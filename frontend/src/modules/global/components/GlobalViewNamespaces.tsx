import {
  useClusterNameResolver,
  useClusterWorkspaceSnapshot,
} from '@core/cluster-workspace/useClusterWorkspace';
import { useClusterLifecycle } from '@core/contexts/ClusterLifecycleContext';
import { useSidebarState } from '@core/contexts/SidebarStateContext';
import { useViewState } from '@core/contexts/ViewStateContext';
import NamespaceSummaryTable, {
  type NamespaceTableRow,
  projectNamespaceSummary,
} from '@modules/cluster/components/NamespaceSummaryTable';
import { useKubeconfig } from '@modules/kubernetes/config/KubeconfigContext';
import {
  isNamespaceRefreshAvailable,
  useNamespace,
  useNamespaceMetricStatesByScope,
  useNamespaceStatesByScope,
} from '@modules/namespace/contexts/NamespaceContext';
import { joinNamespaceMetrics } from '@modules/namespace/contexts/namespaceMetrics';
import type { GridTablePartialData } from '@shared/components/tables/GridTable.types';
import { DEFAULT_GRID_TABLE_FILTER_STATE } from '@shared/components/tables/gridTableFilterState';
import { requestGridTableFilters } from '@shared/components/tables/hooks/gridTableFilterRequest';
import type { ClusterObjectReference } from '@shared/utils/objectIdentity';
import React, { useCallback, useMemo } from 'react';
import { useScopedRefreshDomainLifecycle } from '@/core/data-access';
import {
  isPermissionDenied,
  localFailure,
  permissionDeniedFailure,
  type RefreshFailure,
} from '@/core/refresh/refreshFailure';
import { buildClusterRefreshScope } from '@/core/refresh/scopeSelector';
import type {
  NamespaceMetricsSnapshotPayload,
  NamespaceSnapshotPayload,
} from '@/core/refresh/types';
import { GLOBAL_TABLE_OWNERS } from '../globalTableOwner';

interface GlobalNamespaceTarget {
  clusterId: string;
  clusterName: string;
  selection: string;
}

const missingClusters = (missing: number, total: number): GridTablePartialData | null =>
  missing > 0
    ? {
        summary: `${missing} of ${total} clusters not shown`,
        reasons: [`Showing namespace data from ${total - missing} of ${total} clusters.`],
      }
    : null;

const attentionKindsBySignal = {
  unhealthy: ['Pod', 'Deployment', 'StatefulSet', 'DaemonSet', 'Job', 'CronJob'],
  warnings: ['Event'],
} as const;

const NamespaceMetricsOwner = ({ scope }: { scope: string }) => {
  useScopedRefreshDomainLifecycle({
    domain: 'namespace-metrics',
    scope,
    enabled: true,
    preserveState: true,
    fetchOnEnable: 'foreground',
  });
  return null;
};

const GlobalViewNamespaces: React.FC = () => {
  const { selectedKubeconfigs, getClusterMeta, setActiveKubeconfig } = useKubeconfig();
  const resolveClusterName = useClusterNameResolver();
  const { clusters } = useClusterWorkspaceSnapshot();
  const { getClusterState } = useClusterLifecycle();
  const { setSelectedNamespace } = useNamespace();
  const namespaceStatesByScope = useNamespaceStatesByScope();
  const namespaceMetricStatesByScope = useNamespaceMetricStatesByScope();
  const { setClusterNavigationTarget, activateClusterWorkspace } = useViewState();
  const { setSidebarSelectionForCluster } = useSidebarState();

  const targets = useMemo<GlobalNamespaceTarget[]>(
    () =>
      selectedKubeconfigs.flatMap((selection) => {
        const { id: clusterId } = getClusterMeta(selection);
        return clusterId
          ? [{ clusterId, clusterName: resolveClusterName(clusterId) ?? clusterId, selection }]
          : [];
      }),
    [getClusterMeta, resolveClusterName, selectedKubeconfigs]
  );

  const denied = targets.some((target) => {
    const state = namespaceStatesByScope[buildClusterRefreshScope('namespaces', target.clusterId)];
    return state?.permissionDenied || isPermissionDenied(state?.error);
  });

  const metricScopes = useMemo(
    () =>
      targets
        .filter((target) => {
          if (!isNamespaceRefreshAvailable(getClusterState(target.clusterId))) {
            return false;
          }
          const data = namespaceStatesByScope[
            buildClusterRefreshScope('namespaces', target.clusterId)
          ]?.data as NamespaceSnapshotPayload | null | undefined;
          return data?.clusterId === target.clusterId;
        })
        .map((target) => buildClusterRefreshScope('namespace-metrics', target.clusterId)),
    [getClusterState, namespaceStatesByScope, targets]
  );

  const resolvedTargets = useMemo(
    () =>
      targets.flatMap((target) => {
        const state =
          namespaceStatesByScope[buildClusterRefreshScope('namespaces', target.clusterId)];
        const data = state?.data as NamespaceSnapshotPayload | null | undefined;
        if (!data || data.clusterId !== target.clusterId) {
          return [];
        }
        return [{ target, data }];
      }),
    [namespaceStatesByScope, targets]
  );

  const rows = useMemo<NamespaceTableRow[]>(
    () =>
      resolvedTargets.flatMap(({ target, data }) => {
        const metrics = namespaceMetricStatesByScope[
          buildClusterRefreshScope('namespace-metrics', target.clusterId)
        ]?.data as NamespaceMetricsSnapshotPayload | null | undefined;
        const clusterPausedAt = clusters.get(target.clusterId)?.pausedAt;
        return joinNamespaceMetrics(data.namespaces ?? [], metrics?.namespaces)
          .filter((namespace) => namespace.ref.clusterId === target.clusterId)
          .map((namespace) => ({
            ...projectNamespaceSummary(namespace, metrics?.metricsState ?? 'unavailable'),
            clusterPausedAt,
          }));
      }),
    [clusters, namespaceMetricStatesByScope, resolvedTargets]
  );

  const targetByClusterId = useMemo(
    () => new Map(targets.map((target) => [target.clusterId, target])),
    [targets]
  );
  const goToNamespace = useCallback(
    (namespace: ClusterObjectReference) => {
      const target = targetByClusterId.get(namespace.clusterId);
      if (!target) {
        return;
      }
      setSelectedNamespace(namespace.name, namespace.clusterId);
      setClusterNavigationTarget(namespace.clusterId, {
        viewType: 'namespace',
        activeNamespaceView: 'workloads',
      });
      setSidebarSelectionForCluster(namespace.clusterId, {
        type: 'namespace',
        value: namespace.name,
      });
      activateClusterWorkspace();
      setActiveKubeconfig(target.selection);
    },
    [
      activateClusterWorkspace,
      setActiveKubeconfig,
      setClusterNavigationTarget,
      setSelectedNamespace,
      setSidebarSelectionForCluster,
      targetByClusterId,
    ]
  );
  const navigateCluster = useCallback(
    (row: NamespaceTableRow) => {
      const target = targetByClusterId.get(row.ref.clusterId);
      if (!target) {
        return;
      }
      setClusterNavigationTarget(row.ref.clusterId, {
        viewType: 'overview',
        activeClusterView: null,
      });
      setSidebarSelectionForCluster(row.ref.clusterId, {
        type: 'overview',
        value: 'overview',
      });
      activateClusterWorkspace();
      setActiveKubeconfig(target.selection);
    },
    [
      activateClusterWorkspace,
      setActiveKubeconfig,
      setClusterNavigationTarget,
      setSidebarSelectionForCluster,
      targetByClusterId,
    ]
  );
  const navigateAttention = useCallback(
    (row: NamespaceTableRow, signal: keyof typeof attentionKindsBySignal) => {
      if (row.scopeStatus) {
        return;
      }
      const target = targetByClusterId.get(row.ref.clusterId);
      if (!target) {
        return;
      }
      requestGridTableFilters({
        clusterId: row.ref.clusterId,
        destinationViewId: 'cluster-attention',
        filters: {
          ...DEFAULT_GRID_TABLE_FILTER_STATE,
          kinds: { mode: 'some', values: [...attentionKindsBySignal[signal]] },
          namespaces: { mode: 'some', values: [row.ref.name] },
        },
      });
      setClusterNavigationTarget(row.ref.clusterId, {
        viewType: 'cluster',
        activeClusterView: 'attention',
      });
      setSidebarSelectionForCluster(row.ref.clusterId, {
        type: 'cluster',
        value: 'cluster',
      });
      activateClusterWorkspace();
      setActiveKubeconfig(target.selection);
    },
    [
      activateClusterWorkspace,
      setActiveKubeconfig,
      setClusterNavigationTarget,
      setSidebarSelectionForCluster,
      targetByClusterId,
    ]
  );

  const pending = targets.some((target) => {
    if (!isNamespaceRefreshAvailable(getClusterState(target.clusterId))) {
      return false;
    }
    const state = namespaceStatesByScope[buildClusterRefreshScope('namespaces', target.clusterId)];
    return (
      !state?.permissionDenied &&
      !state?.data &&
      (state?.status === undefined ||
        state.status === 'idle' ||
        state.status === 'loading' ||
        state.status === 'initialising' ||
        state.status === 'updating')
    );
  });
  const resolvedCount = resolvedTargets.length;
  // A cached page can contain a denied cluster's rows. While another
  // list is still pending, show loading and withhold the whole page.
  const withholdPage = denied && pending && resolvedCount === 0;
  let error: RefreshFailure | null = null;
  if (targets.length > 0 && resolvedCount === 0 && !pending) {
    error = denied
      ? permissionDeniedFailure(null)
      : localFailure('Namespace data is unavailable for all open clusters');
  }
  const isComplete = resolvedCount === targets.length;
  const tableMode = isComplete ? 'Local Complete' : 'Local Partial';
  const partialData = useMemo(
    () => missingClusters(targets.length - resolvedCount, targets.length),
    [resolvedCount, targets.length]
  );
  const tableOwner = GLOBAL_TABLE_OWNERS.namespaces;

  return (
    <div className="global-namespaces">
      {metricScopes.map((scope) => (
        <NamespaceMetricsOwner key={scope} scope={scope} />
      ))}
      <NamespaceSummaryTable
        rows={rows}
        goToNamespace={goToNamespace}
        navigateAttention={navigateAttention}
        navigateCluster={navigateCluster}
        showClusterColumn
        clusterOptions={targets.map(({ clusterId, clusterName }) => ({
          value: clusterId,
          label: clusterName,
        }))}
        clusterIdentity={tableOwner.identity}
        persistenceEnabled={targets.length > 0}
        loading={targets.length > 0 && resolvedCount === 0 && pending}
        loaded={targets.length === 0 || resolvedCount > 0 || !pending}
        error={error}
        blocked={targets.length === 0}
        tableMode={tableMode}
        partialData={partialData}
        cacheKey={
          withholdPage
            ? undefined
            : {
                view: tableOwner.identity,
                clusterIds: targets.map((target) => target.clusterId),
              }
        }
        emptyMessage="No namespaces found across open clusters"
      />
    </div>
  );
};

export default React.memo(GlobalViewNamespaces);
