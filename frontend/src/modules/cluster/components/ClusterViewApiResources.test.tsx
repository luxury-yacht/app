/**
 * frontend/src/modules/cluster/components/ClusterViewApiResources.test.tsx
 *
 * The cluster API Resources view lists every kind the cluster serves, built-in
 * and custom, from the backend's cluster-api-resources query. A built-in kind
 * opens the kind panel (it is a description of a kind, never an object panel);
 * a custom kind opens its CustomResourceDefinition with complete identity.
 * Runs in the full app, navigated through the sidebar, over a faked backend
 * (test-utils/appState).
 */

import { act } from 'react';
import { describe, expect, it } from 'vitest';
import { eventBus } from '@/core/events';
import { buildRefreshScope, CLUSTER_SELECTOR } from '@/core/refresh/scopeSelector';
import type { ClusterAPIResourceEntry, ClusterAPIResourcesSnapshot } from '@/core/refresh/types';
import { useNavigateToView } from '@/shared/hooks/useNavigateToView';
import {
  installAppStateHarness,
  type MountedApp,
  type ObjectIdentity,
  type TestCluster,
} from '@/test-utils/appState/harness';
import { snapshotResponse, statusResponse } from '@/test-utils/appState/transport';
import { makeErrorStatus } from '@/test-utils/errorStatusFixtures';
import { requireValue } from '@/test-utils/requireValue';

const app = installAppStateHarness();
let dev: TestCluster;
let view: MountedApp;
let navigateToView: ReturnType<typeof useNavigateToView>['navigateToView'] | undefined;

function NavigateProbe() {
  navigateToView = useNavigateToView().navigateToView;
  return null;
}

const certificatesDefinition: ObjectIdentity = {
  group: 'apiextensions.k8s.io',
  version: 'v1',
  kind: 'CustomResourceDefinition',
  namespace: '',
  name: 'certificates.cert-manager.io',
};

const kinds = (): ClusterAPIResourceEntry[] => [
  {
    clusterId: dev.clusterId,
    kind: 'Deployment',
    group: 'apps',
    version: 'v1',
    apiVersion: 'apps/v1',
    versions: ['v1'],
    resource: 'deployments',
    scope: 'Namespaced',
    shortNames: ['deploy'],
    verbs: ['get', 'list'],
    categories: ['all'],
    type: 'Built-in',
  },
  {
    clusterId: dev.clusterId,
    kind: 'Certificate',
    group: 'cert-manager.io',
    version: 'v1',
    apiVersion: 'cert-manager.io/v1',
    versions: ['v1'],
    resource: 'certificates',
    scope: 'Namespaced',
    shortNames: ['cert', 'certs'],
    verbs: ['get', 'list'],
    categories: [],
    type: 'Custom',
    definition: {
      ...certificatesDefinition,
      clusterId: dev.clusterId,
      resource: 'customresourcedefinitions',
    },
  },
];

/**
 * `anchor` is what the cluster answers a read that asks for a definition's row
 * (a "show in list"); other reads carry no anchor and get none back.
 */
const start = async (
  rows: () => ClusterAPIResourceEntry[] = kinds,
  anchor?: ClusterAPIResourcesSnapshot['anchor']
) => {
  dev = app.cluster({ name: 'dev', context: 'alpha' });
  app.namespaces(dev, ['payments']);
  app.startScreen(dev);
  app.serveTable(dev, 'cluster-api-resources', ({ scope }) => ({
    rows: rows(),
    ...(anchor && scope.includes('anchor.name=') ? { anchor } : {}),
  }));
  view = await app.mountApp(<NavigateProbe />);
  await view.goTo({ clusterView: 'api-resources' });
};

const rowOf = (name: string) =>
  requireValue(
    Array.from(view.container.querySelectorAll<HTMLElement>('.gridtable-row')).find((row) =>
      row.textContent?.includes(name)
    ),
    `expected the ${name} row`
  );

const nameLink = (name: string) =>
  requireValue(
    Array.from(rowOf(name).querySelectorAll<HTMLButtonElement>('button')).find(
      (button) => button.textContent === name
    ),
    `expected the ${name} name link`
  );

const click = async (element: HTMLElement) => {
  await act(async () => element.click());
  await app.settle();
};

describe('ClusterViewApiResources', () => {
  it('describes each kind with its short names, API version, scope, and type', async () => {
    await start();

    const cells = (name: string) =>
      Array.from(rowOf(name).querySelectorAll<HTMLElement>('.grid-cell')).map((cell) =>
        cell.textContent?.trim()
      );
    expect(cells('deployments')).toEqual(
      expect.arrayContaining(['deployments', 'deploy', 'apps/v1', 'Namespaced', 'Built-in'])
    );
    expect(cells('certificates')).toEqual(
      expect.arrayContaining(['certificates', 'cert, certs', 'cert-manager.io/v1', 'Custom'])
    );
  });

  it('opens the kind panel for a built-in kind', async () => {
    await start();

    await click(nameLink('deployments'));

    expect(view.openPanels()).toEqual([
      {
        targetType: 'api-resource',
        clusterId: dev.clusterId,
        group: 'apps',
        kind: 'Deployment',
        resource: 'deployments',
      },
    ]);
  });

  it('opens the CustomResourceDefinition of a custom kind with complete identity', async () => {
    await start();
    app.servePanel(dev, certificatesDefinition);

    await click(nameLink('certificates'));

    expect(view.openPanels()).toEqual([
      { clusterId: dev.clusterId, clusterName: dev.clusterName, ...certificatesDefinition },
    ]);
  });

  // "Show in list" on a CustomResourceDefinition (Alt+click in Browse, or from
  // its panel) lands here, on the custom kind the definition defines.
  it('focuses the kind a CustomResourceDefinition defines when asked to show it in its list', async () => {
    await start(kinds, { found: true, rank: 1 });
    await view.goTo({ clusterView: 'overview' });

    await act(async () => {
      requireValue(
        navigateToView,
        'mounted navigation hook'
      )({
        ...certificatesDefinition,
        clusterId: dev.clusterId,
        clusterName: dev.clusterName,
        uid: 'definition-uid',
      });
    });
    await app.settle();

    expect(view.owners().viewState?.activeClusterTab).toBe('api-resources');
    expect(rowOf('certificates').getAttribute('data-row-focused')).toBe('true');
    expect(rowOf('deployments').getAttribute('data-row-focused')).toBeNull();
  });

  it('checks a supplied definition UID before focusing a row already on screen', async () => {
    await start(kinds, { found: false, rank: -1, reason: 'not-found' });
    const show = requireValue(navigateToView, 'mounted navigation hook');
    await act(async () =>
      show({ ...certificatesDefinition, clusterId: dev.clusterId, uid: 'deleted-uid' })
    );
    await app.settle();
    expect(
      app.snapshots.reads().some(({ scope }) => scope.includes('anchor.uid=deleted-uid'))
    ).toBe(true);
    expect(rowOf('certificates').getAttribute('data-row-focused')).toBeNull();
    expect(
      app.errors.take((record) => record.context?.source === 'resource-grid-anchor')
    ).toHaveLength(1);
  });

  // Right after connecting, the table is served before the cluster's
  // CustomResourceDefinitions have been read: rows have no Type and no
  // definition yet. Showing a definition in its list must still find its kind.
  it("focuses a definition's kind before kinds are known to be custom", async () => {
    await start(
      () => kinds().map(({ definition: _definition, ...row }) => ({ ...row, type: '' })),
      { found: true, rank: 1 }
    );
    await view.goTo({ clusterView: 'overview' });

    await act(async () => {
      requireValue(
        navigateToView,
        'mounted navigation hook'
      )({
        ...certificatesDefinition,
        clusterId: dev.clusterId,
        clusterName: dev.clusterName,
      });
    });
    await app.settle();

    expect(rowOf('certificates').getAttribute('data-row-focused')).toBe('true');
  });

  // A definition's kind can be on the cluster but hidden by the table's own
  // filters (Type = Built-in, say). That is this table's to explain: the user
  // stays here and is told the filters hide it, not sent to Browse.
  it('says the filters hide a definition’s kind instead of handing it to Browse', async () => {
    await start(() => kinds().slice(0, 1), { found: false, rank: -1, reason: 'filtered' });
    await view.goTo({ clusterView: 'overview' });

    await act(async () => {
      requireValue(
        navigateToView,
        'mounted navigation hook'
      )({
        ...certificatesDefinition,
        clusterId: dev.clusterId,
        clusterName: dev.clusterName,
      });
    });
    await app.settle();
    await app.settle();

    expect(view.owners().viewState?.activeClusterTab).toBe('api-resources');
    const reports = app.errors
      .take((record) => record.context?.source === 'resource-grid-anchor')
      .map((record) => (record.error as Error).message);
    expect(reports).toHaveLength(1);
    expect(reports[0]).toContain('filters');
  });

  it('keeps the newer request in API Resources when the older request resolves as unlisted', async () => {
    let release: (() => void) | undefined;
    const older = new Promise<void>((resolve) => {
      release = resolve;
    });
    await start(() => kinds().slice(0, 1));
    app.snapshots.respond((request) => {
      if (request.domain !== 'cluster-api-resources') {
        return undefined;
      }
      const query = new URLSearchParams(request.scope.split('?')[1]);
      const name = query.get('anchor.name');
      if (name === 'widgets.example.com') {
        return older.then(() =>
          snapshotResponse({
            ...request,
            version: 100,
            payload: {
              rows: kinds().slice(0, 1),
              total: 1,
              anchor: { found: false, reason: 'unlisted', rank: -1 },
            },
          })
        );
      }
      if (name === certificatesDefinition.name) {
        return snapshotResponse({
          ...request,
          version: 101,
          payload: {
            rows: kinds().slice(1),
            total: 2,
            anchor: { found: true, rank: 1 },
            self: 'certificates-page',
          },
        });
      }
      if (query.get('continue') === 'certificates-page') {
        return snapshotResponse({
          ...request,
          version: 102,
          payload: { rows: kinds().slice(1), total: 2 },
        });
      }
      return undefined;
    });
    const show = async (name: string) => {
      await act(async () =>
        requireValue(
          navigateToView,
          'mounted navigation hook'
        )({
          ...certificatesDefinition,
          name,
          clusterId: dev.clusterId,
          clusterName: dev.clusterName,
        })
      );
      await app.settle();
    };

    await view.goTo({ clusterView: 'overview' });
    await show('widgets.example.com');
    expect(
      app.snapshots
        .reads('cluster-api-resources')
        .some(({ scope }) => scope.includes('anchor.name=widgets.example.com'))
    ).toBe(true);
    await show(certificatesDefinition.name);
    await act(async () => requireValue(release, 'parked older anchor response')());
    await app.settle();

    expect(view.owners().viewState?.activeClusterTab).toBe('api-resources');
    expect(rowOf('certificates').getAttribute('data-row-focused')).toBe('true');
  });

  it('abandons a pending CRD jump when leaving API Resources', async () => {
    await start(() => kinds().slice(0, 1));
    let release: (() => void) | undefined;
    const parked = new Promise<void>((resolve) => {
      release = resolve;
    });
    const uid = 'abandoned-uid';
    app.snapshots.respond((request) =>
      request.domain === 'cluster-api-resources' && request.scope.includes(`anchor.uid=${uid}`)
        ? parked.then(() =>
            snapshotResponse({
              ...request,
              version: 100,
              payload: {
                rows: kinds().slice(0, 1),
                total: 1,
                anchor: { found: false, reason: 'unlisted', rank: -1 },
              },
            })
          )
        : undefined
    );
    const jumps = () =>
      app.snapshots
        .reads('cluster-api-resources')
        .filter(({ scope }) => scope.includes(`anchor.uid=${uid}`));

    const show = requireValue(navigateToView, 'mounted navigation hook');
    await act(async () => show({ ...certificatesDefinition, clusterId: dev.clusterId, uid }));
    await app.settle();
    expect(jumps()).toHaveLength(1);

    await view.goTo({ clusterView: 'overview' });
    await act(async () => requireValue(release, 'parked anchor response')());
    await view.goTo({ clusterView: 'api-resources' });
    await app.settle();

    expect(jumps()).toHaveLength(1);
    expect(view.owners().viewState?.activeClusterTab).toBe('api-resources');
    expect(rowOf('deployments').getAttribute('data-row-focused')).toBeNull();
  });

  // The first discovery can fail outright: the identity may not be allowed to
  // read the cluster's API discovery, or the API server may be failing. The
  // table must say what happened rather than look like it is still loading,
  // and must load once a discovery succeeds.
  describe('when the first discovery fails', () => {
    const failDiscovery = (reason: 'Forbidden' | 'InternalError', message: string) =>
      app.snapshots.respond((request) =>
        request.domain === 'cluster-api-resources'
          ? statusResponse(makeErrorStatus(reason, message))
          : undefined
      );

    const discoverySucceeds = async () => {
      app.snapshots.respond(null);
      await act(async () => {
        app.streams.ring(
          'cluster-api-resources',
          buildRefreshScope('cluster-api-resources', {
            clusterId: dev.clusterId,
            selector: CLUSTER_SELECTOR,
          }),
          'catalog',
          'v1'
        );
      });
      await app.settle();
    };

    it('keeps a discovery denial across catalog updates and retries when access changes', async () => {
      failDiscovery('Forbidden', 'API discovery failed: discovery is forbidden');
      await start();

      expect(view.container.textContent).toContain('Insufficient permissions');
      expect(view.container.querySelectorAll('.gridtable-row')).toHaveLength(0);

      const deniedReads = app.snapshots.reads('cluster-api-resources').length;
      await discoverySucceeds();
      expect(app.snapshots.reads('cluster-api-resources')).toHaveLength(deniedReads);
      expect(view.container.textContent).toContain('Insufficient permissions');

      await act(async () => {
        eventBus.emit('cluster:permissions-changed', { clusterId: dev.clusterId });
      });
      await app.settle();
      expect(rowOf('deployments')).toBeDefined();
      expect(view.container.textContent).not.toContain('Insufficient permissions');
    });

    it('reports any other failure with its reason', async () => {
      failDiscovery('InternalError', 'API discovery failed: the server is unavailable');
      await start();

      expect(view.container.querySelectorAll('.gridtable-row')).toHaveLength(0);
      const reports = app.errors.take(() => true).map((record) => (record.error as Error).message);
      expect(reports.some((message) => message.includes('the server is unavailable'))).toBe(true);

      await discoverySucceeds();
      expect(rowOf('deployments')).toBeDefined();
    });
  });

  // This is also the form that favorites of the old CRDs view are converted to
  // (backend/saved_data_migration.go).
  it('opens a favorite with the kinds, search and order it was saved with', async () => {
    app.backend.answer('GetFavorites', () => [
      {
        id: 'fav-crds',
        name: 'cert-manager definitions',
        clusterSelection: '',
        viewType: 'cluster',
        view: 'api-resources',
        namespace: '',
        filters: {
          search: 'cert-manager',
          kinds: { mode: 'all' },
          namespaces: { mode: 'all' },
          clusters: { mode: 'all' },
          queryFacets: { types: { mode: 'some', values: ['Custom'] } },
          includeMetadata: false,
        },
        tableState: { sortColumn: 'scope', sortDirection: 'desc', columnVisibility: {} },
        order: 0,
      },
    ]);
    await start();
    await view.goTo({ clusterView: 'overview' });

    await click(
      requireValue(
        view.container.querySelector<HTMLButtonElement>('button[aria-label="Favorites"]'),
        'the Favorites trigger'
      )
    );
    await click(
      requireValue(
        Array.from(
          view.container.querySelectorAll<HTMLElement>('.fav-dropdown-anchor [role="menuitem"]')
        ).find((row) => row.textContent?.includes('cert-manager definitions')),
        'the saved favorite'
      )
    );

    // A query's search applies after the 250 ms pause-in-typing wait
    // (useCursorPageSession.ts useQuerySearch).
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 300));
    });
    await app.settle();

    expect(view.owners().viewState?.activeClusterTab).toBe('api-resources');
    const reads = app.snapshots.reads('cluster-api-resources');
    const asked = new URLSearchParams(reads[reads.length - 1]?.scope.split('?')[1]);
    expect(asked.getAll('facet.types')).toEqual(['Custom']);
    expect(asked.get('search')).toBe('cert-manager');
    expect(asked.get('sort')).toBe('scope');
    expect(asked.get('sortDirection')).toBe('desc');
  });
});
