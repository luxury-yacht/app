import { describe, expect, it, vi } from 'vitest';

import {
  ClusterRefreshRuntime,
  transitionClusterAuthState,
  transitionScopedActivationState,
  transitionScopedPermissionState,
  transitionScopedReadinessState,
  transitionScopedStreamState,
} from './refreshRuntime';

describe('transitionScopedStreamState', () => {
  it('keeps one start owner and rejects a stale completion', () => {
    const firstTask = Promise.resolve();
    const replacementTask = Promise.resolve();
    let state = transitionScopedStreamState(
      {
        initialization: { status: 'idle' },
        connection: { status: 'inactive' },
        startRetry: { status: 'idle', failures: 0 },
      },
      { type: 'start-began', task: firstTask }
    );
    state = transitionScopedStreamState(state, { type: 'start-cancelled' });
    state = transitionScopedStreamState(state, {
      type: 'start-began',
      task: replacementTask,
    });

    expect(
      transitionScopedStreamState(state, {
        type: 'start-finished',
        task: firstTask,
      })
    ).toBe(state);
    expect(
      transitionScopedStreamState(state, {
        type: 'start-finished',
        task: replacementTask,
      })
    ).toEqual({
      initialization: { status: 'idle' },
      connection: { status: 'active', cancellationRequested: false },
      startRetry: { status: 'idle', failures: 0 },
    });
  });
});

describe('scoped readiness, permission, and cluster auth transitions', () => {
  it('coalesces deferred intent and resets permission only at a new epoch', () => {
    const first = {
      domain: 'cluster-config' as const,
      scope: 'cluster-a|',
      intents: ['background'] as const,
    };
    let readiness = transitionScopedReadinessState(
      { status: 'ready' },
      { type: 'request-deferred', request: first }
    );
    readiness = transitionScopedReadinessState(readiness, {
      type: 'request-deferred',
      request: {
        ...first,
        intents: ['user'],
        coalesce: true,
      },
    });

    // Merged deferrals keep every intent, so the replay can apply the pause rule.
    expect(readiness).toEqual({
      status: 'waiting',
      request: {
        ...first,
        intents: ['background', 'user'],
        coalesce: true,
      },
    });
    expect(transitionScopedReadinessState(readiness, { type: 'cluster-ready' })).toEqual({
      status: 'ready',
    });

    const denied = transitionScopedPermissionState(
      { status: 'unknown' },
      { type: 'permission-denied' }
    );
    expect(denied).toEqual({ status: 'denied' });
    expect(transitionScopedPermissionState(denied, { type: 'permission-allowed' })).toEqual({
      status: 'allowed',
    });
    expect(transitionScopedPermissionState(denied, { type: 'permission-epoch-reset' })).toEqual({
      status: 'unknown',
    });
  });

  it('makes duplicate auth lifecycle events no-ops', () => {
    const failed = transitionClusterAuthState({ status: 'available' }, { type: 'auth-failed' });
    expect(failed).toEqual({ status: 'failed' });
    expect(transitionClusterAuthState(failed, { type: 'auth-failed' })).toBe(failed);
    expect(transitionClusterAuthState(failed, { type: 'auth-recovered' })).toEqual({
      status: 'available',
    });
  });
});

describe('transitionScopedActivationState', () => {
  it('keeps leases, query/snapshot demand, and a deferred reset in one valid state', () => {
    let state = transitionScopedActivationState(
      { status: 'untracked' },
      { type: 'lease-acquired', demand: 'query' }
    );

    expect(state).toEqual({
      status: 'enabled',
      demands: { query: 1, snapshot: 0 },
      resetOnRelease: false,
    });
    expect(transitionScopedActivationState(state, { type: 'disabled' })).toBe(state);

    // A reset requested while a holder remains waits for the last release.
    state = transitionScopedActivationState(state, { type: 'reset-requested' });
    state = transitionScopedActivationState(state, {
      type: 'lease-acquired',
      demand: 'snapshot',
    });
    state = transitionScopedActivationState(state, {
      type: 'lease-released',
      demand: 'query',
    });

    expect(state).toEqual({
      status: 'enabled',
      demands: { query: 0, snapshot: 1 },
      resetOnRelease: true,
    });

    state = transitionScopedActivationState(state, {
      type: 'lease-released',
      demand: 'snapshot',
    });
    expect(state).toEqual({
      status: 'enabled',
      demands: { query: 0, snapshot: 0 },
      resetOnRelease: true,
    });
    expect(transitionScopedActivationState(state, { type: 'reset-requested' })).toBe(state);
    expect(transitionScopedActivationState(state, { type: 'disabled' })).toEqual({
      status: 'disabled',
    });
  });
});

describe('ClusterRefreshRuntime', () => {
  it('retires old page addresses while keeping a denial until access changes', () => {
    const runtime = new ClusterRefreshRuntime('cluster-a');
    const denied = 'cluster-a|namespace:default?limit=50';
    const page = 'cluster-a|namespace:default?continue=page2&limit=50';
    for (const scope of [denied, page]) {
      runtime.acquireScopedLease('pods', scope);
      if (scope === denied) {
        runtime.markPermissionDenied('pods', scope);
      } else {
        runtime.markPermissionAllowed('pods', scope);
      }
      runtime.releaseScopedLease('pods', scope);
      runtime.disableScopedDomain('pods', scope);
    }
    expect(runtime.getKnownScopes('pods')).toEqual([denied]);
    expect(runtime.isScopedDomainEnabled('pods', page)).toBe(false);
    expect(runtime.isPermissionDenied('pods', denied)).toBe(true);
    runtime.resetPermissionEpoch();
    expect(runtime.getKnownScopes('pods')).toEqual([]);
  });

  it('lists exactly the leased scopes as enabled', () => {
    const runtime = new ClusterRefreshRuntime('cluster-a');

    runtime.acquireScopedLease('pods', 'cluster-a|namespace:default');
    runtime.acquireScopedLease('pods', 'cluster-a|namespace:kube-system');
    expect(runtime.hasEnabledScopedSources('pods')).toBe(true);
    expect(runtime.getEnabledScopes('pods')).toEqual([
      'cluster-a|namespace:default',
      'cluster-a|namespace:kube-system',
    ]);

    runtime.releaseScopedLease('pods', 'cluster-a|namespace:default');
    expect(runtime.disableScopedDomain('pods', 'cluster-a|namespace:default')).toEqual({
      previous: true,
      changed: true,
    });
    expect(runtime.getEnabledScopes('pods')).toEqual(['cluster-a|namespace:kube-system']);
    expect(runtime.isScopedDomainEnabled('pods', 'cluster-a|namespace:default')).toBe(false);
  });

  it('keeps a held scope enabled when asked to disable it', () => {
    const runtime = new ClusterRefreshRuntime('cluster-a');

    runtime.acquireScopedLease('nodes', 'cluster-a|');
    runtime.acquireScopedLease('nodes', 'cluster-a|?limit=50&sort=name&sortDirection=asc');
    runtime.releaseScopedLease('nodes', 'cluster-a|?limit=50&sort=name&sortDirection=asc');
    runtime.disableScopedDomain('nodes', 'cluster-a|?limit=50&sort=name&sortDirection=asc');

    expect(runtime.disableScopedDomain('nodes', 'cluster-a|')).toEqual({
      previous: true,
      changed: false,
    });
    expect(runtime.getEnabledScopes('nodes')).toEqual(['cluster-a|']);
  });

  it('defers a reset of a held scope to its last release', () => {
    const runtime = new ClusterRefreshRuntime('cluster-a');

    expect(runtime.deferResetUntilReleased('object-details', 'cluster-a|ns:/v1:Pod:a')).toBe(false);
    runtime.acquireScopedLease('object-details', 'cluster-a|ns:/v1:Pod:a');
    runtime.acquireScopedLease('object-details', 'cluster-a|ns:/v1:Pod:a');
    expect(runtime.deferResetUntilReleased('object-details', 'cluster-a|ns:/v1:Pod:a')).toBe(true);

    expect(runtime.releaseScopedLease('object-details', 'cluster-a|ns:/v1:Pod:a')).toMatchObject({
      lastLease: false,
      resetOnRelease: false,
    });
    expect(runtime.releaseScopedLease('object-details', 'cluster-a|ns:/v1:Pod:a')).toMatchObject({
      lastLease: true,
      resetOnRelease: true,
    });
  });

  it('owns async streaming lifecycle bookkeeping', async () => {
    const runtime = new ClusterRefreshRuntime('cluster-a');
    const startPromise = Promise.resolve();

    runtime.beginStreamingStart('cluster-config', 'cluster-a|', startPromise);
    expect(runtime.isStreamingStartingOrActive('cluster-config', 'cluster-a|')).toBe(true);
    expect(runtime.getStreamingScopes()).toEqual([
      { domain: 'cluster-config', scope: 'cluster-a|' },
    ]);

    await startPromise;
    runtime.finishStreamingStart('cluster-config', 'cluster-a|', startPromise);

    const pending = runtime.cancelStreamingStart('cluster-config', 'cluster-a|');
    expect(pending).toBeNull();
    expect(runtime.isStreamingCancelled('cluster-config', 'cluster-a|')).toBe(true);

    runtime.markStreamingStopped('cluster-config', 'cluster-a|');
    runtime.clearStreamingCancelled('cluster-config', 'cluster-a|');

    expect(runtime.isStreamingStartingOrActive('cluster-config', 'cluster-a|')).toBe(false);
    expect(runtime.isStreamingCancelled('cluster-config', 'cluster-a|')).toBe(false);
  });

  it('aborts an in-flight read and cleans up without dropping the lease', () => {
    const runtime = new ClusterRefreshRuntime('cluster-a');
    const controller = new AbortController();
    const cleanup = vi.fn();
    const request = {
      controller,
      cleanup,
      intent: 'background' as const,
      requestId: 1,
      contextVersion: 0,
      domain: 'cluster-config' as const,
      scope: 'cluster-a|',
    };

    const key = runtime.setInFlight(request);
    runtime.acquireScopedLease('cluster-config', 'cluster-a|');
    runtime.teardownInFlight(key, request);

    expect(controller.signal.aborted).toBe(true);
    expect(cleanup).toHaveBeenCalled();
    expect(runtime.getInFlight('cluster-config', 'cluster-a|')).toBeUndefined();

    expect(runtime.getEnabledScopes('cluster-config')).toEqual(['cluster-a|']);
  });

  it('ignores stale settle and cancel events after a request is replaced', () => {
    const runtime = new ClusterRefreshRuntime('cluster-a');
    const scope = 'cluster-a|';
    const firstRequest = {
      controller: new AbortController(),
      intent: 'background' as const,
      requestId: 1,
      contextVersion: 0,
      domain: 'cluster-config' as const,
      scope,
    };
    const replacementRequest = {
      ...firstRequest,
      controller: new AbortController(),
      intent: 'user' as const,
      requestId: 2,
    };

    const key = runtime.setInFlight(firstRequest);
    runtime.setInFlight(replacementRequest);

    expect(runtime.settleInFlight('cluster-config', scope, firstRequest.requestId)).toBeUndefined();
    expect(runtime.teardownInFlight(key, firstRequest)).toBeUndefined();
    expect(replacementRequest.controller.signal.aborted).toBe(false);
    expect(runtime.getInFlight('cluster-config', scope)?.requestId).toBe(
      replacementRequest.requestId
    );

    expect(runtime.settleInFlight('cluster-config', scope, replacementRequest.requestId)).toEqual(
      replacementRequest
    );
    expect(runtime.getInFlight('cluster-config', scope)).toBeUndefined();
  });

  it('reference-counts scoped leases so concurrent holders share one enable', () => {
    const runtime = new ClusterRefreshRuntime('cluster-a');

    expect(runtime.hasScopedLease('nodes', 'cluster-a|')).toBe(false);
    expect(runtime.getScopedLeaseCount('nodes', 'cluster-a|')).toBe(0);

    // Old table instance acquires the first lease.
    expect(runtime.acquireScopedLease('nodes', 'cluster-a|')).toEqual({
      count: 1,
      firstLease: true,
      activationChanged: true,
    });
    // New instance mounts before the old one unmounts: shares the lease.
    expect(runtime.acquireScopedLease('nodes', 'cluster-a|')).toEqual({
      count: 2,
      firstLease: false,
      activationChanged: false,
    });
    expect(runtime.hasScopedLease('nodes', 'cluster-a|')).toBe(true);

    // Old instance unmounts: a holder remains, so this is not the last lease.
    expect(runtime.releaseScopedLease('nodes', 'cluster-a|')).toEqual({
      count: 1,
      lastLease: false,
      hadLease: true,
      resetOnRelease: false,
    });
    expect(runtime.hasScopedLease('nodes', 'cluster-a|')).toBe(true);

    // New instance unmounts: the final lease is gone.
    expect(runtime.releaseScopedLease('nodes', 'cluster-a|')).toEqual({
      count: 0,
      lastLease: true,
      hadLease: true,
      resetOnRelease: false,
    });
    expect(runtime.hasScopedLease('nodes', 'cluster-a|')).toBe(false);

    // Over-release is a no-op and never produces a negative count.
    expect(runtime.releaseScopedLease('nodes', 'cluster-a|')).toEqual({
      count: 0,
      lastLease: false,
      hadLease: false,
      resetOnRelease: false,
    });
    expect(runtime.getScopedLeaseCount('nodes', 'cluster-a|')).toBe(0);
  });

  it('tracks query and snapshot demand independently within one scoped lease count', () => {
    const runtime = new ClusterRefreshRuntime('cluster-a');
    const scope = 'cluster-a|';

    expect(runtime.acquireScopedLease('nodes', scope, 'query')).toEqual({
      count: 1,
      firstLease: true,
      activationChanged: true,
    });
    expect(runtime.getScopedLeaseCount('nodes', scope, 'query')).toBe(1);
    expect(runtime.getScopedLeaseCount('nodes', scope, 'snapshot')).toBe(0);

    expect(runtime.acquireScopedLease('nodes', scope, 'snapshot')).toEqual({
      count: 2,
      firstLease: false,
      activationChanged: false,
    });
    expect(runtime.getScopedLeaseCount('nodes', scope)).toBe(2);
    expect(runtime.hasScopedDemand('nodes', scope, 'snapshot')).toBe(true);

    expect(runtime.releaseScopedLease('nodes', scope, 'query')).toEqual({
      count: 1,
      lastLease: false,
      hadLease: true,
      resetOnRelease: false,
    });
    expect(runtime.hasScopedDemand('nodes', scope, 'query')).toBe(false);
    expect(runtime.hasScopedDemand('nodes', scope, 'snapshot')).toBe(true);

    expect(runtime.releaseScopedLease('nodes', scope, 'snapshot')).toEqual({
      count: 0,
      lastLease: true,
      hadLease: true,
      resetOnRelease: false,
    });
  });
});
