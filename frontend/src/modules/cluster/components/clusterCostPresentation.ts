/**
 * Presentation rules shared by the Cost views and the Overview Compute Cost
 * card: which rows a breakdown shows, period projection, and the text for a
 * report that cannot show rows.
 */

import { backend } from '@core/backend-api/models';
import type { ClusterCostReportState } from '@core/data-access/clusterCostReports';
import type { CostAllocation, CostDisplayPrecision } from '@core/settings/appPreferences';
import { describePricingIssue, formatCostUSD } from '@core/settings/costDisplay';
import { assertNever } from '@shared/utils/assertNever';

export type CostBreakdown = 'nodes' | 'namespaces' | 'workloads' | 'pods';

const Status = backend.ClusterCostReportStatus;

export const COST_ALLOCATIONS = [
  { value: 'requests', label: 'Requests' },
  { value: 'capacity', label: 'Capacity' },
] as const satisfies ReadonlyArray<{ value: CostAllocation; label: string }>;

export const HOURS_PER_MONTH = 730;

/** Each period a cost is shown for: its column key and header, unit, and hours. */
export const COST_PERIODS = [
  { key: 'cost', header: 'Hourly', unit: 'hour', hours: 1 },
  { key: 'dailyCost', header: 'Daily', unit: 'day', hours: 24 },
  { key: 'monthlyCost', header: 'Monthly', unit: 'month', hours: HOURS_PER_MONTH },
] as const;

/** An hourly run-rate projected over `hours`. */
export const formatPeriodCost = (
  hourlyUSD: number,
  hours: number,
  precision: CostDisplayPrecision
) => formatCostUSD(hourlyUSD * hours, precision);

/** A row's part of the cluster's priced compute, or a dash when nothing is priced. */
export const formatCostShare = (hourlyUSD: number, totalHourlyUSD: number) =>
  totalHourlyUSD > 0 ? `${((hourlyUSD / totalHourlyUSD) * 100).toFixed(1)}%` : '—';

const allocationBreakdown = (report: backend.ClusterCostReport, allocation: CostAllocation) =>
  allocation === 'capacity' ? report.capacityBased : report.requestBased;

/** The rows a breakdown lists. Node prices do not depend on the allocation. */
export const costRows = (
  report: backend.ClusterCostReport,
  breakdown: CostBreakdown,
  allocation: CostAllocation
): backend.ClusterCostRow[] =>
  (breakdown === 'nodes' ? report.nodes : allocationBreakdown(report, allocation)[breakdown]) ?? [];

/**
 * Cost no pod is charged for. Request-based allocation charges each node's
 * full price to its pods, so only nodes without pods are idle; capacity-based
 * allocation leaves the capacity no pod requested.
 */
const idleCost = (report: backend.ClusterCostReport, allocation: CostAllocation) =>
  allocation === 'capacity'
    ? { name: 'unallocated', hourlyUSD: report.capacityBased.idleHourlyUSD }
    : { name: 'idle', hourlyUSD: report.requestBased.idleHourlyUSD };

// The workload kinds the Overview colors; anything else (bare pods, owners
// that could not be resolved, other controllers) is "other".
const OVERVIEW_WORKLOAD_KINDS = [
  { key: 'deployment', label: 'deployments', group: 'apps', kind: 'Deployment' },
  { key: 'statefulset', label: 'statefulsets', group: 'apps', kind: 'StatefulSet' },
  { key: 'daemonset', label: 'daemonsets', group: 'apps', kind: 'DaemonSet' },
  { key: 'job', label: 'jobs', group: 'batch', kind: 'Job' },
  { key: 'cronjob', label: 'cronjobs', group: 'batch', kind: 'CronJob' },
] as const;

const workloadKindKey = ({ group, kind }: backend.ClusterCostRow['ref']) =>
  OVERVIEW_WORKLOAD_KINDS.find((entry) => entry.group === group && entry.kind === kind)?.key ??
  'other';

/** The Overview card's figures: idle cost, cost per workload kind, top namespaces. */
export function costOverview(report: backend.ClusterCostReport, allocation: CostAllocation) {
  const breakdown = allocationBreakdown(report, allocation);
  const byKind = new Map<string, number>();
  for (const { ref, hourlyUSD } of breakdown.workloads ?? []) {
    const key = workloadKindKey(ref);
    byKind.set(key, (byKind.get(key) ?? 0) + hourlyUSD);
  }
  return {
    idle: idleCost(report, allocation),
    workloadKinds: [...OVERVIEW_WORKLOAD_KINDS, { key: 'other', label: 'other' }].map(
      ({ key, label }) => ({ key, label, hourlyUSD: byKind.get(key) ?? 0 })
    ),
    topNamespaces: [...(breakdown.namespaces ?? [])]
      .sort((a, b) => b.hourlyUSD - a.hourlyUSD)
      .slice(0, 5),
  };
}

export const unpricedNodeCount = (report: backend.ClusterCostReport) =>
  Math.max(0, report.totalNodes - report.pricedNodes);

/**
 * Why some nodes have no price: the price lookup that failed, or else a node
 * the provider cannot price at all (backend/resources/nodes/pricing.go), which
 * records no issue.
 */
export const unpricedNodesReason = ({ pricingIssue }: backend.ClusterCostReport) =>
  pricingIssue
    ? describePricingIssue(pricingIssue)
    : 'Only Linux EC2 and EKS Fargate nodes with region and instance-type labels can be priced.';

/** The report on screen, if it has prices to show. */
export const readyCostReport = (state: ClusterCostReportState) =>
  state.report?.status === Status.ClusterCostReportStatusReady ? state.report : undefined;

export const isCostReportLoading = (state: ClusterCostReportState) =>
  state.status === 'idle' || state.status === 'loading';

function reportStatusMessage({ status, pricingIssue }: backend.ClusterCostReport): string {
  switch (status) {
    case Status.ClusterCostReportStatusUnconfigured:
      return 'Add an AWS provider in Settings → Cost Data.';
    case Status.ClusterCostReportStatusScoped:
      return 'Cluster-wide pod visibility is required to allocate node costs.';
    case Status.ClusterCostReportStatusEmpty:
      return 'No nodes are available to price.';
    case Status.ClusterCostReportStatusUnsupported:
      return 'No Linux EC2 or EKS Fargate nodes were found.';
    // A ready report shows its rows instead of a message.
    case Status.ClusterCostReportStatusReady:
    case Status.ClusterCostReportStatusUnavailable:
    case Status.$zero:
      return describePricingIssue(pricingIssue);
    default:
      return assertNever(status, 'cost report status');
  }
}

/**
 * Why a view has no rows to show. An error has no message here: its text must
 * go through ErrorSurface, which reports it.
 */
export function costStateMessage(state: ClusterCostReportState): string | null {
  switch (state.status) {
    case 'idle':
    case 'loading':
      return 'Calculating compute costs…';
    case 'paused':
      return 'Automatic refresh is paused.';
    case 'unavailable':
      return describePricingIssue(state.issue);
    case 'error':
      return null;
    case 'loaded':
      return reportStatusMessage(state.report);
    default:
      return assertNever(state, 'cost report state');
  }
}

/** Explains why the report on screen is the previous one. */
export function costUpdateFailure(state: ClusterCostReportState): string | null {
  switch (state.status) {
    case 'unavailable':
      return `Could not update estimates. ${describePricingIssue(state.issue)} Showing the previous report.`;
    case 'error':
      return 'Could not update estimates. Showing the previous report.';
    default:
      return null;
  }
}
