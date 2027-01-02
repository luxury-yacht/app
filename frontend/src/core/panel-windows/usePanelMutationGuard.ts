import { useCallback, useEffect, useRef, useSyncExternalStore } from 'react';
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
  const beginMutation = useCallback(
    () => (panelId ? registry.register(panelId, () => mutationBlocker(panelId)) : undefined),
    [panelId, registry]
  );
  // Admission is synchronous. A stale dialog or a second click must never
  // replace another action's guard, even before React renders its busy state.
  const executeMutation = useCallback(
    async (execute: () => Promise<unknown>, key?: string): Promise<boolean> => {
      const release = key
        ? registry.registerMutation(key, panelId, () => mutationBlocker(panelId))
        : beginMutation();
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
    [beginMutation, panelId, registry]
  );

  usePanelLifecycleGuard(panelId, () => (externalLoading ? mutationBlocker(panelId) : null));
  return {
    executeMutation,
    beginMutation,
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
