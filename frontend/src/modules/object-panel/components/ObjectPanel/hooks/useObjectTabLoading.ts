import { useAutoRefreshLoadingState } from '@/core/refresh/hooks/useAutoRefreshLoadingState';
import { applyPassiveLoadingPolicy } from '@/core/refresh/loadingPolicy';
import type { DomainSnapshotState } from '@/core/refresh/store';

// A manual read can settle with an error while auto-refresh is off. Keep
// that result visible instead of asking the user to refresh again.
export function useObjectTabLoading(
  snapshot: Pick<DomainSnapshotState<unknown>, 'data' | 'error'>,
  loading: boolean
) {
  return applyPassiveLoadingPolicy({
    ...useAutoRefreshLoadingState(),
    loading,
    hasLoaded: Boolean(snapshot.data || snapshot.error),
  });
}
