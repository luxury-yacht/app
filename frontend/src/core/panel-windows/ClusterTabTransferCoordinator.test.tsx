/**
 * frontend/src/core/panel-windows/ClusterTabTransferCoordinator.test.tsx
 *
 * Moving a cluster tab between app windows. The source freezes its panels,
 * lands its publication, and hands off its view state; a dirty or closing
 * source refuses. The target restores navigation only for a new tab and
 * acknowledges once its publication lands and the directory's panels are
 * mounted. Runs in the full app: its own coordinator, publication queue, guard
 * registry, view state, namespace, and kubeconfig owners, with open panels
 * hosted by its layout; transfer events and the directory come from the faked
 * backend (test-utils/appState).
 */

import { act } from 'react';
import { expect, it } from 'vitest';
import { panelwindow } from '@/core/backend-api/models';
import { workspaceViews } from '@/core/navigation/workspaceViews';
import { makeNamespaceWorkloadSnapshotPayload } from '@/core/refresh/refreshContractTestBuilders';
import { parseRefreshScope } from '@/core/refresh/scopeSelector';
import {
  useYamlEditSession,
  type YamlEditSession,
} from '@/modules/object-panel/components/ObjectPanel/Yaml/yamlEditSession';
import { objectPanelId } from '@/modules/object-panel/objectPanelRef';
import {
  buildGridTableStorageKey,
  computeClusterHash,
  loadPersistedState,
  registerPendingGridTableSave,
  resetGridTablePersistenceCacheForTesting,
  savePersistedState,
} from '@/shared/components/tables/persistence/gridTablePersistence';
import { useGridTablePersistence } from '@/shared/components/tables/persistence/useGridTablePersistence';
import {
  installAppStateHarness,
  type MountedApp,
  setAutoRefresh,
  type TestCluster,
} from '@/test-utils/appState/harness';
import { snapshotResponse } from '@/test-utils/appState/transport';
import { requireValue } from '@/test-utils/requireValue';
import { useDockablePanelContext } from '@/ui/dockable';
import { getGroupForPanel } from '@/ui/dockable/tabGroupState';
import { usePanelLifecycleGuard } from './panelLifecycleGuards';
import { objectPanelTabSnapshot } from './tabTransfer';

const app = installAppStateHarness();
let view: MountedApp;
let production: TestCluster;
let dock: ReturnType<typeof useDockablePanelContext> | undefined;

const apiRef = () => ({
  clusterId: production.clusterId,
  group: '',
  version: 'v1',
  kind: 'Pod',
  namespace: 'payments',
  name: 'api',
});
const apiPanelId = () => objectPanelId(apiRef());

function DockProbe() {
  dock = useDockablePanelContext();
  return null;
}

function UnsavedApiPanel() {
  usePanelLifecycleGuard(apiPanelId(), () => ({ reason: 'unsaved-yaml', focus: () => undefined }));
  return null;
}

const navigation = {
  viewType: 'namespace',
  previousView: 'overview',
  activeNamespaceView: 'workloads',
  activeClusterView: null,
};
const snapshot = (tables: Record<string, unknown> = {}) => ({
  schemaVersion: 1,
  viewState: JSON.stringify({
    clusterId: production.clusterId,
    navigation,
    namespace: 'payments',
    sidebar: { type: 'namespace', value: 'payments' },
    tables,
  }),
});
const sourceRequest = () => ({
  transferId: 'move-1',
  sourceWindowName: app.windowName,
  targetWindowName: 'workspace-2',
  clusterId: production.clusterId,
  targetIndex: 0,
});
const targetRequest = () => ({
  ...sourceRequest(),
  sourceWindowName: 'workspace-2',
  targetWindowName: app.windowName,
});

const emit = async (name: string, payload: object) => {
  await act(async () => {
    app.events.emit(name, payload, { sender: app.windowName });
  });
  await app.settle();
};
const requestSource = () => emit('cluster-tab-transfer:requested', { request: sourceRequest() });
const insertTarget = (
  options: { targetAlreadyOpen: boolean; groups?: panelwindow.WorkspaceGroup[] } = {
    targetAlreadyOpen: true,
  }
) =>
  emit('cluster-tab-transfer:insert', {
    request: targetRequest(),
    snapshot: snapshot(),
    groups: options.groups ?? [],
    targetAlreadyOpen: options.targetAlreadyOpen,
  });

const windowFrozen = () =>
  view.container.querySelector('.panel-lifecycle-surface')?.hasAttribute('inert') ?? false;

const tableKey = async (viewId = 'namespace-pods') =>
  requireValue(
    buildGridTableStorageKey({
      clusterHash: await computeClusterHash(production.clusterId),
      viewId,
    }),
    'table identity'
  );

/** Moves the docked panel to the other edge, so the window has a placement to publish. */
const rearrange = async () => {
  const dockContext = requireValue(dock, 'dock');
  const edge =
    getGroupForPanel(dockContext.tabGroups, apiPanelId()) === 'bottom' ? 'right' : 'bottom';
  await act(async () => dockContext.requestTabMove(apiPanelId(), edge));
};

const start = async ({ openApi = true, extra = null as React.ReactNode } = {}) => {
  production = app.cluster({ name: 'dev', context: 'production' });
  app.namespaces(production, ['default', 'payments']);
  app.startScreen(production);
  const { clusterId: _clusterId, ...api } = apiRef();
  app.servePanel(production, api);
  // A restored namespace view lists its workloads (a sorted, paged query).
  app.snapshots.respond((request) =>
    request.domain === 'namespace-workloads'
      ? snapshotResponse({
          domain: 'namespace-workloads',
          scope: request.scope,
          version: 1,
          payload: makeNamespaceWorkloadSnapshotPayload({
            clusterId: production.clusterId,
            clusterName: production.clusterName,
          }),
        })
      : undefined
  );
  app.backend.answer('AcceptClusterTabTransfer', () => undefined);
  app.backend.answer('AcknowledgeClusterTabTransfer', () => undefined);
  app.backend.answer('FailClusterTabTransfer', () => undefined);
  app.backend.answer('AcknowledgeWorkspaceWindowClose', () => undefined);
  view = await app.mountApp(
    <>
      <DockProbe />
      {extra}
    </>
  );
  if (openApi) {
    await act(async () => {
      view.owners().objectPanel.openWithObject(apiRef());
    });
    await app.settle();
  }
};

it('freezes and flushes the source before handing off its local view state', async () => {
  await start();
  const publish = app.backend.hold('ApplyWorkspaceCommand');
  await rearrange();

  await requestSource();

  expect(windowFrozen()).toBe(true);
  expect(app.backend.calls('AcceptClusterTabTransfer')).toEqual([]);
  await act(async () => publish());
  await app.settle();

  const [[windowName, transferId, handoff]] = app.backend.calls('AcceptClusterTabTransfer');
  expect([windowName, transferId]).toEqual([app.windowName, 'move-1']);
  expect(JSON.parse(handoff.viewState)).toEqual(
    expect.objectContaining({ clusterId: production.clusterId })
  );
  // The directory, not this renderer, decides which docked panels move.
  expect(handoff).not.toHaveProperty('groups');
  expect(view.owners().objectPanels.openPanels.has(apiPanelId())).toBe(true);
  expect(windowFrozen()).toBe(true);
});

it('protects a draft in the replacement renderer when the old source handoff fails', async () => {
  await start({ openApi: false });
  await requestSource();
  expect(app.backend.calls('AcceptClusterTabTransfer')).toHaveLength(1);
  expect(windowFrozen()).toBe(true);

  let editor!: YamlEditSession;
  function ReplacementEditor() {
    editor = useYamlEditSession(apiPanelId());
    return null;
  }
  view.unmount();
  view = await app.mountApp(<ReplacementEditor />);
  await act(async () => view.owners().objectPanel.openWithObject(apiRef()));
  await app.settle();
  expect(windowFrozen()).toBe(false);
  const draftYaml = 'kind: Pod\nmetadata:\n  name: api\n';
  await act(async () => editor.update({ isEditing: true, draftYaml }));
  await emit('cluster-tab-transfer:failed', { request: sourceRequest(), groups: [] });
  await emit('workspace-window:close-requested', { windowName: app.windowName });
  expect(app.backend.calls('AcknowledgeWorkspaceWindowClose')).toEqual([]);
  expect(app.errors.take((record) => record.kinds.includes('warning'))).toHaveLength(1);
  expect(view.owners().objectPanels.openPanels.has(apiPanelId())).toBe(true);
  expect(editor.getState().draftYaml).toBe(draftYaml);
});

it('waits for the source window’s debounced layout before handing the cluster to its peer', async () => {
  await start();
  await act(async () => app.events.emit('settings:views-reset', 1));
  await app.settle();
  const key = await tableKey();
  const unregister = registerPendingGridTableSave(key, () =>
    savePersistedState(key, { version: 3, pageSize: 75 })
  );
  const publish = app.backend.hold('ApplyWorkspaceCommand');
  try {
    await requestSource();
    const early = app.backend.calls('AcceptClusterTabTransfer').length;
    await act(async () => publish());
    await app.settle();
    expect(early).toBe(0);
    const [[, , handoff]] = app.backend.calls('AcceptClusterTabTransfer');
    expect(handoff.tableRevision).toBe(1);
    expect(JSON.parse(handoff.viewState).tables[key].pageSize).toBe(75);
  } finally {
    unregister();
  }
});

it('refuses a dirty source without staging the destination', async () => {
  await start({ extra: <UnsavedApiPanel /> });

  await requestSource();

  expect(app.backend.calls('FailClusterTabTransfer')).toEqual([[app.windowName, 'move-1']]);
  expect(app.backend.calls('AcceptClusterTabTransfer')).toEqual([]);
  expect(windowFrozen()).toBe(false);
  // The user is told why.
  expect(
    app.errors.take((record) => record.kinds.includes('warning')).map(({ kinds }) => kinds)
  ).toEqual([['warning']]);
});

it.each([
  ['source', requestSource],
  ['target', () => insertTarget()],
] as const)(
  'refuses the %s handoff if a newer layout fails during a successful retry',
  async (_role, begin) => {
    await start({ openApi: false });
    const key = await tableKey();
    const rejected = new Error('layout rejected');
    const rejectLayout = () =>
      app.backend.answer('ApplyWorkspaceCommand', (_, edit) => {
        if (edit.tables) {
          throw rejected;
        }
        return edit.sequence;
      });
    rejectLayout();
    await act(async () => savePersistedState(key, { version: 3, pageSize: 25 }));
    await app.settle();
    expect(app.errors.take((record) => record.error === rejected)).toHaveLength(1);

    app.backend.answer('ApplyWorkspaceCommand', (_, edit) => edit.sequence);
    const retry = app.backend.hold('ApplyWorkspaceCommand');
    await begin();
    const unregister = registerPendingGridTableSave(key, () =>
      savePersistedState(key, { version: 3, pageSize: 75 })
    );
    try {
      rejectLayout();
      await act(async () => retry());
      await app.settle();
      expect(app.errors.take((record) => record.error === rejected).length).toBeGreaterThan(0);
      const layouts = app.backend
        .calls('ApplyWorkspaceCommand')
        .flatMap(([, edit]) => edit.tables ?? [])
        .map(({ entries }) => JSON.parse(entries)[key]?.pageSize);
      expect(layouts).toEqual([25, 25, 75]);
      expect(app.backend.calls('AcceptClusterTabTransfer')).toHaveLength(0);
      expect(app.backend.calls('AcknowledgeClusterTabTransfer')).toHaveLength(0);
      expect(app.backend.calls('FailClusterTabTransfer')).toEqual([[app.windowName, 'move-1']]);
    } finally {
      unregister();
    }
  }
);

it.each([
  ['source', requestSource],
  ['insert', () => insertTarget()],
] as const)('rejects a %s transfer while the renderer is closing', async (role, transfer) => {
  await start();
  const publish = app.backend.hold('ApplyWorkspaceCommand');
  await rearrange();
  await emit('workspace-window:close-requested', { windowName: app.windowName });

  await transfer();

  expect(app.backend.calls('FailClusterTabTransfer')).toEqual([[app.windowName, 'move-1']]);
  expect(app.backend.calls('AcceptClusterTabTransfer')).toEqual([]);
  expect(app.backend.calls('AcknowledgeClusterTabTransfer')).toEqual([]);
  // A refused source tells the user its panels are busy; a target just refuses.
  expect(
    app.errors.take((record) => record.kinds.includes('warning')).map(({ kinds }) => kinds)
  ).toEqual(role === 'source' ? [['warning']] : []);
  await act(async () => publish());
  await app.settle();
});

it('reuses existing destination navigation and acknowledges only after publication', async () => {
  await start();
  const before = workspaceViews.getNavigation(production.clusterId);
  const publish = app.backend.hold('ApplyWorkspaceCommand');
  await rearrange();

  await insertTarget({ targetAlreadyOpen: true });

  expect(app.backend.calls('AcknowledgeClusterTabTransfer')).toEqual([]);
  await act(async () => publish());
  await app.settle();
  expect(app.backend.calls('AcknowledgeClusterTabTransfer')).toEqual([[app.windowName, 'move-1']]);
  expect(workspaceViews.getNavigation(production.clusterId)).toEqual(before);
  expect(view.owners().namespace.selectedNamespace).not.toBe('payments');
});

it.each(['empty', 'ascending', 'reset'] as const)(
  'recovers the existing destination’s untouched %s layout after a peer changes shared defaults',
  async (initial) => {
    let table: ReturnType<typeof useGridTablePersistence> | undefined;
    function Nodes() {
      table = useGridTablePersistence({
        clusterIdentity: production.clusterId,
        viewId: 'cluster-nodes',
        isNamespaceScoped: false,
        columns: [{ key: 'name', header: 'Name', sortable: true, render: () => null }],
      });
      return null;
    }
    const original = initial === 'empty' ? undefined : 'asc';
    let shared = original;
    app.backend.answer('GetGridTablePersistence', async () => {
      const key = await tableKey('cluster-nodes');
      return shared ? { [key]: { version: 3, sort: { key: 'name', direction: shared } } } : {};
    });
    await start({ openApi: false, extra: <Nodes /> });
    const key = await tableKey('cluster-nodes');
    expect(table?.hydrated).toBe(true);
    expect(table?.sortConfig?.direction).toBe(original);
    shared = 'desc';
    const save = app.backend.hold('ApplyWorkspaceCommand');
    const tableRevision = initial === 'reset' ? 1 : 0;
    const transfer = {
      request: targetRequest(),
      snapshot: { ...snapshot({ [key]: { version: 3, pageSize: 75 } }), tableRevision },
      groups: [],
      targetAlreadyOpen: true,
    };
    await emit('cluster-tab-transfer:insert', transfer);
    const early = app.backend.calls('AcknowledgeClusterTabTransfer').length;
    const checkpoint = app.backend
      .calls('ApplyWorkspaceCommand')
      .filter(([, edit]) => edit.tables)
      .pop()?.[1];
    await act(async () => save());
    await app.settle();
    expect(early).toBe(0);
    expect(checkpoint?.tableRevision).toBe(tableRevision);
    expect(app.backend.calls('AcknowledgeClusterTabTransfer')).toEqual([
      [app.windowName, 'move-1'],
    ]);
    await emit('cluster-tab-transfer:committed', transfer);
    view.unmount();
    resetGridTablePersistenceCacheForTesting();
    const tables = checkpoint?.tables;
    app.backend.answer('GetNativeWindowDescriptor', (windowName) => ({
      schemaVersion: 1,
      role: panelwindow.NativeRole.NativeRoleWorkspace,
      workspace: {
        windowName,
        state: {
          revision: 2,
          clusterIds: [production.clusterId],
          panels: [],
          tables,
          tableRevision,
        },
      },
    }));
    await app.mountApp(<Nodes />);
    expect(table?.hydrated).toBe(true);
    expect(table?.sortConfig?.direction).toBe(initial === 'reset' ? undefined : original);
    expect(loadPersistedState(key)?.pageSize).toBeUndefined();
    expect(app.backend.calls('SetGridTablePersistence')).toHaveLength(0);
    expect(app.backend.calls('DeleteGridTablePersistence')).toHaveLength(0);
  }
);

it.each([
  ['source', requestSource, sourceRequest],
  ['target', () => insertTarget(), targetRequest],
] as const)(
  'does not resume a cancelled %s transfer when publication finishes',
  async (_role, begin, request) => {
    await start();
    const publish = app.backend.hold('ApplyWorkspaceCommand');
    await rearrange();
    await begin();
    expect(windowFrozen()).toBe(true);
    await emit('cluster-tab-transfer:failed', {
      request: request(),
      groups: [],
      targetAlreadyOpen: true,
    });
    expect(windowFrozen()).toBe(false);
    await act(async () => publish());
    await app.settle();
    await begin();
    expect(windowFrozen()).toBe(false);
    expect(app.backend.calls('AcceptClusterTabTransfer')).toHaveLength(0);
    expect(app.backend.calls('AcknowledgeClusterTabTransfer')).toHaveLength(0);
    expect(app.backend.calls('FailClusterTabTransfer')).toHaveLength(0);
  }
);

it('restores the source navigation when the destination tab is new', async () => {
  await start({ openApi: false });

  await insertTarget({ targetAlreadyOpen: false });

  expect(workspaceViews.getNavigation(production.clusterId)).toEqual(
    expect.objectContaining(navigation)
  );
  expect(view.owners().namespace.selectedNamespace).toBe('payments');
  expect(app.backend.calls('AcknowledgeClusterTabTransfer')).toEqual([[app.windowName, 'move-1']]);
});

it.each(['restored', 'explicitly opened'])(
  'refreshes and checkpoints a %s tab when a paused transfer leaves Global',
  async (origin) => {
    if (origin === 'restored') {
      app.preferences({ autoRefreshEnabled: false });
    } else {
      app.backend.answer('GetNativeWindowDescriptor', (windowName) => ({
        schemaVersion: 1,
        role: panelwindow.NativeRole.NativeRoleWorkspace,
        workspace: {
          windowName,
          state: {
            revision: 1,
            clusterIds: [production.clusterId],
            openedClusterId: production.clusterId,
            panels: [],
          },
        },
      }));
    }
    await start({ openApi: false });
    if (origin === 'restored') {
      expect(app.snapshots.reads('namespaces')).toHaveLength(0);
    } else {
      expect(view.owners().namespace.namespaces.map(({ name }) => name)).toContain('payments');
    }
    const peer = app.cluster({ name: 'dev', context: 'peer' });
    app.namespaces(peer, ['default']);
    app.startScreen(peer);
    await act(async () => view.owners().kubeconfig.loadKubeconfigs(true));
    await act(async () => setAutoRefresh(false));
    await act(async () => view.owners().viewState?.navigateToGlobal());
    await app.settle();
    expect(view.owners().viewState?.viewType).toBe('global');
    expect(view.owners().kubeconfig.selectedClusterId).toBe(production.clusterId);
    app.snapshots.clearReads();
    app.namespaces(production, ['payments', 'incoming']);
    await insertTarget();
    expect(app.backend.calls('AcknowledgeClusterTabTransfer')).toEqual([
      [app.windowName, 'move-1'],
    ]);
    expect(view.owners().viewState?.viewType).toBe('overview');
    const routes = app.backend
      .calls('ApplyWorkspaceCommand')
      .flatMap(([, edit]) => (edit.views ? [edit.views] : []));
    expect(routes[routes.length - 1]).toMatchObject({
      activeClusterId: production.clusterId,
      workspace: 'cluster',
    });
    await emit('cluster-tab-transfer:committed', {
      request: targetRequest(),
      snapshot: snapshot(),
      groups: [],
      targetAlreadyOpen: true,
    });
    expect(view.owners().namespace.namespaces.map(({ name }) => name)).toContain('incoming');
    for (const domain of ['namespaces', 'namespace-metrics', 'catalog'] as const) {
      const reads = app.snapshots.reads(domain);
      expect(reads.map(({ scope }) => parseRefreshScope(domain, scope).clusterId)).toEqual([
        production.clusterId,
      ]);
    }
    expect(app.streams.active()).toEqual([]);
  }
);

it.each(['normal', 'reset before insert', 'reset during admission'])(
  'waits for membership and honors layout resets before acknowledging a transferred view (%s)',
  async (timing) => {
    await start({ openApi: false });
    // The backend stages the incoming cluster after this renderer hydrated.
    production = app.cluster({ name: 'dev', context: 'incoming' });
    app.namespaces(production, ['payments']);
    app.startScreen(production);
    const key = await tableKey();
    const tables = { [key]: { version: 3, pageSize: 75 } };
    const admit = app.backend.hold('GetClusterWorkspaceStateForWindow');
    const reset = async () => {
      await act(async () => app.events.emit('settings:views-reset', 1));
      await app.settle();
    };
    if (timing === 'reset before insert') {
      await reset();
    }
    await emit('cluster-tab-transfer:insert', {
      request: targetRequest(),
      snapshot: snapshot(tables),
      groups: [],
      targetAlreadyOpen: false,
    });
    if (timing === 'reset during admission') {
      await reset();
    }
    const beforeAdmission = loadPersistedState(key);
    const publish = app.backend.hold('ApplyWorkspaceCommand');
    await act(async () => admit());
    await app.settle();
    const earlyAcknowledgments = app.backend.calls('AcknowledgeClusterTabTransfer').length;
    await act(async () => publish());
    await app.settle();
    expect(beforeAdmission).toBeNull();
    expect(earlyAcknowledgments).toBe(0);
    expect(app.backend.calls('AcknowledgeClusterTabTransfer')).toEqual([
      [app.windowName, 'move-1'],
    ]);
    const checkpoints = app.backend
      .calls('ApplyWorkspaceCommand')
      .flatMap(([, edit]) => edit.tables ?? [])
      .filter((item) => item.clusterId === production.clusterId);
    if (timing === 'normal') {
      expect(JSON.parse(requireValue(checkpoints[0], 'transferred table layout').entries)).toEqual(
        tables
      );
    } else {
      expect(loadPersistedState(key)).toBeNull();
      for (const checkpoint of checkpoints) {
        expect(JSON.parse(checkpoint.entries)[key]).toBeUndefined();
      }
      await act(async () => savePersistedState(key, { version: 3, pageSize: 100 }));
      await app.settle();
      const updated = app.backend
        .calls('ApplyWorkspaceCommand')
        .filter(([, edit]) => edit.tables)
        .pop()?.[1];
      expect(updated?.tableRevision).toBe(1);
      const table = updated?.tables?.find((item) => item.clusterId === production.clusterId);
      expect(JSON.parse(requireValue(table, 'post-reset layout').entries)[key]).toEqual({
        version: 3,
        pageSize: 100,
      });
    }
  }
);

it.each(['cancel', 'reset then cancel'])(
  'discards provisional layouts when a failed transfer target reopens the cluster (%s)',
  async (timing) => {
    await start({ openApi: false });
    const original = production;
    production = app.cluster({ name: 'dev', context: 'incoming' });
    app.namespaces(production, ['payments']);
    app.startScreen(production);
    const key = await tableKey();
    await act(async () => savePersistedState(key, { version: 3, pageSize: 25 }));
    await app.settle();
    const acknowledge = app.backend.hold('AcknowledgeClusterTabTransfer');
    const transfer = {
      request: targetRequest(),
      snapshot: snapshot({ [key]: { version: 3, pageSize: 75 } }),
      groups: [],
      targetAlreadyOpen: false,
    };
    await emit('cluster-tab-transfer:insert', transfer);
    expect(app.backend.calls('AcknowledgeClusterTabTransfer')).toHaveLength(1);
    expect(loadPersistedState(key)?.pageSize).toBe(75);
    if (timing === 'reset then cancel') {
      await act(async () => app.events.emit('settings:views-reset', 1));
      await app.settle();
    }
    app.backend.answer('GetClusterWorkspaceStateForWindow', () => ({
      selectedKubeconfigs: [original.selection],
      visibleClusterId: original.clusterId,
      clusters: {},
    }));
    await emit('cluster-tab-transfer:failed', transfer);
    await act(async () => acknowledge());
    await app.settle();
    expect(view.owners().kubeconfig.selectedClusterIds).toEqual([original.clusterId]);
    await act(async () => view.owners().kubeconfig.openKubeconfig(production.selection));
    await app.settle();
    expect(view.owners().kubeconfig.selectedClusterId).toBe(production.clusterId);
    expect(loadPersistedState(key)?.pageSize).toBe(timing === 'cancel' ? 25 : undefined);
  }
);

it('acknowledges once the directory-listed panels are mounted, without mounting them itself', async () => {
  await start({ openApi: false });
  const tab = objectPanelTabSnapshot(apiPanelId(), apiRef(), 'yaml');
  const group: panelwindow.WorkspaceGroup = {
    clusterId: production.clusterId,
    groupId: 'bottom',
    tabs: [tab],
    activePanelId: tab.panelId,
  };

  await insertTarget({ targetAlreadyOpen: true, groups: [group] });

  expect(windowFrozen()).toBe(true);
  // The panel projection, not the coordinator, mounts the copies.
  expect(view.owners().objectPanels.openPanels.has(apiPanelId())).toBe(false);
  expect(app.backend.calls('AcknowledgeClusterTabTransfer')).toEqual([]);

  // The directory lists the panels moving with the view, targeted at this view.
  const placement = (windowName: string) => ({
    kind: panelwindow.PanelLocationKind.PanelLocationDocked,
    windowName,
    groupId: 'bottom',
    index: 0,
    active: true,
  });
  app.backend.answer('GetPanelWorkspace', () => ({
    revision: 2,
    panels: [
      {
        tab,
        location: placement('workspace-2'),
        transfer: { transferId: 'move-1', view: true, target: placement(app.windowName) },
      },
    ],
  }));
  await emit('panel-workspace:changed', { clusterId: production.clusterId });

  expect(view.owners().objectPanels.openPanels.has(apiPanelId())).toBe(true);
  expect(app.backend.calls('AcknowledgeClusterTabTransfer')).toEqual([[app.windowName, 'move-1']]);

  // The move fails: the target drops its copies and accepts input again.
  await emit('cluster-tab-transfer:failed', {
    request: targetRequest(),
    snapshot: snapshot(),
    groups: [group],
    targetAlreadyOpen: true,
  });

  expect(view.owners().objectPanels.openPanels.has(apiPanelId())).toBe(false);
  expect(windowFrozen()).toBe(false);
});
