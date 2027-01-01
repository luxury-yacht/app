import { clearTableLayoutCache } from '@shared/components/tables/persistence/gridTablePersistence';
import { ClearGridTablePersistence } from '@/core/backend-api';
import {
  desktopRuntimeAvailable,
  emitBroadcastEvent,
  getWindowIdentity,
} from '@/core/desktop-runtime';
import { reportOperationalError } from '@/utils/errorHandler';

type ResetListener = () => void;
const resetListeners = new Set<ResetListener>();

export const discardWindowGridTableState = (): number => {
  // Invalidate pending changes before a checkpoint can flush them.
  resetListeners.forEach((listener) => {
    try {
      listener();
    } catch {
      /* ignore */
    }
  });
  return clearTableLayoutCache();
};

export const clearAllGridTableState = async (): Promise<number> => {
  const removed = discardWindowGridTableState();
  if (!desktopRuntimeAvailable()) {
    return removed;
  }
  try {
    const cleared = await ClearGridTablePersistence();
    await emitBroadcastEvent('settings:views-reset', getWindowIdentity());
    return typeof cleared === 'number' ? cleared : removed;
  } catch (error) {
    reportOperationalError(error, { source: 'GridTablePersistence', action: 'clearState' });
    return removed;
  }
};

export const subscribeGridTableResetAll = (listener: ResetListener): (() => void) => {
  resetListeners.add(listener);
  return () => {
    resetListeners.delete(listener);
  };
};
