import { clusterView, workspaceViews } from '@/core/navigation/workspaceViews';
import { captureClusterTableState } from '@/shared/components/tables/persistence/gridTablePersistence';
import type { ClusterViewState } from './clusterViewState';

export async function captureClusterViewState(
  clusterId: string,
  snapshot = workspaceViews.getSnapshot()
): Promise<ClusterViewState> {
  return {
    clusterId,
    ...clusterView(snapshot, clusterId),
    tables: await captureClusterTableState(clusterId),
  };
}
