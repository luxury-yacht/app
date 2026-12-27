import { kubeconfigSelectionText } from '@modules/kubernetes/config/kubeconfigSelection';
import { calculateResourceMetrics } from '@shared/utils/resourceCalculations';
import { describe, expect, it } from 'vitest';
import type { ClusterOverviewPayload } from '@/core/refresh/types';
import {
  buildOverviewDisplayState,
  buildOverviewRestrictions,
  buildResourceUsageSummaries,
  buildWorkloadUsagePresentation,
  getClusterContextLabel,
  selectClusterScopedValue,
} from './clusterOverviewModel';

const MIB = 1024 ** 2;
const GIB = 1024 ** 3;

const overviewWithWorkloadUsage = (
  workloadResourceUsage: ClusterOverviewPayload['workloadResourceUsage']
): ClusterOverviewPayload => ({ workloadResourceUsage }) as ClusterOverviewPayload;

describe('clusterOverviewModel', () => {
  it.each([
    ['', 'default'],
    ['Default', 'default'],
    ['arn:aws:eks:us-west-2:123:cluster/demo', 'cluster/demo'],
    ['plain-context', 'plain-context'],
    ['prefix:', 'default'],
    [kubeconfigSelectionText({ path: '/kube/team:a/config', context: 'dev' }), 'dev'],
  ])('derives the display label for %s', (clusterContext, expected) => {
    expect(getClusterContextLabel(clusterContext, [clusterContext])).toBe(expected);
  });

  // EKS names shorten to the part after the last colon, which drops the region.
  it('titles clusters whose short names match as their tabs do', () => {
    const east = '/kube/aws:arn:aws:eks:us-east-1:123:cluster/demo';
    const west = '/kube/aws:arn:aws:eks:us-west-2:123:cluster/demo';

    expect(getClusterContextLabel(east, [east, west])).toBe(
      'arn:aws:eks:us-east-1:123:cluster/demo'
    );
  });

  it('rejects data whose explicit or hydrated cluster does not match', () => {
    expect(
      selectClusterScopedValue({
        value: 'overview',
        payloadClusterId: 'cluster-1',
        selectedClusterId: 'cluster-2',
        hydratedClusterId: 'cluster-1',
      })
    ).toBeNull();
    expect(
      selectClusterScopedValue({
        value: 'overview',
        payloadClusterId: undefined,
        selectedClusterId: 'cluster-2',
        hydratedClusterId: 'cluster-1',
      })
    ).toBeNull();
  });

  it('shows only data hydrated for the selected cluster', () => {
    const overview = {} as ClusterOverviewPayload;
    const emptyOverview = { clusterType: '' } as ClusterOverviewPayload;

    expect(
      buildOverviewDisplayState({
        overviewData: overview,
        emptyOverview,
        isHydrated: true,
        hydratedClusterId: 'cluster-1',
        selectedClusterId: 'cluster-1',
        isSwitching: false,
        domainStatus: 'ready',
        domainError: null,
        suppressPassiveLoading: false,
        lifecycleState: 'ready',
      })
    ).toEqual({
      displayOverview: overview,
      isHydratedForCluster: true,
      errorMessage: null,
      showSkeleton: false,
    });
  });

  it('builds independent restrictions for unavailable cluster sources', () => {
    const restrictions = buildOverviewRestrictions({
      showSkeleton: false,
      nodesUnavailable: true,
      podsUnavailable: true,
      namespacesUnavailable: true,
      metricsInfo: {
        disabled: true,
        stale: false,
        successCount: 0,
        failureCount: 1,
        lastError: 'metrics forbidden',
      },
    });

    expect(restrictions.utilization.map(({ key }) => key)).toEqual([
      'capacity',
      'requests-limits',
      'metrics',
    ]);
    expect(restrictions.nodes.map(({ key }) => key)).toEqual(['nodes']);
    expect(restrictions.workloads.map(({ key }) => key)).toEqual(['pods', 'namespaces']);
    expect(restrictions.podStatus.map(({ key }) => key)).toEqual(['pod-status']);
  });

  it('formats utilization summaries with and without known node capacity', () => {
    const cpuMetrics = calculateResourceMetrics({ usage: 1500, allocatable: 4000 });
    const memoryMetrics = calculateResourceMetrics({ usage: 1536 * MIB, allocatable: 8 * GIB });

    expect(
      buildResourceUsageSummaries({ cpuMetrics, memoryMetrics, nodesUnavailable: false })
    ).toEqual({ cpu: '1.50 of 4 cores', memory: '1.5Gi of 8.0Gi' });
    expect(
      buildResourceUsageSummaries({ cpuMetrics, memoryMetrics, nodesUnavailable: true })
    ).toEqual({ cpu: '1.50 used', memory: '1.5Gi used' });
  });

  it('reports each workload kind’s raw usage and sums the exact values', () => {
    const overview = overviewWithWorkloadUsage({
      deployments: { cpuUsageMilli: 500, memoryUsageBytes: GIB },
      daemonSets: { cpuUsageMilli: 250, memoryUsageBytes: 256 * MIB },
      statefulSets: { cpuUsageMilli: 1000, memoryUsageBytes: 512 * MIB },
      jobs: { cpuUsageMilli: 0, memoryUsageBytes: 0 },
    });
    const emptyOverview = overviewWithWorkloadUsage({
      deployments: { cpuUsageMilli: 0, memoryUsageBytes: 0 },
      daemonSets: { cpuUsageMilli: 0, memoryUsageBytes: 0 },
      statefulSets: { cpuUsageMilli: 0, memoryUsageBytes: 0 },
      jobs: { cpuUsageMilli: 0, memoryUsageBytes: 0 },
    });

    const presentation = buildWorkloadUsagePresentation(overview, emptyOverview);

    expect(presentation.cpuItems.map(({ key, value }) => [key, value])).toEqual([
      ['deployment', 500],
      ['statefulset', 1000],
      ['daemonset', 250],
      ['job', 0],
    ]);
    expect(presentation.memoryItems.map(({ key, value }) => [key, value])).toEqual([
      ['deployment', GIB],
      ['statefulset', 512 * MIB],
      ['daemonset', 256 * MIB],
      ['job', 0],
    ]);
    expect(presentation.cpuTotal).toBe(1750);
    expect(presentation.memoryTotal).toBe(1792 * MIB);
  });
});
