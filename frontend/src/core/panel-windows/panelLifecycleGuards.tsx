import './panelLifecycleGuards.css';
import type React from 'react';
import {
  createContext,
  useContext,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
} from 'react';
import { errorHandler } from '@/utils/errorHandler';

export type PanelBlockReason = 'unsaved-yaml' | 'mutation-in-flight' | 'transfer-in-flight';

export interface PanelLifecycleBlocker {
  panelId?: string;
  reason: PanelBlockReason;
  focus: () => void;
}

type PanelGuard = () => PanelLifecycleBlocker | null;
type WindowPanelGuard = (panelId: string) => PanelLifecycleBlocker | null;

export class PanelLifecycleGuardRegistry {
  readonly #transfers = new Map<
    string,
    { panelIds: readonly string[]; status: string; clusterId: string | null }
  >();
  readonly #listeners = new Set<() => void>();
  subscribe = (listener: () => void) => {
    this.#listeners.add(listener);
    return () => {
      this.#listeners.delete(listener);
    };
  };
  isFrozen = (exceptTransactionId?: string) =>
    Array.from(this.#transfers.keys()).some((id) => id !== exceptTransactionId);
  isWindowFrozen = () =>
    Array.from(this.#transfers.values()).some((entry) => entry.clusterId === null);
  isClusterFrozen = (clusterId: string) =>
    Array.from(this.#transfers.values()).some(
      (entry) => entry.clusterId === null || entry.clusterId === clusterId
    );
  frozenStatus = () =>
    Array.from(this.#transfers.values()).find((entry) => entry.clusterId === null)?.status ?? '';
  freeze(transferId: string, panelIds: readonly string[], status = 'Moving panels…'): void {
    this.#freeze(transferId, panelIds, status, null);
  }
  freezeCluster(transferId: string, clusterId: string, panelIds: readonly string[]): void {
    this.#freeze(transferId, panelIds, '', clusterId);
  }
  #freeze(
    transferId: string,
    panelIds: readonly string[],
    status: string,
    clusterId: string | null
  ): void {
    this.#transfers.set(transferId, { panelIds: [...panelIds], status, clusterId });
    this.#notify();
  }
  releaseTransfer(transferId: string): void {
    if (!this.#transfers.delete(transferId)) {
      return;
    }
    this.#notify();
  }
  readonly #guards = new Map<string, Set<PanelGuard>>();

  register(panelId: string, guard: PanelGuard): () => void {
    const guards = this.#guards.get(panelId) ?? new Set<PanelGuard>();
    guards.add(guard);
    this.#guards.set(panelId, guards);
    return () => {
      guards.delete(guard);
      if (guards.size === 0) {
        this.#guards.delete(panelId);
      }
    };
  }

  // A table and a panel in this window can both ask for the same action.
  // Only the initiating panel owns a close blocker.
  readonly #mutations = new Map<string, { panelId: string | null; guard: PanelGuard }>();
  hasMutation = (key: string): boolean => this.#mutations.has(key);

  registerMutation(key: string, panelId: string | null, guard: PanelGuard): (() => void) | null {
    if (this.#mutations.has(key)) {
      return null;
    }
    this.#mutations.set(key, { panelId, guard });
    this.#notify();
    return () => {
      this.#mutations.delete(key);
      this.#notify();
    };
  }

  #notify(): void {
    for (const listener of this.#listeners) {
      listener();
    }
  }

  readonly #windowGuards = new Set<WindowPanelGuard>();

  /** Adds a guard asked about every panel, whether or not it is mounted. */
  registerForWindow(guard: WindowPanelGuard): () => void {
    this.#windowGuards.add(guard);
    return () => {
      this.#windowGuards.delete(guard);
    };
  }

  #guardsFor(panelId: string): PanelGuard[] {
    return [
      ...(this.#guards.get(panelId) ?? []),
      ...Array.from(this.#mutations.values())
        .filter((entry) => entry.panelId === panelId)
        .map((entry) => entry.guard),
      ...Array.from(this.#windowGuards, (guard) => () => guard(panelId)),
    ];
  }

  firstBlocker(panelIds: readonly string[]): PanelLifecycleBlocker | null {
    for (const panelId of panelIds) {
      if (Array.from(this.#transfers.values()).some((entry) => entry.panelIds.includes(panelId))) {
        return {
          panelId,
          reason: 'transfer-in-flight',
          focus: () =>
            errorHandler.warn('Wait for the panel move to finish.', { title: 'Moving panels' }),
        };
      }
      for (const guard of this.#guardsFor(panelId)) {
        const blocker = guard();
        if (blocker) {
          return {
            ...blocker,
            panelId,
            focus: () => {
              blocker.focus();
              const unsaved = blocker.reason === 'unsaved-yaml';
              errorHandler.warn(
                unsaved
                  ? 'Save or discard your YAML changes before closing or moving this panel.'
                  : 'Wait for the current operation to finish before closing or moving this panel.',
                { title: unsaved ? 'Unsaved YAML changes' : 'Operation in progress' }
              );
            },
          };
        }
      }
    }
    return null;
  }
}

// Keep the renderer inert from the guard decision through publication. The
// caller releases the transaction only after disposal commits or is cancelled.
export async function preparePanelClose({
  guards,
  transactionId,
  panelIds,
  status,
  flush,
  focusBlocker,
  clusterId,
}: {
  guards: PanelLifecycleGuardRegistry;
  transactionId: string;
  panelIds: readonly string[];
  status: string;
  flush: () => Promise<void>;
  focusBlocker: (blocker: PanelLifecycleBlocker) => void;
  clusterId?: string;
}): Promise<boolean> {
  if (clusterId ? guards.isClusterFrozen(clusterId) : guards.isFrozen()) {
    return false;
  }
  const blocker = guards.firstBlocker(panelIds);
  if (blocker) {
    focusBlocker(blocker);
    return false;
  }
  if (clusterId) {
    guards.freezeCluster(transactionId, clusterId, panelIds);
  } else {
    guards.freeze(transactionId, panelIds, status);
  }
  try {
    await flush();
    return true;
  } catch (error) {
    guards.releaseTransfer(transactionId);
    throw error;
  }
}

const PanelLifecycleGuardContext = createContext<PanelLifecycleGuardRegistry | null>(null);

function PanelTransferStatus({ status }: Readonly<{ status: string }>) {
  const [visible, setVisible] = useState(false);
  useEffect(() => {
    // Brief handoffs need no status. The provider guards input immediately,
    // independently of this delayed indicator.
    const timer = window.setTimeout(() => setVisible(true), 500);
    return () => window.clearTimeout(timer);
  }, []);

  return visible ? <output className="panel-transfer-status">{status}</output> : null;
}

export const PanelLifecycleGuardProvider: React.FC<{ children: React.ReactNode }> = ({
  children,
}) => {
  const registry = useMemo(() => new PanelLifecycleGuardRegistry(), []);
  const surface = useRef<HTMLDivElement>(null);
  const status = useSyncExternalStore(registry.subscribe, registry.frozenStatus, () => '');
  const frozen = Boolean(status);
  useLayoutEffect(() => {
    const update = () => {
      if (surface.current) {
        surface.current.inert = registry.isWindowFrozen();
      }
    };
    const cancel = registry.subscribe(update);
    const blockInput = (event: Event) => {
      const clusterId =
        event.target instanceof Element
          ? event.target.closest<HTMLElement>('[data-panel-lifecycle-cluster]')?.dataset
              .panelLifecycleCluster
          : undefined;
      if (!(clusterId ? registry.isClusterFrozen(clusterId) : registry.isWindowFrozen())) {
        return;
      }
      event.preventDefault();
      event.stopImmediatePropagation();
    };
    const events = ['keydown', 'beforeinput', 'pointerdown', 'click', 'contextmenu'];
    for (const name of events) {
      window.addEventListener(name, blockInput, true);
    }
    return () => {
      cancel();
      for (const name of events) {
        window.removeEventListener(name, blockInput, true);
      }
    };
  }, [registry]);
  return (
    <PanelLifecycleGuardContext.Provider value={registry}>
      <div ref={surface} className="panel-lifecycle-surface" inert={frozen}>
        {children}
      </div>
      {frozen && <PanelTransferStatus status={status} />}
    </PanelLifecycleGuardContext.Provider>
  );
};

// Wrap every surface a cluster owns in this, portaled menus included. Closing a cluster
// tab freezes only what is inside; other tabs, menus, and navigation stay usable.
export function PanelLifecycleClusterSurface({
  clusterId,
  children,
}: Readonly<{ clusterId: string; children: React.ReactNode }>) {
  const registry = useContext(PanelLifecycleGuardContext);
  const surface = useRef<HTMLDivElement>(null);
  const subscribe = registry?.subscribe ?? (() => () => undefined);
  const frozen = useSyncExternalStore(
    subscribe,
    () => registry?.isClusterFrozen(clusterId) ?? false,
    () => false
  );
  useLayoutEffect(() => {
    const update = () => {
      if (surface.current) {
        surface.current.inert = registry?.isClusterFrozen(clusterId) ?? false;
      }
    };
    update();
    return registry?.subscribe(update);
  }, [registry, clusterId]);
  const blockInput = (event: React.SyntheticEvent) => {
    if (registry?.isClusterFrozen(clusterId)) {
      event.preventDefault();
      event.stopPropagation();
    }
  };
  return (
    <div
      ref={surface}
      className="panel-lifecycle-surface"
      data-panel-lifecycle-cluster={clusterId}
      inert={frozen}
      onClickCapture={blockInput}
      onPointerDownCapture={blockInput}
      onKeyDownCapture={blockInput}
      onBeforeInputCapture={blockInput}
      onContextMenuCapture={blockInput}
    >
      {children}
    </div>
  );
}

export const usePanelLifecycleGuardRegistry = (): PanelLifecycleGuardRegistry => {
  const registry = useContext(PanelLifecycleGuardContext);
  if (!registry) {
    throw new Error('Panel lifecycle guards require PanelLifecycleGuardProvider');
  }
  return registry;
};

export const useOptionalPanelLifecycleGuardRegistry = (): PanelLifecycleGuardRegistry | null =>
  useContext(PanelLifecycleGuardContext);

export const usePanelLifecycleGuard = (panelId: string | null, guard: PanelGuard): void => {
  const registry = useContext(PanelLifecycleGuardContext);
  const guardRef = useRef(guard);
  guardRef.current = guard;
  useEffect(() => {
    if (!registry || !panelId) {
      return;
    }
    return registry.register(panelId, () => guardRef.current());
  }, [panelId, registry]);
};

/** Guards every panel of this window, including panels that are not mounted. */
export const useWindowPanelGuard = (guard: WindowPanelGuard): void => {
  const registry = usePanelLifecycleGuardRegistry();
  const guardRef = useRef(guard);
  guardRef.current = guard;
  useEffect(() => registry.registerForWindow((panelId) => guardRef.current(panelId)), [registry]);
};
