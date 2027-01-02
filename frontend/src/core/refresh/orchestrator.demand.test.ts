/**
 * frontend/src/core/refresh/orchestrator.demand.test.ts
 *
 * Demand contract of the refresh layer, driven through the real orchestrator,
 * runtimes, store, domain registrations, and stream managers. Only the
 * refresh HTTP API and the named-stream sockets are faked
 * (test-utils/appState).
 * Each test states what the backend is asked for: which scopes are read and
 * which stream subscriptions are open.
 */

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import {
  acquireRefreshDomainLease,
  releaseRefreshDomainLease,
  requestContextRefresh,
  requestRefreshDomain,
  requestRefreshDomainState,
  resetRefreshDomain,
} from '@/core/data-access/dataAccess';
import { eventBus } from '@/core/events';
import {
  flushRefreshWork,
  installAppStateHarness,
  markClusterReady,
  setAutoRefresh,
} from '@/test-utils/appState/harness';
import {
  type SnapshotRequest,
  snapshotResponse,
  statusResponse,
  streamKey,
} from '@/test-utils/appState/transport';
import { makeErrorStatus } from '@/test-utils/errorStatusFixtures';
import { testScope } from '@/test-utils/refreshScope';
import { clusterReadiness } from './clusterReadiness';
import { refreshOrchestrator } from './orchestrator';
import {
  makeCatalogSnapshotPayload,
  makeClusterEventsSnapshotPayload,
} from './refreshContractTestBuilders';
import { getScopedDomainState, setScopedDomainState } from './store';
import { resourceStreamManager } from './streaming/resourceStreamManager';
import type { RefreshDomain } from './types';

const yamlScope = (clusterId: string) => testScope(clusterId, 'default:apps/v1:Deployment:web');
const eventsScope = (clusterId: string) => testScope(clusterId, '');
const overviewScope = (clusterId: string) => testScope(clusterId, '');
const namespaceScope = (clusterId: string, namespace = 'team-a') =>
  testScope(clusterId, `namespace:${namespace}`);

const defaultPayload = (domain: RefreshDomain): unknown =>
  domain === 'cluster-events' ? makeClusterEventsSnapshotPayload() : {};

const app = installAppStateHarness({ streams: 'manual' });

let snapshotVersion = 0;

/** A fresh snapshot version for every read, as a changing backend answers. */
const answerRead = ({ domain, scope }: SnapshotRequest) => {
  snapshotVersion += 1;
  return snapshotResponse({
    domain,
    scope,
    version: snapshotVersion,
    payload: defaultPayload(domain as RefreshDomain),
    itemCount: 0,
  });
};

/** A read the backend never answers; it settles only when the client aborts. */
const stalledRead = (signal: AbortSignal | null): Promise<Response> =>
  new Promise((_resolve, reject) => {
    signal?.addEventListener('abort', () => reject(signal.reason));
  });

const answerReads = () => {
  app.snapshots.respond(answerRead);
};

/** Scopes read since the last reset, in order. */
const reads = (domain?: RefreshDomain): string[] =>
  app.snapshots.reads(domain).map((read) => `${read.domain} ${read.scope}`);

const readsOf = (domain: RefreshDomain, scope: string): number =>
  reads(domain).filter((entry) => entry === `${domain} ${scope}`).length;

const resultVersion = (result: { version?: number }): number => {
  if (result.version === undefined) {
    throw new Error('Expected an initial versioned query result');
  }
  return result.version;
};

const advance = async (ms: number) => {
  await vi.advanceTimersByTimeAsync(ms);
  await flushRefreshWork();
};

const settle = async () => {
  await flushRefreshWork();
  await vi.advanceTimersByTimeAsync(0);
  await flushRefreshWork();
};

beforeEach(() => {
  vi.useFakeTimers();
  setAutoRefresh(true);
  answerReads();
});

afterEach(async () => {
  await vi.runOnlyPendingTimersAsync();
  vi.useRealTimers();
});

describe('live YAML leases', () => {
  it('accepts an initial result and server replacements without scheduling client reads', async () => {
    markClusterReady('yaml-a');
    const scope = yamlScope('yaml-a');
    const domain = 'object-yaml';
    acquireRefreshDomainLease({ domain, scope });
    await settle();
    app.streams.acknowledge(domain, scope);
    await advance(60_000);

    expect(readsOf(domain, scope)).toBe(1);
    const initial = getScopedDomainState(domain, scope);
    expect(initial.status).toBe('ready');

    app.streams.poll(domain, scope);
    await settle();
    expect(getScopedDomainState(domain, scope).version).toBeGreaterThan(resultVersion(initial));
    expect(readsOf(domain, scope)).toBe(2);
    expect(app.streams.requests()).toHaveLength(1);
    releaseRefreshDomainLease({ domain, scope });
    await settle();
    expect(app.streams.active()).toEqual([]);
  });

  it('keeps the other cluster live when the same object closes in one cluster', async () => {
    markClusterReady('yaml-b1');
    markClusterReady('yaml-b2');
    const first = yamlScope('yaml-b1');
    const second = yamlScope('yaml-b2');
    const domain = 'object-yaml';
    acquireRefreshDomainLease({ domain, scope: first });
    acquireRefreshDomainLease({ domain, scope: second });
    await settle();
    const initial = getScopedDomainState(domain, second);
    releaseRefreshDomainLease({ domain, scope: first });
    await settle();
    app.snapshots.clearReads();

    app.streams.poll(domain, first);
    app.streams.poll(domain, second);
    await settle();

    expect(reads(domain)).toEqual([streamKey(domain, second)]);
    expect(getScopedDomainState(domain, second).version).toBeGreaterThan(resultVersion(initial));
    releaseRefreshDomainLease({ domain, scope: second });
  });

  it('waits for the server to recover an initial failure and closes a paused watch', async () => {
    markClusterReady('yaml-fail');
    const scope = yamlScope('yaml-fail');
    const domain = 'object-yaml';
    app.snapshots.respond(() => statusResponse(makeErrorStatus('InternalError')));
    acquireRefreshDomainLease({ domain, scope });
    await settle();
    app.streams.acknowledge(domain, scope);
    await advance(130_000);
    expect(getScopedDomainState(domain, scope).status).toBe('error');
    expect(readsOf(domain, scope)).toBe(1);

    answerReads();
    app.streams.poll(domain, scope);
    await settle();
    expect(getScopedDomainState(domain, scope)).toMatchObject({ status: 'ready', error: null });
    setAutoRefresh(false);
    await advance(130_000);
    expect(app.streams.active()).toEqual([]);
    expect(readsOf(domain, scope)).toBe(2);

    setAutoRefresh(true);
    await settle();
    expect(readsOf(domain, scope)).toBe(3);
    releaseRefreshDomainLease({ domain, scope });
    expect(app.errors.take((record) => record.kinds.includes('toast'))).toHaveLength(1);
  });
});

describe('waiting for the first query result', () => {
  const stallReads = () => {
    app.snapshots.respond(({ signal }) => stalledRead(signal));
  };

  it('leaves one acknowledged watch pending without a competing client timeout', async () => {
    markClusterReady('stall-a');
    const scope = yamlScope('stall-a');
    stallReads();
    acquireRefreshDomainLease({ domain: 'object-yaml', scope });
    await settle();
    app.streams.acknowledge('object-yaml', scope);
    await advance(90_000);

    expect(getScopedDomainState('object-yaml', scope)).toMatchObject({
      status: 'initialising',
      error: null,
    });
    expect(readsOf('object-yaml', scope)).toBe(1);
    expect(app.streams.active()).toEqual([streamKey('object-yaml', scope)]);
    releaseRefreshDomainLease({ domain: 'object-yaml', scope });
  });

  it('records nothing when a release cancels a stalled watch', async () => {
    markClusterReady('stall-b');
    const scope = yamlScope('stall-b');
    stallReads();
    acquireRefreshDomainLease({ domain: 'object-yaml', scope, preserveState: true });
    await settle();
    await advance(5_000);

    releaseRefreshDomainLease({ domain: 'object-yaml', scope, preserveState: true });
    await advance(20_000);

    expect(getScopedDomainState('object-yaml', scope).error).toBeNull();
  });

  // Activation cancels in-flight reads while their scopes stay leased; that is
  // the backend being re-warmed, not the read failing.
  it('records nothing when foreground activation cancels a stalled watch', async () => {
    markClusterReady('stall-c');
    const scope = yamlScope('stall-c');
    stallReads();
    acquireRefreshDomainLease({ domain: 'object-yaml', scope });
    await settle();
    await advance(5_000);

    clusterReadiness.beginForegroundActivation('stall-c');
    await advance(20_000);

    expect(getScopedDomainState('object-yaml', scope).error).toBeNull();
    clusterReadiness.endForegroundActivation('stall-c');
    releaseRefreshDomainLease({ domain: 'object-yaml', scope });
  });
});

describe('retained data', () => {
  it('keeps a preserved scope’s rows through release and paints them on re-acquire', async () => {
    markClusterReady('retain-a');
    const scope = eventsScope('retain-a');
    acquireRefreshDomainLease({ domain: 'cluster-events', scope, preserveState: true });
    await settle();
    app.streams.acknowledge('cluster-events', scope);
    await settle();
    const painted = getScopedDomainState('cluster-events', scope).data;
    expect(painted).toBeTruthy();

    releaseRefreshDomainLease({ domain: 'cluster-events', scope, preserveState: true });
    await settle();
    expect(getScopedDomainState('cluster-events', scope).data).toBe(painted);

    app.snapshots.clearReads();
    acquireRefreshDomainLease({ domain: 'cluster-events', scope, preserveState: true });
    expect(getScopedDomainState('cluster-events', scope).data).toBe(painted);
    releaseRefreshDomainLease({ domain: 'cluster-events', scope, preserveState: true });
  });
});

describe('resetting a leased scope', () => {
  it('keeps rows a holder still shows, then clears them on the last release', async () => {
    markClusterReady('reset-a');
    const scope = yamlScope('reset-a');
    acquireRefreshDomainLease({ domain: 'object-details', scope, preserveState: true });
    await requestRefreshDomain({ domain: 'object-details', scope, reason: 'startup' });
    await settle();
    expect(getScopedDomainState('object-details', scope).data).toBeTruthy();

    resetRefreshDomain('object-details', scope);
    expect(getScopedDomainState('object-details', scope).data).toBeTruthy();

    releaseRefreshDomainLease({ domain: 'object-details', scope, preserveState: true });
    await settle();
    expect(getScopedDomainState('object-details', scope).data).toBeNull();
  });
});

describe('quiet live queries', () => {
  it('keeps the initial events result when a quiet stream acknowledges', async () => {
    markClusterReady('stream-a');
    const scope = eventsScope('stream-a');
    acquireRefreshDomainLease({ domain: 'cluster-events', scope });
    await settle();
    expect(app.streams.active()).toContain(streamKey('cluster-events', scope));

    app.streams.acknowledge('cluster-events', scope);
    await settle();
    expect(getScopedDomainState('cluster-events', scope).data).toBeTruthy();

    app.snapshots.clearReads();
    await advance(15_000);
    expect(readsOf('cluster-events', scope)).toBe(0);
    releaseRefreshDomainLease({ domain: 'cluster-events', scope });
  });

  it('uses the shared backend cadence for overview while connected and ignores late ticks', async () => {
    markClusterReady('overview-poll');
    const scope = overviewScope('overview-poll');
    acquireRefreshDomainLease({ domain: 'cluster-overview', scope });
    await settle();
    app.streams.acknowledge('cluster-overview', scope);
    await settle();

    app.snapshots.clearReads();
    await advance(20_000);
    expect(readsOf('cluster-overview', scope)).toBe(0);
    app.streams.poll('cluster-overview', scope);
    await settle();
    expect(readsOf('cluster-overview', scope)).toBe(1);
    releaseRefreshDomainLease({ domain: 'cluster-overview', scope });
    app.streams.poll('cluster-overview', scope);
    await settle();
    expect(readsOf('cluster-overview', scope)).toBe(1);
  });
});

describe('auto-refresh pause', () => {
  it('stops live queries but still serves foreground and user reads', async () => {
    markClusterReady('pause-a');
    const scope = eventsScope('pause-a');
    acquireRefreshDomainLease({ domain: 'cluster-events', scope });
    await settle();
    app.streams.acknowledge('cluster-events', scope);
    await settle();

    setAutoRefresh(false);
    await advance(30_000);
    expect(app.streams.active()).not.toContain(streamKey('cluster-events', scope));

    app.snapshots.clearReads();
    await advance(30_000);
    expect(readsOf('cluster-events', scope)).toBe(0);

    await requestRefreshDomain({ domain: 'cluster-events', scope, reason: 'startup' });
    await requestRefreshDomain({ domain: 'cluster-events', scope, reason: 'stream-signal' });
    await settle();
    expect(readsOf('cluster-events', scope)).toBe(0);

    await requestRefreshDomain({ domain: 'cluster-events', scope, reason: 'foreground' });
    await settle();
    expect(readsOf('cluster-events', scope)).toBe(1);

    await requestRefreshDomain({ domain: 'cluster-events', scope, reason: 'user' });
    await settle();
    expect(readsOf('cluster-events', scope)).toBe(2);
    releaseRefreshDomainLease({ domain: 'cluster-events', scope });
  });
});

describe('settled permission denial', () => {
  it('stops automatic reads after a typed denial and lets the user ask again', async () => {
    markClusterReady('denied-a');
    const scope = yamlScope('denied-a');
    app.snapshots.respond(() => statusResponse(makeErrorStatus('Forbidden')));
    acquireRefreshDomainLease({ domain: 'object-yaml', scope });
    await requestRefreshDomain({ domain: 'object-yaml', scope, reason: 'startup' });
    await settle();
    expect(getScopedDomainState('object-yaml', scope).permissionDenied).toBe(true);

    app.snapshots.clearReads();
    await advance(30_000);
    expect(readsOf('object-yaml', scope)).toBe(0);

    await requestRefreshDomain({ domain: 'object-yaml', scope, reason: 'user' });
    await settle();
    expect(readsOf('object-yaml', scope)).toBe(1);
    releaseRefreshDomainLease({ domain: 'object-yaml', scope });
  });
});

describe('cluster readiness', () => {
  it('replays a read deferred for warm-up once the cluster serves, while leased', async () => {
    const scope = yamlScope('warm-a');
    acquireRefreshDomainLease({ domain: 'object-yaml', scope });
    await requestRefreshDomain({ domain: 'object-yaml', scope, reason: 'startup' });
    await settle();
    expect(readsOf('object-yaml', scope)).toBe(0);

    markClusterReady('warm-a');
    await settle();
    expect(readsOf('object-yaml', scope)).toBe(1);
    releaseRefreshDomainLease({ domain: 'object-yaml', scope });
  });

  it('drops a deferred read whose lease was released before the cluster served', async () => {
    const scope = yamlScope('warm-b');
    acquireRefreshDomainLease({ domain: 'object-yaml', scope });
    await requestRefreshDomain({ domain: 'object-yaml', scope, reason: 'startup' });
    releaseRefreshDomainLease({ domain: 'object-yaml', scope });

    markClusterReady('warm-b');
    await settle();
    expect(readsOf('object-yaml', scope)).toBe(0);
  });
});

describe('closing a cluster', () => {
  it('prunes the closed cluster’s leases, streams, and retained data, and nothing else', async () => {
    markClusterReady('close-a');
    markClusterReady('close-b');
    const closed = eventsScope('close-a');
    const kept = eventsScope('close-b');
    const closedYaml = yamlScope('close-a');
    refreshOrchestrator.setConnectedClusters(['close-a', 'close-b']);
    acquireRefreshDomainLease({ domain: 'cluster-events', scope: closed, preserveState: true });
    acquireRefreshDomainLease({ domain: 'cluster-events', scope: kept, preserveState: true });
    acquireRefreshDomainLease({ domain: 'object-yaml', scope: closedYaml });
    await settle();
    app.streams.acknowledge('cluster-events', closed);
    app.streams.acknowledge('cluster-events', kept);
    await settle();
    expect(getScopedDomainState('cluster-events', closed).data).toBeTruthy();
    const keptData = getScopedDomainState('cluster-events', kept).data;
    expect(keptData).toBeTruthy();

    refreshOrchestrator.setConnectedClusters(['close-b']);
    await settle();
    expect(app.streams.active()).not.toContain(streamKey('cluster-events', closed));
    expect(app.streams.active()).toContain(streamKey('cluster-events', kept));
    expect(getScopedDomainState('cluster-events', closed).data).toBeNull();
    expect(getScopedDomainState('cluster-events', kept).data).toBe(keptData);

    app.snapshots.clearReads();
    await advance(10_000);
    expect(readsOf('cluster-events', closed)).toBe(0);
    expect(readsOf('object-yaml', closedYaml)).toBe(0);
    releaseRefreshDomainLease({ domain: 'cluster-events', scope: kept, preserveState: true });
  });
});

describe('closing every cluster', () => {
  // kubeconfig:changing fires only when the selection becomes empty
  // (kubeconfigSelection.ts), when every cluster view unmounts.
  it('tears down all refresh work, and a reopened cluster starts fresh', async () => {
    markClusterReady('all-a');
    const events = eventsScope('all-a');
    const yaml = yamlScope('all-a');
    acquireRefreshDomainLease({ domain: 'cluster-events', scope: events });
    acquireRefreshDomainLease({ domain: 'object-yaml', scope: yaml });
    await settle();
    app.streams.acknowledge('cluster-events', events);
    await settle();
    expect(app.streams.active()).toContain(streamKey('cluster-events', events));
    expect(getScopedDomainState('cluster-events', events).data).toBeTruthy();

    eventBus.emit('kubeconfig:changing', '');
    await settle();
    expect(getScopedDomainState('cluster-events', events).data).toBeNull();
    releaseRefreshDomainLease({ domain: 'cluster-events', scope: events });
    releaseRefreshDomainLease({ domain: 'object-yaml', scope: yaml });
    expect(app.streams.active()).not.toContain(streamKey('cluster-events', events));
    app.snapshots.clearReads();
    await advance(20_000);
    expect(reads()).toEqual([]);

    eventBus.emit('kubeconfig:changed', '');
    markClusterReady('all-a');
    acquireRefreshDomainLease({ domain: 'cluster-events', scope: events });
    await settle();
    expect(app.streams.active()).toContain(streamKey('cluster-events', events));
    releaseRefreshDomainLease({ domain: 'cluster-events', scope: events });
  });
});

describe('errors during a live query', () => {
  it('keeps the last result on failure and applies a later server retry without a client read', async () => {
    markClusterReady('retry-a');
    const scope = eventsScope('retry-a');
    const domain = 'cluster-events';
    acquireRefreshDomainLease({ domain, scope });
    await settle();
    app.streams.acknowledge(domain, scope);
    await settle();
    const initial = getScopedDomainState(domain, scope);
    expect(initial.status).toBe('ready');

    app.snapshots.clearReads();
    app.snapshots.respond(() => statusResponse(makeErrorStatus('InternalError')));
    app.streams.ring(domain, scope, 'event', 'e1');
    await advance(60_000);
    expect(readsOf(domain, scope)).toBe(1);
    expect(getScopedDomainState(domain, scope).data).toEqual(initial.data);
    expect(getScopedDomainState(domain, scope).error).toBeTruthy();

    answerReads();
    app.streams.poll(domain, scope);
    await settle();
    expect(readsOf(domain, scope)).toBe(2);
    expect(getScopedDomainState(domain, scope)).toMatchObject({ status: 'ready', error: null });
    expect(getScopedDomainState(domain, scope).version).toBeGreaterThan(resultVersion(initial));
    releaseRefreshDomainLease({ domain, scope });
    expect(app.errors.take((record) => record.kinds.includes('toast'))).toHaveLength(1);
  });

  it('stops a failing query on release and leaves the next visit free to start again', async () => {
    markClusterReady('retry-b');
    const scope = eventsScope('retry-b');
    const domain = 'cluster-events';
    acquireRefreshDomainLease({ domain, scope });
    await settle();
    app.snapshots.respond(() => statusResponse(makeErrorStatus('InternalError')));
    app.streams.poll(domain, scope);
    await settle();
    expect(getScopedDomainState(domain, scope).error).toBeTruthy();

    releaseRefreshDomainLease({ domain, scope });
    app.snapshots.clearReads();
    await advance(60_000);
    expect(app.streams.active()).toEqual([]);
    expect(readsOf(domain, scope)).toBe(0);

    answerReads();
    acquireRefreshDomainLease({ domain, scope });
    await settle();
    expect(readsOf(domain, scope)).toBe(1);
    expect(getScopedDomainState(domain, scope)).toMatchObject({ status: 'ready', error: null });
    releaseRefreshDomainLease({ domain, scope });
    expect(app.errors.take((record) => record.kinds.includes('toast'))).toHaveLength(1);
  });
});

describe('Overview cluster switch', () => {
  // Mirrors ClusterOverview: it leases the selected cluster's scope (the
  // previous cluster's lease is released) and asks for a foreground read. The
  // selection still reaches the refresh context while that copy exists.
  let shownOverview: string | null = null;
  const showOverviewFor = (clusterId: string) => {
    const scope = overviewScope(clusterId);
    if (shownOverview) {
      releaseRefreshDomainLease({
        domain: 'cluster-overview',
        scope: shownOverview,
        preserveState: true,
      });
    }
    shownOverview = scope;
    acquireRefreshDomainLease({ domain: 'cluster-overview', scope, preserveState: true });
    void requestRefreshDomain({ domain: 'cluster-overview', scope, reason: 'foreground' });
  };

  afterEach(() => {
    if (shownOverview) {
      releaseRefreshDomainLease({
        domain: 'cluster-overview',
        scope: shownOverview,
        preserveState: true,
      });
      shownOverview = null;
    }
  });

  it.each([
    { paused: false, retained: false },
    { paused: false, retained: true },
    { paused: true, retained: false },
    { paused: true, retained: true },
  ])(
    'reads the new cluster’s overview (paused=$paused, retained=$retained)',
    async ({ paused, retained }) => {
      const from = `ov-from-${paused}-${retained}`;
      const to = `ov-to-${paused}-${retained}`;
      markClusterReady(from);
      markClusterReady(to);
      showOverviewFor(from);
      await settle();
      if (retained) {
        setScopedDomainState('cluster-overview', overviewScope(to), (previous) => ({
          ...previous,
          status: 'ready',
          data: {} as never,
        }));
      }
      if (paused) {
        setAutoRefresh(false);
        await settle();
      }
      app.snapshots.clearReads();

      showOverviewFor(to);
      await settle();

      expect(readsOf('cluster-overview', overviewScope(to))).toBeGreaterThanOrEqual(1);
    }
  );
});

describe('hidden document', () => {
  it('waits for visibility and auto-refresh before reading a new passive namespace lease', async () => {
    const clusterId = 'hidden-namespaces';
    const namespaces = { domain: 'namespaces', scope: testScope(clusterId, '') } as const;
    markClusterReady(clusterId);
    eventBus.emit('app:visibility-hidden');
    acquireRefreshDomainLease(namespaces);
    await requestRefreshDomain({ ...namespaces, reason: 'startup' });
    await settle();

    setAutoRefresh(false);
    eventBus.emit('app:visibility-visible');
    await settle();
    expect(reads()).toEqual([]);

    setAutoRefresh(true);
    await settle();
    expect(readsOf(namespaces.domain, namespaces.scope)).toBe(1);
    releaseRefreshDomainLease(namespaces);
  });

  it('defers passive discovery until shown when the cluster becomes ready while hidden', async () => {
    const clusterId = 'hidden-startup';
    const discovery = { domain: 'catalog', scope: testScope(clusterId, 'limit=1') } as const;
    const foreground = { domain: 'object-yaml', scope: yamlScope(clusterId) } as const;
    acquireRefreshDomainLease(discovery);
    acquireRefreshDomainLease(foreground);
    await requestRefreshDomain({ ...discovery, reason: 'startup' });
    await requestRefreshDomain({ ...foreground, reason: 'foreground' });

    eventBus.emit('app:visibility-hidden');
    markClusterReady(clusterId);
    await settle();
    const hiddenReads = reads();

    eventBus.emit('app:visibility-visible');
    await settle();
    expect(hiddenReads).toEqual([streamKey(foreground.domain, foreground.scope)]);
    expect(readsOf(discovery.domain, discovery.scope)).toBe(1);
    expect(app.streams.active()).toContain(streamKey(discovery.domain, discovery.scope));
    releaseRefreshDomainLease(discovery);
    releaseRefreshDomainLease(foreground);
  });

  it('stops passive work while hidden and opens one fresh query when shown', async () => {
    markClusterReady('hidden-a');
    const scope = yamlScope('hidden-a');
    acquireRefreshDomainLease({ domain: 'object-yaml', scope });
    await settle();

    eventBus.emit('app:visibility-hidden');
    app.snapshots.clearReads();
    await advance(20_000);
    expect(readsOf('object-yaml', scope)).toBe(0);

    await requestRefreshDomain({ domain: 'object-yaml', scope, reason: 'user' });
    await settle();
    expect(readsOf('object-yaml', scope)).toBe(1);

    app.snapshots.clearReads();
    eventBus.emit('app:visibility-visible');
    await settle();
    app.streams.acknowledge('object-yaml', scope);
    await advance(30_000);
    expect(readsOf('object-yaml', scope)).toBe(1);
    expect(app.streams.active()).toEqual([streamKey('object-yaml', scope)]);
    releaseRefreshDomainLease({ domain: 'object-yaml', scope });
  });

  it('keeps a query live across a repeated window-visible event', async () => {
    markClusterReady('hidden-b');
    const scope = yamlScope('hidden-b');
    acquireRefreshDomainLease({ domain: 'object-yaml', scope });
    await settle();
    app.snapshots.clearReads();

    app.streams.acknowledge('object-yaml', scope);
    eventBus.emit('app:visibility-visible');
    await advance(20_000);
    expect(readsOf('object-yaml', scope)).toBe(0);
    expect(app.streams.requests()).toHaveLength(1);

    app.streams.poll('object-yaml', scope);
    await settle();
    expect(readsOf('object-yaml', scope)).toBe(1);
    releaseRefreshDomainLease({ domain: 'object-yaml', scope });
  });
});

describe('manual refresh', () => {
  it('retries only the fresh read when a paused YAML refresh loses readiness after its job', async () => {
    const clusterId = 'manual-reconnecting';
    const lease = { domain: 'object-yaml', scope: yamlScope(clusterId) } as const;
    markClusterReady(clusterId);
    setAutoRefresh(false);
    acquireRefreshDomainLease(lease);
    app.snapshots.respond(() => {
      eventBus.emit('cluster:lifecycle', { clusterId, state: 'reconnecting' });
      return statusResponse(makeErrorStatus('ClusterNotReady'));
    });
    const pending = requestContextRefresh({ reason: 'user', clusterId });
    await advance(2000);
    await pending;
    const resumed: SnapshotRequest[] = [];
    app.snapshots.respond((request) => {
      resumed.push(request);
      return answerRead(request);
    });
    markClusterReady(clusterId);
    await settle();
    expect(resumed.map((request) => request.fresh)).toEqual([true]);
    expect(getScopedDomainState(lease.domain, lease.scope).status).toBe('ready');
    expect(
      app.snapshots.requests().filter((r) => r === 'POST /api/v2/refresh/object-yaml')
    ).toHaveLength(1);
    releaseRefreshDomainLease(lease);
  });

  it('retries only the page if cluster selection changes after a paused manual job', async () => {
    const clusterId = 'manual-selection';
    const lease = { domain: 'object-yaml', scope: yamlScope(clusterId) } as const;
    markClusterReady(clusterId);
    setAutoRefresh(false);
    acquireRefreshDomainLease(lease);
    const fresh: boolean[] = [];
    app.snapshots.respond((request) => {
      fresh.push(Boolean(request.fresh));
      if (fresh.length === 1) {
        eventBus.emit('kubeconfig:selection-changed');
      }
      return answerRead(request);
    });
    await requestContextRefresh({ reason: 'user', clusterId });
    expect(fresh).toEqual([true, true]);
    expect(
      app.snapshots.requests().filter((r) => r === 'POST /api/v2/refresh/object-yaml')
    ).toHaveLength(1);
    releaseRefreshDomainLease(lease);
  });

  it.each(['before job', 'live delivery', 'finite delivery'])(
    'finishes one Refresh Now after activation interrupts %s and auto-refresh stays off',
    async (step) => {
      const clusterId = 'manual-activation';
      const lease = { domain: 'object-yaml', scope: yamlScope(clusterId) } as const;
      markClusterReady(clusterId);
      acquireRefreshDomainLease(lease);
      await settle();
      const initial = resultVersion(getScopedDomainState(lease.domain, lease.scope));
      if (step === 'finite delivery') {
        setAutoRefresh(false);
      }
      app.snapshots.respond(({ signal }) => stalledRead(signal));
      const refresh = requestContextRefresh({ reason: 'user', clusterId });
      if (step !== 'before job') {
        await settle();
        expect(readsOf(lease.domain, lease.scope)).toBe(2);
      }
      clusterReadiness.beginForegroundActivation(clusterId);
      setAutoRefresh(false);
      await refresh;
      const replacements: SnapshotRequest[] = [];
      app.snapshots.respond((request) => {
        replacements.push(request);
        return answerRead(request);
      });
      clusterReadiness.endForegroundActivation(clusterId);
      await settle();
      expect(replacements.map((request) => request.fresh)).toEqual([true]);
      const page = getScopedDomainState(lease.domain, lease.scope);
      expect(page.version).toBeGreaterThan(initial);
      expect(page.isManual).toBe(true);
      expect(
        app.snapshots.requests().filter((r) => r === 'POST /api/v2/refresh/object-yaml')
      ).toHaveLength(1);
      releaseRefreshDomainLease(lease);
    }
  );

  it.each(['resume', 'show'])(
    'finishes a finite Refresh Now before reopening the watch on %s',
    async (step) => {
      const clusterId = 'manual-resuming';
      const lease = { domain: 'object-yaml', scope: yamlScope(clusterId) } as const;
      const state = () => getScopedDomainState(lease.domain, lease.scope);
      markClusterReady(clusterId);
      acquireRefreshDomainLease(lease);
      await settle();
      const initial = resultVersion(state());
      if (step === 'resume') {
        setAutoRefresh(false);
      } else {
        eventBus.emit('app:visibility-hidden');
      }
      let finish!: (response: Response) => void;
      const page = new Promise<Response>((resolve) => {
        finish = resolve;
      });
      app.snapshots.respond(() => page);
      const done = vi.fn();
      const refresh = requestContextRefresh({ reason: 'user', clusterId }).then(done);
      await settle();
      expect(readsOf(lease.domain, lease.scope)).toBe(2);
      // The backend has accepted the job but has not delivered the fresh page.
      app.snapshots.respond(({ signal }) => stalledRead(signal));
      if (step === 'resume') {
        setAutoRefresh(true);
      } else {
        eventBus.emit('app:visibility-visible');
      }
      await settle();
      expect(done).not.toHaveBeenCalled();
      expect(app.streams.active()).toEqual([]);
      finish(snapshotResponse({ ...lease, payload: {}, version: initial + 1 }));
      await refresh;
      await settle();
      expect(state().version).toBe(initial + 1);
      expect(state().lastManualRefresh).toBeGreaterThan(0);
      expect(
        app.snapshots.requests().filter((r) => r === 'POST /api/v2/refresh/object-yaml')
      ).toHaveLength(1);
      expect(app.streams.active()).toEqual([streamKey(lease.domain, lease.scope)]);
      releaseRefreshDomainLease(lease);
    }
  );

  it.each(['pause during job', 'pause during delivery', 'hide during delivery'])(
    'finishes Refresh Now with a fresh page and a single job on %s',
    async (step) => {
      const clusterId = 'manual-interrupted';
      const lease = { domain: 'object-yaml', scope: yamlScope(clusterId) } as const;
      const state = () => getScopedDomainState(lease.domain, lease.scope);
      markClusterReady(clusterId);
      acquireRefreshDomainLease(lease);
      await settle();
      const initial = resultVersion(state());
      app.snapshots.respond(({ signal }) => stalledRead(signal));
      const done = vi.fn();
      const refresh = requestContextRefresh({ reason: 'user', clusterId }).then(done);
      if (step !== 'pause during job') {
        await settle();
        expect(app.streams.requests().slice(-1)[0]?.fresh).toBe(true);
      }
      let finish!: (response: Response) => void;
      let request: SnapshotRequest | undefined;
      app.snapshots.respond((read) => {
        request = read;
        return new Promise<Response>((resolve) => {
          finish = resolve;
        });
      });
      if (step === 'hide during delivery') {
        eventBus.emit('app:visibility-hidden');
      } else {
        setAutoRefresh(false);
      }
      await settle();
      expect(app.streams.active()).toEqual([]);
      expect(done).not.toHaveBeenCalled();
      expect(state().lastManualRefresh).toBeUndefined();
      expect(request?.fresh).toBe(true);
      finish(snapshotResponse({ ...lease, payload: {}, version: initial + 1 }));
      await refresh;
      expect(state()).toMatchObject({ version: initial + 1, isManual: true });
      expect(state().lastManualRefresh).toBeGreaterThan(0);
      expect(
        app.snapshots.requests().filter((r) => r === 'POST /api/v2/refresh/object-yaml')
      ).toHaveLength(1);
      releaseRefreshDomainLease(lease);
      eventBus.emit('app:visibility-visible');
    }
  );

  it.each(['release and reopen', 'access change'])(
    'does not attribute an interrupted manual watch to a replacement lease after %s',
    async (step) => {
      const clusterId = 'manual-retired';
      const lease = { domain: 'object-yaml', scope: yamlScope(clusterId) } as const;
      markClusterReady(clusterId);
      acquireRefreshDomainLease(lease);
      await settle();
      app.snapshots.respond(({ signal }) => stalledRead(signal));
      const refresh = requestContextRefresh({ reason: 'user', clusterId });
      await settle();
      const replacements: SnapshotRequest[] = [];
      app.snapshots.respond((read) => {
        replacements.push(read);
        return answerRead(read);
      });
      setAutoRefresh(false);
      if (step === 'access change') {
        eventBus.emit('cluster:permissions-changed', { clusterId });
      } else {
        releaseRefreshDomainLease(lease);
        acquireRefreshDomainLease(lease);
      }
      await refresh;
      await settle();
      expect(replacements.filter((request) => request.fresh)).toHaveLength(0);
      expect(getScopedDomainState(lease.domain, lease.scope).lastManualRefresh).toBeUndefined();
      releaseRefreshDomainLease(lease);
    }
  );

  it('records manual completion only when the failed page actually recovers', async () => {
    const clusterId = 'failed-manual';
    const lease = { domain: 'cluster-events', scope: eventsScope(clusterId) } as const;
    markClusterReady(clusterId);
    acquireRefreshDomainLease(lease);
    await settle();
    const previous = getScopedDomainState(lease.domain, lease.scope).lastManualRefresh;
    app.snapshots.respond(() => statusResponse(makeErrorStatus('InternalError')));
    await requestContextRefresh({ reason: 'user', clusterId });
    const failed = getScopedDomainState(lease.domain, lease.scope);
    expect(failed.status).toBe('error');
    expect(app.errors.take((record) => record.kinds.includes('toast'))).toHaveLength(1);
    expect(failed.lastManualRefresh).toBe(previous);
    answerReads();
    app.streams.poll(lease.domain, lease.scope);
    await settle();
    const recovered = getScopedDomainState(lease.domain, lease.scope);
    expect(recovered.status).toBe('ready');
    expect(recovered.lastManualRefresh).toBeGreaterThan(0);
    releaseRefreshDomainLease(lease);
  });

  it('signals a completed manual page read even when the server confirms the cached version', async () => {
    setAutoRefresh(false);
    const clusterId = 'cached-page';
    markClusterReady(clusterId);
    const lease = { domain: 'cluster-events', scope: eventsScope(clusterId) } as const;
    acquireRefreshDomainLease(lease);
    await requestRefreshDomain({ ...lease, reason: 'foreground' });
    const page = getScopedDomainState(lease.domain, lease.scope);
    expect(page.status).toBe('ready');
    app.snapshots.respond(() => new Response(null, { status: 304 }));
    await requestContextRefresh({ reason: 'user', clusterId });
    const updated = getScopedDomainState(lease.domain, lease.scope);
    expect(updated.data).toBe(page.data);
    expect(updated.lastManualRefresh).toBeGreaterThan(0);
    releaseRefreshDomainLease(lease);
  });

  it('reads every leased scope of the named cluster and nothing in other clusters', async () => {
    markClusterReady('manual-a');
    markClusterReady('manual-b');
    const yamlA = yamlScope('manual-a');
    const eventsA = eventsScope('manual-a');
    const yamlB = yamlScope('manual-b');
    acquireRefreshDomainLease({ domain: 'object-yaml', scope: yamlA });
    acquireRefreshDomainLease({ domain: 'cluster-events', scope: eventsA });
    acquireRefreshDomainLease({ domain: 'object-yaml', scope: yamlB });
    await settle();
    app.snapshots.clearReads();

    await requestContextRefresh({ reason: 'user', clusterId: 'manual-a' });
    await settle();

    expect(readsOf('object-yaml', yamlA)).toBe(1);
    expect(readsOf('cluster-events', eventsA)).toBe(1);
    expect(readsOf('object-yaml', yamlB)).toBe(0);
    releaseRefreshDomainLease({ domain: 'object-yaml', scope: yamlA });
    releaseRefreshDomainLease({ domain: 'cluster-events', scope: eventsA });
    releaseRefreshDomainLease({ domain: 'object-yaml', scope: yamlB });
  });

  it('never asks for a container-logs snapshot, even paused or while the cluster warms up', async () => {
    const logs = testScope('manual-logs', 'default:/v1:Pod:web');
    acquireRefreshDomainLease({ domain: 'container-logs', scope: logs, preserveState: true });

    await requestContextRefresh({ reason: 'user', clusterId: 'manual-logs' });
    markClusterReady('manual-logs');
    await settle();
    setAutoRefresh(false);
    await requestContextRefresh({ reason: 'user', clusterId: 'manual-logs' });
    await settle();
    setAutoRefresh(true);
    await requestContextRefresh({ reason: 'user', clusterId: 'manual-logs' });
    await settle();

    expect(reads('container-logs')).toEqual([]);
    releaseRefreshDomainLease({ domain: 'container-logs', scope: logs, preserveState: true });
  });

  it('announces only manual refreshes as refreshing', async () => {
    markClusterReady('announce-a');
    const scope = yamlScope('announce-a');
    const starts: boolean[] = [];
    const completes: boolean[] = [];
    const offStart = eventBus.on('refresh:start', ({ isManual }) => starts.push(isManual));
    const offComplete = eventBus.on('refresh:complete', ({ isManual }) => completes.push(isManual));
    acquireRefreshDomainLease({ domain: 'object-yaml', scope });
    await advance(10_000);
    expect(starts).toEqual([]);

    await requestContextRefresh({ reason: 'user', clusterId: 'announce-a' });
    await settle();
    expect(starts).toEqual([true]);
    expect(completes).toEqual([true]);
    offStart();
    offComplete();
    releaseRefreshDomainLease({ domain: 'object-yaml', scope });
  });
});

describe('snapshotless domains', () => {
  it('never reads a snapshot for a stream-only domain from any path', async () => {
    markClusterReady('snapless-a');
    const logs = testScope('snapless-a', 'default:/v1:Pod:web');
    acquireRefreshDomainLease({ domain: 'container-logs', scope: logs, preserveState: true });
    await requestRefreshDomain({ domain: 'container-logs', scope: logs, reason: 'user' });
    await requestRefreshDomain({ domain: 'container-logs', scope: logs, reason: 'startup' });
    await advance(20_000);
    expect(reads('container-logs')).toEqual([]);
    releaseRefreshDomainLease({ domain: 'container-logs', scope: logs, preserveState: true });
  });
});

describe('request intent survives deferral', () => {
  it.each(['auth', 'lifecycle'])(
    'finishes a paused foreground read after auth fails mid-load and %s recovers first',
    async (first) => {
      setAutoRefresh(false);
      const clusterId = 'auth-interrupted';
      const scope = yamlScope(clusterId);
      const view = { domain: 'object-yaml', scope } as const;
      markClusterReady(clusterId);
      acquireRefreshDomainLease(view);
      app.snapshots.respond(({ signal }) => stalledRead(signal));
      const request = requestRefreshDomain({ ...view, reason: 'foreground' });
      await settle();
      expect(readsOf(view.domain, scope)).toBe(1);
      eventBus.emit('cluster:lifecycle', { clusterId, state: 'auth_failed' });
      eventBus.emit('cluster:auth:failed', { clusterId });
      await request;
      answerReads();
      const recoverAuth = () => eventBus.emit('cluster:auth:recovered', { clusterId });
      const serve = () => markClusterReady(clusterId);
      const steps = first === 'auth' ? [recoverAuth, serve] : [serve, recoverAuth];
      steps[0]();
      await settle();
      expect(readsOf(view.domain, scope)).toBe(1);
      steps[1]();
      await settle();
      expect(getScopedDomainState(view.domain, scope).status).toBe('ready');
      expect(readsOf(view.domain, scope)).toBe(2);
      expect(app.streams.active()).toEqual([]);
      releaseRefreshDomainLease(view);
    }
  );

  it('does not pass a released manual request to a new passive lease at the same address', async () => {
    setAutoRefresh(false);
    const clusterId = 'held-manual';
    const view = { domain: 'object-yaml', scope: yamlScope(clusterId) } as const;
    acquireRefreshDomainLease(view);
    await requestRefreshDomain({ ...view, reason: 'user' });
    releaseRefreshDomainLease(view);
    acquireRefreshDomainLease(view);
    markClusterReady(clusterId);
    await settle();
    expect(readsOf(view.domain, view.scope)).toBe(0);
    await requestRefreshDomain({ ...view, reason: 'foreground' });
    expect(readsOf(view.domain, view.scope)).toBe(1);
    releaseRefreshDomainLease(view);
  });

  it.each(['last viewer closed', 'access changed'])(
    'retires a suspended Refresh Now when the %s before service returns',
    async (step) => {
      const clusterId = 'suspended-manual';
      const lease = { domain: 'object-yaml', scope: yamlScope(clusterId) } as const;
      const query = { ...lease, demand: 'query' } as const;
      markClusterReady(clusterId);
      acquireRefreshDomainLease(lease);
      await settle();
      app.snapshots.respond(({ signal }) => stalledRead(signal));
      const refresh = requestContextRefresh({ reason: 'user', clusterId });
      await settle();
      clusterReadiness.beginForegroundActivation(clusterId);
      setAutoRefresh(false);
      await refresh;
      if (step === 'last viewer closed') {
        // An export can still hold this address after the viewer leaves.
        acquireRefreshDomainLease(query);
        releaseRefreshDomainLease(lease);
        acquireRefreshDomainLease(lease);
        releaseRefreshDomainLease(query);
      } else {
        eventBus.emit('cluster:permissions-changed', { clusterId });
      }
      await settle();
      const replacements: SnapshotRequest[] = [];
      app.snapshots.respond((request) => {
        replacements.push(request);
        return answerRead(request);
      });
      clusterReadiness.endForegroundActivation(clusterId);
      await settle();
      expect(replacements.map((request) => request.fresh)).toEqual(
        step === 'last viewer closed' ? [] : [false]
      );
      expect(getScopedDomainState(lease.domain, lease.scope).lastManualRefresh).toBeUndefined();
      releaseRefreshDomainLease(lease);
    }
  );

  it('runs a deferred foreground read while paused and holds deferred passive reads', async () => {
    const foregroundScope = yamlScope('defer-a');
    const passiveScope = testScope('defer-a', 'default:apps/v1:Deployment:other');
    acquireRefreshDomainLease({ domain: 'object-yaml', scope: foregroundScope });
    acquireRefreshDomainLease({ domain: 'object-yaml', scope: passiveScope });
    await requestRefreshDomain({
      domain: 'object-yaml',
      scope: foregroundScope,
      reason: 'foreground',
    });
    await requestRefreshDomain({ domain: 'object-yaml', scope: passiveScope, reason: 'startup' });
    setAutoRefresh(false);

    markClusterReady('defer-a');
    await settle();
    expect(readsOf('object-yaml', foregroundScope)).toBe(1);
    expect(readsOf('object-yaml', passiveScope)).toBe(0);

    setAutoRefresh(true);
    await advance(10_000);
    expect(readsOf('object-yaml', passiveScope)).toBeGreaterThanOrEqual(1);
    releaseRefreshDomainLease({ domain: 'object-yaml', scope: foregroundScope });
    releaseRefreshDomainLease({ domain: 'object-yaml', scope: passiveScope });
  });

  it('reopens interrupted watches once after foreground activation', async () => {
    markClusterReady('activate-a');
    const passive = yamlScope('activate-a');
    const asked = testScope('activate-a', 'default:apps/v1:Deployment:asked');
    acquireRefreshDomainLease({ domain: 'object-yaml', scope: passive });
    acquireRefreshDomainLease({ domain: 'object-yaml', scope: asked });
    await settle();

    const hung = new Set<string>();
    app.snapshots.respond(({ scope, signal }) => {
      hung.add(scope);
      return stalledRead(signal);
    });
    app.streams.poll('object-yaml', passive);
    void requestRefreshDomain({ domain: 'object-yaml', scope: asked, reason: 'user' });
    await settle();
    expect(hung).toEqual(new Set([passive, asked]));

    clusterReadiness.beginForegroundActivation('activate-a');
    await settle();
    answerReads();
    app.snapshots.clearReads();
    clusterReadiness.endForegroundActivation('activate-a');
    await settle();

    expect(readsOf('object-yaml', asked)).toBe(1);
    expect(readsOf('object-yaml', passive)).toBe(1);
    releaseRefreshDomainLease({ domain: 'object-yaml', scope: passive });
    releaseRefreshDomainLease({ domain: 'object-yaml', scope: asked });
  });
});

// No test here publishes navigation: a lease alone must decide streaming, as
// it does in a native panel window.
describe('leases own streaming', () => {
  it('streams a leased resource table with no navigation published', async () => {
    markClusterReady('own-a');
    const scope = namespaceScope('own-a');
    acquireRefreshDomainLease({ domain: 'namespace-config', scope });
    await settle();

    expect(app.streams.active()).toContain(streamKey('namespace-config', scope));
    releaseRefreshDomainLease({ domain: 'namespace-config', scope });
  });

  it('keeps the watch until the last snapshot lease is released', async () => {
    markClusterReady('own-b');
    const scope = namespaceScope('own-b');
    const domain = 'namespace-config';
    acquireRefreshDomainLease({ domain, scope });
    acquireRefreshDomainLease({ domain, scope });
    await settle();
    expect(readsOf(domain, scope)).toBe(1);

    releaseRefreshDomainLease({ domain, scope });
    await settle();
    expect(app.streams.active()).toContain(streamKey(domain, scope));

    releaseRefreshDomainLease({ domain, scope });
    await settle();
    expect(app.streams.active()).not.toContain(streamKey(domain, scope));
  });

  it('never starts a stream for a read of an unleased scope', async () => {
    markClusterReady('own-c');
    const scope = eventsScope('own-c');
    await requestRefreshDomain({ domain: 'cluster-events', scope, reason: 'startup' });
    await settle();
    expect(readsOf('cluster-events', scope)).toBe(0);
    const result = await requestRefreshDomainState({
      domain: 'cluster-events',
      scope,
      reason: 'user',
    });
    expect(result).toMatchObject({ status: 'executed', data: { status: 'ready' } });

    expect(readsOf('cluster-events', scope)).toBe(1);
    expect(app.streams.active()).not.toContain(streamKey('cluster-events', scope));
  });

  it('starts nothing before the cluster serves, then streams and reads once it does', async () => {
    const scope = namespaceScope('own-d');
    acquireRefreshDomainLease({ domain: 'namespace-config', scope });
    await settle();
    expect(app.streams.active()).not.toContain(streamKey('namespace-config', scope));
    expect(readsOf('namespace-config', scope)).toBe(0);

    markClusterReady('own-d');
    await settle();
    expect(app.streams.active()).toContain(streamKey('namespace-config', scope));
    app.streams.acknowledge('namespace-config', scope);
    await settle();
    expect(readsOf('namespace-config', scope)).toBe(1);
    releaseRefreshDomainLease({ domain: 'namespace-config', scope });
  });

  it('retries a failed stream start with backoff while leased, and stops on release', async () => {
    markClusterReady('own-e');
    const scope = namespaceScope('own-e');
    const start = vi.spyOn(resourceStreamManager, 'start').mockImplementation(() => {
      throw new Error('stream unavailable');
    });
    try {
      acquireRefreshDomainLease({ domain: 'namespace-config', scope });
      await settle();
      expect(start).toHaveBeenCalledTimes(1);

      // Retries wait 1 s, then 2 s.
      await advance(1_000);
      expect(start).toHaveBeenCalledTimes(2);
      await advance(1_000);
      expect(start).toHaveBeenCalledTimes(2);
      await advance(1_000);
      expect(start).toHaveBeenCalledTimes(3);

      start.mockRestore();
      await advance(4_000);
      expect(app.streams.active()).toContain(streamKey('namespace-config', scope));

      releaseRefreshDomainLease({ domain: 'namespace-config', scope });
      const restarted = vi.spyOn(resourceStreamManager, 'start');
      await advance(60_000);
      expect(restarted).not.toHaveBeenCalled();
    } finally {
      vi.restoreAllMocks();
    }

    // The user is told about the failing stream start once, not on every retry.
    expect(app.errors.take((record) => record.kinds.includes('toast'))).toHaveLength(1);
  });

  it('stops a released scope’s retries even while its start keeps failing', async () => {
    markClusterReady('own-e2');
    const scope = namespaceScope('own-e2');
    const start = vi.spyOn(resourceStreamManager, 'start').mockImplementation(() => {
      throw new Error('stream unavailable');
    });
    try {
      acquireRefreshDomainLease({ domain: 'namespace-config', scope });
      await settle();
      await advance(1_000);
      expect(start).toHaveBeenCalledTimes(2);

      releaseRefreshDomainLease({ domain: 'namespace-config', scope });
      start.mockClear();
      await advance(60_000);
      expect(start).not.toHaveBeenCalled();
    } finally {
      vi.restoreAllMocks();
    }

    // The user is told about the failing stream start once, not on every retry.
    expect(app.errors.take((record) => record.kinds.includes('toast'))).toHaveLength(1);
  });

  it('stops streams while auto-refresh is off and restarts only leased scopes', async () => {
    markClusterReady('own-f');
    const leased = namespaceScope('own-f', 'team-a');
    const released = namespaceScope('own-f', 'team-b');
    acquireRefreshDomainLease({ domain: 'namespace-config', scope: leased });
    acquireRefreshDomainLease({ domain: 'namespace-config', scope: released });
    await settle();
    releaseRefreshDomainLease({ domain: 'namespace-config', scope: released });

    setAutoRefresh(false);
    await advance(1_000);
    expect(app.streams.active()).toEqual([]);

    setAutoRefresh(true);
    await settle();
    expect(app.streams.active()).toEqual([streamKey('namespace-config', leased)]);
    releaseRefreshDomainLease({ domain: 'namespace-config', scope: leased });
  });

  it('streams a panel metrics lease on namespace-workloads instead of polling it', async () => {
    markClusterReady('own-g');
    const scope = namespaceScope('own-g');
    acquireRefreshDomainLease({ domain: 'namespace-workloads', scope, preserveState: true });
    await settle();
    expect(app.streams.active()).toContain(streamKey('namespace-workloads', scope));
    app.streams.acknowledge('namespace-workloads', scope);
    await settle();

    app.snapshots.clearReads();
    await advance(30_000);
    expect(readsOf('namespace-workloads', scope)).toBe(0);
    releaseRefreshDomainLease({ domain: 'namespace-workloads', scope, preserveState: true });
  });
});

describe('leaving the namespace view', () => {
  it('keeps a retained namespace scope’s rows for the return visit', async () => {
    markClusterReady('leave-a');
    const scope = namespaceScope('leave-a');
    acquireRefreshDomainLease({ domain: 'namespace-config', scope, preserveState: true });
    await requestRefreshDomain({ domain: 'namespace-config', scope, reason: 'startup' });
    await settle();
    const painted = getScopedDomainState('namespace-config', scope).data;
    expect(painted).toBeTruthy();

    releaseRefreshDomainLease({ domain: 'namespace-config', scope, preserveState: true });
    await settle();

    acquireRefreshDomainLease({ domain: 'namespace-config', scope, preserveState: true });
    expect(getScopedDomainState('namespace-config', scope).data).toBe(painted);
    releaseRefreshDomainLease({ domain: 'namespace-config', scope, preserveState: true });
  });
});

describe('object events cadence', () => {
  it('does not poll while an open Events tab waits for acknowledgement', async () => {
    markClusterReady('events-cadence');
    const scope = testScope('events-cadence', 'team-a:apps/v1:Deployment:web');
    acquireRefreshDomainLease({ domain: 'object-events', scope, preserveState: true });
    await settle();
    app.snapshots.clearReads();
    await advance(6_500);
    expect(readsOf('object-events', scope)).toBe(0);

    app.streams.acknowledge('object-events', scope);
    await settle();
    app.snapshots.clearReads();
    await advance(30_000);
    expect(readsOf('object-events', scope)).toBe(0);
    releaseRefreshDomainLease({ domain: 'object-events', scope, preserveState: true });
  });
});

describe('live results follow snapshot leases', () => {
  const leaseHealthyEvents = async (clusterId: string) => {
    markClusterReady(clusterId);
    const scope = eventsScope(clusterId);
    acquireRefreshDomainLease({ domain: 'cluster-events', scope });
    await settle();
    app.streams.acknowledge('cluster-events', scope);
    await settle();
    app.snapshots.clearReads();
    return scope;
  };

  it('updates both a filtered page and a leased base snapshot on shared recovery', async () => {
    const scope = await leaseHealthyEvents('mixed-retry');
    const domain = 'cluster-events';
    const page = testScope('mixed-retry', '?limit=50&sort=age');
    acquireRefreshDomainLease({ domain, scope: page });
    await settle();
    expect(reads(domain)).toEqual([streamKey(domain, page)]);
    const pageInitial = getScopedDomainState(domain, page);
    const baseInitial = getScopedDomainState(domain, scope);
    app.snapshots.clearReads();
    app.streams.poll(domain, scope);
    await settle();
    expect(readsOf(domain, scope)).toBe(1);
    expect(readsOf(domain, page)).toBe(1);
    expect(getScopedDomainState(domain, page).version).toBeGreaterThan(resultVersion(pageInitial));
    expect(getScopedDomainState(domain, scope).version).toBeGreaterThan(resultVersion(baseInitial));
    releaseRefreshDomainLease({ domain, scope: page });
    releaseRefreshDomainLease({ domain, scope });
  });

  it('recovers an unanswered first page and a painted peer when Wails polls stall after ACK', async () => {
    const peer = await leaseHealthyEvents('stalled-peer');
    const page = { domain: 'object-yaml', scope: yamlScope('stalled-page') } as const;
    markClusterReady('stalled-page');
    app.snapshots.respond(({ signal }) => stalledRead(signal));
    acquireRefreshDomainLease(page);
    await settle();
    app.streams.acknowledge(page.domain, page.scope);
    app.streams.stall();
    app.snapshots.clearReads();
    let finish!: (response: Response) => void;
    const held = new Promise<Response>((resolve) => {
      finish = resolve;
    });
    const abort = vi.fn();
    app.snapshots.respond((request) => {
      if (request.scope !== page.scope) {
        return answerRead(request);
      }
      request.signal?.addEventListener('abort', abort);
      return held;
    });

    await advance(45_000);
    expect(reads()).toEqual([streamKey(page.domain, page.scope)]);
    expect(resourceStreamManager.isHealthy(page.domain, page.scope)).toBe(false);
    await advance(9_000);
    expect(readsOf('cluster-events', peer)).toBe(3);
    expect(readsOf(page.domain, page.scope)).toBe(1);
    expect(abort).not.toHaveBeenCalled();
    finish(snapshotResponse({ ...page, payload: {}, version: 42 }));
    await settle();
    expect(getScopedDomainState(page.domain, page.scope)).toMatchObject({
      status: 'ready',
      version: 42,
    });
    releaseRefreshDomainLease(page);
    releaseRefreshDomainLease({ domain: 'cluster-events', scope: peer });
  });

  it('coalesces changes during an oversized page GET and leaves the shared stream quiet after delivery', async () => {
    const peer = await leaseHealthyEvents('small-peer');
    const clusterId = 'oversized';
    markClusterReady(clusterId);
    const page = { domain: 'nodes', scope: testScope(clusterId, '?limit=500&sort=age') } as const;
    app.streams.oversized(page.domain, page.scope);
    let finish!: (response: Response) => void;
    app.snapshots.respond(
      () =>
        new Promise<Response>((resolve) => {
          finish = resolve;
        })
    );
    acquireRefreshDomainLease(page);
    await settle();
    expect(reads()).toEqual([streamKey(page.domain, page.scope)]);
    expect(resourceStreamManager.pendingResults(clusterId)).toBe(1);
    for (let i = 0; i < 3; i++) {
      app.streams.ring(page.domain, page.scope, 'object', String(i));
    }
    await settle();
    expect(readsOf(page.domain, page.scope)).toBe(1);
    app.snapshots.respond(() => snapshotResponse({ ...page, payload: {}, version: 22 }));
    finish(snapshotResponse({ ...page, payload: {}, version: 21 }));
    await advance(60_000);
    expect(readsOf(page.domain, page.scope)).toBe(2);
    expect(getScopedDomainState(page.domain, page.scope)).toMatchObject({
      status: 'ready',
      version: 22,
    });
    expect(resourceStreamManager.pendingResults(clusterId)).toBe(0);
    expect(readsOf('cluster-events', peer)).toBe(0);
    expect(app.streams.requests()).toHaveLength(2);
    expect(app.streams.active()).toHaveLength(2);
    releaseRefreshDomainLease(page);
    releaseRefreshDomainLease({ domain: 'cluster-events', scope: peer });
  });

  it('cancels an oversized read on hide, settles denial, and awaits the one fresh manual replacement', async () => {
    const clusterId = 'oversized-access';
    markClusterReady(clusterId);
    const page = { domain: 'object-yaml', scope: yamlScope(clusterId) } as const;
    app.streams.oversized(page.domain, page.scope);
    const abort = vi.fn();
    app.snapshots.respond(({ signal }) => {
      signal?.addEventListener('abort', abort);
      return stalledRead(signal);
    });
    acquireRefreshDomainLease(page);
    await settle();
    eventBus.emit('app:visibility-hidden');
    expect(abort).toHaveBeenCalledOnce();
    await advance(60_000);
    expect(readsOf(page.domain, page.scope)).toBe(1);
    app.snapshots.respond(() => statusResponse(makeErrorStatus('Forbidden')));
    eventBus.emit('app:visibility-visible');
    await advance(60_000);
    expect(getScopedDomainState(page.domain, page.scope).permissionDenied).toBe(true);
    expect(readsOf(page.domain, page.scope)).toBe(2);
    expect(app.streams.active()).toEqual([]);

    let finish!: (response: Response) => void;
    let manual: SnapshotRequest | undefined;
    app.snapshots.respond(
      (request) =>
        new Promise<Response>((resolve) => {
          manual = request;
          finish = resolve;
        })
    );
    const done = vi.fn();
    void requestRefreshDomain({ ...page, reason: 'user' }).then(done);
    await settle();
    expect(done).not.toHaveBeenCalled();
    expect(manual?.fresh).toBe(true);
    const renewal = app.streams.requests().find((frame) => frame.fresh);
    expect(manual?.headers.get('X-Correlation-ID')).toBe(renewal?.correlationId);
    finish(snapshotResponse({ ...page, payload: {}, version: 42 }));
    await settle();
    expect(done).toHaveBeenCalledOnce();
    expect(getScopedDomainState(page.domain, page.scope)).toMatchObject({
      status: 'ready',
      version: 42,
    });
    expect(
      app.snapshots.requests().filter((r) => r === 'POST /api/v2/refresh/object-yaml')
    ).toHaveLength(1);
    releaseRefreshDomainLease(page);
  });

  it('retires a slow oversized GET and its trailing change before the next generation attaches', async () => {
    const clusterId = 'large-reattach';
    markClusterReady(clusterId);
    const page = { domain: 'nodes', scope: testScope(clusterId, '?limit=500') } as const;
    app.streams.oversized(page.domain, page.scope);
    const abort = vi.fn();
    let finish!: (response: Response) => void;
    app.snapshots.respond(
      ({ signal }) =>
        new Promise<Response>((resolve) => {
          signal?.addEventListener('abort', abort);
          finish = resolve;
        })
    );
    acquireRefreshDomainLease(page);
    await settle();
    app.streams.ring(page.domain, page.scope, 'object', 'change');
    await settle();
    app.streams.retire(page.domain, page.scope);
    expect(abort).toHaveBeenCalledOnce();
    app.snapshots.respond(() => snapshotResponse({ ...page, payload: {}, version: 2 }));
    await advance(1_000);
    finish(snapshotResponse({ ...page, payload: {}, version: 1 }));
    await settle();
    expect(getScopedDomainState(page.domain, page.scope).version).toBe(2);
    expect(readsOf(page.domain, page.scope)).toBe(2);
    releaseRefreshDomainLease(page);
  });

  it('retries a failed oversized catalog at its domain interval and a partial page after one second', async () => {
    const clusterId = 'oversized-catalog';
    markClusterReady(clusterId);
    const page = { domain: 'catalog', scope: testScope(clusterId, 'limit=500') } as const;
    app.streams.oversized(page.domain, page.scope);
    app.snapshots.respond(() => statusResponse(makeErrorStatus('InternalError')));
    acquireRefreshDomainLease(page);
    await settle();
    expect(getScopedDomainState(page.domain, page.scope).status).toBe('error');
    expect(app.errors.take((record) => record.kinds.includes('toast'))).toHaveLength(1);
    let version = 0;
    app.snapshots.respond(() =>
      snapshotResponse({
        ...page,
        version: ++version,
        payload: makeCatalogSnapshotPayload({ clusterId, loading: version === 1 }),
      })
    );
    await advance(14_999);
    expect(readsOf(page.domain, page.scope)).toBe(1);
    await advance(1);
    expect(getScopedDomainState(page.domain, page.scope).data?.loading).toBe(true);
    await advance(1000);
    expect(getScopedDomainState(page.domain, page.scope).data?.loading).toBe(false);
    await advance(60_000);
    expect(readsOf(page.domain, page.scope)).toBe(3);
    releaseRefreshDomainLease(page);
  });

  it('loads a new view over HTTP during an outage and replaces it on reconnection', async () => {
    const scope = await leaseHealthyEvents('gap');
    const domain = 'object-yaml';
    const lease = { domain, scope: yamlScope('gap') } as const;
    const current = () => getScopedDomainState(domain, lease.scope);
    app.streams.disconnect();
    acquireRefreshDomainLease(lease);
    await settle();
    expect(current()).toMatchObject({ status: 'ready', error: null });
    const initial = resultVersion(current());
    expect(readsOf(domain, lease.scope)).toBe(1);
    await advance(30_000);
    expect(resultVersion(current())).toBeGreaterThan(initial);
    expect(readsOf(domain, lease.scope)).toBe(2);
    releaseRefreshDomainLease(lease);
    releaseRefreshDomainLease({ domain: 'cluster-events', scope });
  });

  it('finishes Refresh Now for the exact table and a manual job once while the socket is down', async () => {
    const clusterId = 'offline-refresh';
    const events = await leaseHealthyEvents(clusterId);
    const page = { domain: 'nodes', scope: testScope(clusterId, '?limit=50&sort=age') } as const;
    const yaml = { domain: 'object-yaml', scope: yamlScope(clusterId) } as const;
    acquireRefreshDomainLease(page);
    acquireRefreshDomainLease(yaml);
    await settle();
    app.snapshots.clearReads();
    app.streams.disconnect();
    const finished = vi.fn();
    void requestContextRefresh({ reason: 'user', clusterId }).then(finished);
    await settle();
    expect(finished).toHaveBeenCalledOnce();
    expect(readsOf(page.domain, page.scope)).toBe(1);
    expect(readsOf(yaml.domain, yaml.scope)).toBe(1);
    expect(
      app.snapshots
        .requests()
        .filter((r) => r.startsWith('POST /api/v2/refresh/'))
        .sort()
    ).toEqual(['POST /api/v2/refresh/cluster-events', 'POST /api/v2/refresh/object-yaml']);
    expect(getScopedDomainState(page.domain, page.scope).lastManualRefresh).toBeGreaterThan(0);
    releaseRefreshDomainLease(page);
    releaseRefreshDomainLease(yaml);
    releaseRefreshDomainLease({ domain: 'cluster-events', scope: events });
  });

  it('aborts a stalled catalog read when its replacement stream opens', async () => {
    const events = await leaseHealthyEvents('catalog-gap');
    const page = { domain: 'catalog', scope: testScope('catalog-gap', 'limit=20') } as const;
    app.streams.disconnect();
    const aborted = vi.fn();
    app.snapshots.respond((request) => {
      request.signal?.addEventListener('abort', aborted);
      return stalledRead(request.signal);
    });
    acquireRefreshDomainLease(page);
    await settle();
    expect(readsOf(page.domain, page.scope)).toBe(1);
    answerReads();
    await advance(2_000);
    expect(aborted).toHaveBeenCalledOnce();
    expect(getScopedDomainState(page.domain, page.scope)).toMatchObject({
      status: 'ready',
      error: null,
    });
    releaseRefreshDomainLease(page);
    releaseRefreshDomainLease({ domain: 'cluster-events', scope: events });
  });

  it('keeps the active page current at its domain interval during an outage and stops on pause', async () => {
    const scope = await leaseHealthyEvents('active-gap');
    const domain = 'cluster-events';
    const lease = { domain, scope } as const;
    const initial = resultVersion(getScopedDomainState(domain, scope));
    app.streams.disconnect({ stayOffline: true });
    await advance(2_999);
    expect(reads()).toHaveLength(0);
    await advance(3_001);
    expect(reads()).toEqual([streamKey(domain, scope), streamKey(domain, scope)]);
    expect(resultVersion(getScopedDomainState(domain, scope))).toBeGreaterThan(initial);
    setAutoRefresh(false);
    await advance(10_000);
    expect(readsOf(domain, scope)).toBe(2);
    await requestRefreshDomain({ ...lease, reason: 'user' });
    expect(readsOf(domain, scope)).toBe(3);
    releaseRefreshDomainLease(lease);
  });

  it('answers an unacknowledged table without disturbing another cluster on the socket', async () => {
    const other = await leaseHealthyEvents('ack-peer');
    markClusterReady('ack-gap');
    const page = { domain: 'nodes', scope: testScope('ack-gap', '?limit=10') } as const;
    let stalled = true;
    app.snapshots.respond((request) => {
      if (stalled) {
        stalled = false;
        return stalledRead(request.signal);
      }
      return answerRead(request);
    });
    acquireRefreshDomainLease(page);
    await advance(10_000);
    expect(getScopedDomainState(page.domain, page.scope)).toMatchObject({
      status: 'ready',
      error: null,
    });
    expect(readsOf('cluster-events', other)).toBe(0);
    await advance(1_000);
    expect(app.streams.requests().filter((frame) => frame.domain === page.domain)).toHaveLength(2);
    releaseRefreshDomainLease(page);
    releaseRefreshDomainLease({ domain: 'cluster-events', scope: other });
  });

  it('rejects a finite page for the same query in another cluster during an outage', async () => {
    const events = await leaseHealthyEvents('scope-gap');
    app.streams.disconnect({ stayOffline: true });
    const page = { domain: 'nodes', scope: testScope('scope-gap', '?limit=10') } as const;
    app.snapshots.respond(({ domain }) =>
      snapshotResponse({
        domain,
        scope: testScope('peer', '?limit=10'),
        version: 1,
        payload: { nodes: [] },
      })
    );
    acquireRefreshDomainLease(page);
    await settle();
    expect(getScopedDomainState(page.domain, page.scope)).toMatchObject({
      status: 'error',
      data: null,
    });
    expect(app.errors.take((record) => record.kinds.includes('toast'))).toHaveLength(1);
    releaseRefreshDomainLease(page);
    releaseRefreshDomainLease({ domain: 'cluster-events', scope: events });
  });

  it('recovers disconnected leases retained across a cluster selection change', async () => {
    const scope = await leaseHealthyEvents('selection-gap');
    eventBus.emit('kubeconfig:selection-changed');
    await settle();
    app.snapshots.clearReads();
    app.streams.disconnect();
    await advance(6_000);
    expect(readsOf('cluster-events', scope)).toBeGreaterThan(0);
    releaseRefreshDomainLease({ domain: 'cluster-events', scope });
  });

  it('applies a replacement without an echo read or re-subscription', async () => {
    const scope = await leaseHealthyEvents('signal-a');
    const initial = getScopedDomainState('cluster-events', scope);
    app.streams.ring('cluster-events', scope, 'event', 'e1');
    await advance(60_000);
    expect(getScopedDomainState('cluster-events', scope).version).toBeGreaterThan(
      resultVersion(initial)
    );
    expect(readsOf('cluster-events', scope)).toBe(1);
    expect(app.streams.requests()).toHaveLength(1);
    releaseRefreshDomainLease({ domain: 'cluster-events', scope });
  });

  it('reads once for a scope however many consumers lease it', async () => {
    const scope = await leaseHealthyEvents('signal-b');
    acquireRefreshDomainLease({ domain: 'cluster-events', scope });

    app.streams.ring('cluster-events', scope, 'event', 'e1');
    await advance(500);
    expect(readsOf('cluster-events', scope)).toBe(1);
    releaseRefreshDomainLease({ domain: 'cluster-events', scope });
    releaseRefreshDomainLease({ domain: 'cluster-events', scope });
  });

  it('turns signals during an in-flight read into exactly one trailing read', async () => {
    const scope = await leaseHealthyEvents('signal-c');
    let finishFirst: () => void = () => undefined;
    const first = new Promise<void>((resolve) => {
      finishFirst = resolve;
    });
    let held = true;
    app.snapshots.respond(async (request) => {
      if (held) {
        held = false;
        await first;
      }
      return answerRead(request);
    });

    app.streams.ring('cluster-events', scope, 'event', 'e1');
    await advance(500);
    app.streams.ring('cluster-events', scope, 'event', 'e2');
    await advance(500);
    app.streams.ring('cluster-events', scope, 'event', 'e3');
    await advance(500);
    expect(readsOf('cluster-events', scope)).toBe(1);

    finishFirst();
    await advance(500);
    expect(readsOf('cluster-events', scope)).toBe(2);
    releaseRefreshDomainLease({ domain: 'cluster-events', scope });
  });

  it('never reads the base snapshot for a query-only lease', async () => {
    markClusterReady('signal-d');
    const scope = eventsScope('signal-d');
    acquireRefreshDomainLease({ domain: 'cluster-events', scope, demand: 'query' });
    await advance(60_000);
    expect(app.streams.requests()).toHaveLength(0);
    expect(readsOf('cluster-events', scope)).toBe(0);
    releaseRefreshDomainLease({ domain: 'cluster-events', scope, demand: 'query' });
  });

  it('drops interrupted results while paused and gets a fresh result once on resume', async () => {
    const scope = await leaseHealthyEvents('signal-e');
    const initial = getScopedDomainState('cluster-events', scope);
    let finishFirst: () => void = () => undefined;
    const first = new Promise<void>((resolve) => {
      finishFirst = resolve;
    });
    let held = true;
    app.snapshots.respond(async (request) => {
      if (held) {
        held = false;
        await first;
      }
      return answerRead(request);
    });
    app.streams.ring('cluster-events', scope, 'event', 'e1');
    await advance(500);
    // Lands during the read, so it latches the one trailing read.
    app.streams.ring('cluster-events', scope, 'event', 'e2');
    await advance(500);

    setAutoRefresh(false);
    finishFirst();
    await advance(10_000);
    expect(readsOf('cluster-events', scope)).toBe(1);

    expect(getScopedDomainState('cluster-events', scope).version).toBe(initial.version);
    app.snapshots.clearReads();
    setAutoRefresh(true);
    await settle();
    app.streams.acknowledge('cluster-events', scope);
    await settle();
    expect(getScopedDomainState('cluster-events', scope).version).toBeGreaterThan(
      resultVersion(initial)
    );
    await advance(10_000);
    expect(readsOf('cluster-events', scope)).toBe(1);
    releaseRefreshDomainLease({ domain: 'cluster-events', scope });
  });
});
