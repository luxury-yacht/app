/**
 * frontend/src/modules/namespace/components/NsViewPods.test.tsx
 *
 * The namespace Pods view lists the namespace's pods from the backend's pods
 * query in the visible cluster, opens a pod, its owner, and its node with
 * full identity, offers Port Forward only for pods with forwardable ports,
 * deletes a pod after confirmation where the user may delete it, and under All
 * Namespaces checks pod permissions in the listed pods' namespaces and links
 * each pod's namespace back to its Pods view. The pods table a workload
 * attaches under its row is covered in NsViewWorkloads.test.tsx, and the
 * owner-link identity edge cases in PodsTab.test.tsx (the same
 * podOwnerReference). Runs in the full app, navigated through the sidebar,
 * over a faked backend (test-utils/appState).
 */

import { act } from 'react';
import { beforeEach, describe, expect, it } from 'vitest';
import {
  makeClusterNodeSnapshotPayload,
  makePodSnapshotEntry,
} from '@/core/refresh/refreshContractTestBuilders';
import { buildClusterRefreshScope } from '@/core/refresh/scopeSelector';
import type { CanonicalRowTestOverrides, PodSnapshotEntry } from '@/core/refresh/types';
import { objectPanelId } from '@/modules/object-panel/objectPanelRef';
import {
  installAppStateHarness,
  type MountedApp,
  type ObjectIdentity,
  type TestCluster,
} from '@/test-utils/appState/harness';
import { objectDetailOf } from '@/test-utils/objectDetail';
import { requireValue } from '@/test-utils/requireValue';

const app = installAppStateHarness();
let dev: TestCluster;
let view: MountedApp;

const podIdentity = (name: string, namespace = 'team-a'): ObjectIdentity => ({
  group: '',
  version: 'v1',
  kind: 'Pod',
  namespace,
  name,
});

/** A pod row as backend/refresh/snapshot/pods.go projects it, in the visible cluster. */
const pod = (overrides: CanonicalRowTestOverrides<PodSnapshotEntry> = {}) => {
  const { ref, ...row } = overrides;
  return makePodSnapshotEntry({
    ownerKind: 'Deployment',
    ownerName: 'api',
    ownerApiVersion: 'apps/v1',
    node: 'node-a',
    portForwardAvailable: true,
    ...row,
    ref: { clusterId: dev.clusterId, namespace: 'team-a', name: 'api-0', ...ref },
  });
};

const start = async (rows: PodSnapshotEntry[], target = 'team-a') => {
  app.startScreen(dev);
  app.serveTable(dev, 'pods', {
    rows,
    metrics: { stale: false, successCount: 1, failureCount: 0 },
    totalCount: rows.length,
    healthCounts: {},
  });
  view = await app.mountApp();
  await view.goTo({ namespace: target, view: 'pods' });
};

const inCluster = (identity: ObjectIdentity) => ({
  clusterId: dev.clusterId,
  clusterName: dev.clusterName,
  ...identity,
});

const rowOf = (name: string) =>
  requireValue(
    Array.from(view.container.querySelectorAll<HTMLElement>('.gridtable-row')).find((row) =>
      row.textContent?.includes(name)
    ),
    `expected the ${name} row`
  );

/** The link a row's cell renders for `text` (its owner, node, or namespace). */
const linkIn = (rowName: string, text: string) =>
  requireValue(
    Array.from(rowOf(rowName).querySelectorAll<HTMLButtonElement>('button')).find(
      (button) => button.textContent === text
    ),
    `expected the ${text} link in the ${rowName} row`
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

/** Right-clicks the row, as the user opens its menu, and returns the menu's labels. */
const openRowMenu = async (name: string) => {
  const cell = requireValue(
    rowOf(name).querySelector<HTMLElement>('.grid-cell'),
    `expected a cell in the ${name} row`
  );
  await activate(() => {
    cell.dispatchEvent(
      new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: 10, clientY: 10 })
    );
  });
  return menuItems().map((item) => item.querySelector('.context-menu-label')?.textContent?.trim());
};

const deletePod = async (name: string) => {
  await openRowMenu(name);
  await activate(() => menuItem('Delete').click());
  const confirm = requireValue(
    Array.from(
      document.body.querySelectorAll<HTMLButtonElement>('.confirmation-modal-footer button')
    ).find((button) => button.textContent?.trim() === 'Delete'),
    'expected the delete confirmation'
  );
  await activate(() => confirm.click());
};

beforeEach(() => {
  dev = app.cluster({ name: 'dev', context: 'alpha' });
  app.namespaces(dev, ['team-a', 'team-b']);
});

describe('NsViewPods', () => {
  it('lists the namespace’s pods from the backend query in the visible cluster', async () => {
    await start([pod()]);

    const rows = Array.from(view.container.querySelectorAll<HTMLElement>('.gridtable-row'));
    expect(rows.map((row) => row.textContent)).toEqual([expect.stringContaining('api-0')]);
    const read = requireValue(app.snapshots.reads('pods').slice(-1)[0], 'expected a pods read');
    expect(read.scope.startsWith(`${dev.clusterId}|namespace:team-a`)).toBe(true);
  });

  it('opens the focused pod in its panel with full identity on Enter', async () => {
    app.servePanel(dev, podIdentity('api-0'), objectDetailOf('pod', { name: 'api-0' }) as never);
    await start([pod()]);
    const table = requireValue(
      view.container.querySelector<HTMLElement>('table[tabindex="0"]'),
      'expected the Pods table'
    );

    await activate(() => table.focus());
    await activate(() => {
      document.activeElement?.dispatchEvent(
        new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true })
      );
    });

    expect(view.openPanels()).toEqual([inCluster(podIdentity('api-0'))]);
  });

  it('opens a pod’s owner with its controller UID and API group', async () => {
    const owner: ObjectIdentity = {
      group: 'operators.example.io',
      version: 'v1beta2',
      kind: 'Widget',
      namespace: 'team-a',
      name: 'custom-owner',
    };
    app.servePanel(
      dev,
      owner,
      objectDetailOf('customresource', { kind: owner.kind, name: owner.name }) as never
    );
    await start([
      pod({
        ownerKind: 'Widget',
        ownerName: 'custom-owner',
        ownerApiVersion: 'operators.example.io/v1beta2',
        ownerUid: 'widget-generation-2',
      }),
    ]);

    await activate(() => linkIn('api-0', 'custom-owner').click());

    expect(view.openPanels()).toEqual([inCluster(owner)]);
    expect([...view.owners().objectPanels.openPanels.values()]).toMatchObject([
      { uid: 'widget-generation-2' },
    ]);
  });

  it('opens a scheduled pod’s node in the visible cluster; an unscheduled pod links no node', async () => {
    const node: ObjectIdentity = {
      group: '',
      version: 'v1',
      kind: 'Node',
      namespace: '',
      name: 'node-b',
    };
    // A Node panel also reads the cluster's node table and its drain jobs
    // (backend/refresh/snapshot/nodes.go, node_maintenance.go).
    const clusterFields = { clusterId: dev.clusterId, clusterName: dev.clusterName };
    app.snapshots.serve(
      'nodes',
      buildClusterRefreshScope('nodes', dev.clusterId),
      makeClusterNodeSnapshotPayload(clusterFields)
    );
    app.snapshots.serve(
      'object-maintenance',
      buildClusterRefreshScope('object-maintenance', dev.clusterId),
      { ...clusterFields, drains: [] }
    );
    app.servePanel(dev, node, objectDetailOf('node', { name: 'node-b' }) as never);
    // backend/node_logs.go DiscoverNodeLogs: the Node panel's log sources; none here.
    app.backend.answer('DiscoverNodeLogs', () => ({
      supported: false,
      reason: 'node log proxy unavailable',
    }));
    await start([pod({ node: 'node-b' }), pod({ ref: { name: 'pending-0' }, node: '' })]);
    expect(rowOf('pending-0').querySelector('[data-column="node"] button')).toBeNull();

    await activate(() => linkIn('api-0', 'node-b').click());

    expect(view.openPanels()).toEqual([inCluster(node)]);
  });

  it('offers Port Forward only for pods with forwardable ports', async () => {
    await start([
      pod({ ref: { name: 'web-0' }, portForwardAvailable: true }),
      pod({ ref: { name: 'worker-0' }, portForwardAvailable: false }),
    ]);
    const portForward = async (name: string) => {
      await openRowMenu(name);
      const item = menuItem('Port Forward');
      await activate(() =>
        document.body.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
      );
      return item.getAttribute('aria-disabled');
    };

    expect(await portForward('web-0')).toBe('false');
    expect(await portForward('worker-0')).toBe('true');
  });

  it.each(['Port Forward', 'Copy Files'])(
    'says in %s which of two clusters that share a name the pod is in',
    async (action) => {
      app.namespaces(app.cluster({ name: 'stg', context: 'alpha' }), ['team-a']);
      app.backend.answer('GetTargetPorts', () => []);
      app.backend.answer('GetPodContainers', () => []);
      app.backend.answer('ListLocalDirectory', () => ({
        path: '/home',
        parent: '',
        home: '/home',
        entries: [],
      }));
      await start([pod({ portForwardAvailable: true })]);
      await openRowMenu('api-0');
      await activate(() => menuItem(action).click());

      expect(document.querySelector('[role="dialog"]')?.textContent).toContain('dev:alpha');
    }
  );

  it('opens a pod on its Logs tab from Open Logs and on its Events tab from Open Events', async () => {
    const panel = app.servePanel(
      dev,
      podIdentity('api-0'),
      objectDetailOf('pod', { name: 'api-0' }) as never
    );
    // The Logs tab lists the pod's containers (backend/pod_logs.go).
    app.backend.answer('GetContainerLogsScopeContainers', () => []);
    await start([pod()]);
    const activeView = () =>
      view.owners().objectPanels.getOwnedPanel(dev.clusterId, objectPanelId(panel.ref))?.activeView;

    expect(await openRowMenu('api-0')).toEqual(
      expect.arrayContaining(['Open Logs', 'Open Events'])
    );
    await activate(() => menuItem('Open Logs').click());

    expect(view.openPanels()).toEqual([inCluster(podIdentity('api-0'))]);
    expect(activeView()).toBe('logs');

    await openRowMenu('api-0');
    await activate(() => menuItem('Open Events').click());

    expect(view.openPanels()).toEqual([inCluster(podIdentity('api-0'))]);
    expect(activeView()).toBe('events');
  });

  it('opens a pod on its Shell tab from Open Shell without starting a shell', async () => {
    const panel = app.servePanel(
      dev,
      podIdentity('api-0'),
      objectDetailOf('pod', { name: 'api-0' }) as never
    );
    // The Shell tab lists the pod's containers (backend/pod_logs.go).
    app.backend.answer('GetPodContainers', () => [
      { name: 'api', isInit: false, isEphemeral: false },
    ]);
    await start([pod()]);

    const labels = await openRowMenu('api-0');
    expect(labels[labels.indexOf('Open Shell') + 1]).toBe('Port Forward');
    await activate(() => menuItem('Open Shell').click());

    expect(view.openPanels()).toEqual([inCluster(podIdentity('api-0'))]);
    expect(
      view.owners().objectPanels.getOwnedPanel(dev.clusterId, objectPanelId(panel.ref))?.activeView
    ).toBe('shell');
    // The Shell tab is the selected panel tab, and nothing has connected.
    const shellTab = Array.from(document.body.querySelectorAll('[role="tab"]')).find(
      (tab) => tab.textContent?.trim() === 'Shell'
    );
    expect(shellTab?.getAttribute('aria-selected')).toBe('true');
    expect(app.backend.calls('StartShellSession')).toEqual([]);
  });

  it('offers no Open Shell where the user may not exec into pods', async () => {
    app.denyPermissions([
      { verb: 'get', resourceKind: 'Pod', subresource: 'exec', namespace: 'team-a' },
      { verb: 'create', resourceKind: 'Pod', subresource: 'exec', namespace: 'team-a' },
    ]);
    await start([pod()]);

    const labels = await openRowMenu('api-0');
    expect(labels).toContain('Port Forward');
    expect(labels).not.toContain('Open Shell');
  });

  it('offers no Open Logs where the user may not read pod logs', async () => {
    app.denyPermissions([
      { verb: 'get', resourceKind: 'Pod', subresource: 'log', namespace: 'team-a' },
    ]);
    await start([pod()]);

    const labels = await openRowMenu('api-0');
    expect(labels).toContain('Open Events');
    expect(labels).not.toContain('Open Logs');
  });

  it('deletes a pod with full identity after confirmation where the user may delete it', async () => {
    app.backend.answer('RunObjectAction', () => ({}) as never);
    await start([pod()]);

    await deletePod('api-0');

    expect(app.backend.calls('RunObjectAction')).toEqual([
      [{ action: 'delete', target: { clusterId: dev.clusterId, ...podIdentity('api-0') } }],
    ]);
  });

  // A StatefulSet gives a replaced pod its old name, so the name alone could delete the new one.
  it('deletes only the pod its row showed, even if the name is reused meanwhile', async () => {
    app.backend.answer('RunObjectAction', () => ({}) as never);
    await start([pod({ ref: { name: 'web-0', uid: 'uid-before' } })]);

    await deletePod('web-0');

    expect(app.backend.calls('RunObjectAction')).toEqual([
      [
        {
          action: 'delete',
          target: { clusterId: dev.clusterId, ...podIdentity('web-0'), uid: 'uid-before' },
        },
      ],
    ]);
  });

  it('offers no Delete where the user may not delete pods', async () => {
    app.denyPermissions([{ verb: 'delete', resourceKind: 'Pod', namespace: 'team-a' }]);
    await start([pod()]);

    expect(await openRowMenu('api-0')).not.toContain('Delete');
  });

  it('reports a delete the backend refuses', async () => {
    app.backend.answer('RunObjectAction', () => {
      throw new Error('pods "api-0" is forbidden');
    });
    await start([pod()]);

    await deletePod('api-0');

    expect(app.errors.take((record) => record.context?.action === 'delete')).toEqual([
      expect.objectContaining({
        context: expect.objectContaining({ kind: 'Pod', name: 'api-0' }),
      }),
    ]);
    expect(document.body.querySelector('.confirmation-modal-footer')).toBeNull();
  });

  it('under All Namespaces, checks pod permissions in the listed pods’ namespaces and links each namespace to its Pods view', async () => {
    await start([pod(), pod({ ref: { name: 'db-0', namespace: 'team-b' } })], 'namespace:all');

    expect(
      app.snapshots
        .reads('pods')
        .some((read) => read.scope.startsWith(`${dev.clusterId}|namespace:all`))
    ).toBe(true);
    const podQueries = app.backend
      .calls('QueryPermissions')
      .flatMap(([queries]) => queries ?? [])
      .filter((query) => query.resourceKind === 'Pod' && query.verb === 'delete');
    expect(podQueries).toContainEqual(
      expect.objectContaining({ clusterId: dev.clusterId, namespace: 'team-b' })
    );

    await activate(() => linkIn('db-0', 'team-b').click());

    const owners = view.owners();
    expect(owners.namespace.selectedNamespace).toBe('team-b');
    expect(owners.viewState?.viewType).toBe('namespace');
    expect(owners.viewState?.activeNamespaceTab).toBe('pods');
  });

  it('deletes the pods picked in batch-select mode, each with its full identity', async () => {
    app.backend.answer('RunObjectAction', () => ({}));
    await start([
      pod({ ref: { name: 'api-0', uid: 'uid-api-0' } }),
      pod({ ref: { name: 'api-1', uid: 'uid-api-1' } }),
      pod({ ref: { name: 'api-2', uid: 'uid-api-2' } }),
    ]);
    const toolbarButton = (label: string) =>
      requireValue(
        view.container.querySelector<HTMLButtonElement>(`.icon-bar-button[aria-label="${label}"]`),
        `expected the ${label} button`
      );
    const batchAction = (label: string) =>
      requireValue(
        Array.from(
          view.container.querySelectorAll<HTMLButtonElement>('.gridtable-batch-action')
        ).find(
          (button) => button.querySelector('.gridtable-batch-action-label')?.textContent === label
        ),
        `expected the ${label} action`
      );
    const ageCell = (name: string) =>
      requireValue(
        rowOf(name).querySelector<HTMLElement>('[data-column="age"]'),
        `${name} age cell`
      );

    expect(rowOf('api-0').querySelector('input[type="checkbox"]')).toBeNull();
    await activate(() => toolbarButton('Batch select').click());
    await activate(() => ageCell('api-0').click());
    await activate(() => ageCell('api-2').click());
    await app.settle();
    await activate(() => batchAction('Delete 2').click());
    await activate(() =>
      requireValue(
        Array.from(
          document.body.querySelectorAll<HTMLButtonElement>('.confirmation-modal-footer button')
        ).find((button) => button.textContent === 'Delete 2'),
        'expected the confirm button'
      ).click()
    );

    expect(app.backend.calls('RunObjectAction').map(([request]) => request)).toEqual(
      ['api-0', 'api-2'].map((name) => ({
        action: 'delete',
        target: {
          clusterId: dev.clusterId,
          group: '',
          version: 'v1',
          kind: 'Pod',
          namespace: 'team-a',
          name,
          uid: `uid-${name}`,
        },
      }))
    );
  });
});
