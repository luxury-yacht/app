import { clusterLabels } from '@modules/kubernetes/config/kubeconfigSelection';
import type { ResourceCalculations } from '@shared/utils/resourceCalculations';
import { formatCpuValue, formatMemoryValue } from '@shared/utils/resourceCalculations';
import type { ClusterLifecycleState } from '@/core/contexts/clusterLifecycleState';
import { shouldSuppressClusterOverviewUnavailableError } from '@/core/refresh/clusterOverviewLifecycle';
import { failureMessage, type RefreshFailure } from '@/core/refresh/refreshFailure';
import type { DomainStatus } from '@/core/refresh/store';
import type { ClusterOverviewMetrics, ClusterOverviewPayload } from '@/core/refresh/types';
import { type ClusterWorkloadUsageKey, clusterWorkloadUsageValue } from '@/core/resource-metrics';
import type { OverviewRestriction } from './ClusterOverviewRestrictionNotice';

const shortClusterName = (clusterContext: string): string => {
  if (!clusterContext || clusterContext === 'Default') {
    return 'default';
  }
  const lastColonIndex = clusterContext.lastIndexOf(':');
  if (lastColonIndex === -1) {
    return clusterContext;
  }
  return clusterContext.substring(lastColonIndex + 1) || 'default';
};

/** The cluster's short name, or its tab's label while another open cluster shares that name. */
export const getClusterContextLabel = (
  clusterContext: string,
  openSelections: readonly string[]
): string => {
  const name = shortClusterName(clusterContext);
  const isShared = openSelections.some(
    (other) => other !== clusterContext && shortClusterName(other) === name
  );
  return (isShared && clusterLabels(openSelections).get(clusterContext)) || name;
};

// The snapshot's value when it belongs to the selected cluster: by the
// payload's own cluster id, or else by the cluster it was hydrated for.
export const selectClusterScopedValue = <T>({
  value,
  payloadClusterId,
  selectedClusterId,
  hydratedClusterId,
}: {
  value: T | null | undefined;
  payloadClusterId: string | undefined;
  selectedClusterId: string | null;
  hydratedClusterId: string | null;
}): T | null => {
  if (!value) {
    return null;
  }

  const normalizedPayloadClusterId = payloadClusterId?.trim() || '';
  if (
    selectedClusterId &&
    normalizedPayloadClusterId &&
    normalizedPayloadClusterId !== selectedClusterId
  ) {
    return null;
  }
  if (!normalizedPayloadClusterId && hydratedClusterId && hydratedClusterId !== selectedClusterId) {
    return null;
  }
  return value;
};

interface OverviewDisplayStateInput {
  overviewData: ClusterOverviewPayload;
  emptyOverview: ClusterOverviewPayload;
  isHydrated: boolean;
  hydratedClusterId: string | null;
  selectedClusterId: string | null;
  isSwitching: boolean;
  domainStatus: DomainStatus;
  domainError: RefreshFailure | null | undefined;
  suppressPassiveLoading: boolean;
  lifecycleState: ClusterLifecycleState | undefined;
}

export interface OverviewDisplayState {
  displayOverview: ClusterOverviewPayload;
  isHydratedForCluster: boolean;
  errorMessage: string | null;
  showSkeleton: boolean;
}

const getUnavailableError = (
  domainStatus: DomainStatus,
  domainError: RefreshFailure | null | undefined,
  isHydratedForCluster: boolean,
  suppressUnavailableError: boolean
): string | null => {
  if (domainStatus !== 'error' || isHydratedForCluster || suppressUnavailableError) {
    return null;
  }
  return failureMessage(domainError);
};

const shouldShowOverviewSkeleton = ({
  errorMessage,
  isHydratedForCluster,
  suppressPassiveLoading,
  isSwitching,
  domainStatus,
  suppressUnavailableError,
  lifecycleState,
}: Omit<
  OverviewDisplayStateInput,
  | 'overviewData'
  | 'emptyOverview'
  | 'isHydrated'
  | 'hydratedClusterId'
  | 'selectedClusterId'
  | 'domainError'
> & {
  errorMessage: string | null;
  isHydratedForCluster: boolean;
  suppressUnavailableError: boolean;
}): boolean => {
  if (errorMessage || isHydratedForCluster || suppressPassiveLoading) {
    return false;
  }
  return (
    isSwitching ||
    domainStatus === 'loading' ||
    domainStatus === 'idle' ||
    suppressUnavailableError ||
    lifecycleState === undefined ||
    lifecycleState === 'connecting' ||
    lifecycleState === 'connected'
  );
};

export const buildOverviewDisplayState = ({
  overviewData,
  emptyOverview,
  isHydrated,
  hydratedClusterId,
  selectedClusterId,
  isSwitching,
  domainStatus,
  domainError,
  suppressPassiveLoading,
  lifecycleState,
}: OverviewDisplayStateInput): OverviewDisplayState => {
  const isHydratedForCluster = isHydrated && hydratedClusterId === selectedClusterId;
  const suppressUnavailableError =
    domainStatus === 'error' &&
    !isHydratedForCluster &&
    shouldSuppressClusterOverviewUnavailableError(lifecycleState, domainError);
  const errorMessage = getUnavailableError(
    domainStatus,
    domainError,
    isHydratedForCluster,
    suppressUnavailableError
  );

  return {
    displayOverview: isHydratedForCluster ? overviewData : emptyOverview,
    isHydratedForCluster,
    errorMessage,
    showSkeleton: shouldShowOverviewSkeleton({
      errorMessage,
      isHydratedForCluster,
      suppressPassiveLoading,
      isSwitching,
      domainStatus,
      suppressUnavailableError,
      lifecycleState,
    }),
  };
};

const metricsRestriction = (
  metricsInfo: ClusterOverviewMetrics | null
): OverviewRestriction | null => {
  if (!metricsInfo?.disabled) {
    return null;
  }
  const reason = metricsInfo.lastError?.trim();
  return {
    key: 'metrics',
    headline: 'Metrics unavailable',
    detail: reason
      ? `Live CPU and memory usage cannot be shown. ${reason}`
      : 'Live CPU and memory usage cannot be shown.',
    testId: 'utilization-metrics-permission-note',
  };
};

export interface OverviewRestrictions {
  utilization: OverviewRestriction[];
  nodes: OverviewRestriction[];
  workloads: OverviewRestriction[];
  podStatus: OverviewRestriction[];
}

export const buildOverviewRestrictions = ({
  showSkeleton,
  nodesUnavailable,
  podsUnavailable,
  namespacesUnavailable,
  metricsInfo,
}: {
  showSkeleton: boolean;
  nodesUnavailable: boolean;
  podsUnavailable: boolean;
  namespacesUnavailable: boolean;
  metricsInfo: ClusterOverviewMetrics | null;
}): OverviewRestrictions => {
  const restrictions: OverviewRestrictions = {
    utilization: [],
    nodes: [],
    workloads: [],
    podStatus: [],
  };
  if (showSkeleton) {
    return restrictions;
  }
  if (nodesUnavailable) {
    restrictions.utilization.push({
      key: 'capacity',
      headline: 'Capacity unavailable',
      detail:
        'Cluster capacity is unavailable, so utilization is measured against requests and limits. Requires Node permissions: list, watch.',
      testId: 'utilization-capacity-permission-chip',
    });
    restrictions.nodes.push({
      key: 'nodes',
      headline: 'Node details unavailable',
      detail:
        'Your account has insufficient access to node data. Requires Node permissions: list, watch.',
      testId: 'cluster-nodes-permission-note',
    });
  }
  if (podsUnavailable) {
    restrictions.utilization.push({
      key: 'requests-limits',
      headline: 'Requests and limits unavailable',
      detail: 'Only current usage is shown. Requires Pod permissions: list, watch.',
      testId: 'utilization-requests-permission-chip',
    });
    restrictions.workloads.push({
      key: 'pods',
      headline: 'Pod and container counts unavailable',
      detail:
        'Your account has insufficient access to pod data. Requires Pod permissions: list, watch.',
      testId: 'workloads-pods-permission-note',
    });
    restrictions.podStatus.push({
      key: 'pod-status',
      headline: 'Pod status unavailable',
      detail:
        'Your account has insufficient access to pod data. Requires Pod permissions: list, watch.',
      testId: 'pod-status-permission-note',
    });
  }
  if (namespacesUnavailable) {
    restrictions.workloads.push({
      key: 'namespaces',
      headline: 'Namespace count unavailable',
      detail:
        'Your account has insufficient access to namespaces. Requires Namespace permission: list.',
      testId: 'workloads-namespaces-permission-note',
    });
  }

  const metrics = metricsRestriction(metricsInfo);
  if (metrics) {
    restrictions.utilization.push(metrics);
  }
  return restrictions;
};

export const buildResourceUsageSummaries = ({
  cpuMetrics,
  memoryMetrics,
  nodesUnavailable,
}: {
  cpuMetrics: ResourceCalculations;
  memoryMetrics: ResourceCalculations;
  nodesUnavailable: boolean;
}): { cpu: string; memory: string } => ({
  cpu: nodesUnavailable
    ? `${formatCpuValue(cpuMetrics.usage)} used`
    : `${formatCpuValue(cpuMetrics.usage)} of ${formatCpuValue(cpuMetrics.allocatable)} cores`,
  memory: nodesUnavailable
    ? `${formatMemoryValue(memoryMetrics.usage)} used`
    : `${formatMemoryValue(memoryMetrics.usage)} of ${formatMemoryValue(
        memoryMetrics.allocatable
      )}`,
});

interface WorkloadUsageSource {
  key: string;
  label: string;
  variant: string;
  /** Millicores. */
  cpuUsage: number;
  /** Bytes. */
  memoryUsage: number;
}

const workloadUsageOrZero = (
  usage: ClusterOverviewPayload['workloadResourceUsage'],
  key: ClusterWorkloadUsageKey,
  type: 'cpu' | 'memory'
): number => clusterWorkloadUsageValue(usage, key, type) ?? 0;

const buildWorkloadUsageSource = (
  usage: ClusterOverviewPayload['workloadResourceUsage'],
  key: string,
  label: string,
  variant: string,
  workloadKey: ClusterWorkloadUsageKey
): WorkloadUsageSource => ({
  key,
  label,
  variant,
  cpuUsage: workloadUsageOrZero(usage, workloadKey, 'cpu'),
  memoryUsage: workloadUsageOrZero(usage, workloadKey, 'memory'),
});

const sumWorkloadUsage = (items: Array<{ value: number }>): number =>
  items.reduce((sum, item) => sum + item.value, 0);

export const buildWorkloadUsagePresentation = (
  overview: ClusterOverviewPayload,
  emptyOverview: ClusterOverviewPayload
) => {
  const usage = overview.workloadResourceUsage ?? emptyOverview.workloadResourceUsage;
  const sources = [
    buildWorkloadUsageSource(usage, 'deployment', 'deployments', 'deployment', 'deployments'),
    buildWorkloadUsageSource(usage, 'statefulset', 'statefulsets', 'statefulset', 'statefulSets'),
    buildWorkloadUsageSource(usage, 'daemonset', 'daemonsets', 'daemonset', 'daemonSets'),
    buildWorkloadUsageSource(usage, 'job', 'jobs', 'job', 'jobs'),
  ];
  const cpuItems = sources.map((item) => ({ ...item, value: item.cpuUsage }));
  const memoryItems = sources.map((item) => ({ ...item, value: item.memoryUsage }));

  return {
    cpuItems,
    memoryItems,
    cpuTotal: sumWorkloadUsage(cpuItems),
    memoryTotal: sumWorkloadUsage(memoryItems),
  };
};
