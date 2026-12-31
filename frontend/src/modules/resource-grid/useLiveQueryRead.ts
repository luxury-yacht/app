import { type DataRequestReason, useRefreshDomainHandle } from '@/core/data-access';
import type { RefreshDomain } from '@/core/refresh/types';
import { failureOfState } from './queryPageRequest';

export const QUERY_WARMUP_RETRY_MS = 1000;

export function useLiveQueryRead<K extends RefreshDomain>({
  domain,
  scope,
  enabled,
  reason = 'foreground',
}: {
  domain: K;
  scope: string;
  enabled: boolean;
  reason?: DataRequestReason;
}) {
  const { state, data } = useRefreshDomainHandle({
    domain,
    scope,
    enabled: enabled && Boolean(scope),
    fetchOnEnable: reason,
  });
  return { payload: data, failure: failureOfState(state) };
}
