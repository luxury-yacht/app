/**
 * A ranked breakdown for the Cluster Overview cards: one row per part of a
 * whole, each with its label, a bar scaled to the largest row, its figure, and
 * its share of the whole. The Cost card ranks costs; the Workloads card ranks
 * workload counts.
 */

const DASH = '—';

/** `value` as a share of `total`, such as "40.0%", or a dash without a total. */
export const formatShare = (value: number, total: number) =>
  total > 0 ? `${((value / total) * 100).toFixed(1)}%` : DASH;

export interface RankedBreakdownRow {
  key: string;
  label: string;
  value: number;
  /** The bar color (a `stacked-bar__segment--` modifier); no bar without one. */
  variant?: string;
  /** The color dot before the label (a `metric-legend__dot--` modifier). */
  dot?: string;
}

/**
 * The rows in the order given. A row without a bar color (such as the
 * namespaces past the Cost card's top five) has no bar, and a zero row is
 * dimmed. While `pending`, figures and shares are dashes and bars are empty.
 */
export function RankedBreakdown({
  labelledBy,
  rows,
  total,
  formatValue,
  pending = false,
}: {
  labelledBy: string;
  rows: RankedBreakdownRow[];
  total: number;
  formatValue: (value: number) => string;
  pending?: boolean;
}) {
  // Bars scale to the largest row that has one.
  const largest = Math.max(0, ...rows.filter(({ variant }) => variant).map(({ value }) => value));
  const barWidth = (value: number) => (pending || largest <= 0 ? 0 : (value / largest) * 100);
  return (
    <ol className="ranked-breakdown" aria-labelledby={labelledBy}>
      {rows.map(({ key, label, value, variant, dot }) => (
        <li
          key={key}
          className={`ranked-breakdown__row${!pending && value === 0 ? ' ranked-breakdown__row--empty' : ''}`}
        >
          <span className="ranked-breakdown__label" title={label}>
            {dot ? (
              <span
                className={`metric-legend__dot metric-legend__dot--${dot}`}
                aria-hidden="true"
              />
            ) : null}
            {label}
          </span>
          {variant ? (
            <span className="stacked-bar ranked-breakdown__bar" aria-hidden="true">
              <span
                className={`stacked-bar__segment stacked-bar__segment--${variant}`}
                style={{ width: `${barWidth(value)}%` }}
              />
            </span>
          ) : (
            <span aria-hidden="true" />
          )}
          <span className="ranked-breakdown__value">{pending ? DASH : formatValue(value)}</span>
          <span className="ranked-breakdown__share">
            {pending ? DASH : formatShare(value, total)}
          </span>
        </li>
      ))}
    </ol>
  );
}
