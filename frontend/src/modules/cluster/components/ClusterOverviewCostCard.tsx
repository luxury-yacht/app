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
  formatCostShare,
  formatPeriodCost,
  readyCostReport,
  unpricedNodeCount,
  unpricedNodesReason,
} from './clusterCostPresentation';
import { useClusterCostReport } from './useClusterCostReport';

interface CostRankingRow {
  key: string;
  label: string;
  hourlyUSD: number;
  /** The bar color (a `stacked-bar__segment--` modifier); no bar without one. */
  variant?: string;
  /** The color dot before the label (a `metric-legend__dot--` modifier). */
  dot?: string;
}

/**
 * Rows ranked by cost: label, a bar scaled to the costliest row, the hourly
 * cost, and its share of the cluster's cost. A row without a bar color (the
 * namespaces past the top five) has no bar.
 */
function CostRanking({
  labelledBy,
  rows,
  totalHourlyUSD,
  formatHourly,
}: {
  labelledBy: string;
  rows: CostRankingRow[];
  totalHourlyUSD: number;
  formatHourly: (hourlyUSD: number) => string;
}) {
  // Bars scale to the costliest row that has one.
  const highest = Math.max(
    0,
    ...rows.filter(({ variant }) => variant).map(({ hourlyUSD }) => hourlyUSD)
  );
  return (
    <ol className="cost-ranking" aria-labelledby={labelledBy}>
      {rows.map(({ key, label, hourlyUSD, variant, dot }) => (
        <li key={key} className="cost-ranking__row">
          <span className="cost-ranking__label" title={label}>
            {dot ? (
              <span
                className={`metric-legend__dot metric-legend__dot--${dot}`}
                aria-hidden="true"
              />
            ) : null}
            {label}
          </span>
          {variant ? (
            <span className="stacked-bar cost-ranking__bar" aria-hidden="true">
              <span
                className={`stacked-bar__segment stacked-bar__segment--${variant}`}
                style={{ width: `${highest > 0 ? (hourlyUSD / highest) * 100 : 0}%` }}
              />
            </span>
          ) : (
            <span aria-hidden="true" />
          )}
          <span className="cost-ranking__amount">{formatHourly(hourlyUSD)}</span>
          <span className="cost-ranking__share">{formatCostShare(hourlyUSD, totalHourlyUSD)}</span>
        </li>
      ))}
    </ol>
  );
}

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
  const namespaceRows: CostRankingRow[] = topNamespaces.map(({ ref, hourlyUSD }) => ({
    key: ref.name ?? '',
    label: ref.name ?? '',
    hourlyUSD,
    variant: 'namespace',
  }));
  if (otherNamespaces.count > 0) {
    namespaceRows.push({
      key: 'more',
      label: `${otherNamespaces.count} more ${otherNamespaces.count === 1 ? 'namespace' : 'namespaces'}`,
      hourlyUSD: otherNamespaces.hourlyUSD,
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
      <div className="cost-summary__columns">
        <section className="cost-summary__column">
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
                <span className="cost-ranking__share">{formatCostShare(idleHourlyUSD, total)}</span>
              </dd>
            </div>
          </dl>
        </section>
        <section className="cost-summary__column">
          <div className="metric-header">
            <h3 id={kindsHeadingId}>By workload kind</h3>
            <div className="metric-legend__total">per hour</div>
          </div>
          <CostRanking
            labelledBy={kindsHeadingId}
            totalHourlyUSD={total}
            formatHourly={hourly}
            rows={[
              ...workloadKinds.map(({ key, label, hourlyUSD }) => ({
                key,
                label,
                hourlyUSD,
                variant: key,
                dot: key,
              })),
              {
                key: 'idle',
                label: 'idle',
                hourlyUSD: idleHourlyUSD,
                variant: 'idle',
                dot: 'idle',
              },
            ]}
          />
        </section>
        <section className="cost-summary__column">
          <div className="metric-header">
            <h3 id={namespacesHeadingId}>Highest-cost namespaces</h3>
            <div className="metric-legend__total">per hour</div>
          </div>
          <CostRanking
            labelledBy={namespacesHeadingId}
            totalHourlyUSD={total}
            formatHourly={hourly}
            rows={namespaceRows}
          />
        </section>
      </div>
    </div>
  );
}
