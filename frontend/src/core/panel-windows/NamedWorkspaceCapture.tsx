import { useCallback } from 'react';
import { getWindowIdentity } from '@/core/desktop-runtime';
import { resolveNavigationWorkspace } from '@/core/navigation/workspaceViews';
import { GLOBAL_TABLE_OWNERS } from '@/modules/global/globalTableOwner';
import { captureClusterTableState } from '@/shared/components/tables/persistence/gridTablePersistence';
import { useDockablePanelContext } from '@/ui/dockable';
import { captureClusterViewState } from './captureClusterViewState';
import { type CapturedView, useNamedWorkspaceCapture } from './useNamedWorkspaceCapture';
import { usePanelWorkspaceSync } from './WorkspacePanelSync';
import { captureWorkspaceCheckpoint } from './workspaceCheckpoint';

async function captureGlobalTables() {
  const snapshots = await Promise.all(
    Object.values(GLOBAL_TABLE_OWNERS).map(({ identity }) => captureClusterTableState(identity))
  );
  return Object.assign({}, ...snapshots);
}

export function NamedWorkspaceCapture() {
  const { getClusterGroupLayout } = useDockablePanelContext();
  const sync = usePanelWorkspaceSync();
  const capture = useCallback(async (): Promise<CapturedView> => {
    await sync.flush();
    const { cursor, snapshot, clusterIds } = captureWorkspaceCheckpoint();
    const selectedClusterId = snapshot.activeClusterId;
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
  }, [getClusterGroupLayout, sync]);
  useNamedWorkspaceCapture(getWindowIdentity(), capture);
  return null;
}
