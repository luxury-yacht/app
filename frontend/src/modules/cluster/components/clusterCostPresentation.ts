/**
 * Presentation rules shared by the Cost views and the Overview Cost
 * card: which rows a breakdown shows, period projection, and the text for a
 * report that cannot show rows.
 */

import { backend } from '@core/backend-api/models';
import type { ClusterCostReportState } from '@core/data-access/clusterCostReports';
import { describePricingIssue, formatCostUSD } from '@core/settings/costDisplay';
import { assertNever } from '@shared/utils/assertNever';

export type CostBreakdown = 'nodes' | 'namespaces' | 'workloads' | 'pods';

const Status = backend.ClusterCostReportStatus;

const HOURS_PER_MONTH = 730;

/** Each period a cost is shown for: its column key and header, unit, and hours. */
export const COST_PERIODS = [
  { key: 'cost', header: 'Hourly', unit: 'hour', hours: 1 },
  { key: 'dailyCost', header: 'Daily', unit: 'day', hours: 24 },
  { key: 'monthlyCost', header: 'Monthly', unit: 'month', hours: HOURS_PER_MONTH },
] as const;

/** An hourly run-rate projected over `hours`. */
export const formatPeriodCost = (hourlyUSD: number, hours: number, exact: boolean) =>
  formatCostUSD(hourlyUSD * hours, exact);

/**
 * The report's breakdown for the Separate idle costs setting. Splitting each
 * node's price by its pods' requests shares the node's idle capacity among
 * them; splitting it by the node's allocatable resources keeps it separate.
 */
const allocationBreakdown = (report: backend.ClusterCostReport, separateIdle: boolean) =>
  separateIdle ? report.capacityBased : report.requestBased;

/** The rows a breakdown lists. Node prices do not depend on how idle cost is handled. */
export const costRows = (
  report: backend.ClusterCostReport,
  breakdown: CostBreakdown,
  separateIdle: boolean
): backend.ClusterCostRow[] =>
  (breakdown === 'nodes' ? report.nodes : allocationBreakdown(report, separateIdle)[breakdown]) ??
  [];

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

const TOP_NAMESPACE_COUNT = 5;

/**
 * The Overview card's figures: idle cost, the workload kinds with cost and
 * the namespaces, each highest first, with the namespaces past the top five
 * summed.
 */
export function costOverview(report: backend.ClusterCostReport, separateIdle: boolean) {
  const breakdown = allocationBreakdown(report, separateIdle);
  const byKind = new Map<string, number>();
  for (const { ref, hourlyUSD } of breakdown.workloads ?? []) {
    const key = workloadKindKey(ref);
    byKind.set(key, (byKind.get(key) ?? 0) + hourlyUSD);
  }
  const highestFirst = (a: { hourlyUSD: number }, b: { hourlyUSD: number }) =>
    b.hourlyUSD - a.hourlyUSD;
  const namespaces = [...(breakdown.namespaces ?? [])].sort(highestFirst);
  const remaining = namespaces.slice(TOP_NAMESPACE_COUNT);
  return {
    // Cost no pod is charged for. Sharing idle cost leaves only nodes without
    // pods; keeping it separate leaves all the capacity no pod requested.
    idleHourlyUSD: breakdown.idleHourlyUSD,
    workloadKinds: [...OVERVIEW_WORKLOAD_KINDS, { key: 'other', label: 'other' }]
      .map(({ key, label }) => ({ key, label, hourlyUSD: byKind.get(key) ?? 0 }))
      .filter(({ hourlyUSD }) => hourlyUSD > 0)
      .sort(highestFirst),
    topNamespaces: namespaces.slice(0, TOP_NAMESPACE_COUNT),
    otherNamespaces: {
      count: remaining.length,
      hourlyUSD: remaining.reduce((sum, { hourlyUSD }) => sum + hourlyUSD, 0),
    },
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
    : 'Only Linux EC2, EKS Fargate, Azure VM, and GKE Standard nodes without GPUs, with region and instance-type labels, can be priced; EC2 Spot nodes also need a zone label.';

/** The report on screen, if it has prices to show. */
export const readyCostReport = (state: ClusterCostReportState) =>
  state.report?.status === Status.ClusterCostReportStatusReady ? state.report : undefined;

export const isCostReportLoading = (state: ClusterCostReportState) =>
  state.status === 'idle' || state.status === 'loading';

/** Whether no provider covers the cluster, so the view links to the Cost Data settings. */
export const needsCostProvider = (state: ClusterCostReportState) =>
  state.status === 'loaded' && state.report.status === Status.ClusterCostReportStatusUnconfigured;

const CALCULATING_MESSAGE = 'Calculating compute costs…';

function reportStatusMessage({ status, pricingIssue }: backend.ClusterCostReport): string | null {
  switch (status) {
    // The report store reads a pending report again instead of keeping it.
    case Status.ClusterCostReportStatusPending:
      return CALCULATING_MESSAGE;
    // The caller shows a link to the Cost Data settings.
    case Status.ClusterCostReportStatusUnconfigured:
      return null;
    case Status.ClusterCostReportStatusScoped:
      return 'Cluster-wide pod visibility is required to allocate node costs.';
    case Status.ClusterCostReportStatusEmpty:
      return 'No nodes are available to price.';
    case Status.ClusterCostReportStatusUnsupported:
      return 'No Linux EC2, EKS Fargate, Azure VM, or GKE Standard nodes were found.';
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
      return CALCULATING_MESSAGE;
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
