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

/** The rows, largest value first; ties keep their given order. */
export const largestFirst = <Row extends { value: number }>(rows: Row[]) =>
  [...rows].sort((a, b) => b.value - a.value);

export interface RankedBreakdownRow {
  key: string;
  label: string;
  value: number;
  /** The bar color (a `stacked-bar__segment--` modifier); no bar without one. */
  variant?: string;
  /** The color dot before the label (a `metric-legend__dot--` modifier). */
  dot?: string;
  /** Makes the label a button that opens what the row counts. */
  onSelect?: () => void;
}

/** A row's color dot and label, the label a button when the row opens something. */
function RowLabel({
  label,
  dot,
  onSelect,
}: Readonly<Pick<RankedBreakdownRow, 'label' | 'dot' | 'onSelect'>>) {
  return (
    <span className="ranked-breakdown__label" title={label}>
      {dot ? (
        <span className={`metric-legend__dot metric-legend__dot--${dot}`} aria-hidden="true" />
      ) : null}
      {onSelect ? (
        <button type="button" className="ranked-breakdown__link" onClick={onSelect}>
          {label}
        </button>
      ) : (
        label
      )}
    </span>
  );
}

/** A row's bar, `width` percent filled; an empty cell when the row has no bar color. */
function RowBar({ variant, width }: Readonly<{ variant?: string; width: number }>) {
  if (!variant) {
    return <span aria-hidden="true" />;
  }
  return (
    <span className="stacked-bar ranked-breakdown__bar" aria-hidden="true">
      <span
        className={`stacked-bar__segment stacked-bar__segment--${variant}`}
        style={{ width: `${width}%` }}
      />
    </span>
  );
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
}: Readonly<{
  labelledBy: string;
  rows: RankedBreakdownRow[];
  total: number;
  formatValue: (value: number) => string;
  pending?: boolean;
}>) {
  // Bars scale to the largest row that has one.
  const largest = Math.max(0, ...rows.filter(({ variant }) => variant).map(({ value }) => value));
  const barWidth = (value: number) => (pending || largest <= 0 ? 0 : (value / largest) * 100);
  return (
    <ol className="ranked-breakdown" aria-labelledby={labelledBy}>
      {rows.map(({ key, label, value, variant, dot, onSelect }) => (
        <li
          key={key}
          className={`ranked-breakdown__row${!pending && value === 0 ? ' ranked-breakdown__row--empty' : ''}`}
        >
          <RowLabel label={label} dot={dot} onSelect={onSelect} />
          <RowBar variant={variant} width={barWidth(value)} />
          <span className="ranked-breakdown__value">{pending ? DASH : formatValue(value)}</span>
          <span className="ranked-breakdown__share">
            {pending ? DASH : formatShare(value, total)}
          </span>
        </li>
      ))}
    </ol>
  );
}
