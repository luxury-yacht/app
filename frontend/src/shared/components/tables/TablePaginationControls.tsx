import type { DropdownOption } from '@shared/components/dropdowns/Dropdown';
import { Dropdown } from '@shared/components/dropdowns/Dropdown';
import NumberInput from '@shared/components/inputs/NumberInput';
import { formatShortcut } from '@ui/shortcuts/utils';
import type React from 'react';
import { useId, useMemo, useState } from 'react';
import { isMacPlatform } from '@/utils/platform';
import './TablePaginationControls.css';

export interface TablePaginationControlsProps {
  idPrefix: string;
  pageIndex: number;
  pageSize: number;
  visibleItemCount: number;
  pageSizeOptions: readonly number[];
  totalCount: number;
  totalIsExact: boolean;
  hasPrevious: boolean;
  hasNext: boolean;
  loading: boolean;
  onPrevious: () => void;
  onNext: () => void;
  onPageSizeChange: (value: number) => void;
  onPageJump?: (page: number) => void;
}

type TablePaginationVisibility = Pick<
  TablePaginationControlsProps,
  'pageSizeOptions' | 'totalCount' | 'hasPrevious' | 'hasNext'
>;

// The footer appears only when there is something to page: another page, or
// more rows than the smallest page size. An approximate total (a degraded
// result) that fits one page with no other page has nothing to page.
export const shouldRenderTablePaginationControls = ({
  pageSizeOptions,
  totalCount,
  hasPrevious,
  hasNext,
}: TablePaginationVisibility): boolean => {
  const smallestPageSize = pageSizeOptions.length > 0 ? Math.min(...pageSizeOptions) : 0;
  return smallestPageSize <= 0 || hasPrevious || hasNext || totalCount > smallestPageSize;
};

const formatCount = (value: number): string => Math.max(0, value).toLocaleString();

// The footer's "start-end of total" text, and the page count when the total is
// exact (an approximate total is a lower bound, shown as "N+", with no count).
const paginationStatus = ({
  pageIndex,
  pageSize,
  visibleItemCount,
  totalCount,
  totalIsExact,
}: Pick<
  TablePaginationControlsProps,
  'pageIndex' | 'pageSize' | 'visibleItemCount' | 'totalCount' | 'totalIsExact'
>) => {
  const empty = totalCount === 0 || visibleItemCount === 0;
  const pageOffset = (pageIndex - 1) * pageSize;
  const rangeStart = empty ? 0 : pageOffset + 1;
  const visibleEnd = pageOffset + visibleItemCount;
  let rangeEnd = visibleEnd;
  if (empty) {
    rangeEnd = 0;
  } else if (totalIsExact) {
    rangeEnd = Math.min(visibleEnd, Math.max(totalCount, 0));
  }
  return {
    rangeLabel:
      rangeStart > 0 && rangeEnd >= rangeStart
        ? `${formatCount(rangeStart)}-${formatCount(rangeEnd)}`
        : '0',
    totalLabel: totalIsExact ? formatCount(totalCount) : `${formatCount(totalCount)}+`,
    totalPages: totalIsExact && pageSize > 0 ? Math.max(1, Math.ceil(totalCount / pageSize)) : 0,
  };
};

const PaginationArrowIcon: React.FC<{ direction: 'previous' | 'next' }> = ({ direction }) => (
  <svg
    className="table-pagination-button-icon"
    viewBox="0 0 16 16"
    width="16"
    height="16"
    aria-hidden="true"
    focusable="false"
  >
    {direction === 'previous' ? (
      <path d="M10.4 3.2 5.6 8l4.8 4.8-1.2 1.2L4 8l5.2-6z" />
    ) : (
      <path d="m5.6 3.2 4.8 4.8-4.8 4.8 1.2 1.2L12 8 6.8 2z" />
    )}
  </svg>
);

// Jumps on Enter or on leaving the field. Mount it with the page as its key.
const PageJumpInput: React.FC<{
  pageIndex: number;
  totalPages: number;
  disabled: boolean;
  onPageJump: (page: number) => void;
}> = ({ pageIndex, totalPages, disabled, onPageJump }) => {
  const [draft, setDraft] = useState(String(pageIndex));
  const commit = (typed: string) => {
    const page = Math.min(Number(typed), totalPages);
    // Only a successful landing changes the displayed page. Blur after
    // Enter must not resubmit a request that already failed.
    setDraft(String(pageIndex));
    if (page < 1 || page === pageIndex) {
      return;
    }
    onPageJump(page);
  };

  return (
    <NumberInput
      className="table-pagination-page-jump-input"
      value={draft}
      min={1}
      max={totalPages}
      disabled={disabled}
      aria-label={`Page ${pageIndex} of ${totalPages} — edit to jump`}
      title={`Go to page (1 to ${formatCount(totalPages)})`}
      onChange={(event) => setDraft(event.target.value)}
      onKeyDown={(event) => {
        if (event.key === 'Enter') {
          commit(event.currentTarget.value);
        }
      }}
      onBlur={(event) => commit(event.target.value)}
    />
  );
};

const TablePaginationControls: React.FC<TablePaginationControlsProps> = ({
  idPrefix,
  pageIndex,
  pageSize,
  visibleItemCount,
  pageSizeOptions,
  totalCount,
  totalIsExact,
  hasPrevious,
  hasNext,
  loading,
  onPrevious,
  onNext,
  onPageSizeChange,
  onPageJump,
}) => {
  // Tables of one view can be mounted together (attached tables share their
  // view's idPrefix), so the control's id also carries this instance.
  const instanceId = useId().replace(/:/g, '');
  const pageOptions = useMemo<DropdownOption[]>(
    () =>
      pageSizeOptions.map((value) => ({
        value: String(value),
        label: String(value),
      })),
    [pageSizeOptions]
  );
  if (
    !shouldRenderTablePaginationControls({
      pageSizeOptions,
      totalCount,
      hasPrevious,
      hasNext,
    })
  ) {
    return null;
  }

  const { rangeLabel, totalLabel, totalPages } = paginationStatus({
    pageIndex,
    pageSize,
    visibleItemCount,
    totalCount,
    totalIsExact,
  });
  const canJump = totalIsExact && totalPages > 1;
  const pageNavigationModifiers = isMacPlatform() ? { meta: true } : { ctrl: true };
  const previousPageTitle = `Previous page (${formatShortcut('ArrowLeft', pageNavigationModifiers)})`;
  const nextPageTitle = `Next page (${formatShortcut('ArrowRight', pageNavigationModifiers)})`;

  return (
    <nav className="table-pagination-controls" aria-label="Table pagination">
      <div className="table-pagination-page-size">
        <span className="table-pagination-page-size-label">Rows per page</span>
        <Dropdown
          id={`${idPrefix}-${instanceId}-page-size`}
          name={`${idPrefix}-page-size`}
          ariaLabel="Rows per page"
          value={String(pageSize)}
          options={pageOptions}
          onChange={(value) => {
            const rawValue = Array.isArray(value) ? value[0] : value;
            const next = Number(rawValue);
            if (pageSizeOptions.includes(next)) {
              onPageSizeChange(next);
            }
          }}
          renderValue={(value, options) => {
            const selected = options.find((option) => option.value === value);
            return selected?.label ?? String(pageSize);
          }}
        />
      </div>
      <div className="table-pagination-status" aria-live="polite">
        <span className="table-pagination-range">
          {rangeLabel} of {totalLabel}
        </span>
        <output
          className="table-pagination-progress"
          aria-label={loading ? 'Page request in progress' : undefined}
          aria-hidden={loading ? undefined : true}
        />
      </div>
      <div className="table-pagination-buttons">
        <button
          type="button"
          className="table-pagination-button"
          onClick={onPrevious}
          disabled={!hasPrevious || loading}
          aria-label="Previous page"
          title={previousPageTitle}
        >
          <PaginationArrowIcon direction="previous" />
        </button>
        {onPageJump && canJump ? (
          <span className="table-pagination-page-jump">
            <PageJumpInput
              key={pageIndex}
              pageIndex={pageIndex}
              totalPages={totalPages}
              disabled={loading}
              onPageJump={onPageJump}
            />
            <span className="table-pagination-page-jump-total">/ {formatCount(totalPages)}</span>
          </span>
        ) : null}
        <button
          type="button"
          className="table-pagination-button"
          onClick={onNext}
          disabled={!hasNext || loading}
          aria-label="Next page"
          title={nextPageTitle}
        >
          <PaginationArrowIcon direction="next" />
        </button>
      </div>
    </nav>
  );
};

export default TablePaginationControls;
