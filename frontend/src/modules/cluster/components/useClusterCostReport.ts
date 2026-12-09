import { backend } from '@core/backend-api/models';
import { useClusterWorkspaceSnapshot } from '@core/cluster-workspace/useClusterWorkspace';
import {
  getClusterCostReportState,
  loadClusterCostReport,
  subscribeClusterCostReport,
} from '@core/data-access/clusterCostReports';
import { useCallback, useEffect, useSyncExternalStore } from 'react';

/**
 * One cluster's cost report for the current workspace scope. Mounting asks the
 * store for a report; the store decides whether a recent one can be reused.
 */
export function useClusterCostReport(clusterId: string) {
  const { clusters } = useClusterWorkspaceSnapshot();
  const scopeRevision = clusters.get(clusterId)?.scopeRevision ?? 0;
  const subscribe = useCallback(
    (onChange: () => void) => subscribeClusterCostReport(clusterId, onChange),
    [clusterId]
  );
  const snapshot = useCallback(
    () => getClusterCostReportState(clusterId, scopeRevision),
    [clusterId, scopeRevision]
  );
  const state = useSyncExternalStore(subscribe, snapshot);
  useEffect(() => {
    const ready =
      snapshot().report?.status === backend.ClusterCostReportStatus.ClusterCostReportStatusReady;
    void loadClusterCostReport(clusterId, scopeRevision, ready ? 'foreground' : 'startup');
  }, [clusterId, scopeRevision, snapshot]);
  const refresh = useCallback(
    () => void loadClusterCostReport(clusterId, scopeRevision, 'user'),
    [clusterId, scopeRevision]
  );
  return { state, refresh };
}
