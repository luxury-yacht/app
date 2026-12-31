import { act } from 'react';
import { expect, it } from 'vitest';
import { backend, panelwindow } from '@/core/backend-api/models';
import {
  getClusterTabOrder,
  restoreWindowClusterTabOrder,
} from '@/core/persistence/clusterTabOrder';
import {
  buildGridTableStorageKey,
  computeClusterHash,
  loadPersistedState,
  restoreSavedClusterTableState,
  savePersistedState,
} from '@/shared/components/tables/persistence/gridTablePersistence';
import { installAppStateHarness } from '@/test-utils/appState/harness';
import { requireValue } from '@/test-utils/requireValue';

const app = installAppStateHarness();
const viewEdits = () => app.backend.calls('ApplyWorkspaceCommand').filter(([, edit]) => edit.views);

it('keeps edits to an opening tab local until admission and then checkpoints its route and layout', async () => {
  const alpha = app.cluster({ name: 'dev', context: 'alpha' });
  const beta = app.cluster({ name: 'dev', context: 'beta', open: false });
  app.namespaces(alpha, ['blue']);
  app.namespaces(beta, ['green']);
  const key = requireValue(
    buildGridTableStorageKey({
      clusterHash: await computeClusterHash(beta.clusterId),
      viewId: 'namespace-pods',
    }),
    'table identity'
  );
  const view = await app.render(null);
  const admit = app.backend.hold('ApplyClusterWorkspace');
  act(() => {
    void view.owners().kubeconfig.openKubeconfig(beta.selection);
  });
  await app.settle();
  await act(async () => {
    view.owners().viewState?.onNamespaceSelect('green');
    savePersistedState(key, { version: 3, pageSize: 75 });
  });
  await app.settle();
  const premature = viewEdits().filter(([, edit]) =>
    edit.views?.clusters?.some((tab) => tab.clusterId === beta.clusterId)
  );
  await act(async () => admit());
  await app.settle();
  expect(premature).toHaveLength(0);
  expect(viewEdits().pop()?.[1].views).toMatchObject({
    activeClusterId: beta.clusterId,
    clusters: [{ clusterId: beta.clusterId, namespace: 'green' }],
  });
  const table = app.backend
    .calls('ApplyWorkspaceCommand')
    .flatMap(([, edit]) => edit.tables ?? [])
    .find(({ clusterId }) => clusterId === beta.clusterId);
  expect(JSON.parse(requireValue(table, 'admitted layout').entries)[key].pageSize).toBe(75);
});

it('reconstructs each tab and Global before the replacement renderer starts, then commits navigation to the same native window', async () => {
  const alpha = app.cluster({ name: 'dev', context: 'alpha' });
  const beta = app.cluster({ name: 'dev', context: 'beta' });
  app.namespaces(alpha, ['blue']);
  app.namespaces(beta, ['green']);
  const views = {
    schemaVersion: 1,
    revision: 7,
    workspace: 'global',
    activeClusterId: beta.clusterId,
    activeGlobalView: 'global-namespaces',
    clusters: [
      {
        clusterId: alpha.clusterId,
        namespace: 'blue',
        sidebar: { type: 'namespace', value: 'blue' },
        navigation: {
          viewType: 'namespace',
          previousView: 'overview',
          activeNamespaceView: 'workloads',
          activeClusterView: null,
        },
      },
      {
        clusterId: beta.clusterId,
        namespace: 'green',
        sidebar: { type: 'cluster', value: 'cluster' },
        navigation: {
          viewType: 'cluster',
          previousView: 'namespace',
          activeNamespaceView: 'workloads',
          activeClusterView: 'nodes',
        },
      },
    ],
  };
  app.backend.answer('GetNativeWindowDescriptor', (name) => ({
    schemaVersion: 1,
    role: panelwindow.NativeRole.NativeRoleWorkspace,
    workspace: {
      windowName: name,
      state: { revision: 8, clusterIds: [alpha.clusterId, beta.clusterId], panels: [], views },
    },
  }));
  const view = await app.render(null);
  const navigation = () => requireValue(view.owners().viewState, 'workspace navigation');
  expect(navigation().viewType).toBe('global');
  expect(navigation().activeGlobalTab).toBe('global-namespaces');
  expect(
    app.backend.calls('ApplyClusterWorkspace').some(([command]) => command.visibleClusterId !== '')
  ).toBe(false);
  expect(view.owners().kubeconfig.selectedClusterId).toBe(beta.clusterId);
  expect(navigation().activeClusterTab).toBe('nodes');
  expect(view.owners().namespace.selectedNamespace).toBe('green');
  await act(async () => navigation().activateClusterWorkspace());
  expect(navigation().viewType).toBe('cluster');
  await view.selectCluster(alpha);
  expect(navigation().viewType).toBe('namespace');
  expect(view.owners().namespace.selectedNamespace).toBe('blue');
  expect(navigation().sidebarSelection).toEqual(views.clusters[0].sidebar);
  const [windowName, { page, views: commit }] = requireValue(viewEdits()[0], 'native checkpoint');
  expect([windowName, page]).toEqual(app.backend.calls('WithdrawRendererReady')[0]);
  expect(commit).toMatchObject({ ...views, workspace: 'cluster', revision: 8 });
  expect(viewEdits()[1][1].views).toMatchObject({
    activeClusterId: alpha.clusterId,
    revision: 9,
  });
});

it('keeps the previous route across failed discovery until a successful read confirms the tab', async () => {
  const alpha = app.cluster({ name: 'dev', context: 'alpha' });
  app.namespaces(alpha, ['blue']);
  app.backend.answer('GetNativeWindowDescriptor', (windowName) => ({
    schemaVersion: 1,
    role: panelwindow.NativeRole.NativeRoleWorkspace,
    workspace: {
      windowName,
      state: {
        revision: 4,
        clusterIds: [alpha.clusterId],
        panels: [],
        views: {
          schemaVersion: 1,
          revision: 3,
          workspace: 'cluster',
          activeClusterId: alpha.clusterId,
          activeGlobalView: 'fleet',
          clusters: [
            {
              clusterId: alpha.clusterId,
              namespace: 'blue',
              sidebar: { type: 'namespace', value: 'blue' },
              navigation: {
                viewType: 'namespace',
                previousView: 'overview',
                activeNamespaceView: 'workloads',
                activeClusterView: null,
              },
            },
          ],
        },
      },
    },
  }));
  let fail = true;
  app.backend.answer('GetKubeconfigs', () => {
    if (fail) {
      throw new Error('initial discovery failed');
    }
    return {
      kubeconfigs: [],
      searchPaths: [],
      state: backend.KubeconfigDiscoveryState.KubeconfigDiscoveryStateNoKubeconfigs,
    };
  });
  const view = await app.render(null);
  app.errors.take((record) => record.context?.context === 'loadKubeconfigs');
  expect(viewEdits()).toHaveLength(0);
  fail = false;
  await act(async () => view.owners().kubeconfig.loadKubeconfigs(true));
  expect(view.owners().viewState?.viewType).toBe('namespace');
  expect(view.owners().namespace.selectedNamespace).toBe('blue');
});

it('resumes a committed namespace without duplicating the previous page’s publications', async () => {
  const alpha = app.cluster({ name: 'dev', context: 'alpha' });
  app.namespaces(alpha, ['blue']);
  let views: panelwindow.WorkspaceViews | undefined;
  app.backend.answer('GetNativeWindowDescriptor', (windowName) => ({
    schemaVersion: 1,
    role: panelwindow.NativeRole.NativeRoleWorkspace,
    workspace: {
      windowName,
      state: { revision: 2, clusterIds: [alpha.clusterId], panels: [], views },
    },
  }));
  app.backend.answer('ApplyWorkspaceCommand', (_window, edit) => {
    if (edit.views) {
      views = edit.views;
    }
    return edit.sequence;
  });
  const first = await app.render(null);
  await act(async () => {
    const state = requireValue(first.owners().viewState, 'first window');
    state.onNamespaceSelect('blue');
    state.setActiveNamespaceTab('config');
  });
  const checkpoint = requireValue(views, 'committed namespace');
  first.unmount();
  const restored = await app.render(null);
  const state = requireValue(restored.owners().viewState, 'restored window');
  expect(state.activeNamespaceTab).toBe('config');
  expect(restored.owners().namespace.selectedNamespace).toBe('blue');
  const before = viewEdits().length;
  await act(async () => state.onClusterObjectsClick());
  const publications = viewEdits().slice(before);
  expect(publications).toHaveLength(1);
  expect(publications[0][1].views?.revision).toBe(checkpoint.revision + 1);
});

it('recovers the window tab order and its own filters after a peer changed the shared defaults', async () => {
  const alpha = app.cluster({ name: 'dev', context: 'alpha' });
  const beta = app.cluster({ name: 'dev', context: 'beta' });
  app.namespaces(alpha, ['blue']);
  app.namespaces(beta, ['green']);
  const key = requireValue(
    buildGridTableStorageKey({
      clusterHash: await computeClusterHash(alpha.clusterId),
      viewId: 'namespace-pods',
    }),
    'table identity'
  );
  let entries: string | undefined;
  let order: string[] | undefined;
  app.backend.answer('ApplyWorkspaceCommand', (_window, edit) => {
    entries = edit.tables?.find((item) => item.clusterId === alpha.clusterId)?.entries ?? entries;
    if (edit.order?.length) {
      order = edit.order;
    }
    return edit.sequence;
  });
  const first = await app.render(null);
  await act(async () => {
    await restoreSavedClusterTableState(alpha.clusterId, {
      [key]: { version: 3, sort: { key: 'name', direction: 'asc' } },
    });
    restoreWindowClusterTabOrder([beta.selection, alpha.selection]);
  });
  await app.settle();
  expect(order).toEqual([beta.clusterId, alpha.clusterId]);
  const saved = requireValue(entries, 'table edit');
  first.unmount();
  savePersistedState(key, { version: 3, sort: { key: 'name', direction: 'desc' } });
  restoreWindowClusterTabOrder([alpha.selection, beta.selection]);
  app.backend.answer('GetNativeWindowDescriptor', (windowName) => ({
    schemaVersion: 1,
    role: panelwindow.NativeRole.NativeRoleWorkspace,
    workspace: {
      windowName,
      state: {
        revision: 9,
        clusterIds: order ?? [],
        panels: [],
        tables: [{ clusterId: alpha.clusterId, entries: saved }],
      },
    },
  }));
  await app.render(null);
  expect(loadPersistedState(key)?.sort?.direction).toBe('asc');
  expect(getClusterTabOrder()).toEqual([beta.selection, alpha.selection]);
});
