/**
 * The Cluster Overview's Cost card: the cluster's run-rate and idle
 * cost, then the cost of each workload kind and of the highest-cost
 * namespaces, following Separate idle costs in Settings → Cost Data. Shown
 * only while the cluster has prices.
 */

import { usePreference } from '@core/settings/usePreference';
import { useId } from 'react';
import {
  COST_PERIODS,
  costOverview,
  formatPeriodCost,
  readyCostReport,
  unpricedNodeCount,
  unpricedNodesReason,
} from './clusterCostPresentation';
import { formatShare, RankedBreakdown, type RankedBreakdownRow } from './RankedBreakdown';
import { useClusterCostReport } from './useClusterCostReport';

export function ClusterOverviewCostCard({ clusterId }: { clusterId: string }) {
  const { state } = useClusterCostReport(clusterId);
  const separateIdle = usePreference('separateIdleCost');
  const exact = usePreference('useExactCostPrecision');
  const kindsHeadingId = useId();
  const namespacesHeadingId = useId();
  const report = readyCostReport(state);
  if (!report) {
    return null;
  }
  const { idleHourlyUSD, workloadKinds, topNamespaces, otherNamespaces } = costOverview(
    report,
    separateIdle
  );
  const total = report.totalHourlyUSD;
  const hourly = (hourlyUSD: number) => formatPeriodCost(hourlyUSD, 1, exact);
  const unpriced = unpricedNodeCount(report);
  const namespaceRows: RankedBreakdownRow[] = topNamespaces.map(({ ref, hourlyUSD }) => ({
    key: ref.name ?? '',
    label: ref.name ?? '',
    value: hourlyUSD,
    variant: 'namespace',
  }));
  if (otherNamespaces.count > 0) {
    namespaceRows.push({
      key: 'more',
      label: `${otherNamespaces.count} more ${otherNamespaces.count === 1 ? 'namespace' : 'namespaces'}`,
      value: otherNamespaces.hourlyUSD,
    });
  }

  return (
    <div className="overview-section cost-summary" data-testid="cluster-cost-summary">
      <div className="overview-section-header">
        <h2>Cost</h2>
        {unpriced > 0 ? (
          <div className="metrics-warning-banner" title={unpricedNodesReason(report)}>
            <span className="metrics-warning-banner__dot" />
            <span className="metrics-warning-banner__text">
              {report.pricedNodes} of {report.totalNodes} nodes priced
            </span>
          </div>
        ) : null}
      </div>
      <div className="overview-columns cost-summary__columns">
        <section className="overview-columns__column">
          <dl className="cost-summary__figures">
            {COST_PERIODS.map(({ key, unit, hours }) => (
              <div key={key} className="metric-stat cost-summary__figure">
                <dt className="metric-stat__label">per {unit}</dt>
                <dd className="metric-stat__count">
                  <span>{formatPeriodCost(total, hours, exact)}</span>
                </dd>
              </div>
            ))}
            <div className="metric-stat cost-summary__figure">
              <dt className="metric-stat__label">idle per hour</dt>
              <dd className="metric-stat__count">
                <span>{hourly(idleHourlyUSD)}</span>
                <span className="ranked-breakdown__share">{formatShare(idleHourlyUSD, total)}</span>
              </dd>
            </div>
          </dl>
        </section>
        <section className="overview-columns__column">
          <div className="metric-header">
            <h3 id={kindsHeadingId}>By workload kind</h3>
            <div className="metric-legend__total">per hour</div>
          </div>
          <RankedBreakdown
            labelledBy={kindsHeadingId}
            total={total}
            formatValue={hourly}
            rows={[
              ...workloadKinds.map(({ key, label, hourlyUSD }) => ({
                key,
                label,
                value: hourlyUSD,
                variant: key,
                dot: key,
              })),
              { key: 'idle', label: 'idle', value: idleHourlyUSD, variant: 'idle', dot: 'idle' },
            ]}
          />
        </section>
        <section className="overview-columns__column">
          <div className="metric-header">
            <h3 id={namespacesHeadingId}>Highest-cost namespaces</h3>
            <div className="metric-legend__total">per hour</div>
          </div>
          <RankedBreakdown
            labelledBy={namespacesHeadingId}
            total={total}
            formatValue={hourly}
            rows={namespaceRows}
          />
        </section>
      </div>
    </div>
  );
}
