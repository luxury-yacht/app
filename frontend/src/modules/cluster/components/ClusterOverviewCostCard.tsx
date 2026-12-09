/**
 * The Cluster Overview's Compute Cost card: the cluster's run-rate, its idle
 * cost, cost per workload kind, and the highest-cost namespaces, following
 * Separate idle costs in Settings → Cost Data. Shown only while the cluster
 * has prices.
 */

import { usePreference } from '@core/settings/usePreference';
import { WorkloadUsageBreakdown } from './ClusterOverviewView';
import {
  costOverview,
  formatPeriodCost,
  HOURS_PER_MONTH,
  readyCostReport,
  unpricedNodeCount,
  unpricedNodesReason,
} from './clusterCostPresentation';
import { useClusterCostReport } from './useClusterCostReport';

function CostStat({ count, label }: { count: string; label: string }) {
  return (
    <div className="metric-stat">
      <span className="metric-stat__count">{count}</span>
      <span className="metric-stat__label">{label}</span>
    </div>
  );
}

export function ClusterOverviewCostCard({ clusterId }: { clusterId: string }) {
  const { state } = useClusterCostReport(clusterId);
  const separateIdle = usePreference('separateIdleCost');
  const exact = usePreference('useExactCostPrecision');
  const report = readyCostReport(state);
  if (!report) {
    return null;
  }
  const { idleHourlyUSD, workloadKinds, topNamespaces } = costOverview(report, separateIdle);
  const hourly = (hourlyUSD: number) => formatPeriodCost(hourlyUSD, 1, exact);
  const unpriced = unpricedNodeCount(report);

  return (
    <div className="overview-section cost-summary" data-testid="cluster-cost-summary">
      <div className="overview-section-header">
        <h2>Compute Cost</h2>
        {unpriced > 0 ? (
          <div className="metrics-warning-banner" title={unpricedNodesReason(report)}>
            <span className="metrics-warning-banner__dot" />
            <span className="metrics-warning-banner__text">
              {report.pricedNodes} of {report.totalNodes} nodes priced
            </span>
          </div>
        ) : null}
      </div>
      <div className="metric-stats">
        <CostStat count={hourly(report.totalHourlyUSD)} label="per hour" />
        <CostStat
          count={formatPeriodCost(report.totalHourlyUSD, HOURS_PER_MONTH, exact)}
          label="per month"
        />
        <CostStat count={hourly(idleHourlyUSD)} label="idle per hour" />
      </div>
      <div className="metric-header">
        <h3>Cost per hour by workload kind</h3>
      </div>
      <WorkloadUsageBreakdown
        testKey="cost"
        total={report.totalHourlyUSD}
        showSkeleton={false}
        items={workloadKinds.map(({ key, label, hourlyUSD }) => ({
          key,
          label,
          value: hourlyUSD,
          variant: key,
          usage: hourly(hourlyUSD),
        }))}
      />
      <div className="metric-header">
        <h3>Highest-cost namespaces per hour</h3>
      </div>
      <div className="metric-legend">
        <div className="metric-legend__items">
          {topNamespaces.map(({ ref, hourlyUSD }) => (
            <div
              key={ref.name}
              className="metric-legend__item"
              data-testid="cluster-cost-namespace"
            >
              <span className="metric-legend__count">{hourly(hourlyUSD)}</span>
              <span className="metric-legend__label">{ref.name}</span>
            </div>
          ))}
        </div>
      </div>
    </div>
  );
}
