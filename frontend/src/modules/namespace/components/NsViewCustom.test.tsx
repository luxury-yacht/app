/**
 * frontend/src/modules/namespace/components/NsViewCustom.test.tsx
 *
 * The namespace Custom Resources view and the resource-family views built on
 * it (Argo CD, External Secrets). They list the namespace's custom resources
 * from the object catalog's custom-only query in the visible cluster, with
 * the status and family facts the backend hydrates for the page; open a row's
 * object with its own API group when Kinds collide, and its CRD; sort only by
 * the catalog's fields; delete after confirmation with full identity; discard
 * a pending delete when the user leaves the view; and under All Namespaces
 * list every namespace's objects. The status column and page hydration are
 * covered once in CustomResourceGridView.test.tsx and
 * useHydratedCustomCatalogRows.test.tsx. Runs in the full app, navigated
 * through the sidebar, over a faked backend (test-utils/appState).
 */

import { Browser } from '@wailsio/runtime';
import { act } from 'react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { requestContextRefresh } from '@/core/data-access';
import { eventBus } from '@/core/events';
import { makeCatalogSnapshotPayload } from '@/core/refresh/refreshContractTestBuilders';
import { buildRefreshScope, CLUSTER_SELECTOR } from '@/core/refresh/scopeSelector';
import type { CatalogItem, CustomResourceSummary } from '@/core/refresh/types';
import {
  installAppStateHarness,
  type MountedApp,
  type ObjectIdentity,
  setAutoRefresh,
  type TestCluster,
} from '@/test-utils/appState/harness';
import { requireValue } from '@/test-utils/requireValue';

const app = installAppStateHarness();
let dev: TestCluster;
let view: MountedApp;

type CustomObject = ObjectIdentity & {
  resource: string;
  /** What the backend hydrates for the object (HydrateCatalogCustomRows). */
  hydrated?: Partial<CustomResourceSummary>;
};

const rdsInstance: CustomObject = {
  group: 'rds.services.k8s.aws',
  version: 'v1alpha1',
  kind: 'DBInstance',
  resource: 'dbinstances',
  namespace: 'team-a',
  name: 'db-1',
  hydrated: { status: 'Available', statusPresentation: 'ready' },
};
// Same Kind, namespace, and name, from another operator's API group.
const documentDbInstance: CustomObject = {
  ...rdsInstance,
  group: 'documentdb.services.k8s.aws',
  hydrated: { status: 'Creating', statusPresentation: 'warning' },
};

const identityOf = ({ group, version, kind, namespace, name }: CustomObject): ObjectIdentity => ({
  group,
  version,
  kind,
  namespace,
  name,
});

/** A catalog row as backend/objectcatalog projects a namespaced custom resource. */
const catalogItem = ({ hydrated: _hydrated, ...object }: CustomObject): CatalogItem => ({
  ref: { clusterId: dev.clusterId, uid: `${object.group}/${object.name}-uid`, ...object },
  resourceVersion: '1',
  creationTimestamp: '2026-10-01T10:00:00Z',
  scope: 'Namespace',
});

/**
 * Answers the view's custom-only catalog queries in the visible cluster with
 * the objects in the queried namespace and resource family, and hydrates each
 * page the way backend/refresh_object_catalog.go HydrateCatalogCustomRows does.
 */
const serveCustomResources = (objects: CustomObject[], families: Record<string, string[]> = {}) => {
  app.snapshots.answer(({ domain, scope }) => {
    if (domain !== 'catalog' || !scope.startsWith(`${dev.clusterId}|`)) {
      return undefined;
    }
    const query = new URLSearchParams(scope.slice(scope.indexOf('|') + 1));
    if (query.get('customOnly') !== 'true' && !query.get('resourceFamily')) {
      return undefined;
    }
    const namespaces = query.getAll('namespace');
    const family = query.get('resourceFamily');
    const items = objects
      .filter((object) => namespaces.length === 0 || namespaces.includes(object.namespace))
      .filter((object) => !family || (families[family] ?? []).includes(object.group))
      .map(catalogItem);
    return makeCatalogSnapshotPayload({
      clusterId: dev.clusterId,
      clusterName: dev.clusterName,
      items,
      total: items.length,
      unfilteredTotal: items.length,
      resourceCount: items.length,
    });
  });
  app.backend.answer(
    'HydrateCatalogCustomRows',
    (_clusterId, pageRows) =>
      (pageRows ?? []).map((row) => ({
        ref: row,
        crdName: `${row.resource}.${row.group}`,
        age: '3d',
        ...objects.find((object) => object.group === row.group && object.name === row.name)
          ?.hydrated,
      })) as never
  );
};

/** The cluster discovered these resource families (core/navigation/useAvailableResourceViews.ts). */
const discoverFamilies = (namespaced: string[]) => {
  app.snapshots.serve(
    'catalog',
    buildRefreshScope('catalog', {
      clusterId: dev.clusterId,
      selector: CLUSTER_SELECTOR,
      query: 'limit=1',
    }),
    makeCatalogSnapshotPayload({
      clusterId: dev.clusterId,
      clusterName: dev.clusterName,
      resourceFamilies: { namespaced },
    })
  );
};

const start = async (target: { namespace: string; view: string }) => {
  view = await app.mountApp();
  await view.goTo(target);
};

const rows = () => Array.from(view.container.querySelectorAll<HTMLElement>('.gridtable-row'));
const rowTexts = () => rows().map((row) => row.textContent);

const cellButton = (row: HTMLElement, column: string) =>
  requireValue(
    row.querySelector<HTMLButtonElement>(`[data-column="${column}"] button`),
    `expected the ${column} link`
  );

const activate = async (run: () => void) => {
  await act(async () => {
    run();
  });
  await app.settle();
};

const menuItems = () =>
  Array.from(document.body.querySelectorAll<HTMLElement>('[role="menu"] .context-menu-item'));
const menuItem = (label: string) =>
  requireValue(
    menuItems().find(
      (item) => item.querySelector('.context-menu-label')?.textContent?.trim() === label
    ),
    `expected the ${label} menu item`
  );

const openRowMenu = async (row: HTMLElement) => {
  const cell = requireValue(
    row.querySelector<HTMLElement>('[data-column="age"]'),
    'expected a cell in the row'
  );
  await activate(() => {
    cell.dispatchEvent(
      new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: 10, clientY: 10 })
    );
  });
};

const deleteConfirmation = () =>
  Array.from(
    document.body.querySelectorAll<HTMLButtonElement>('.confirmation-modal-footer button')
  ).find((button) => button.textContent?.trim() === 'Delete');

const requestDelete = async (row: HTMLElement) => {
  await openRowMenu(row);
  await activate(() => menuItem('Delete').click());
};

const inCluster = (identity: ObjectIdentity) => ({
  clusterId: dev.clusterId,
  clusterName: dev.clusterName,
  ...identity,
});

beforeEach(() => {
  dev = app.cluster({ name: 'dev', context: 'alpha' });
  app.namespaces(dev, ['team-a', 'team-b']);
  app.startScreen(dev);
  // The sidebar's Extensions group, where these views live, as the user left it open.
  app.preferences({ sidebarNamespaceExtensionsExpanded: true });
});

describe('NsViewCustom', () => {
  it('reads details for the namespace the user opens while auto-refresh is paused', async () => {
    const instance = { ...rdsInstance };
    serveCustomResources([
      instance,
      { ...rdsInstance, namespace: 'team-b', name: 'db-2', hydrated: { status: 'Rebuilding' } },
    ]);
    await start({ namespace: 'team-a', view: 'custom' });
    expect(rowTexts()).toEqual([expect.stringMatching(/db-1.*Available/)]);
    await activate(() => setAutoRefresh(false));
    await view.goTo({ namespace: 'team-b', view: 'custom' });
    expect(rowTexts()).toEqual([expect.stringMatching(/db-2.*Rebuilding/)]);
    await view.goTo({ namespace: 'team-a', view: 'custom' });
    expect(rowTexts()).toEqual([expect.stringMatching(/db-1.*Available/)]);
    instance.hydrated = { status: 'Failed' };
    await activate(() => setAutoRefresh(true));
    expect(rowTexts()).toEqual([expect.stringMatching(/db-1.*Failed/)]);
  });

  it('refreshes details for unchanged catalog rows after access changes while paused', async () => {
    const instance = { ...rdsInstance };
    serveCustomResources([instance]);
    await start({ namespace: 'team-a', view: 'custom' });
    expect(rowTexts()).toEqual([expect.stringMatching(/Available/)]);
    await activate(() => setAutoRefresh(false));
    const reads = app.backend.calls('HydrateCatalogCustomRows').length;
    let finishRead!: () => void;
    const held = new Promise<void>((resolve) => {
      finishRead = resolve;
    });
    app.snapshots.respond(async ({ domain }) => {
      if (domain === 'catalog') {
        await held;
      }
      return undefined;
    });
    await activate(() =>
      eventBus.emit('cluster:permissions-changed', { clusterId: dev.clusterId })
    );
    expect(rowTexts().join('')).not.toContain('Available');
    expect(app.backend.calls('HydrateCatalogCustomRows')).toHaveLength(reads);
    instance.hydrated = { status: 'Checking' };
    await activate(finishRead);
    expect(rowTexts().join('')).toContain('Checking');
    expect(app.backend.calls('HydrateCatalogCustomRows')).toHaveLength(reads + 1);

    for (const status of ['Rebuilding', 'Recovered']) {
      instance.hydrated = { status };
      await act(async () => {
        await requestContextRefresh({ reason: 'user', clusterId: dev.clusterId });
      });
      await app.settle();
      expect(rowTexts().join('')).toContain(status);
    }
  });

  it('lists the namespace’s custom resources from the catalog with their hydrated status, in the visible cluster', async () => {
    serveCustomResources([rdsInstance, { ...rdsInstance, namespace: 'team-b', name: 'db-2' }]);
    await start({ namespace: 'team-a', view: 'custom' });

    expect(rowTexts()).toEqual([expect.stringMatching(/db-1.*Available.*dbinstances\.rds/)]);
    const pageRead = requireValue(
      app.snapshots
        .reads('catalog')
        .map((read) => read.scope)
        .find((scope) => scope.includes('customOnly=true') && scope.includes('limit=50')),
      'expected the custom resources query'
    );
    expect(pageRead.startsWith(`${dev.clusterId}|`)).toBe(true);
    expect(
      new URLSearchParams(pageRead.slice(pageRead.indexOf('|') + 1)).getAll('namespace')
    ).toEqual(['team-a']);
    expect(app.backend.calls('HydrateCatalogCustomRows')).toEqual([
      [
        dev.clusterId,
        [expect.objectContaining({ clusterId: dev.clusterId, ...identityOf(rdsInstance) })],
      ],
    ]);
  });

  it('opens a row’s object with its own API group when another operator’s Kind collides', async () => {
    app.servePanel(dev, identityOf(documentDbInstance));
    serveCustomResources([rdsInstance, documentDbInstance]);
    await start({ namespace: 'team-a', view: 'custom' });
    const documentDbRow = requireValue(
      rows().find((row) => row.textContent?.includes('documentdb')),
      'expected the DocumentDB row'
    );

    await activate(() => cellButton(documentDbRow, 'name').click());

    expect(view.openPanels()).toEqual([inCluster(identityOf(documentDbInstance))]);
  });

  it('opens a row’s CRD from its CRD cell', async () => {
    const crd: ObjectIdentity = {
      group: 'apiextensions.k8s.io',
      version: 'v1',
      kind: 'CustomResourceDefinition',
      namespace: '',
      name: 'dbinstances.rds.services.k8s.aws',
    };
    app.servePanel(dev, crd);
    serveCustomResources([rdsInstance]);
    await start({ namespace: 'team-a', view: 'custom' });

    await activate(() => cellButton(requireValue(rows()[0], 'expected the row'), 'crd').click());

    expect(view.openPanels()).toEqual([inCluster(crd)]);
  });

  it('sorts only by the catalog’s fields, through the catalog query', async () => {
    serveCustomResources([rdsInstance]);
    await start({ namespace: 'team-a', view: 'custom' });
    const sortControls = () =>
      Array.from(view.container.querySelectorAll<HTMLButtonElement>('.gridtable-sort-button')).map(
        (button) => button.getAttribute('aria-label')
      );

    // Status and CRD are hydrated after the catalog selects the page, so no global sort exists.
    expect(sortControls()).toEqual(['Sort by Kind', 'Sort by Name', 'Sort by Age']);

    const sortByName = requireValue(
      view.container.querySelector<HTMLButtonElement>('[aria-label="Sort by Name"]'),
      'expected the Name sort control'
    );
    await activate(() => sortByName.click());

    const lastPageQuery = new URLSearchParams(
      requireValue(
        app.snapshots
          .reads('catalog')
          .map((read) => read.scope)
          .filter((scope) => scope.includes('limit=50'))
          .slice(-1)[0],
        'expected a page query'
      ).split('|')[1]
    );
    expect(lastPageQuery.get('sort')).toBe('name');
    expect(lastPageQuery.get('sortDirection')).toBe('desc');
  });

  it('deletes the row’s own object after confirmation when Kinds collide', async () => {
    app.backend.answer('RunObjectAction', () => ({}) as never);
    serveCustomResources([rdsInstance, documentDbInstance]);
    await start({ namespace: 'team-a', view: 'custom' });
    const documentDbRow = requireValue(
      rows().find((row) => row.textContent?.includes('documentdb')),
      'expected the DocumentDB row'
    );

    await requestDelete(documentDbRow);
    expect(app.backend.calls('RunObjectAction')).toEqual([]);
    await activate(() => requireValue(deleteConfirmation(), 'expected the confirmation').click());

    expect(app.backend.calls('RunObjectAction')).toEqual([
      [
        {
          action: 'delete',
          target: {
            clusterId: dev.clusterId,
            ...identityOf(documentDbInstance),
            uid: 'documentdb.services.k8s.aws/db-1-uid',
          },
        },
      ],
    ]);
    expect(deleteConfirmation()).toBeUndefined();
  });

  it('reports a delete the backend refuses', async () => {
    app.backend.answer('RunObjectAction', () => {
      throw new Error('dbinstances "db-1" is forbidden');
    });
    serveCustomResources([rdsInstance]);
    await start({ namespace: 'team-a', view: 'custom' });

    await requestDelete(requireValue(rows()[0], 'expected the row'));
    await activate(() => requireValue(deleteConfirmation(), 'expected the confirmation').click());

    expect(app.errors.take((record) => record.context?.action === 'delete')).toEqual([
      expect.objectContaining({
        context: expect.objectContaining({ kind: 'DBInstance', name: 'db-1' }),
      }),
    ]);
    expect(deleteConfirmation()).toBeUndefined();
  });

  it('lists the namespace’s Argo CD objects with the sync, health and auto sync each one reports', async () => {
    const application: CustomObject = {
      group: 'argoproj.io',
      version: 'v1alpha1',
      kind: 'Application',
      resource: 'applications',
      namespace: 'team-a',
      name: 'storefront',
      hydrated: {
        argoCD: {
          sync: 'Synced',
          syncPresentation: 'ready',
          health: 'Degraded',
          healthPresentation: 'error',
          autoSync: true,
          project: 'production',
        },
      },
    };
    const manualApplication: CustomObject = {
      ...application,
      name: 'checkout',
      hydrated: { argoCD: { sync: 'OutOfSync', syncPresentation: 'warning', autoSync: false } },
    };
    const applicationSet: CustomObject = {
      ...application,
      kind: 'ApplicationSet',
      resource: 'applicationsets',
      name: 'storefront-set',
      hydrated: { argoCD: { project: 'production' } },
    };
    discoverFamilies(['argocd']);
    serveCustomResources([application, manualApplication, applicationSet, rdsInstance], {
      argocd: ['argoproj.io'],
    });
    await start({ namespace: 'team-a', view: 'argocd' });

    expect(
      app.snapshots
        .reads('catalog')
        .some(
          (read) =>
            read.scope.includes('resourceFamily=argocd') && read.scope.includes('namespace=team-a')
        )
    ).toBe(true);
    const cellText = (name: string, column: string) =>
      requireValue(
        rows().find((row) => row.querySelector('[data-column="name"]')?.textContent === name),
        `expected the ${name} row`
      ).querySelector(`[data-column="${column}"]`)?.textContent;
    const header = (column: string) =>
      view.container
        .querySelector(`.grid-cell-header[data-column="${column}"] .gridtable-header-label`)
        ?.textContent?.trim();
    // The sync column is headed Status; Auto Sync says whether Argo CD syncs on its own.
    expect([header('sync'), header('autoSync')]).toEqual(['Status', 'Auto Sync']);
    // A synced Application can still be degraded: each signal is its own.
    expect([cellText('storefront', 'sync'), cellText('storefront', 'health')]).toEqual([
      'Synced',
      'Degraded',
    ]);
    expect([cellText('storefront', 'autoSync'), cellText('checkout', 'autoSync')]).toEqual([
      'Enabled',
      'Disabled',
    ]);
    // An object that reports none of them shows none.
    expect(
      ['sync', 'health', 'autoSync'].map((column) => cellText('storefront-set', column))
    ).toEqual(['-', '-', '-']);
    expect(rows()).toHaveLength(3);
  });

  it('lists the namespace’s Flux objects with whether Flux reconciles them, what they applied and where they read from', async () => {
    const commit = '0123456789abcdef0123456789abcdef01234567';
    const gitRepository: ObjectIdentity = {
      group: 'source.toolkit.fluxcd.io',
      version: 'v1',
      kind: 'GitRepository',
      namespace: 'team-a',
      name: 'platform',
    };
    const kustomization: CustomObject = {
      group: 'kustomize.toolkit.fluxcd.io',
      version: 'v1',
      kind: 'Kustomization',
      resource: 'kustomizations',
      namespace: 'team-a',
      name: 'apps',
      hydrated: {
        status: 'Ready',
        statusPresentation: 'ready',
        flux: {
          reconcile: 'Active',
          revision: `main@sha1:${commit}`,
          interval: '10m',
          source: {
            ref: {
              clusterId: dev.clusterId,
              group: gitRepository.group,
              version: gitRepository.version,
              kind: gitRepository.kind,
              resource: 'gitrepositories',
              namespace: gitRepository.namespace,
              name: gitRepository.name,
            },
          },
        },
      },
    };
    const release: CustomObject = {
      group: 'helm.toolkit.fluxcd.io',
      version: 'v2',
      kind: 'HelmRelease',
      resource: 'helmreleases',
      namespace: 'team-a',
      name: 'podinfo',
      hydrated: {
        status: 'Ready',
        statusPresentation: 'ready',
        flux: { reconcile: 'Suspended', revision: '6.7.1' },
      },
    };
    const repository: CustomObject = {
      ...kustomization,
      group: gitRepository.group,
      kind: 'GitRepository',
      resource: 'gitrepositories',
      name: 'platform',
      hydrated: {
        status: 'Ready',
        statusPresentation: 'ready',
        flux: { reconcile: 'Active', url: 'https://github.com/example/platform', interval: '1m' },
      },
    };
    // Flux keeps no reconciler for an OCI HelmRepository: it has no reconcile state.
    const charts: CustomObject = {
      ...repository,
      kind: 'HelmRepository',
      resource: 'helmrepositories',
      name: 'charts',
      hydrated: {
        status: 'Ready',
        statusPresentation: 'ready',
        flux: { url: 'oci://ghcr.io/example/charts' },
      },
    };
    app.servePanel(dev, gitRepository);
    discoverFamilies(['flux']);
    serveCustomResources([kustomization, release, repository, charts, rdsInstance], {
      flux: ['kustomize.toolkit.fluxcd.io', 'helm.toolkit.fluxcd.io', 'source.toolkit.fluxcd.io'],
    });
    await start({ namespace: 'team-a', view: 'flux' });

    expect(
      app.snapshots
        .reads('catalog')
        .some(
          (read) =>
            read.scope.includes('resourceFamily=flux') && read.scope.includes('namespace=team-a')
        )
    ).toBe(true);
    const row = (name: string) =>
      requireValue(
        rows().find((item) => item.querySelector('[data-column="name"]')?.textContent === name),
        `expected the ${name} row`
      );
    const cell = (name: string, column: string) =>
      row(name).querySelector<HTMLElement>(`[data-column="${column}"]`);
    expect(rows()).toHaveLength(4);
    // Reconcile says whether Flux acts on the object: suspended objects are left alone.
    expect([
      cell('apps', 'reconcile')?.textContent,
      cell('podinfo', 'reconcile')?.textContent,
      cell('charts', 'reconcile')?.textContent,
    ]).toEqual(['Active', 'Suspended', '-']);
    // A commit shortens as git does, with the full revision on hover.
    expect(cell('apps', 'revision')?.textContent).toBe('main@sha1:01234567');
    expect(cell('apps', 'revision')?.querySelector('[title]')?.getAttribute('title')).toBe(
      `main@sha1:${commit}`
    );
    expect(cell('podinfo', 'revision')?.textContent).toBe('6.7.1');
    // A source shows where it fetches from; a deployer opens the source it reads from.
    expect(cell('platform', 'source')?.textContent).toBe('https://github.com/example/platform');
    expect(cell('platform', 'interval')?.textContent).toBe('1m');

    await activate(() => cellButton(row('apps'), 'source').click());

    expect(view.openPanels()).toEqual([inCluster(gitRepository)]);
  });

  it('refreshes an Argo CD Application from its row menu, held to the row’s object', async () => {
    app.backend.answer('RunObjectAction', () => ({}) as never);
    const application: CustomObject = {
      group: 'argoproj.io',
      version: 'v1alpha1',
      kind: 'Application',
      resource: 'applications',
      namespace: 'team-a',
      name: 'storefront',
      hydrated: {
        familyActions: [
          { id: 'argocd-refresh' },
          { id: 'argocd-hard-refresh', disabledReason: 'A refresh is already pending.' },
        ],
      },
    };
    discoverFamilies(['argocd']);
    serveCustomResources([application], { argocd: ['argoproj.io'] });
    await start({ namespace: 'team-a', view: 'argocd' });

    await openRowMenu(requireValue(rows()[0], 'expected the Application row'));
    const hardRefresh = menuItem('Hard Refresh') as HTMLButtonElement;
    expect(hardRefresh.disabled).toBe(true);
    expect(hardRefresh.querySelector('.context-menu-reason')?.textContent).toBe(
      'A refresh is already pending.'
    );
    await activate(() => menuItem('Refresh').click());

    expect(app.backend.calls('RunObjectAction')).toEqual([
      [
        {
          action: 'familyAction',
          target: {
            clusterId: dev.clusterId,
            ...identityOf(application),
            uid: 'argoproj.io/storefront-uid',
          },
          familyActionId: 'argocd-refresh',
        },
      ],
    ]);
  });

  it('opens an Argo CD Application in Argo CD’s web UI from its row menu', async () => {
    vi.mocked(Browser.OpenURL).mockClear().mockResolvedValue(undefined);
    const page = 'https://argo.example.com/applications/team-a/storefront';
    const application: CustomObject = {
      group: 'argoproj.io',
      version: 'v1alpha1',
      kind: 'Application',
      resource: 'applications',
      namespace: 'team-a',
      name: 'storefront',
      hydrated: { familyWebLinks: [{ id: 'argocd-open', url: page }] },
    };
    discoverFamilies(['argocd']);
    serveCustomResources([application], { argocd: ['argoproj.io'] });
    await start({ namespace: 'team-a', view: 'argocd' });

    await openRowMenu(requireValue(rows()[0], 'expected the Application row'));
    await activate(() => menuItem('Open in Argo CD').click());

    expect(vi.mocked(Browser.OpenURL)).toHaveBeenCalledWith(page);
    expect(app.backend.calls('RunObjectAction')).toEqual([]);
  });

  it.each([
    { scope: 'one namespace', namespace: 'team-a' },
    { scope: 'All Namespaces', namespace: 'namespace:all' },
  ])('discards a pending delete when the user leaves the view in $scope', async ({ namespace }) => {
    app.backend.answer('RunObjectAction', () => ({}) as never);
    const application: CustomObject = {
      group: 'argoproj.io',
      version: 'v1alpha1',
      kind: 'Application',
      resource: 'applications',
      namespace: 'team-a',
      name: 'storefront',
    };
    discoverFamilies(['argocd', 'external-secrets']);
    serveCustomResources([application], {
      argocd: ['argoproj.io'],
      'external-secrets': ['external-secrets.io'],
    });
    await start({ namespace, view: 'argocd' });
    await requestDelete(requireValue(rows()[0], 'expected the Application row'));
    expect(deleteConfirmation()).toBeDefined();

    await view.goTo({ namespace, view: 'external-secrets' });
    expect(deleteConfirmation()).toBeUndefined();
    await view.goTo({ namespace, view: 'argocd' });

    expect(deleteConfirmation()).toBeUndefined();
    expect(app.backend.calls('RunObjectAction')).toEqual([]);
  });

  it('lists every namespace’s custom resources under All Namespaces and opens a row’s namespace in Custom Resources', async () => {
    serveCustomResources([rdsInstance, { ...rdsInstance, namespace: 'team-b', name: 'db-2' }]);
    await start({ namespace: 'namespace:all', view: 'custom' });

    expect(rowTexts()).toEqual([
      expect.stringMatching(/db-1.*team-a/),
      expect.stringMatching(/db-2.*team-b/),
    ]);

    const teamBRow = requireValue(rows()[1], 'expected the team-b row');
    await activate(() => cellButton(teamBRow, 'namespace').click());

    const owners = view.owners();
    expect(owners.namespace.selectedNamespace).toBe('team-b');
    expect(owners.viewState?.viewType).toBe('namespace');
    expect(owners.viewState?.activeNamespaceTab).toBe('custom');
  });
});
