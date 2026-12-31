import {
  acquireRefreshDomainLease,
  releaseRefreshDomainLease,
  requestRefreshDomain,
  type requestRefreshDomainState,
} from '@/core/data-access';
import {
  localFailure,
  permissionDeniedFailure,
  type RefreshFailure,
} from '@/core/refresh/refreshFailure';
import { getScopedDomainState, subscribe } from '@/core/refresh/store';

export type QueryPageRequestResult = Awaited<ReturnType<typeof requestRefreshDomainState>>;

interface QueryPageRequestCallbacks {
  isCurrent: () => boolean;
  onResult: (result: QueryPageRequestResult) => void;
  onError: (error: unknown) => void;
  onSettled: () => void;
  onPending?: () => void;
  // Browse reports failures in the same scope even after a quiet request was
  // superseded. Typed requests discard every outcome after cancellation.
  acceptsError?: () => boolean;
}

// A failed domain state that carries no failure of its own.
const SNAPSHOT_REQUEST_FAILED = localFailure('Snapshot request failed');

// The failure an executed read settled into its scope's state: the refresh
// layer resolves a failed read rather than rejecting it. A denial is settled
// like any other failure: no warm-up retries.
export const failureOfState = (
  state: { status?: string; error?: RefreshFailure | null; permissionDenied?: boolean } | undefined
): RefreshFailure | null => {
  const error = state?.error ?? null;
  if (state?.permissionDenied) {
    return permissionDeniedFailure(error);
  }
  return state?.status === 'error' ? (error ?? SNAPSHOT_REQUEST_FAILED) : null;
};

// Keep the exact page leased until its consumer changes the declaration.
// The transport commits complete replacements into the scoped store.
export function watchQueryPage(
  request: Parameters<typeof requestRefreshDomainState>[0],
  callbacks: QueryPageRequestCallbacks
): () => void {
  const { domain, scope } = request;
  const lease = { domain, scope, preserveState: request.preserveState };
  let active = true;
  acquireRefreshDomainLease(lease);
  let previous: ReturnType<typeof getScopedDomainState> | undefined;
  const onChange = () => {
    const data = getScopedDomainState(domain, scope);
    if (previous === data || !active || !callbacks.isCurrent()) {
      return;
    }
    const retrying = previous?.status === 'error';
    previous = data;
    if (data.status === 'initialising' && retrying) {
      callbacks.onPending?.();
      return;
    }
    if (data.status !== 'ready' && data.status !== 'error') {
      return;
    }
    callbacks.onResult({ status: 'executed', data });
    callbacks.onSettled();
  };
  const unsubscribe = subscribe(onChange);
  // A second observer of an already delivered page gets the current result.
  onChange();
  void requestRefreshDomain({
    ...request,
    reason: request.reason === 'user' ? 'foreground' : request.reason,
  })
    .then((response) => {
      if (active && response.status === 'blocked' && callbacks.isCurrent()) {
        callbacks.onResult({ status: 'blocked', blockedReason: response.blockedReason });
        callbacks.onSettled();
      }
    })
    .catch((error: unknown) => {
      if (active && (callbacks.acceptsError ?? callbacks.isCurrent)()) {
        callbacks.onError(error);
        callbacks.onSettled();
      }
    });
  return () => {
    active = false;
    unsubscribe();
    releaseRefreshDomainLease(lease);
  };
}
