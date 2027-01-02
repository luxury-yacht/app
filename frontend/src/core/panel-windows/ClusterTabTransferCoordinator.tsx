import { useCallback, useEffect, useRef, useState } from 'react';
import type { panelwindow } from '@/core/backend-api/models';
import { getWindowIdentity } from '@/core/desktop-runtime';
import { workspaceViews } from '@/core/navigation/workspaceViews';
import { getClusterTabOrder, setClusterTabOrder } from '@/core/persistence/clusterTabOrder';
import { useKubeconfig } from '@/modules/kubernetes/config/KubeconfigContext';
import {
  checkpointClusterTableState,
  currentTableRevision,
  restoreClusterTableState,
} from '@/shared/components/tables/persistence/gridTablePersistence';
import { discardWindowGridTableState } from '@/shared/components/tables/persistence/gridTablePersistenceReset';
import { useDockablePanelContext } from '@/ui/dockable';
import { reportOperationalError } from '@/utils/errorHandler';
import { captureClusterViewState } from './captureClusterViewState';
import { type ClusterViewState, decodeClusterViewState } from './clusterViewState';
import {
  acceptClusterTabTransfer,
  acknowledgeClusterTabTransfer,
  failClusterTabTransfer,
  onClusterTabTransferCommitted,
  onClusterTabTransferFailed,
  onClusterTabTransferInsert,
  onClusterTabTransferRequested,
} from './index';
import { usePanelLifecycleGuardRegistry } from './panelLifecycleGuards';
import { workspaceGroupsMounted } from './tabTransfer';
import { useActivateCluster } from './useActivateCluster';
import { useFocusPanelBlocker } from './useFocusPanelBlocker';
import { useRemoveWorkspacePanels } from './useRemoveWorkspacePanels';
import { usePanelWorkspaceSync } from './WorkspacePanelSync';
import { flushWorkspace } from './workspaceCheckpoint';

type PendingTarget = {
  event: panelwindow.ClusterTabTransferEvent;
  state: ClusterViewState;
  phase: 'pending' | 'restoring' | 'mounted' | 'acknowledging';
  layouts: AbortController;
};
const panelIds = (groups: panelwindow.WorkspaceGroup[]) =>
  groups.flatMap((group) => (group.tabs ?? []).map((tab) => tab.panelId));

export function ClusterTabTransferCoordinator() {
  const windowName = getWindowIdentity();
  const sync = usePanelWorkspaceSync();
  const guards = usePanelLifecycleGuardRegistry();
  const {
    selectedClusterIds,
    selectedClusterId,
    selectedKubeconfigs,
    getClusterMeta,
    loadKubeconfigs,
  } = useKubeconfig();
  const { tabGroups } = useDockablePanelContext();
  const removeWorkspacePanels = useRemoveWorkspacePanels();
  const focusPanelBlocker = useFocusPanelBlocker();
  const activateTargetCluster = useActivateCluster();
  const pending = useRef(new Map<string, PendingTarget>());
  // A timeout can settle either endpoint while publication or capture is in flight.
  const finished = useRef(new Set<string>());
  const [revision, setRevision] = useState(0);
  const report = useCallback(
    (error: unknown, action: string) =>
      reportOperationalError(error, { source: 'ClusterTabTransferCoordinator', action }),
    []
  );
  const fail = useCallback(
    async (id: string, error?: unknown) => {
      if (finished.current.has(id)) {
        return;
      }
      if (error) {
        report(error, 'transfer-cluster-view');
      }
      try {
        await failClusterTabTransfer(windowName, id);
      } catch (error_) {
        report(error_, 'cancel-cluster-view-transfer');
      }
    },
    [windowName, report]
  );

  useEffect(
    () =>
      onClusterTabTransferRequested(({ request }) => {
        if (request.sourceWindowName !== windowName || finished.current.has(request.transferId)) {
          return;
        }
        const groups = sync.groupsForCluster(request.clusterId);
        const ids = panelIds(groups);
        const blocker = guards.firstBlocker(ids);
        if (guards.isFrozen() || !selectedClusterIds.includes(request.clusterId) || blocker) {
          if (blocker) {
            focusPanelBlocker(blocker);
          }
          void fail(request.transferId);
          return;
        }
        guards.freeze(request.transferId, ids);
        const accept = async () => {
          // Close intents queue with publications; land them before the
          // directory decides which docked panels travel with the view.
          await sync.flush();
          const tableRevision = currentTableRevision();
          const viewState = await captureClusterViewState(request.clusterId);
          if (finished.current.has(request.transferId)) {
            return;
          }
          await acceptClusterTabTransfer(windowName, request.transferId, {
            schemaVersion: 1,
            tableRevision,
            viewState: JSON.stringify(viewState),
          });
        };
        void accept().catch((error) => fail(request.transferId, error));
      }),
    [windowName, sync, guards, selectedClusterIds, fail, focusPanelBlocker]
  );

  useEffect(
    () =>
      onClusterTabTransferInsert((event) => {
        const { request, snapshot } = event;
        if (request.targetWindowName !== windowName || finished.current.has(request.transferId)) {
          return;
        }
        if (guards.isFrozen(request.transferId)) {
          void fail(request.transferId);
          return;
        }
        // The panel projection mounts these groups from directory reads.
        guards.freeze(request.transferId, panelIds(event.groups ?? []));
        const prepare = async () => {
          const state = decodeClusterViewState(snapshot.viewState, request.clusterId);
          await loadKubeconfigs(true);
          if (finished.current.has(request.transferId)) {
            return;
          }
          discardWindowGridTableState(snapshot.tableRevision ?? 0);
          pending.current.set(request.transferId, {
            event,
            state,
            phase: event.targetAlreadyOpen ? 'mounted' : 'pending',
            layouts: new AbortController(),
          });
          setRevision((value) => value + 1);
        };
        void prepare().catch((error) => fail(request.transferId, error));
      }),
    [windowName, guards, loadKubeconfigs, fail]
  );

  const restoreTargetView = useCallback(
    async (target: PendingTarget) => {
      const { request } = target.event;
      // The window writer can checkpoint only a confirmed member's layouts.
      // Restore them before activating the tab and mounting its tables.
      target.phase = 'restoring';
      const tableRevision = target.event.snapshot.tableRevision ?? 0;
      await restoreClusterTableState(
        request.clusterId,
        target.state.tables,
        tableRevision,
        target.layouts.signal
      );
      if (pending.current.get(request.transferId) !== target) {
        return;
      }
      workspaceViews.restoreTab(target.state);
      const selection = selectedKubeconfigs.find(
        (value) => getClusterMeta(value).id === request.clusterId
      );
      if (selection) {
        const order = getClusterTabOrder().filter((value) => value !== selection);
        order.splice(Math.min(request.targetIndex, order.length), 0, selection);
        setClusterTabOrder(order);
      }
      target.phase = 'mounted';
      setRevision((value) => value + 1);
    },
    [selectedKubeconfigs, getClusterMeta]
  );

  const acknowledgeTarget = useCallback(
    async (target: PendingTarget) => {
      const { request, groups } = target.event;
      if (!workspaceGroupsMounted(groups ?? [], sync.groupsForCluster(request.clusterId))) {
        return;
      }
      target.phase = 'acknowledging';
      await sync.flush();
      if (target.event.targetAlreadyOpen) {
        await checkpointClusterTableState(request.clusterId, target.layouts.signal);
        await flushWorkspace();
      }
      if (pending.current.get(request.transferId) === target) {
        await acknowledgeClusterTabTransfer(windowName, request.transferId);
      }
    },
    [sync, windowName]
  );

  const advanceTarget = useCallback(
    (target: PendingTarget) => {
      const { request } = target.event;
      if (!selectedClusterIds.includes(request.clusterId)) {
        return;
      }
      if (target.phase === 'pending') {
        void restoreTargetView(target).catch((error) => fail(request.transferId, error));
        return;
      }
      if (target.phase !== 'mounted') {
        return;
      }
      // Returning from Global is a foreground visit even for the selected tab.
      if (
        workspaceViews.getSnapshot().workspace === 'global' ||
        selectedClusterId !== request.clusterId
      ) {
        workspaceViews.activateCluster();
        activateTargetCluster(request.clusterId);
      }
      if (selectedClusterId === request.clusterId) {
        void acknowledgeTarget(target).catch((error) => fail(request.transferId, error));
      }
    },
    [
      selectedClusterIds,
      selectedClusterId,
      restoreTargetView,
      acknowledgeTarget,
      fail,
      activateTargetCluster,
    ]
  );

  useEffect(() => {
    void revision;
    void tabGroups;
    // Finish one reconstruction before changing the active cluster for another.
    const target = pending.current.values().next().value;
    if (target) {
      advanceTarget(target);
    }
  }, [revision, tabGroups, advanceTarget]);

  const settle = useCallback(
    (event: panelwindow.ClusterTabTransferEvent, committed: boolean) => {
      const { request, groups } = event;
      if (request.sourceWindowName !== windowName && request.targetWindowName !== windowName) {
        return;
      }
      const target = pending.current.get(request.transferId);
      pending.current.delete(request.transferId);
      finished.current.add(request.transferId);
      if (!committed) {
        target?.layouts.abort();
      }
      if ((committed && request.sourceWindowName === windowName) || (!committed && target)) {
        removeWorkspacePanels(request.clusterId, panelIds(groups ?? []));
      }
      void loadKubeconfigs(true)
        .catch((error) => report(error, 'refresh-cluster-views'))
        .finally(() => guards.releaseTransfer(request.transferId));
      setRevision((value) => value + 1);
    },
    [windowName, removeWorkspacePanels, loadKubeconfigs, report, guards]
  );
  useEffect(() => onClusterTabTransferCommitted((event) => settle(event, true)), [settle]);
  useEffect(() => onClusterTabTransferFailed((event) => settle(event, false)), [settle]);
  return null;
}
