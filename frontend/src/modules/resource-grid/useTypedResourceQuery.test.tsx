/**
 * frontend/src/modules/resource-grid/useTypedResourceQuery.test.tsx
 *
 * The typed resource query every query-backed table pages through: which
 * snapshot reads it issues (cluster, selector, page size, filters, sort,
 * cursor), the page it delivers, warm-up versus failure, quiet refetches that
 * keep rows visible, cursor navigation and its rollback, cluster isolation,
 * and the export walk. The hook runs inside the app shell through the real
 * data-access broker, orchestrator, and refresh store; only the backend
 * boundary is faked (test-utils/appState).
 */

import type { SortConfig } from '@hooks/useTableSort';
import type { GridTableFilterState } from '@shared/components/tables/GridTable';
import { DEFAULT_GRID_TABLE_FILTER_STATE } from '@shared/components/tables/gridTableFilterState';
import { act, useLayoutEffect } from 'react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { backend } from '@/core/backend-api/models';
import { requestContextRefresh } from '@/core/data-access';
import { eventBus } from '@/core/events';
import { clusterReadiness } from '@/core/refresh/clusterReadiness';
import { getRefreshDomainDescriptor } from '@/core/refresh/domainRegistry';
import {
  makeNamespaceConfigSnapshotPayload,
  makePodSnapshotEntry,
  makePodSnapshotPayload,
} from '@/core/refresh/refreshContractTestBuilders';
import { ALL_NAMESPACES_SELECTOR, parseRefreshScope } from '@/core/refresh/scopeSelector';
import { getScopedDomainState } from '@/core/refresh/store';
import type { CanonicalResourceRef, PodSnapshotPayload, RefreshDomain } from '@/core/refresh/types';
import {
  installAppStateHarness,
  type MountedApp,
  setAutoRefresh,
  type TestCluster,
} from '@/test-utils/appState/harness';
import { snapshotResponse, statusResponse } from '@/test-utils/appState/transport';
import { makeErrorStatus } from '@/test-utils/errorStatusFixtures';
import { requireValue } from '@/test-utils/requireValue';
import { selectPayloadRows, type TypedQueryPayload } from './typedResourceQueryScope';
import { type UseTypedResourceQueryResult, useTypedResourceQuery } from './useTypedResourceQuery';

type Row = { ref: CanonicalResourceRef } & Record<string, unknown>;
type Payload = TypedQueryPayload & { rows?: Row[] };

const app = installAppStateHarness();
let dev: TestCluster;
let view: MountedApp;
let query: UseTypedResourceQueryResult<Row, Payload> | undefined;
// Every committed render: which cluster it showed and the rows it painted.
let committed: Array<{ clusterId: string; names: string[]; settledEmpty: boolean }> = [];

const NAME_ASC: SortConfig = { key: 'name', direction: 'asc' };

interface ProbeProps {
  clusterId?: string;
  domain?: RefreshDomain;
  filters?: GridTableFilterState;
  sortConfig?: SortConfig | null;
  pageLimit?: number;
  enabled?: boolean;
}

function QueryProbe({
  clusterId,
  domain = 'pods',
  filters = DEFAULT_GRID_TABLE_FILTER_STATE,
  sortConfig = NAME_ASC,
  pageLimit,
  enabled = true,
}: Readonly<ProbeProps>) {
  const cluster = clusterId ?? dev.clusterId;
  const result = useTypedResourceQuery<Payload, Row>({
    enabled,
    clusterId: cluster,
    domain,
    label: 'All Namespaces Pods',
    baseSelector: ALL_NAMESPACES_SELECTOR,
    filters,
    sortConfig,
    pageLimit,
    selectRows: selectPayloadRows,
  });
  query = result;
  useLayoutEffect(() => {
    committed.push({
      clusterId: cluster,
      names: result.rows.map((row) => row.ref.name),
      settledEmpty: result.loaded && !result.error && result.rows.length === 0,
    });
  });
  return null;
}

const current = () => requireValue(query, 'expected the typed query result');
const rowNames = () => current().rows.map((row) => row.ref.name);

/** A pods page as backend/refresh/snapshot/pods.go serves it, in `cluster`. */
const page = (
  names: string[],
  overrides: Partial<PodSnapshotPayload> = {},
  cluster: TestCluster = dev
): PodSnapshotPayload =>
  makePodSnapshotPayload({
    clusterId: cluster.clusterId,
    clusterName: cluster.clusterName,
    rows: names.map((name) =>
      makePodSnapshotEntry({ ref: { clusterId: cluster.clusterId, namespace: 'team-a', name } })
    ),
    total: names.length,
    unfilteredTotal: names.length,
    ...overrides,
  });

interface PageRequest {
  domain: string;
  clusterId: string;
  params: URLSearchParams;
}

// What the backend answers for each typed read; tests replace it.
let answerPage: (request: PageRequest) => unknown = () => undefined;

const paramsOf = (domain: string, scope: string) =>
  new URLSearchParams(parseRefreshScope(domain as RefreshDomain, scope).query ?? '');

const readsOf = (domain: RefreshDomain = 'pods') =>
  app.snapshots.reads(domain).map((read) => read.scope);
const lastRead = (domain: RefreshDomain = 'pods') =>
  requireValue(readsOf(domain).slice(-1)[0], `expected a ${domain} read`);

const start = async (lifecycle?: backend.ClusterLifecycleState) => {
  query = undefined;
  committed = [];
  answerPage = () => undefined;
  dev = app.cluster({ name: 'dev', context: 'alpha', lifecycle });
  app.namespaces(dev, ['team-a']);
  app.snapshots.answer(({ domain, scope }) => {
    if (domain !== 'pods' && domain !== 'namespace-config') {
      return undefined;
    }
    const { clusterId } = parseRefreshScope(domain, scope);
    return answerPage({ domain, clusterId, params: paramsOf(domain, scope) });
  });
  view = await app.render(null);
};

let heldVersion = 1_000_000;

/** Parks the typed reads `matches` accepts until the returned release runs. */
const holdReads = (
  matches: (params: URLSearchParams, clusterId: string) => boolean = () => true
) => {
  let release!: () => void;
  const gate = new Promise<void>((resolve) => {
    release = resolve;
  });
  app.snapshots.respond(({ domain, scope }) => {
    if (domain !== 'pods') {
      return undefined;
    }
    const { clusterId } = parseRefreshScope(domain, scope);
    const params = paramsOf(domain, scope);
    if (!matches(params, clusterId)) {
      return undefined;
    }
    // The backend answers once released, with what it serves by then.
    return gate.then(() =>
      snapshotResponse({
        domain,
        scope,
        version: ++heldVersion,
        payload: answerPage({ domain, clusterId, params }),
      })
    );
  });
  return async () => {
    app.snapshots.respond(null);
    release();
    await app.settle();
  };
};

/** The backend fails the typed reads `matches` accepts. */
const failReads = (matches: (params: URLSearchParams) => boolean) => {
  app.snapshots.respond(({ domain, scope }) =>
    domain === 'pods' && matches(paramsOf(domain, scope))
      ? statusResponse(makeErrorStatus('InternalError', 'pods list failed'))
      : undefined
  );
};

/** Takes the failed-read report the orchestrator raises for the pods table. */
const takeReadFailures = () => app.errors.take((record) => record.context?.domain === 'pods');

const run = async (action: () => void) => {
  await act(async () => {
    action();
  });
  await app.settle();
};

const replacePage = (domain: 'pods' | 'namespace-config' = 'pods') =>
  run(() =>
    app.streams.ring(domain, lastRead(domain), 'object', String(readsOf(domain).length + 1))
  );

// Page two of a–f. Adding 0 moves b onto it, but the old cursor still
// starts after b. Any further additions sort at the end.
const middlePage = (params: URLSearchParams, total: number) => {
  const shifted = { total, previous: 'before-b', continue: 'after-c' };
  if (params.get('startRank') === '2') {
    return page(['b', 'c'], { ...shifted, pageStartRank: 2, self: 'after-a' });
  }
  if (params.get('continue') === 'after-a') {
    return page(['b', 'c'], shifted);
  }
  if (params.get('continue') === 'after-b') {
    return page(['c', 'd'], { total, previous: 'before-c', continue: 'after-d' });
  }
  return total > 6
    ? page(['0', 'a'], { total, continue: 'after-a' })
    : page(['a', 'b'], { total, continue: 'after-b' });
};

afterEach(() => {
  vi.useRealTimers();
});

describe('useTypedResourceQuery', () => {
  it('keeps the current page visible until its live replacement lands', async () => {
    await start();
    let names = ['pod-a'];
    answerPage = () => page(names);
    await view.show(<QueryProbe />);
    expect(rowNames()).toEqual(['pod-a']);
    expect(current().loading).toBe(false);

    const release = holdReads();
    names = ['pod-b'];
    await replacePage();
    expect(rowNames()).toEqual(['pod-a']);
    expect(current().loaded).toBe(true);
    expect(current().loading).toBe(false);

    await release();
    expect(rowNames()).toEqual(['pod-b']);
    expect(current().loading).toBe(false);
    expect(app.streams.requests().filter(({ domain }) => domain === 'pods')).toHaveLength(1);
    expect(readsOf()).toHaveLength(2);
    expect(new Set(readsOf())).toEqual(
      new Set([`${dev.clusterId}|namespace:all?limit=50&sort=name&sortDirection=asc`])
    );
  });

  it('reuses unchanged rows and refs across live refetches', async () => {
    await start();
    let data = 2;
    answerPage = ({ domain }) =>
      domain === 'namespace-config'
        ? makeNamespaceConfigSnapshotPayload({
            clusterId: dev.clusterId,
            clusterName: dev.clusterName,
            total: 1,
            unfilteredTotal: 1,
            rows: [
              {
                ref: {
                  clusterId: dev.clusterId,
                  group: '',
                  version: 'v1',
                  kind: 'ConfigMap',
                  resource: 'configmaps',
                  namespace: 'team-a',
                  name: 'api',
                  uid: 'api-uid',
                },
                data,
                age: '1d',
              },
            ],
          })
        : undefined;
    await view.show(<QueryProbe domain="namespace-config" />);
    const first = requireValue(current().rows[0], 'first config row');

    await replacePage('namespace-config');
    const unchanged = requireValue(current().rows[0], 'unchanged config row');
    expect(unchanged).toBe(first);
    expect(unchanged.ref).toBe(first.ref);
    // Row sharing is local to a viewer. Keep the published payload immutable.
    const published = getScopedDomainState('namespace-config', lastRead('namespace-config'));
    expect(published.data?.rows?.[0]).toEqual(first);
    expect(published.data?.rows?.[0]).not.toBe(first);

    data = 3;
    await replacePage('namespace-config');
    const changed = requireValue(current().rows[0], 'changed config row');
    expect(changed).not.toBe(first);
    expect(changed.ref).toBe(first.ref);
    expect(changed.data).toBe(3);
  });

  it('reads a fresh export without replacing an identically sized live page', async () => {
    await start();
    answerPage = () => page(['visible']);
    await view.show(<QueryProbe pageLimit={1000} />);
    expect(rowNames()).toEqual(['visible']);

    answerPage = () => page(['new']);
    const exported = await current().fetchAllRows();
    expect(exported.map((row) => row.ref.name)).toEqual(['new']);
    expect(rowNames()).toEqual(['visible']);

    await replacePage();
    expect(rowNames()).toEqual(['new']);
  });

  it('rejects a failed export even when the live page retains its last good rows', async () => {
    await start();
    answerPage = () => page(['visible']);
    await view.show(<QueryProbe pageLimit={1000} />);
    failReads(() => true);
    await replacePage();
    expect(takeReadFailures()).toHaveLength(1);
    expect(current().error).toBeTruthy();
    const previous = readsOf().length;
    await expect(current().fetchAllRows()).rejects.toThrow(/page 1/);
    expect(readsOf()).toHaveLength(previous + 1);
    expect(current().error).toBeTruthy();
  });

  it('walks every page of the current query for export at the export page size', async () => {
    await start();
    answerPage = ({ params }) => {
      if (params.get('limit') !== '1000') {
        return page([]);
      }
      return params.get('continue') === 'cursor-1'
        ? page(['c'], { total: 3 })
        : page(['a', 'b'], { total: 3, continue: 'cursor-1' });
    };
    await view.show(<QueryProbe />);

    let all: Row[] = [];
    await act(async () => {
      all = await current().fetchAllRows();
    });

    expect(all.map((row) => row.ref.name)).toEqual(['a', 'b', 'c']);
    const exportReads = readsOf()
      .map((scope) => paramsOf('pods', scope))
      .filter((params) => params.get('limit') === '1000');
    expect(exportReads.map((params) => params.get('continue'))).toEqual([null, 'cursor-1']);
    expect(exportReads.every((params) => params.get('sort') === 'name')).toBe(true);
  });

  it('walks an export override query with its own filters, sort, page size, and predicates', async () => {
    await start();
    answerPage = ({ params }) => {
      if (params.get('limit') !== '25') {
        return page([]);
      }
      return params.get('continue') === 'cursor-1'
        ? page(['worker'])
        : page(['api'], { continue: 'cursor-1' });
    };
    await view.show(<QueryProbe />);

    let all: Row[] = [];
    await act(async () => {
      all = await current().fetchAllRows({
        filters: {
          ...DEFAULT_GRID_TABLE_FILTER_STATE,
          search: 'api',
          includeMetadata: true,
          namespaces: { mode: 'some', values: ['team-b', 'team-a'] },
          kinds: { mode: 'some', values: ['Pod'] },
        },
        sortConfig: { key: 'cpu', direction: 'desc' },
        pageLimit: 25,
        predicates: { owner: 'team-a/api|team-a/worker' },
        label: 'Pod Export',
      });
    });

    expect(all.map((row) => row.ref.name)).toEqual(['api', 'worker']);
    const [first, second] = readsOf()
      .map((scope) => paramsOf('pods', scope))
      .filter((params) => params.get('limit') === '25');
    expect(Object.fromEntries(requireValue(first, 'first export page'))).toEqual({
      limit: '25',
      search: 'api',
      includeMetadata: 'true',
      namespaces: 'team-a,team-b',
      kinds: 'Pod',
      sort: 'cpu',
      sortDirection: 'desc',
      'predicate.owner': 'team-a/api|team-a/worker',
    });
    expect(second?.get('continue')).toBe('cursor-1');
  });

  it('rejects an export whose later page fails instead of returning a partial result', async () => {
    await start();
    answerPage = ({ params }) =>
      params.get('limit') === '1000' ? page(['a'], { continue: 'cursor-1' }) : page([]);
    failReads((params) => params.get('continue') === 'cursor-1');
    await view.show(<QueryProbe />);

    await expect(current().fetchAllRows()).rejects.toThrow(/page 2/);
    expect(takeReadFailures()).toHaveLength(1);
  });

  it('rolls back a failed page navigation so the cursor, buttons, and retry stay usable', async () => {
    await start();
    answerPage = ({ params }) =>
      params.get('continue') === 'cursor-2'
        ? page(['c'], { total: 3 })
        : page(['a', 'b'], { total: 3, continue: 'cursor-2' });
    await view.show(<QueryProbe pageLimit={2} />);
    expect(current().continueToken).toBe('cursor-2');
    const pageOne = lastRead();

    failReads((params) => params.get('continue') === 'cursor-2');
    await run(() => current().loadMore());

    // The failure neither advances the page nor latches the pagination buttons,
    // and the failed cursor does not leak into the refetch that follows.
    expect(takeReadFailures()).toHaveLength(1);
    expect(current().pageIndex).toBe(1);
    expect(current().isRequestingMore).toBe(false);
    expect(lastRead()).toBe(pageOne);

    // A retry issues a real page-2 read.
    app.snapshots.respond(null);
    await run(() => current().loadMore());
    expect(paramsOf('pods', lastRead()).get('continue')).toBe('cursor-2');
    expect(rowNames()).toEqual(['c']);
    expect(current().pageIndex).toBe(2);
    expect(current().isRequestingMore).toBe(false);
  });

  it('keeps the current page live after a failed numbered jump and allows the same jump again', async () => {
    await start();
    let updated = false;
    answerPage = ({ params }) => {
      if (params.get('startRank') === '4') {
        return page(['e'], { total: 5, previous: 'second', pageStartRank: 4, self: 'third' });
      }
      if (params.get('continue') === 'third') {
        return page(['e'], { total: 5, previous: 'second' });
      }
      if (params.get('continue') === 'second') {
        return page([updated ? 'updated' : 'c', 'd'], {
          total: 5,
          previous: 'first',
          continue: 'third',
        });
      }
      return page(['a', 'b'], { total: 5, continue: 'second' });
    };
    await view.show(<QueryProbe pageLimit={2} />);
    await run(() => current().loadMore());
    const second = lastRead();
    failReads((params) => params.get('startRank') === '4');
    await run(() => current().jumpToPage(3));
    expect(takeReadFailures()).toHaveLength(1);
    expect(lastRead()).toBe(second);
    expect(current().pageIndex).toBe(2);
    expect(current().hasPrevious).toBe(true);
    expect(current().continueToken).toBe('third');
    app.snapshots.respond(null);
    updated = true;
    await replacePage();
    expect(rowNames()).toEqual(['updated', 'd']);
    await run(() => current().jumpToPage(3));
    expect(current().pageIndex).toBe(3);
    expect(rowNames()).toEqual(['e']);
  });

  it('keeps the backend-published kind vocabulary across filter refetches', async () => {
    await start();
    const capabilities = {
      sortableFields: [],
      filterableFields: [],
      searchableFields: [],
      kindVocabulary: ['Pod', 'Deployment', 'StatefulSet'],
    };
    answerPage = ({ params }) =>
      page(['pod-a'], {
        kinds: params.get('kinds') ? ['Pod'] : ['Pod', 'Deployment'],
        capabilities,
      });
    const release = holdReads();
    await view.show(<QueryProbe />);
    expect(current().kindVocabulary).toBeNull();

    await release();
    expect(current().kindVocabulary).toEqual(['Pod', 'Deployment', 'StatefulSet']);

    // A kind filter collapses the facets; the vocabulary rides the capabilities.
    await view.show(
      <QueryProbe
        filters={{ ...DEFAULT_GRID_TABLE_FILTER_STATE, kinds: { mode: 'some', values: ['Pod'] } }}
      />
    );
    expect(paramsOf('pods', lastRead()).get('kinds')).toBe('Pod');
    expect(current().filterOptions.kinds).toEqual(['Pod']);
    expect(current().kindVocabulary).toEqual(['Pod', 'Deployment', 'StatefulSet']);
  });

  it.each([true, false])(
    'loads an empty first page on readiness with auto-refresh %s',
    async (auto) => {
      await start(backend.ClusterLifecycleState.ClusterStateConnecting);
      setAutoRefresh(auto);
      vi.useFakeTimers();
      answerPage = () => page([]);
      await view.show(<QueryProbe />);

      expect(current().loaded).toBe(false);
      expect(current().error).toBeNull();
      expect(readsOf()).toEqual([]);

      await run(() =>
        app.events.emit('cluster:lifecycle', { clusterId: dev.clusterId, state: 'ready' })
      );
      expect(readsOf()).toHaveLength(1);
      expect(current().loaded).toBe(true);
      expect(current().rows).toEqual([]);
      expect(current().error).toBeNull();
      expect(app.streams.requests().filter(({ domain }) => domain === 'pods')).toHaveLength(
        auto ? 1 : 0
      );
    }
  );

  it('holds a paused first page until a quick login finishes even if routing returns first', async () => {
    await start();
    await run(() => setAutoRefresh(false));
    await app.setClusterState(dev, {
      lifecycle: backend.ClusterLifecycleState.ClusterStateReconnecting,
      auth: { state: 'recovering', reason: '401' },
    });
    answerPage = () => page(['allowed']);
    await view.show(<QueryProbe />);
    await app.setClusterState(dev, {
      lifecycle: backend.ClusterLifecycleState.ClusterStateLoading,
    });
    expect(readsOf()).toEqual([]);

    await app.setClusterState(dev, { auth: { state: 'valid' } });
    expect(readsOf()).toHaveLength(1);
    expect(rowNames()).toEqual(['allowed']);
  });

  it.each([true, false])(
    'rechecks a denied page once the routes return after a quick login with auto-refresh %s',
    async (auto) => {
      await start();
      await run(() => setAutoRefresh(auto));
      app.snapshots.respond(({ domain }) =>
        domain === 'pods' ? statusResponse(makeErrorStatus('Forbidden')) : undefined
      );
      await view.show(<QueryProbe />);
      takeReadFailures();
      expect(current().error).toMatchObject({ status: { reason: 'Forbidden' } });
      const before = readsOf().length;

      await app.setClusterState(dev, {
        lifecycle: backend.ClusterLifecycleState.ClusterStateReconnecting,
        auth: { state: 'recovering', reason: '401' },
      });
      app.snapshots.respond(null);
      answerPage = () => page(['allowed']);
      await app.setClusterState(dev, { auth: { state: 'valid' } });
      expect(readsOf()).toHaveLength(before);

      await app.setClusterState(dev, {
        lifecycle: backend.ClusterLifecycleState.ClusterStateLoading,
      });
      expect(readsOf()).toHaveLength(before + 1);
      expect(rowNames()).toEqual(['allowed']);
      expect(current().error).toBeNull();
    }
  );

  it.each(['authentication', 'activation'])(
    'finishes Next after auto-refresh is paused during %s recovery',
    async (interruption) => {
      await start();
      answerPage = ({ params }) => middlePage(params, 6);
      await view.show(<QueryProbe pageLimit={2} />);
      const release = holdReads();
      await run(() => current().loadMore());
      const destination = lastRead();
      const { clusterId } = dev;
      await run(() => {
        if (interruption === 'authentication') {
          eventBus.emit('cluster:lifecycle', { clusterId, state: 'auth_failed' });
          eventBus.emit('cluster:auth:failed', { clusterId });
        } else {
          clusterReadiness.beginForegroundActivation(clusterId);
        }
      });
      await run(() => setAutoRefresh(false));
      await release();
      expect(rowNames()).toEqual(['a', 'b']);
      expect(readsOf()).toHaveLength(2);

      await run(() => {
        if (interruption === 'authentication') {
          eventBus.emit('cluster:auth:recovered', { clusterId });
          eventBus.emit('cluster:lifecycle', { clusterId, state: 'ready' });
        } else {
          clusterReadiness.endForegroundActivation(clusterId);
        }
      });
      expect(rowNames()).toEqual(['c', 'd']);
      expect(current().pageIndex).toBe(2);
      expect(current().isRequestingMore).toBe(false);
      expect(readsOf().slice(2)).toEqual([destination]);
    }
  );

  it('stops retrying once the query has loaded', async () => {
    await start();
    vi.useFakeTimers();
    answerPage = () => page(['pvc-a']);
    await view.show(<QueryProbe />);
    expect(current().loaded).toBe(true);
    const readsAfterLoad = readsOf().length;

    await act(async () => {
      await vi.advanceTimersByTimeAsync(10_000);
    });

    expect(readsOf()).toHaveLength(readsAfterLoad);
  });

  it.each(['page', 'jump', 'anchor'])(
    'a forbidden %s does not retry the first page until access changes',
    async (navigation) => {
      await start();
      answerPage = () => page(['private'], { continue: 'next', total: 300, totalIsExact: true });
      await view.show(<QueryProbe pageLimit={100} />);
      let denied = true;
      app.snapshots.respond(({ domain }) =>
        denied && domain === 'pods'
          ? statusResponse(makeErrorStatus('Forbidden', 'revoked'))
          : undefined
      );
      const reads = readsOf().length;
      await run(() => {
        if (navigation === 'page') {
          current().loadMore();
        }
        if (navigation === 'jump') {
          current().jumpToPage(3);
        }
        if (navigation === 'anchor') {
          current().anchorTo({
            clusterId: dev.clusterId,
            group: '',
            version: 'v1',
            kind: 'Pod',
            namespace: 'team-a',
            name: 'private',
          });
        }
      });
      takeReadFailures();
      expect(readsOf()).toHaveLength(reads + 1);
      expect(current().error).toMatchObject({ status: { reason: 'Forbidden' } });
      expect(current().payload).toBeNull();
      expect(current().isRequestingMore).toBe(false);
      expect(committed.some((frame) => frame.settledEmpty)).toBe(false);
      expect(rowNames()).toEqual([]);

      denied = false;
      answerPage = () => page(['allowed']);
      await run(() => eventBus.emit('cluster:permissions-changed', { clusterId: dev.clusterId }));
      expect(readsOf()).toHaveLength(reads + 2);
      expect(lastRead()).toBe(readsOf()[0]);
      expect(rowNames()).toEqual(['allowed']);
      expect(current().error).toBeNull();
    }
  );

  it('shows the settled denial on a paused return visit until Refresh Now succeeds', async () => {
    await start();
    await run(() => setAutoRefresh(false));
    app.snapshots.respond(({ domain }) =>
      domain === 'pods' ? statusResponse(makeErrorStatus('Forbidden')) : undefined
    );
    await view.show(<QueryProbe />);
    takeReadFailures();
    expect(current().error).toMatchObject({ status: { reason: 'Forbidden' } });
    const before = readsOf().length;
    await view.show(null);
    app.snapshots.respond(null);
    answerPage = () => page(['allowed']);
    await view.show(<QueryProbe />);
    expect(current().error).toMatchObject({ status: { reason: 'Forbidden' } });
    expect(current().loading).toBe(false);
    expect(readsOf()).toHaveLength(before);
    await run(() => requestContextRefresh({ reason: 'user', clusterId: dev.clusterId }));
    expect(rowNames()).toEqual(['allowed']);
    expect(current().error).toBeNull();
  });

  it.each(['connected', 'disconnected'])(
    'lets Refresh Now retry the exact denied page without retaining its rows or paging controls while %s',
    async (connection) => {
      await start();
      answerPage = () => page(['private'], { continue: 'next', total: 2 });
      await view.show(<QueryProbe pageLimit={1} />);
      if (connection === 'disconnected') {
        vi.useFakeTimers();
        await run(() => app.streams.disconnect({ stayOffline: true }));
      }
      app.snapshots.respond(({ domain }) =>
        domain === 'pods' ? statusResponse(makeErrorStatus('Forbidden')) : undefined
      );
      await run(() => current().loadMore());
      takeReadFailures();
      const denied = lastRead();
      expect(current().error).toMatchObject({ status: { reason: 'Forbidden' } });
      expect(rowNames()).toEqual([]);
      expect(current().continueToken).toBeNull();
      expect(current().hasPrevious).toBe(false);
      const before = readsOf().length;
      app.snapshots.respond(null);
      answerPage = () => page(['allowed'], { total: 2, previous: 'first' });
      if (connection === 'disconnected') {
        await act(async () => vi.advanceTimersByTimeAsync(10_000));
        expect(readsOf()).toHaveLength(before);
      }
      await act(async () => {
        await requestContextRefresh({ reason: 'user', clusterId: dev.clusterId });
      });
      await app.settle();
      expect(readsOf().slice(before)).toEqual([denied]);
      expect(current().error).toBeNull();
      expect(rowNames()).toEqual(['allowed']);
      expect(current().pageIndex).toBe(2);
      expect(current().hasPrevious).toBe(true);
    }
  );

  it.each(['live', 'paused', 'disconnected', 'oversized'])(
    'reports a failed retry after access was denied and recovers without showing revoked rows (%s)',
    async (delivery) => {
      await start();
      answerPage = () => page(['private']);
      await view.show(<QueryProbe />);
      expect(rowNames()).toEqual(['private']);
      app.snapshots.respond(({ domain }) =>
        domain === 'pods' ? statusResponse(makeErrorStatus('Forbidden')) : undefined
      );
      await replacePage();
      takeReadFailures();
      expect(current().error).toMatchObject({ status: { reason: 'Forbidden' } });
      expect(rowNames()).toEqual([]);
      committed = [];

      vi.useFakeTimers();
      if (delivery === 'paused') {
        await run(() => setAutoRefresh(false));
      } else if (delivery === 'disconnected') {
        await run(() => app.streams.disconnect({ stayOffline: true }));
      } else if (delivery === 'oversized') {
        app.streams.oversized('pods', lastRead());
      }
      failReads(() => true);
      await act(async () => {
        await requestContextRefresh({ reason: 'user', clusterId: dev.clusterId });
      });
      await app.settle();
      takeReadFailures();
      expect(current().error).toMatchObject({ status: { reason: 'InternalError' } });
      expect(rowNames()).toEqual([]);

      app.snapshots.respond(null);
      answerPage = () => page(['allowed']);
      if (delivery === 'paused') {
        await run(() => setAutoRefresh(true));
      } else if (delivery === 'live') {
        await replacePage();
      } else {
        await act(async () => {
          await vi.advanceTimersByTimeAsync(getRefreshDomainDescriptor('pods').timing.interval);
        });
      }
      expect(committed.some((frame) => frame.names.includes('private'))).toBe(false);
      expect(rowNames()).toEqual(['allowed']);
      expect(current().error).toBeNull();
    }
  );

  it('keeps Next on the denied cursor when Refresh Now fails before the page recovers', async () => {
    await start();
    answerPage = ({ params }) => middlePage(params, 6);
    await view.show(<QueryProbe pageLimit={2} />);
    app.snapshots.respond(({ domain }) =>
      domain === 'pods' ? statusResponse(makeErrorStatus('Forbidden')) : undefined
    );
    await run(() => current().loadMore());
    takeReadFailures();
    expect(current().error).toMatchObject({ status: { reason: 'Forbidden' } });
    const denied = lastRead();

    failReads((params) => params.has('continue'));
    await act(async () => {
      await requestContextRefresh({ reason: 'user', clusterId: dev.clusterId });
    });
    await app.settle();
    takeReadFailures();
    expect(lastRead()).toBe(denied);
    expect(current().error).toMatchObject({ status: { reason: 'InternalError' } });
    expect(rowNames()).toEqual([]);
    expect(current().isRequestingMore).toBe(false);

    app.snapshots.respond(null);
    await replacePage();
    expect(current().error).toBeNull();
    expect(current().pageIndex).toBe(2);
    expect(rowNames()).toEqual(['c', 'd']);
  });

  it('realigns the current page when a leading row was inserted during a denial', async () => {
    await start();
    let total = 6;
    answerPage = ({ params }) => middlePage(params, total);
    await view.show(<QueryProbe pageLimit={2} />);
    await run(() => current().loadMore());
    expect(rowNames()).toEqual(['c', 'd']);

    app.snapshots.respond(({ domain }) =>
      domain === 'pods' ? statusResponse(makeErrorStatus('Forbidden')) : undefined
    );
    await replacePage();
    takeReadFailures();
    expect(current().error).toMatchObject({ status: { reason: 'Forbidden' } });
    expect(current().payload).toBeNull();
    expect(rowNames()).toEqual([]);
    expect(current().totalCount).toBe(0);
    expect(current().hasPrevious).toBe(false);
    expect(current().continueToken).toBeNull();

    total++;
    app.snapshots.respond(null);
    await act(async () => {
      await requestContextRefresh({ reason: 'user', clusterId: dev.clusterId });
    });
    await app.settle();
    expect(current().pageIndex).toBe(2);
    expect(current().totalCount).toBe(7);
    expect(rowNames()).toEqual(['b', 'c']);
    await run(() => current().loadPrevious());
    expect(rowNames()).toEqual(['0', 'a']);
  });

  it.each(['permission change', 'focus'])(
    'a fresh %s can recover a denial without an empty-table frame',
    async (trigger) => {
      await start();
      app.snapshots.respond(({ domain }) =>
        domain === 'pods' ? statusResponse(makeErrorStatus('Forbidden')) : undefined
      );
      await view.show(<QueryProbe />);
      takeReadFailures();
      expect(current().error).toBeTruthy();
      app.snapshots.respond(null);
      answerPage = () => page(['allowed']);
      const release = holdReads();
      if (trigger === 'permission change') {
        const before = readsOf().length;
        await replacePage();
        expect(readsOf()).toHaveLength(before);
        expect(current().error).toMatchObject({ status: { reason: 'Forbidden' } });
        await run(() => eventBus.emit('cluster:permissions-changed', { clusterId: dev.clusterId }));
      } else {
        await run(() =>
          current().anchorTo({
            clusterId: dev.clusterId,
            group: '',
            version: 'v1',
            kind: 'Pod',
            namespace: 'team-a',
            name: 'allowed',
          })
        );
      }
      await release();
      expect(rowNames()).toEqual(['allowed']);
      expect(committed.some((frame) => frame.settledEmpty)).toBe(false);
    }
  );

  it('discards all previously visible page data when a live refetch is forbidden', async () => {
    await start();
    answerPage = () => page(['private'], { continue: 'next' });
    await view.show(<QueryProbe />);
    expect(rowNames()).toEqual(['private']);
    app.snapshots.respond(() => statusResponse(makeErrorStatus('Forbidden', 'access revoked')));
    await replacePage();
    takeReadFailures();
    expect(current().error).toBeTruthy();
    expect(rowNames()).toEqual([]);
    expect(current().payload).toBeNull();
    expect(current().totalCount).toBe(0);
    expect(current().continueToken).toBeNull();
  });

  it('rechecks a paused table once at page one without reusing its invalidated cursor', async () => {
    await start();
    await run(() => setAutoRefresh(false));
    answerPage = ({ params }) =>
      params.has('continue')
        ? page(['private'], { total: 2, previous: 'first' })
        : page(['first'], { total: 2, continue: 'cursor-2' });
    await view.show(<QueryProbe pageLimit={1} />);
    const first = lastRead();
    await run(() => current().loadMore());
    expect(rowNames()).toEqual(['private']);
    const before = readsOf().length;
    answerPage = () => page(['public']);
    await act(async () => {
      eventBus.emit('cluster:permissions-changed', { clusterId: dev.clusterId });
      // Let the runtime reconcile its leases before React commits the new page.
      await Promise.resolve();
    });
    await app.settle();
    expect(readsOf().slice(before)).toEqual([first]);
    expect(rowNames()).toEqual(['public']);
    expect(current().pageIndex).toBe(1);
  });

  it('withholds the mounted page until the changed cluster access has been checked', async () => {
    await start();
    answerPage = () => page(['private']);
    await view.show(<QueryProbe />);
    const release = holdReads();
    await run(() => eventBus.emit('cluster:permissions-changed', { clusterId: 'other' }));
    expect(rowNames()).toEqual(['private']);
    await run(() => eventBus.emit('cluster:permissions-changed', { clusterId: dev.clusterId }));
    expect(rowNames()).toEqual([]);
    answerPage = () => page(['public']);
    await release();
    expect(rowNames()).toEqual(['public']);
  });

  it('settles a failed read as the query error instead of a warm-up', async () => {
    await start();
    failReads(() => true);
    await view.show(<QueryProbe />);

    expect(current().loading).toBe(false);
    expect(current().loaded).toBe(true);
    expect(current().error).toMatchObject({
      kind: 'backend',
      status: { reason: 'InternalError', message: 'pods list failed' },
    });
    expect(takeReadFailures()).not.toEqual([]);
  });

  it('keeps the applied rows and loaded state through filter refetches (quiet filtering)', async () => {
    await start();
    let names = ['pod-a'];
    answerPage = () => page(names);
    const withReasons = (reasons: string[]): GridTableFilterState => ({
      ...DEFAULT_GRID_TABLE_FILTER_STATE,
      queryFacets: { reasons: { mode: 'some', values: reasons } },
    });
    await view.show(<QueryProbe />);
    expect(rowNames()).toEqual(['pod-a']);

    // The new page is in flight: the table neither dims nor swaps to a spinner.
    let release = holdReads();
    names = [];
    await view.show(<QueryProbe filters={withReasons(['BackOff'])} />);
    expect(rowNames()).toEqual(['pod-a']);
    expect(current().loaded).toBe(true);

    // A no-match page stays loaded, so the next keystroke cannot re-enter the
    // first-load state that unmounts the filter input.
    await release();
    expect(rowNames()).toEqual([]);
    expect(current().loaded).toBe(true);

    release = holdReads();
    await view.show(<QueryProbe filters={withReasons(['BackOff', 'FailedScheduling'])} />);
    expect(current().loaded).toBe(true);
    await release();
    expect(paramsOf('pods', lastRead()).getAll('facet.reasons')).toEqual([
      'BackOff',
      'FailedScheduling',
    ]);
  });

  describe('pageStale: whether the rows on screen are the current query’s page', () => {
    const withReason = (reason: string): GridTableFilterState => ({
      ...DEFAULT_GRID_TABLE_FILTER_STATE,
      queryFacets: { reasons: { mode: 'some', values: [reason] } },
    });

    it('holds while the query is not running yet, since no page can be its own', async () => {
      await start();

      await view.show(<QueryProbe enabled={false} />);

      expect(current().pageStale).toBe(true);
    });

    it('holds from a filter change until that query’s page lands', async () => {
      await start();
      answerPage = () => page(['pod-a']);
      await view.show(<QueryProbe />);
      expect(current().pageStale).toBe(false);

      const release = holdReads();
      await view.show(<QueryProbe filters={withReason('BackOff')} />);
      expect(rowNames()).toEqual(['pod-a']);
      expect(current().pageStale).toBe(true);

      await release();
      expect(current().pageStale).toBe(false);
    });

    it('stays set when the new query fails, because the rows are still the old query’s', async () => {
      await start();
      answerPage = () => page(['pod-a']);
      await view.show(<QueryProbe />);

      failReads((params) => params.has('facet.reasons'));
      await view.show(<QueryProbe filters={withReason('BackOff')} />);
      await app.settle();

      expect(takeReadFailures().length).toBeGreaterThan(0);
      expect(rowNames()).toEqual(['pod-a']);
      expect(current().pageStale).toBe(true);
    });

    it('stays clear through a live refetch of the page already on screen', async () => {
      await start();
      answerPage = () => page(['pod-a']);
      await view.show(<QueryProbe />);

      const release = holdReads();
      await replacePage();
      expect(current().pageStale).toBe(false);

      await release();
      expect(current().pageStale).toBe(false);
    });

    it('holds while a typed search waits for the pause in typing', async () => {
      await start();
      answerPage = () => page(['pod-a']);
      await view.show(<QueryProbe />);
      vi.useFakeTimers();

      await view.show(<QueryProbe filters={{ ...DEFAULT_GRID_TABLE_FILTER_STATE, search: 'a' }} />);

      expect(current().pageStale).toBe(true);
    });

    it('clears when a failed page navigation rolls back to the page on screen', async () => {
      await start();
      answerPage = ({ params }) =>
        params.get('continue') === 'cursor-2'
          ? page(['c'], { total: 3 })
          : page(['a', 'b'], { total: 3, continue: 'cursor-2' });
      await view.show(<QueryProbe pageLimit={2} />);

      failReads((params) => params.get('continue') === 'cursor-2');
      await run(() => current().loadMore());

      expect(takeReadFailures()).toHaveLength(1);
      expect(current().pageStale).toBe(false);
    });
  });

  it('waits for typing to pause before reading a new search', async () => {
    await start();
    answerPage = () => page([]);
    await view.show(<QueryProbe />);
    vi.useFakeTimers();
    const before = readsOf().length;
    const searching = (search: string) => (
      <QueryProbe filters={{ ...DEFAULT_GRID_TABLE_FILTER_STATE, search }} />
    );

    await view.show(searching('a'));
    await view.show(searching('ap'));
    expect(readsOf()).toHaveLength(before);

    await act(async () => {
      await vi.advanceTimersByTimeAsync(250);
    });
    await app.settle();

    const searched = readsOf()
      .slice(before)
      .map((scope) => paramsOf('pods', scope).get('search'));
    expect(new Set(searched)).toEqual(new Set(['ap']));
  });

  it('keeps a shared page live until the last viewer leaves and then releases the data', async () => {
    await start();
    answerPage = () => page(['pod-a']);
    await view.show(<QueryProbe key="one" />);
    expect(rowNames()).toEqual(['pod-a']);

    const scope = lastRead();
    const count = readsOf().length;
    await view.show(
      <>
        <QueryProbe key="one" />
        <QueryProbe key="two" />
      </>
    );
    expect(rowNames()).toEqual(['pod-a']);
    await view.show(<QueryProbe key="two" />);
    expect(getScopedDomainState('pods', scope).data).toBeTruthy();
    expect(app.streams.active()).toContain(`pods ${scope}`);
    expect(readsOf().length).toBe(count);
    view.clear();
    await app.settle();
    expect(getScopedDomainState('pods', scope).data).toBeFalsy();
    expect(app.streams.active().filter((stream) => stream.startsWith('pods '))).toEqual([]);
  });

  it('never paints the previous cluster’s rows under a newly selected cluster', async () => {
    const stg = app.cluster({ name: 'stg', context: 'beta' });
    app.namespaces(stg, ['team-a']);
    await start();
    answerPage = ({ clusterId }) => (clusterId === dev.clusterId ? page(['pod-a']) : undefined);
    await view.show(<QueryProbe />);
    expect(rowNames()).toEqual(['pod-a']);

    // The new cluster's page never arrives: only a stale page could paint.
    const release = holdReads((_params, clusterId) => clusterId === stg.clusterId);
    committed = [];
    await view.show(<QueryProbe clusterId={stg.clusterId} />);

    expect(committed.filter((frame) => frame.clusterId === stg.clusterId)).not.toEqual([]);
    expect(
      committed.filter((frame) => frame.clusterId === stg.clusterId && frame.names.length > 0)
    ).toEqual([]);
    answerPage = () => page([], {}, stg);
    await release();
  });

  it('keeps intermediate back cursors but includes new leading rows on return to page one', async () => {
    await start();
    let inserted = false;
    answerPage = ({ params }) => {
      switch (params.get('continue')) {
        case 'cursor-page-2':
        case 'cursor-page-2-prev':
          return page(['pod-c', 'pod-d'], {
            total: 5,
            previous: 'cursor-page-1-prev',
            continue: 'cursor-page-3',
          });
        case 'cursor-page-3':
          return page(['pod-e'], { total: 5, previous: 'cursor-page-2-prev' });
        case 'cursor-page-1-prev':
          return page(['pod-a', 'pod-b'], { total: 6, previous: 'before-pod-a' });
        default:
          return inserted
            ? page(['pod-0', 'pod-a'], { total: 6, continue: 'after-pod-a' })
            : page(['pod-a', 'pod-b'], { total: 5, continue: 'cursor-page-2' });
      }
    };
    await view.show(<QueryProbe pageLimit={2} />);
    expect(current()).toMatchObject({
      pageIndex: 1,
      pageSize: 2,
      totalCount: 5,
      totalIsExact: true,
      continueToken: 'cursor-page-2',
      hasPrevious: false,
    });

    await run(() => current().loadMore());
    expect(paramsOf('pods', lastRead()).get('continue')).toBe('cursor-page-2');
    expect(rowNames()).toEqual(['pod-c', 'pod-d']);
    expect(current().pageIndex).toBe(2);
    expect(current().hasPrevious).toBe(true);

    await run(() => current().loadMore());
    expect(rowNames()).toEqual(['pod-e']);
    await run(() => current().loadPrevious());
    expect(paramsOf('pods', lastRead()).get('continue')).toBe('cursor-page-2-prev');
    expect(rowNames()).toEqual(['pod-c', 'pod-d']);

    inserted = true;
    await run(() => current().loadPrevious());
    expect(rowNames()).toEqual(['pod-0', 'pod-a']);
    expect(paramsOf('pods', lastRead()).has('continue')).toBe(false);
    expect(current().pageIndex).toBe(1);
    expect(current().hasPrevious).toBe(false);
  });

  it('refetches the current cursor page when live data changes', async () => {
    await start();
    let fresh = false;
    answerPage = ({ params }) => {
      if (params.get('continue') === 'cursor-page-2') {
        return page(fresh ? ['pod-c-fresh', 'pod-d-fresh'] : ['pod-c', 'pod-d'], { total: 4 });
      }
      return page(['pod-a', 'pod-b'], { total: 4, continue: 'cursor-page-2' });
    };
    await view.show(<QueryProbe pageLimit={2} />);
    await run(() => current().loadMore());
    expect(rowNames()).toEqual(['pod-c', 'pod-d']);

    fresh = true;
    await replacePage();

    expect(paramsOf('pods', lastRead()).get('continue')).toBe('cursor-page-2');
    expect(current().pageIndex).toBe(2);
    expect(rowNames()).toEqual(['pod-c-fresh', 'pod-d-fresh']);
  });

  it('keeps Next busy until a changed page has finished realigning', async () => {
    await start();
    answerPage = ({ params }) => middlePage(params, 6);
    await view.show(<QueryProbe pageLimit={2} />);
    const release = holdReads((params) => params.has('startRank'));
    answerPage = ({ params }) => middlePage(params, 7);
    await run(() => current().loadMore());
    const busy = current().isRequestingMore;
    await release();
    expect(busy).toBe(true);
    expect(current().isRequestingMore).toBe(false);
    expect(current().pageIndex).toBe(2);
    expect(rowNames()).toEqual(['b', 'c']);
  });

  it('restores the original page if a changed total makes Next require a seek that fails', async () => {
    await start();
    let total = 6;
    answerPage = ({ params }) => middlePage(params, total);
    await view.show(<QueryProbe pageLimit={2} />);
    const origin = lastRead();
    total++;
    failReads((params) => params.has('startRank'));
    await run(() => current().loadMore());
    expect(takeReadFailures()).toHaveLength(1);
    expect(lastRead()).toBe(origin);
    expect(rowNames()).toEqual(['0', 'a']);
    expect(current().pageIndex).toBe(1);
    expect(current().isRequestingMore).toBe(false);
  });

  it('does not start a seek loop if the table changes again during a position repair', async () => {
    await start();
    let total = 6;
    let seeks = 0;
    answerPage = ({ params }) => {
      if (params.has('startRank')) {
        seeks++;
      }
      // Keep the test finite if every handoff starts another seek.
      if (params.get('continue') === 'after-a' && seeks < 3) {
        total++;
      }
      return middlePage(params, total);
    };
    await view.show(<QueryProbe pageLimit={2} />);
    await run(() => current().loadMore());
    total++;
    await replacePage();
    expect(seeks).toBe(1);
    expect(current().pageIndex).toBe(2);
    expect(rowNames()).toEqual(['b', 'c']);
    expect(current().totalCount).toBe(8);
  });

  it('repairs a leading insert during a numbered jump on the next live update', async () => {
    await start();
    let seeks = 0;
    answerPage = ({ params }) => {
      if (params.has('startRank') && ++seeks === 1) {
        return page(['c', 'd'], {
          total: 6,
          pageStartRank: 2,
          self: 'after-b',
          previous: 'before-c',
          continue: 'after-d',
        });
      }
      // The first read of the new cursor sees an extra row before b.
      return middlePage(params, seeks ? 7 : 6);
    };
    await view.show(<QueryProbe pageLimit={2} />);
    await run(() => current().jumpToPage(2));
    expect(seeks).toBe(1);
    await replacePage();
    expect(current().pageIndex).toBe(2);
    expect(rowNames()).toEqual(['b', 'c']);
    await replacePage();
    expect(seeks).toBe(2);
    await run(() => current().loadPrevious());
    expect(rowNames()).toEqual(['0', 'a']);
  });

  it('keeps a full middle page aligned when matching rows move ahead of its cursor', async () => {
    await start();
    let total = 6;
    answerPage = ({ params }) => middlePage(params, total);
    await view.show(<QueryProbe pageLimit={2} />);
    await run(() => current().loadMore());
    expect(rowNames()).toEqual(['c', 'd']);
    total++;
    await replacePage();
    expect(rowNames()).toEqual(['b', 'c']);
    expect(current().pageIndex).toBe(2);
    await replacePage();
    expect(readsOf().filter((read) => paramsOf('pods', read).has('startRank'))).toHaveLength(1);
    await run(() => current().loadPrevious());
    expect(rowNames()).toEqual(['0', 'a']);
  });

  it('keeps page two stable through Previous and Next after a leading insert and trailing removal', async () => {
    await start();
    let shifted = false;
    answerPage = ({ params }) => {
      const first = shifted && !params.has('continue') && !params.has('startRank');
      const result = first
        ? page(['0', 'a'], { total: 6, continue: 'after-a' })
        : middlePage(params, 6);
      return { ...result, orderRevision: shifted ? 'shifted' : 'initial' };
    };
    await view.show(<QueryProbe pageLimit={2} />);
    await run(() => current().loadMore());
    expect(rowNames()).toEqual(['c', 'd']);
    await replacePage();
    expect(readsOf()).toHaveLength(3);
    shifted = true;
    await replacePage();
    expect(current().pageIndex).toBe(2);
    const second = rowNames();
    await replacePage();
    await run(() => current().loadPrevious());
    expect(rowNames()).toEqual(['0', 'a']);
    await run(() => current().loadMore());
    expect(current().pageIndex).toBe(2);
    expect(rowNames()).toEqual(['b', 'c']);
    expect(second).toEqual(rowNames());
    expect(readsOf().filter((read) => paramsOf('pods', read).has('startRank'))).toHaveLength(1);
  });

  it('waits for an exact total without forgetting the order before a partial update', async () => {
    await start();
    let orderRevision = 'initial';
    let totalIsExact = true;
    answerPage = ({ params }) => ({ ...middlePage(params, 6), orderRevision, totalIsExact });
    await view.show(<QueryProbe pageLimit={2} />);
    await run(() => current().loadMore());
    orderRevision = 'shifted';
    totalIsExact = false;
    await replacePage();
    expect(rowNames()).toEqual(['c', 'd']);
    expect(current().totalIsExact).toBe(false);
    totalIsExact = true;
    await replacePage();
    expect(rowNames()).toEqual(['b', 'c']);
    expect(current().pageIndex).toBe(2);
  });

  it('realigns the last page when a leading insert would skip a row on the way back', async () => {
    await start();
    let inserted = false;
    answerPage = ({ params }) => {
      const total = inserted ? 6 : 5;
      const cursor = params.get('continue');
      if (params.has('startRank')) {
        const self = inserted ? 'after-c' : 'after-d';
        return page(inserted ? ['d', 'e'] : ['e'], { total, pageStartRank: 4, self });
      }
      if (cursor === 'after-c') {
        return page(['d', 'e'], { total, previous: 'before-d' });
      }
      if (cursor === 'after-d') {
        return page(['e'], { total, previous: 'before-e', totalIsExact: true });
      }
      if (cursor === 'before-d') {
        return page(['b', 'c'], { total, previous: 'before-b', continue: 'after-c' });
      }
      return page(inserted ? ['0', 'a'] : ['a', 'b'], { total, continue: 'next' });
    };
    await view.show(<QueryProbe pageLimit={2} />);
    await run(() => current().jumpToPage(3));
    expect(rowNames()).toEqual(['e']);
    inserted = true;
    await replacePage();
    expect(rowNames()).toEqual(['d', 'e']);
    expect(current().pageIndex).toBe(3);
    await run(() => current().loadPrevious());
    expect(rowNames()).toEqual(['b', 'c']);
    await run(() => current().loadPrevious());
    expect(rowNames()).toEqual(['0', 'a']);
  });

  it('leaves a surviving last-page cursor when removals ahead of it eliminate that page number', async () => {
    await start();
    let first = ['a', 'b'];
    let exact = true;
    answerPage = ({ params }) => {
      const total = first.length + 1;
      return params.has('continue')
        ? page(['c'], { total, totalIsExact: exact, previous: 'back' })
        : page([...first, 'c'].slice(0, 2), { total, continue: total > 2 ? 'after-b' : '' });
    };
    await view.show(<QueryProbe pageLimit={2} />);
    await run(() => current().loadMore());
    expect(current().pageIndex).toBe(2);
    first = ['b'];
    exact = false;
    await replacePage();
    expect(rowNames()).toEqual(['c']);
    expect(current().pageIndex).toBe(2);

    exact = true;
    const release = holdReads((params) => !params.has('continue'));
    await replacePage();
    const pending = current();
    await release();
    expect(pending.rows.map((row) => row.ref.name)).toEqual(['c']);
    expect(pending).toMatchObject({ pageIndex: 2, pageStale: true, isRequestingMore: true });
    expect(current()).toMatchObject({ pageStale: false, isRequestingMore: false });
    expect(rowNames()).toEqual(['b', 'c']);
    expect(current().pageIndex).toBe(1);
    expect(current().hasPrevious).toBe(false);
    expect(paramsOf('pods', lastRead()).has('continue')).toBe(false);
  });

  it('drops the current cursor before reading a changed sort', async () => {
    await start();
    answerPage = ({ params }) => {
      if (params.get('sort') === 'status') {
        return page(['pod-status-a', 'pod-status-b'], {
          total: 3,
          continue: 'status-cursor-page-2',
        });
      }
      return params.get('continue') === 'cursor-page-2'
        ? page(['pod-c'], { total: 3 })
        : page(['pod-a', 'pod-b'], { total: 3, continue: 'cursor-page-2' });
    };
    await view.show(<QueryProbe pageLimit={2} />);
    await run(() => current().loadMore());
    expect(paramsOf('pods', lastRead()).get('continue')).toBe('cursor-page-2');

    await view.show(<QueryProbe pageLimit={2} sortConfig={{ key: 'status', direction: 'asc' }} />);

    expect(lastRead()).toBe(`${dev.clusterId}|namespace:all?limit=2&sort=status&sortDirection=asc`);
    expect(current().pageIndex).toBe(1);
    expect(rowNames()).toEqual(['pod-status-a', 'pod-status-b']);
  });

  it('returns to the first page when the backend reports an invalid cursor', async () => {
    await start();
    let cursor = 'stale-cursor';
    answerPage = ({ params }) =>
      params.get('continue') === 'stale-cursor'
        ? page([], { cursorInvalid: true })
        : page(['pod-a'], { total: 2, continue: cursor });
    await view.show(<QueryProbe pageLimit={2} />);

    cursor = 'fresh-cursor';
    const release = holdReads((params) => !params.has('continue'));
    await run(() => current().loadMore());
    const pending = current();
    await release();

    // The old page and its replacement have the same address. Batch actions
    // still have to wait until the replacement supplies a valid next cursor.
    expect(pending).toMatchObject({ pageStale: true, isRequestingMore: true });
    expect(current()).toMatchObject({ pageStale: false, isRequestingMore: false });
    expect(paramsOf('pods', lastRead()).get('continue')).toBeNull();
    expect(rowNames()).toEqual(['pod-a']);
    expect(current().continueToken).toBe('fresh-cursor');
    expect(current().pageIndex).toBe(1);
    expect(current().hasPrevious).toBe(false);
  });
});
