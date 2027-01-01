import {
  clearTableLayoutCache,
  currentTableRevision,
} from '@shared/components/tables/persistence/gridTablePersistence';
import { ClearGridTablePersistence } from '@/core/backend-api';
import { desktopRuntimeAvailable } from '@/core/desktop-runtime';
import { reportOperationalError } from '@/utils/errorHandler';

type ResetListener = () => void;
const resetListeners = new Set<ResetListener>();

export const discardWindowGridTableState = (revision = currentTableRevision() + 1): number => {
  // The initiating window can receive the event and command reply in either order.
  if (revision <= currentTableRevision()) {
    return 0;
  }
  // Invalidate pending changes before a checkpoint can flush them.
  resetListeners.forEach((listener) => {
    try {
      listener();
    } catch {
      /* ignore */
    }
  });
  return clearTableLayoutCache(revision);
};

export const clearAllGridTableState = async (): Promise<number> => {
  if (!desktopRuntimeAvailable()) {
    return discardWindowGridTableState();
  }
  try {
    const { revision, removed } = await ClearGridTablePersistence();
    discardWindowGridTableState(revision);
    return removed;
  } catch (error) {
    reportOperationalError(error, { source: 'GridTablePersistence', action: 'clearState' });
    return 0;
  }
};

export const subscribeGridTableResetAll = (listener: ResetListener): (() => void) => {
  resetListeners.add(listener);
  return () => {
    resetListeners.delete(listener);
  };
};
