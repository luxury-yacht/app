/**
 * The Cluster Overview's Compute Cost card: the cluster's run-rate, its idle
 * cost, cost per workload kind, and the highest-cost namespaces under the
 * allocation chosen in the Cost views. Shown only while the cluster has prices.
 */

import { describePricingIssue } from '@core/settings/costDisplay';
import { usePreference } from '@core/settings/usePreference';
import { WorkloadUsageBreakdown } from './ClusterOverviewView';
import {
  costOverview,
  formatPeriodCost,
  HOURS_PER_MONTH,
  readyCostReport,
  unpricedNodeCount,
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
  const allocation = usePreference('costAllocation');
  const precision = usePreference('costDisplayPrecision');
  const report = readyCostReport(state);
  if (!report) {
    return null;
  }
  const { idle, workloadKinds, topNamespaces } = costOverview(report, allocation);
  const hourly = (hourlyUSD: number) => formatPeriodCost(hourlyUSD, 1, precision);
  const unpriced = unpricedNodeCount(report);

  return (
    <div className="overview-section cost-summary" data-testid="cluster-cost-summary">
      <div className="overview-section-header">
        <h2>Compute Cost</h2>
        {unpriced > 0 ? (
          <div className="metrics-warning-banner" title={describePricingIssue(report.pricingIssue)}>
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
          count={formatPeriodCost(report.totalHourlyUSD, HOURS_PER_MONTH, precision)}
          label="per month"
        />
        <CostStat count={hourly(idle.hourlyUSD)} label={`${idle.name} per hour`} />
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
