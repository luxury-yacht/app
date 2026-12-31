import type { DomainStatus } from '@core/refresh/store';
import { useAutoRefreshLoadingState } from '@/core/refresh/hooks/useAutoRefreshLoadingState';
import { applyPassiveLoadingPolicy } from '@/core/refresh/loadingPolicy';

// An idle map waits for its first read. While paused, that read needs
// an explicit refresh on both the namespace view and the panel tab.
export function useMapSnapshotStatus(status: DomainStatus, enabled: boolean, hasData: boolean) {
  const refresh = useAutoRefreshLoadingState();
  const pending =
    status === 'idle' || status === 'loading' || status === 'initialising' || status === 'updating';
  return applyPassiveLoadingPolicy({
    ...refresh,
    loading: enabled && pending && !hasData,
    hasLoaded: hasData || !enabled,
  });
}
