/**
 * frontend/src/modules/global/components/GlobalViewClusters.test.tsx
 *
 * The Global Clusters view lists every open cluster with its connection state
 * and, for clusters that can serve one, its overview; closing and reopening a
 * cluster changes only that cluster's row and overview read and keeps the
 * table's own state; a cluster's name opens that cluster's Overview. Runs in
 * the full app, entered through the Global tab, over a faked backend
 * (test-utils/appState).
 */

import { act } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { backend } from '@/core/backend-api/models';
import { makeClusterOverviewSnapshotPayload } from '@/core/refresh/refreshContractTestBuilders';
import { buildClusterRefreshScope } from '@/core/refresh/scopeSelector';
import { setAutoRefreshEnabled } from '@/core/settings/appPreferences';
import {
  installAppStateHarness,
  type MountedApp,
  type TestCluster,
} from '@/test-utils/appState/harness';
import { makeErrorStatus } from '@/test-utils/errorStatusFixtures';
import { requireValue } from '@/test-utils/requireValue';

const app = installAppStateHarness();
let alpha: TestCluster;
let beta: TestCluster;
let view: MountedApp;

const overviewScope = (cluster: TestCluster) =>
  buildClusterRefreshScope('cluster-overview', cluster.clusterId);

const serveOverview = (cluster: TestCluster) => {
  const base = makeClusterOverviewSnapshotPayload();
  app.snapshots.serve(
    'cluster-overview',
    overviewScope(cluster),
    makeClusterOverviewSnapshotPayload({
      clusterId: cluster.clusterId,
      clusterName: cluster.clusterName,
      overview: {
        ...base.overview,
        clusterVersion: 'v1.32.1',
        clusterType: 'EKS',
        readyNodes: 3,
        totalNodes: 4,
        notReadyNodes: 1,
        readyPods: 25,
        totalPods: 30,
        failingPods: 2,
        totalNamespaces: 8,
        cpuUsageMilli: 1200,
        cpuRequestsMilli: 2400,
        cpuLimitsMilli: 6000,
        cpuAllocatableMilli: 8000,
        memoryUsageBytes: 8 * 1024 ** 3,
        memoryRequestsBytes: 12 * 1024 ** 3,
        memoryLimitsBytes: 24 * 1024 ** 3,
        memoryAllocatableBytes: 32 * 1024 ** 3,
      },
      metrics: { collectedAt: 1_700_001_000, stale: false, successCount: 2, failureCount: 0 },
    })
  );
};

const overviewReads = () =>
  app.snapshots.reads('cluster-overview').map((read) => read.scope.split('|')[0]);
const overviewStreams = () =>
  app.streams.active().filter((stream) => stream.startsWith('cluster-overview '));

const rows = () => Array.from(view.container.querySelectorAll<HTMLElement>('.gridtable-row'));
const rowOf = (name: string) =>
  requireValue(
    rows().find((row) => row.querySelector('[data-column="name"]')?.textContent === name),
    `expected the ${name} row`
  );
const rowNames = () =>
  rows().map((row) => row.querySelector('[data-column="name"]')?.textContent?.trim());
const cellText = (name: string, column: string) =>
  rowOf(name).querySelector(`[data-column="${column}"]`)?.textContent?.trim();

const click = async (element: HTMLElement) => {
  await act(async () => element.click());
  await app.settle();
};

const openGlobalClusters = async () => {
  const globalTab = requireValue(
    Array.from(view.container.querySelectorAll<HTMLElement>('[role="tab"]')).find(
      (tab) => tab.textContent?.trim() === 'Global'
    ),
    'expected the Global tab'
  );
  await click(globalTab);
  await view.goTo({ globalView: 'fleet' });
};

/** The backend announces that alpha's overview changed. */
const changeOverview = async (version: string) => {
  await act(async () => {
    app.streams.ring('cluster-overview', overviewScope(alpha), 'metric', version);
    // Signals apply after the stream's coalescing window (resourceStreamManager.ts).
    await vi.advanceTimersByTimeAsync(200);
  });
  await app.settle();
};

beforeEach(() => {
  alpha = app.cluster({ name: 'alpha', context: 'alpha' });
  beta = app.cluster({
    name: 'beta',
    context: 'beta',
    lifecycle: backend.ClusterLifecycleState.ClusterStateLoading,
  });
  // gamma's credentials were rejected.
  app.cluster({
    name: 'gamma',
    context: 'gamma',
    lifecycle: backend.ClusterLifecycleState.ClusterStateAuthFailed,
  });
  app.startScreen(alpha);
  app.namespaces(alpha, ['default']);
  app.namespaces(beta, ['default']);
  serveOverview(alpha);
  serveOverview(beta);
});

afterEach(() => {
  vi.useRealTimers();
});

describe('GlobalViewClusters', () => {
  it('lists every open cluster with its state, reading overviews only where a cluster can serve one', async () => {
    view = await app.mountApp();
    await openGlobalClusters();

    expect(rowNames()).toEqual(['alpha', 'beta', 'gamma']);
    expect(cellText('alpha', 'connection')).toBe('Ready');
    expect(cellText('beta', 'connection')).toBe('Loading');
    expect(cellText('gamma', 'connection')).toBe('Authentication required');
    // The overview's counts and capacity, from the cluster's own snapshot.
    expect(cellText('alpha', 'clusterVersion')).toBe('v1.32.1');
    expect(cellText('alpha', 'nodes')).toBe('3 / 4');
    expect(cellText('alpha', 'pods')).toBe('25 / 30');
    expect(
      rowOf('alpha')
        .querySelector('[data-column="cpu"] [data-gridtable-export-text]')
        ?.getAttribute('data-gridtable-export-text')
    ).toBe('1200');
    // An auth-failed cluster has no overview to read.
    expect(rowOf('gamma').querySelector('[data-column="cpu"] [data-gridtable-export-text]')).toBe(
      null
    );
    expect(new Set(overviewReads())).toEqual(new Set([alpha.clusterId, beta.clusterId]));
  });

  it('says which clusters stopped answering, whether or not they had loaded', async () => {
    view = await app.mountApp();
    await openGlobalClusters();

    const health = backend.ClusterHealthState.ClusterHealthDegraded;
    await app.setClusterState(alpha, { health });
    await app.setClusterState(beta, {
      health,
      lifecycle: backend.ClusterLifecycleState.ClusterStateLoading,
    });
    expect(cellText('alpha', 'connection')).toBe('Reconnecting');
    expect(cellText('beta', 'connection')).toBe('Loading');
    await app.setClusterState(beta, {
      health,
      lifecycle: backend.ClusterLifecycleState.ClusterStateLoadingSlow,
    });
    expect(cellText('beta', 'connection')).toBe('Reconnecting');

    await app.setClusterState(alpha, {
      health: backend.ClusterHealthState.ClusterHealthHealthy,
    });
    expect(cellText('alpha', 'connection')).toBe('Ready');
  });

  // A paused cluster keeps the counts it last read, so its row says how old they are.
  it('shows a paused cluster as paused, with the age of its data', async () => {
    view = await app.mountApp();
    await openGlobalClusters();
    const state = (name: string) => [cellText(name, 'connection'), cellText(name, 'updated')];
    expect(state('alpha')).toEqual(['Ready', 'Live']);
    // Nothing updates the row of a cluster that has not loaded or rejected its login.
    expect(state('beta')).toEqual(['Loading', '-']);
    expect(state('gamma')).toEqual(['Authentication required', '-']);

    const pausedAt = Date.now() - 12 * 60_000;
    await app.setClusterState(alpha, { pausedAt });
    await app.setClusterState(beta, { pausedAt });
    expect(state('alpha')).toEqual(['Paused', '12m ago']);
    expect(cellText('alpha', 'pods')).toBe('25 / 30');
    // It was paused before it had loaded, so it is not loading anymore.
    expect(state('beta')).toEqual(['Paused', '12m ago']);

    await app.setClusterState(alpha, {
      health: backend.ClusterHealthState.ClusterHealthDegraded,
    });
    expect(state('alpha')).toEqual(['Reconnecting', '12m ago']);

    await app.setClusterState(alpha, {
      health: backend.ClusterHealthState.ClusterHealthHealthy,
      pausedAt: 0,
    });
    expect(state('alpha')).toEqual(['Ready', 'Live']);
  });

  it('does not call a row live while auto-refresh is off', async () => {
    await app.setClusterState(beta, { pausedAt: Date.now() - 3 * 60 * 60_000 });
    view = await app.mountApp();
    await openGlobalClusters();
    const updated = () => [cellText('alpha', 'updated'), cellText('beta', 'updated')];
    app.backend.answer('UpdateAppPreferences', (request) => ({
      settings: null,
      changedKeys: (request.changes ?? []).map(({ key }) => key),
    }));
    const setAutoRefresh = async (enabled: boolean) => {
      act(() => setAutoRefreshEnabled(enabled));
      await app.settle();
    };
    expect(updated()).toEqual(['Live', '3h ago']);

    await setAutoRefresh(false);
    expect(cellText('alpha', 'connection')).toBe('Ready');
    expect(updated()).toEqual(['-', '3h ago']);

    await setAutoRefresh(true);
    expect(updated()).toEqual(['Live', '3h ago']);
  });

  it('does not call a row live while its overview cannot be read', async () => {
    vi.useFakeTimers();
    const denied = app.cluster({ name: 'denied', context: 'denied' });
    app.namespaces(denied, ['default']);
    app.snapshots.fail(
      'cluster-overview',
      overviewScope(denied),
      makeErrorStatus('Forbidden', 'overview is forbidden')
    );
    view = await app.mountApp();
    await openGlobalClusters();
    const state = (name: string) => [cellText(name, 'connection'), cellText(name, 'updated')];
    expect(state('denied')).toEqual(['Ready', '-']);
    expect(state('alpha')).toEqual(['Ready', 'Live']);

    app.snapshots.fail(
      'cluster-overview',
      overviewScope(alpha),
      makeErrorStatus('InternalError', 'overview is broken')
    );
    await changeOverview('v2');
    expect(cellText('alpha', 'pods')).toBe('25 / 30');
    expect(state('alpha')).toEqual(['Ready', '-']);

    serveOverview(alpha);
    await changeOverview('v3');
    expect(state('alpha')).toEqual(['Ready', 'Live']);
    app.errors.take((record) => String(record.error).includes('overview is'));
  });

  it('knows which clusters were paused before the window opened', async () => {
    const delta = app.cluster({
      name: 'delta',
      context: 'delta',
      pausedAt: Date.now() - 3 * 60 * 60_000,
    });
    app.namespaces(delta, ['default']);
    serveOverview(delta);
    view = await app.mountApp();
    await openGlobalClusters();

    expect(cellText('delta', 'connection')).toBe('Paused');
    expect(cellText('delta', 'updated')).toBe('3h ago');
  });

  it('tells apart two clusters that share a name', async () => {
    const work = app.cluster({ name: 'work', context: 'alpha' });
    app.namespaces(work, ['default']);
    serveOverview(work);
    view = await app.mountApp();
    await openGlobalClusters();

    expect(rowOf('alpha:alpha')).toBeDefined();
    expect(rowOf('work:alpha')).toBeDefined();
  });

  // The ID is a hash, so a short search would match clusters at random.
  it('finds clusters by their kubeconfig file, and never by the internal ID', async () => {
    const delta = app.cluster({ name: 'work', context: 'delta' });
    app.namespaces(delta, ['default']);
    serveOverview(delta);
    view = await app.mountApp();
    await openGlobalClusters();
    const search = async (value: string) => {
      const input = requireValue(
        view.container.querySelector<HTMLInputElement>('.gridtable-filter-container input'),
        'expected the search field'
      );
      await act(async () => {
        Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(
          input,
          value
        );
        input.dispatchEvent(new Event('input', { bubbles: true }));
      });
      await app.settle();
      return rowNames();
    };

    await vi.waitFor(async () => expect(await search('work')).toEqual(['delta']));
    await vi.waitFor(async () => expect(await search('id-')).toEqual([]));
  });

  it('changes only the closed or reopened cluster and keeps the table’s own sort', async () => {
    vi.useFakeTimers();
    // Reopening makes beta the selected cluster, whose sidebar reads its start screen.
    app.startScreen(beta);
    app.backend.answer('DeleteGridTablePersistenceEntries', () => undefined);
    view = await app.mountApp();
    await openGlobalClusters();
    await click(
      requireValue(
        view.container.querySelector<HTMLElement>('[aria-label="Sort by Cluster"]'),
        'expected the Cluster sort control'
      )
    );
    const nameSort = () =>
      view.container.querySelector('th[data-column="name"]')?.getAttribute('aria-sort');
    expect(nameSort()).toBe('descending');
    expect(rowNames()).toEqual(['gamma', 'beta', 'alpha']);
    app.snapshots.clearReads();

    await click(
      requireValue(
        view.container.querySelector<HTMLElement>('[aria-label="Close beta"]'),
        'expected the beta tab close button'
      )
    );
    // A released stream closes after the unsubscribe debounce (resourceStreamManager.ts).
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1_000);
    });

    expect(rowNames()).toEqual(['gamma', 'alpha']);
    expect(overviewStreams()).toEqual([`cluster-overview ${overviewScope(alpha)}`]);
    expect(overviewReads()).toEqual([]);

    await act(async () => view.owners().kubeconfig.openKubeconfig(beta.selection));
    await app.settle();

    expect(rowNames()).toEqual(['gamma', 'beta', 'alpha']);
    expect(new Set(overviewReads())).toEqual(new Set([beta.clusterId]));
    expect(nameSort()).toBe('descending');
  });

  it('opens the cluster’s Overview from its name, whatever view the cluster last showed', async () => {
    app.serveTable(alpha, 'cluster-config');
    view = await app.mountApp();
    await view.goTo({ clusterView: 'config' });
    await openGlobalClusters();

    await click(
      requireValue(
        rowOf('alpha').querySelector<HTMLElement>('[data-column="name"] button'),
        'expected the alpha link'
      )
    );

    const owners = view.owners();
    expect(owners.kubeconfig.selectedClusterId).toBe(alpha.clusterId);
    expect(owners.viewState?.viewType).toBe('overview');
  });
});
