import { useCallback, useEffect, useMemo, useRef, useSyncExternalStore } from 'react';
import {
  type PanelLifecycleBlocker,
  usePanelLifecycleGuard,
  usePanelLifecycleGuardRegistry,
} from './panelLifecycleGuards';

const mutationBlocker = (panelId: string | null): PanelLifecycleBlocker => ({
  reason: 'mutation-in-flight',
  focus: () => {
    if (!panelId || typeof document === 'undefined') {
      return;
    }
    Array.from(document.querySelectorAll<HTMLElement>('[data-panel-id]'))
      .find((element) => element.dataset.panelId === panelId)
      ?.focus();
  },
});

/** A request owns its guard until settlement, even if switching clusters unmounts its UI. */
export function usePanelMutationGuard(panelId: string | null, externalLoading = false) {
  const registry = usePanelLifecycleGuardRegistry();
  const register = useCallback(
    (key?: string) => {
      const guard = () => mutationBlocker(panelId);
      if (key) {
        return registry.registerMutation(key, panelId, guard);
      }
      return panelId ? registry.register(panelId, guard) : undefined;
    },
    [panelId, registry]
  );
  // Nested forms (drain, rollback, forwarding) report admission and settlement in pairs.
  const onMutationChange = useMemo(() => {
    const releases: Array<() => void> = [];
    return (inFlight: boolean) => {
      if (inFlight) {
        const release = register();
        if (release) {
          releases.push(release);
        }
      } else {
        releases.pop()?.();
      }
    };
  }, [register]);
  // Admission is synchronous. A stale dialog or a second click must never
  // replace another action's guard, even before React renders its busy state.
  const executeMutation = useCallback(
    async (execute: () => Promise<unknown>, key?: string): Promise<boolean> => {
      const release = register(key);
      if (release === null) {
        return false;
      }
      try {
        await execute();
        return true;
      } finally {
        release?.();
      }
    },
    [register]
  );

  usePanelLifecycleGuard(panelId, () => (externalLoading ? mutationBlocker(panelId) : null));
  return {
    executeMutation,
    onMutationChange,
    isPending: registry.hasMutation,
    subscribe: registry.subscribe,
  };
}

/** A reopened confirmation belongs to the same running request, even after remount. */
export function usePendingConfirmation(
  { subscribe, isPending }: ReturnType<typeof usePanelMutationGuard>,
  key: string | null,
  dismiss: (() => void) | undefined
) {
  const pending = useSyncExternalStore(subscribe, () => key !== null && isPending(key));
  const previous = useRef<string | null>(null);
  useEffect(() => {
    if (key && previous.current === key && !pending) {
      dismiss?.();
    }
    previous.current = pending ? key : null;
  }, [dismiss, key, pending]);
  return pending;
}
