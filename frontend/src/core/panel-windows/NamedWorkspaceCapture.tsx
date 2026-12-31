import { useCallback } from 'react';
import { getWindowIdentity } from '@/core/desktop-runtime';
import { resolveNavigationWorkspace, workspaceViews } from '@/core/navigation/workspaceViews';
import { getClusterTabOrder, mergeClusterTabOrder } from '@/core/persistence/clusterTabOrder';
import { GLOBAL_TABLE_OWNERS } from '@/modules/global/globalTableOwner';
import { useKubeconfig } from '@/modules/kubernetes/config/KubeconfigContext';
import { captureClusterTableState } from '@/shared/components/tables/persistence/gridTablePersistence';
import { useDockablePanelContext } from '@/ui/dockable';
import { captureClusterViewState } from './captureClusterViewState';
import { type CapturedView, useNamedWorkspaceCapture } from './useNamedWorkspaceCapture';
import { usePanelWorkspaceSync } from './WorkspacePanelSync';
import { workspaceCursor } from './workspaceCheckpoint';

async function captureGlobalTables() {
  const snapshots = await Promise.all(
    Object.values(GLOBAL_TABLE_OWNERS).map(({ identity }) => captureClusterTableState(identity))
  );
  return Object.assign({}, ...snapshots);
}

export function NamedWorkspaceCapture() {
  const { selectedKubeconfigs, selectedClusterId, getClusterMeta } = useKubeconfig();
  const { getClusterGroupLayout } = useDockablePanelContext();
  const sync = usePanelWorkspaceSync();
  const capture = useCallback(async (): Promise<CapturedView> => {
    await sync.flush();
    const cursor = workspaceCursor();
    const snapshot = workspaceViews.getSnapshot();
    const ordered = mergeClusterTabOrder(selectedKubeconfigs, getClusterTabOrder());
    const clusterIds = ordered.map((selection) => getClusterMeta(selection).id);
    const clusterTabs = await Promise.all(
      clusterIds.map(async (clusterId) => ({
        clusterId,
        viewState: await captureClusterViewState(clusterId, snapshot),
      }))
    );
    const dockedGroups = clusterIds.flatMap((clusterId) =>
      sync.groupsForCluster(clusterId).map((group) => {
        const dock = group.groupId === 'bottom' ? 'bottom' : 'right';
        const layout = getClusterGroupLayout(clusterId, dock);
        const size = dock === 'bottom' ? layout.bottomSize : layout.rightSize;
        return { group, ...size, maximized: layout.isMaximized };
      })
    );
    const globalView =
      resolveNavigationWorkspace(snapshot.workspace, clusterIds.length) === 'global'
        ? { view: snapshot.activeGlobalView, tables: await captureGlobalTables() }
        : undefined;
    return { view: { selectedClusterId, clusterTabs, dockedGroups, globalView }, cursor };
  }, [getClusterGroupLayout, getClusterMeta, selectedClusterId, selectedKubeconfigs, sync]);
  useNamedWorkspaceCapture(getWindowIdentity(), capture);
  return null;
}
