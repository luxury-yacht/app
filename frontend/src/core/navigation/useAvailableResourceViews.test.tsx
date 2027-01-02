/**
 * frontend/src/core/navigation/useAvailableResourceViews.test.tsx
 *
 * Optional extension views (cert-manager, External Secrets, Prometheus, …) are
 * offered only where the visible cluster's API discovery found their resource
 * family, in the scope it was found in, and a cluster never offers views from
 * another cluster's discovery while its own is still loading. Runs in the full
 * app, observed through the sidebar that renders the available views, over a
 * faked backend serving each cluster's discovered families (test-utils/appState).
 */

import { act } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { panelwindow } from '@/core/backend-api/models';
import { eventBus } from '@/core/events';
import { makeCatalogSnapshotPayload } from '@/core/refresh/refreshContractTestBuilders';
import {
  buildClusterRefreshScope,
  buildRefreshScope,
  CLUSTER_SELECTOR,
} from '@/core/refresh/scopeSelector';
import type { DomainPayloadMap } from '@/core/refresh/types';
import {
  installAppStateHarness,
  type MountedApp,
  setAutoRefresh,
  type TestCluster,
} from '@/test-utils/appState/harness';
import { snapshotResponse } from '@/test-utils/appState/transport';
import { makeErrorStatus } from '@/test-utils/errorStatusFixtures';
import { requireValue } from '@/test-utils/requireValue';
import { useAvailableClusterViews, useResourceViewDiscovery } from './useAvailableResourceViews';

const app = installAppStateHarness();
let view: MountedApp;
let alpha: TestCluster;
let beta: TestCluster;

type Families = DomainPayloadMap['catalog']['resourceFamilies'];

// The discovered-families read the sidebar makes for a cluster.
const discoveryScope = (cluster: TestCluster) =>
  buildRefreshScope('catalog', {
    clusterId: cluster.clusterId,
    selector: CLUSTER_SELECTOR,
    query: 'limit=1',
  });

const discovery = (cluster: TestCluster, resourceFamilies: Families) =>
  makeCatalogSnapshotPayload({
    clusterId: cluster.clusterId,
    clusterName: cluster.clusterName,
    resourceFamilies,
  });

const serveDiscovery = (cluster: TestCluster, resourceFamilies: Families) => {
  app.snapshots.serve('catalog', discoveryScope(cluster), discovery(cluster, resourceFamilies));
};

const click = async (selector: string) => {
  const entry = requireValue(
    view.container.querySelector<HTMLElement>(selector),
    `expected the sidebar entry ${selector}`
  );
  await act(async () => entry.click());
  await app.settle();
};

/** The extension views the sidebar offers for the visible cluster, by scope. */
const offeredExtensions = async () => {
  const clusterId = view.owners().kubeconfig.selectedClusterId;
  const namespaceKey = `${clusterId}|default`;
  const namespaceToggle = `[data-sidebar-target-kind="namespace-toggle"][data-sidebar-target-namespace="${namespaceKey}"]`;
  if (view.container.querySelector(namespaceToggle)?.getAttribute('aria-expanded') !== 'true') {
    await click(namespaceToggle);
  }
  const ids = (selector: string) =>
    Array.from(view.container.querySelectorAll<HTMLElement>(selector)).map(
      (entry) => entry.dataset.sidebarTargetView
    );
  return {
    cluster: ids('[data-sidebar-target-kind="cluster-view"]'),
    namespaced: ids(
      `[data-sidebar-target-kind="namespace-view"][data-sidebar-target-namespace="${namespaceKey}"]`
    ),
  };
};

beforeEach(() => {
  // Extension views sit in the sidebar's Extensions groups, collapsed by default.
  app.preferences({
    sidebarClusterExtensionsExpanded: true,
    sidebarNamespaceExtensionsExpanded: true,
  });
  alpha = app.cluster({ name: 'dev', context: 'alpha' });
  beta = app.cluster({ name: 'dev', context: 'beta' });
  for (const cluster of [alpha, beta]) {
    app.namespaces(cluster, ['default']);
    app.startScreen(cluster);
  }
  serveDiscovery(alpha, {
    cluster: ['cert-manager'],
    namespaced: ['external-secrets', 'prometheus'],
  });
});

afterEach(() => {
  vi.useRealTimers();
});

/** The cluster views a cluster's discovery offers. */
function ClusterViews({ clusterId }: Readonly<{ clusterId: string }>) {
  useResourceViewDiscovery();
  return (
    <output>
      {useAvailableClusterViews(clusterId)
        .map((entry) => entry.id)
        .join(',')}
    </output>
  );
}

/** The backend announces a change to the cluster's catalog. */
const ringCatalog = async (cluster: TestCluster, version: string) => {
  await act(async () => {
    app.streams.ring(
      'catalog',
      buildClusterRefreshScope('catalog', cluster.clusterId),
      'catalog',
      version
    );
  });
  await app.settle();
};

describe('discovered resource view availability', () => {
  it('loads namespaces and extension views when a cluster tab opens in a new paused window', async () => {
    app.preferences({
      autoRefreshEnabled: false,
      sidebarClusterExtensionsExpanded: true,
      sidebarNamespaceExtensionsExpanded: true,
    });
    app.backend.answer('GetNativeWindowDescriptor', (windowName) => ({
      schemaVersion: 1,
      role: panelwindow.NativeRole.NativeRoleWorkspace,
      workspace: {
        windowName,
        state: {
          revision: 1,
          clusterIds: [alpha.clusterId],
          openedClusterId: alpha.clusterId,
          panels: [],
        },
      },
    }));
    view = await app.mountApp();
    expect(view.owners().namespace.namespaces.map((item) => item.name)).toContain('default');
    expect((await offeredExtensions()).cluster).toContain('cert-manager');
    expect(app.snapshots.reads('namespaces')).toHaveLength(1);
    expect(app.snapshots.reads('namespace-metrics')).toHaveLength(1);
    expect(app.snapshots.reads('catalog').map((read) => read.scope)).toEqual([
      discoveryScope(alpha),
    ]);
    expect(app.streams.active()).toEqual([]);
  });

  it('discovers extension views on a first visit to another cluster while paused', async () => {
    serveDiscovery(beta, { cluster: ['karpenter'], namespaced: ['argocd'] });
    view = await app.mountApp();
    expect((await offeredExtensions()).cluster).toContain('cert-manager');
    await act(async () => setAutoRefresh(false));
    app.snapshots.clearReads();
    await view.selectCluster(beta);
    const offered = await offeredExtensions();
    expect(offered.cluster).toContain('karpenter');
    expect(offered.namespaced).toContain('argocd');
    expect(offered.cluster).not.toContain('cert-manager');
    expect(app.snapshots.reads('catalog').map((read) => read.scope)).toEqual([
      discoveryScope(beta),
    ]);
    expect(app.streams.active()).not.toContain(`catalog ${discoveryScope(beta)}`);
  });

  it('finishes discovery after an access change even when the new catalog is still loading and updates are paused', async () => {
    vi.useFakeTimers();
    view = await app.mountApp();
    expect((await offeredExtensions()).cluster).toContain('cert-manager');
    await act(async () => setAutoRefresh(false));
    app.snapshots.serve('catalog', discoveryScope(alpha), {
      ...discovery(alpha, {}),
      loading: true,
    });
    await act(async () => eventBus.emit('cluster:scope-changed', { clusterId: alpha.clusterId }));
    await app.settle();
    expect((await offeredExtensions()).cluster).not.toContain('cert-manager');
    serveDiscovery(alpha, { namespaced: ['argocd'] });
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1500);
    });
    await app.settle();
    expect((await offeredExtensions()).namespaced).toContain('argocd');
    app.snapshots.clearReads();
    await act(async () => {
      await vi.advanceTimersByTimeAsync(5000);
    });
    expect(app.snapshots.reads('catalog')).toHaveLength(0);
  });

  it('keeps each cluster’s discovered extensions available on a paused return visit', async () => {
    serveDiscovery(beta, { cluster: ['karpenter'], namespaced: ['argocd'] });
    view = await app.mountApp();
    const offered = await offeredExtensions();
    expect(offered.cluster).toContain('cert-manager');
    await view.selectCluster(beta);
    expect((await offeredExtensions()).namespaced).toContain('argocd');
    await act(async () => setAutoRefresh(false));
    await view.selectCluster(alpha);
    expect(await offeredExtensions()).toEqual(offered);
  });

  it('offers a view a later discovery finds, once the catalog changes', async () => {
    vi.useFakeTimers();
    view = await app.mountApp();
    expect((await offeredExtensions()).namespaced).not.toContain('argocd');

    serveDiscovery(alpha, {
      cluster: ['cert-manager'],
      namespaced: ['external-secrets', 'prometheus', 'argocd'],
    });
    await ringCatalog(alpha, 'catalog:2');

    expect((await offeredExtensions()).namespaced).toContain('argocd');
  });

  it('reads discovery again when the catalog changes while its first read is out', async () => {
    vi.useFakeTimers();
    const asSent = discovery(alpha, { cluster: ['cert-manager'], namespaced: [] });
    const held: Array<() => void> = [];
    let holding = true;
    // Every discovery read before the change is answered as it was sent.
    app.snapshots.respond((request) => {
      if (!holding || request.domain !== 'catalog' || request.scope !== discoveryScope(alpha)) {
        return undefined;
      }
      return new Promise<Response>((resolve) => {
        held.push(() =>
          resolve(
            snapshotResponse({
              domain: request.domain,
              scope: request.scope,
              version: 1,
              payload: asSent,
            })
          )
        );
      });
    });
    view = await app.render(null);
    await view.show(<ClusterViews clusterId={alpha.clusterId} />);
    expect(held.length).toBeGreaterThan(0);

    serveDiscovery(alpha, { cluster: ['cert-manager', 'karpenter'], namespaced: [] });
    await ringCatalog(alpha, 'catalog:2');
    holding = false;
    await act(async () => {
      for (const answer of held) {
        answer();
      }
    });
    await app.settle();

    expect(view.container.textContent).toContain('karpenter');
  });

  // A paused cluster has no catalog until it is live again. What it answers meanwhile is
  // no failure, so a change that follows at once is still read.
  it('offers what a paused cluster’s discovery finds as soon as the cluster is live again', async () => {
    vi.useFakeTimers();
    view = await app.mountApp();
    app.snapshots.fail(
      'catalog',
      discoveryScope(beta),
      makeErrorStatus('ClusterNotReady', 'object catalog service unavailable')
    );
    await view.selectCluster(beta);
    await ringCatalog(beta, 'catalog:1');

    serveDiscovery(beta, { cluster: ['karpenter'], namespaced: [] });
    await ringCatalog(beta, 'catalog:2');

    expect((await offeredExtensions()).cluster).toContain('karpenter');
    expect(app.errors.records()).toEqual([]);
  });

  it('reads discovery again only when the catalog changes', async () => {
    vi.useFakeTimers();
    view = await app.mountApp();
    await offeredExtensions();
    const discoveryReads = () =>
      app.snapshots.reads('catalog').filter((read) => read.scope === discoveryScope(alpha)).length;
    const before = discoveryReads();

    await act(async () => {
      await vi.advanceTimersByTimeAsync(60_000);
    });
    await app.settle();

    expect(discoveryReads()).toBe(before);
  });

  it('offers extension views only for the families discovery found, in their scope', async () => {
    view = await app.mountApp();

    const offered = await offeredExtensions();

    expect(offered.cluster).toContain('cert-manager');
    expect(offered.cluster).not.toContain('external-secrets');
    expect(offered.namespaced).toEqual(expect.arrayContaining(['external-secrets', 'prometheus']));
    expect(offered.namespaced).not.toContain('cert-manager');
  });

  it('offers no other cluster’s views while the switched-to cluster’s discovery loads', async () => {
    view = await app.mountApp();
    await offeredExtensions();
    const pendingBeta: Array<() => void> = [];
    app.snapshots.respond((request) => {
      if (request.domain !== 'catalog' || request.scope !== discoveryScope(beta)) {
        return undefined;
      }
      return new Promise<Response>((resolve) => {
        pendingBeta.push(() =>
          resolve(
            snapshotResponse({
              domain: request.domain,
              scope: request.scope,
              version: 100,
              payload: discovery(beta, { cluster: ['karpenter'], namespaced: [] }),
            })
          )
        );
      });
    });

    await view.selectCluster(beta);
    const whileLoading = await offeredExtensions();
    expect(pendingBeta.length).toBeGreaterThan(0);
    await act(async () => {
      for (const answer of pendingBeta.splice(0)) {
        answer();
      }
    });
    await app.settle();
    const loaded = await offeredExtensions();

    // The sidebar lists beta's views; only the discovered extensions wait.
    expect(whileLoading.cluster).toContain('browse');
    expect(whileLoading.cluster).not.toContain('cert-manager');
    expect(whileLoading.namespaced).not.toContain('external-secrets');
    expect(loaded.cluster).toContain('karpenter');
    expect(loaded.cluster).not.toContain('cert-manager');
    expect(loaded.namespaced).not.toContain('prometheus');
  });
});
