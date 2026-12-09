import { DeleteCostProvider, ReorderCostProviders, SaveCostProvider } from '@core/backend-api';
import type { backend } from '@core/backend-api/models';
import { emitBroadcastEvent, onBroadcastEvent } from '@core/desktop-runtime';
import { reportOperationalError } from '@/utils/errorHandler';

// Any provider change can change which provider any cluster uses, so every
// window reloads every cluster's cost data.
async function broadcastCostProvidersChanged(): Promise<void> {
  try {
    await emitBroadcastEvent('settings:cost-providers-changed', undefined);
  } catch (error) {
    reportOperationalError(error, {
      source: 'Cost Data',
      action: 'broadcast-cost-provider-change',
    });
  }
}

export const onCostProvidersChanged = (reload: () => void): (() => void) =>
  onBroadcastEvent('settings:cost-providers-changed', () => reload());

/** Adds a provider (empty `id`) or edits one, and sets the clusters that always use it. */
export async function saveCostProvider(request: backend.SaveCostProviderRequest): Promise<void> {
  await SaveCostProvider(request);
  await broadcastCostProvidersChanged();
}

/** Deletes a provider; its clusters go back to automatic matching. */
export async function deleteCostProvider(id: string): Promise<void> {
  await DeleteCostProvider(id);
  await broadcastCostProvidersChanged();
}

/** Sets the order automatic matching searches. */
export async function reorderCostProviders(ids: string[]): Promise<void> {
  await ReorderCostProviders(ids);
  await broadcastCostProvidersChanged();
}
