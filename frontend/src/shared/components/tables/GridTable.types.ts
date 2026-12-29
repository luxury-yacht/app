/**
 * frontend/src/shared/components/tables/GridTable.types.ts
 *
 * Type definitions for GridTable.types.
 * Defines shared interfaces and payload shapes for the shared components.
 */

import type { ContextMenuItem } from '@shared/components/ContextMenu';
import type { DropdownOption } from '@shared/components/dropdowns/Dropdown';
import type { MultiSelectFilterSelection } from '@shared/components/dropdowns/multiSelectFilterSelection';
import type { IconBarItem } from '@shared/components/IconBar/IconBar';
import type { CustomMetadataColumnDefinition } from '@shared/components/tables/customMetadataColumns';
import type React from 'react';

export type ColumnWidthUnit = 'px' | 'em' | 'rem' | '%';
export type ColumnWidthInput =
  number | `${number}${'px' | 'em' | 'rem' | '%'}` /* explicit unit */ | 'auto';

export interface ColumnWidthState {
  width: number;
  unit: ColumnWidthUnit;
  raw?: ColumnWidthInput | null;
  rawValue?: number | null;
  autoWidth: boolean;
  source: 'column' | 'table' | 'auto' | 'user';
  updatedAt: number;
}

export type GridColumnAlignment = 'left' | 'center' | 'right';

export interface GridColumnAlignmentOptions {
  alignHeader?: GridColumnAlignment;
  alignData?: GridColumnAlignment;
}

export interface GridColumnMeasurementElement {
  tagName: keyof HTMLElementTagNameMap;
  className?: string;
  textContent: string;
}

export interface GridColumnDefinition<T> extends GridColumnAlignmentOptions {
  key: string;
  header: string;
  /** Replaces the header's label, for a control such as a select-all checkbox. */
  renderHeader?: () => React.ReactNode;
  /** Header written by Download when the downloaded values need a unit the screen omits. */
  exportHeader?: string;
  render: (item: T) => React.ReactNode;
  /** Whether the user may hide this column. Defaults to true. */
  hideable?: boolean;
  /** Whether the user may resize this column. Defaults to true. */
  resizable?: boolean;
  sortable?: boolean;
  sortValue?: (item: T) => unknown;
  className?: string;
  width?: ColumnWidthInput;
  minWidth?: ColumnWidthInput;
  maxWidth?: ColumnWidthInput;
  autoSizeMaxWidth?: ColumnWidthInput;
  autoWidth?: boolean;
  /** Inert host markup used when composite-cell box styling affects measured width. */
  measurementElement?: (item: T) => GridColumnMeasurementElement;
  /** Inert visible text used to auto-measure composite cells without mounting them. */
  measurementText?: (item: T) => string;
  /** Groups equivalent rendered values so auto-width measures each distinct sample once. */
  measurementSampleKey?: (item: T) => string;
  disableShortcuts?: boolean | ((item: T) => boolean);
  /** Cell controls repeat row activation and need no Tab stop when the row has an action. */
  rowAction?: boolean;
}

export interface GridTableVirtualizationOptions {
  enabled?: boolean;
  threshold?: number;
  overscan?: number;
  estimateRowHeight?: number;
  columnWindow?: {
    enabled?: boolean;
    overscanColumns?: number;
    stickyStart?: number;
    stickyEnd?: number;
  };
}

export const GRIDTABLE_VIRTUALIZATION_DEFAULT: GridTableVirtualizationOptions = {
  enabled: true,
  threshold: 120,
  overscan: 6,
  estimateRowHeight: 44,
};

export interface GridTableFilterState {
  search: string;
  kinds: MultiSelectFilterSelection;
  namespaces: MultiSelectFilterSelection;
  /** Selected cluster IDs for multi-cluster local tables. */
  clusters: MultiSelectFilterSelection;
  /** Backend-owned query facet selections keyed by the provider's facet name. */
  queryFacets?: Record<string, MultiSelectFilterSelection>;
  includeMetadata: boolean;
}

export interface GridTableQueryFacetDefinition {
  key: string;
  label: string;
  placeholder: string;
  options: DropdownOption[];
  searchable?: boolean;
  bulkActions?: boolean;
  /** Position relative to GridTable's built-in structural filters. */
  placement?: 'before-kinds' | 'after-structural';
  /** Structural selections made invalid when this facet changes. */
  invalidates?: ReadonlyArray<'kinds' | 'namespaces' | 'clusters'>;
}

export interface GridTableFilterAccessors<T> {
  getSearchText?: (row: T) => string | string[] | null | undefined;
  getKind?: (row: T) => string | null | undefined;
  getNamespace?: (row: T) => string | null | undefined;
  getCluster?: (row: T) => string | null | undefined;
}

export interface GridTableFilterOptions {
  searchBehavior?: 'local' | 'query';
  searchPlaceholder?: string;
  kinds?: string[];
  namespaces?: string[];
  /** Cluster IDs and their user-facing context names. */
  clusters?: DropdownOption[];
  /** Additional backend-owned facet controls for query-backed tables. */
  queryFacets?: GridTableQueryFacetDefinition[];
  showKindDropdown?: boolean;
  showNamespaceDropdown?: boolean;
  showClusterDropdown?: boolean;
  namespaceDropdownSearchable?: boolean;
  namespaceDropdownBulkActions?: boolean;
  clusterDropdownSearchable?: boolean;
  clusterDropdownBulkActions?: boolean;
  includeClusterScopedSyntheticNamespace?: boolean;
  /**
   * IconBar items before Download: Include metadata, the view's own icons, a
   * separator, and Favorite, in that order.
   */
  preActions?: IconBarItem[];
  /** IconBar items at the end of the bar, after Columns, such as an attached table's Close. */
  trailingActions?: IconBarItem[];
  /** Override the total item count shown in the filter bar (e.g. server-side total for paginated views). */
  totalCount?: number;
  /**
   * Items in scope before the active filters (the "of M" in "Showing N of M items").
   * Server-paginated views supply it from the backend; local tables derive it from their row count.
   */
  unfilteredTotal?: number;
  /** Indicates whether totalCount is exact; false renders an approximate count. */
  totalIsExact?: boolean;
  /** Set when rows are missing or may be out of date; the footer says so. */
  partialData?: GridTablePartialData;
}

/** What a table is missing. */
export interface GridTablePartialData {
  /** The few words shown in the footer. */
  summary: string;
  /** Full explanations, one sentence or more each, shown on hover. */
  reasons: string[];
}

export interface GridTableFilterConfig<T> {
  enabled: boolean;
  initial?: Partial<GridTableFilterState>;
  value?: GridTableFilterState;
  accessors?: GridTableFilterAccessors<T>;
  options?: GridTableFilterOptions;
  onChange?: (state: GridTableFilterState) => void;
  onReset?: () => void;
}

/**
 * Declares how GridTable diagnostics should interpret row counts and churn for
 * a table family.
 *
 * - `local`: search/filter/sort run over a loaded local row set
 * - `query`: upstream query/filtering shapes the dataset before it reaches the table
 * - `live`: frequent row updates are expected because key fields are time-varying
 */
export type GridTableDiagnosticsMode = 'local' | 'query' | 'live';

export interface GridTableLocalPaginationConfig {
  idPrefix: string;
  pageSize: number;
  pageSizeOptions: readonly number[];
  onPageSizeChange: (value: number) => void;
}

export interface GridTableFilteredEmptyState {
  description: string;
  clearFiltersLabel?: string;
  secondaryAction?: {
    label: string;
    onClick: () => void;
  };
}

/**
 * Each open row shows `render(row)` in a full-width detail directly under it,
 * for example a nested table. The detail is a labelled region whose id is
 * getGridTableRowDetailId(rowKey), for the opening control's aria-controls.
 */
export interface GridTableRowDetail<T> {
  /** keyExtractor keys of the open rows; empty when no row is open. */
  openRowKeys: readonly string[];
  render: (item: T) => React.ReactNode;
  /** Accessible name of the detail region. */
  getLabel: (item: T) => string;
  /**
   * Classes shared by an open row and its detail; a kind color slot
   * (getKindColorClass) tints them as one group.
   */
  getGroupClassName?: (item: T) => string;
}

/** One action in the bar shown over the rows selected in batch-select mode. */
export interface GridTableBatchAction {
  id: string;
  icon: React.ReactNode;
  /** The button's text, stating how many rows it affects. */
  label: string;
  danger?: boolean;
  onRun: () => void;
}

/** A row selected in batch-select mode, with the key that selection is stored under. */
export interface GridTableBatchSelectedRow<T> {
  row: T;
  key: string;
}

/**
 * Batch-select mode, off until the toolbar button turns it on. The view owns
 * the state. Only rows on screen reach getActions.
 */
export interface GridTableBatchSelection<T> {
  active: boolean;
  onActiveChange: (active: boolean) => void;
  selectedKeys: ReadonlySet<string>;
  onSelectedKeysChange: (keys: ReadonlySet<string>) => void;
  getActions: (selected: GridTableBatchSelectedRow<T>[]) => GridTableBatchAction[];
  /** The rows on screen are about to be replaced; actions show but cannot run yet. */
  actionsPending?: boolean;
  /**
   * Tells apart things that share a row key over time, such as an object deleted
   * and recreated under its name. A selection belongs to the instance the user
   * checked, so a replacement shows up unselected.
   */
  getRowInstance?: (row: T) => string | undefined;
}

export interface GridTableProps<T> {
  data: T[];
  columns: GridColumnDefinition<T>[];
  customMetadataColumns?: {
    definitions: CustomMetadataColumnDefinition[];
    onChange: (definitions: CustomMetadataColumnDefinition[]) => void;
  };
  keyExtractor: (item: T, index: number) => string;
  /** Fetch every matching row (all pages); the Download button then copies or saves all of them. */
  fetchAllRows?: () => Promise<T[]>;
  /** Base of the file name Download → Save to File offers. */
  exportFilename?: string;
  diagnosticsLabel?: string;
  diagnosticsMode?: GridTableDiagnosticsMode;
  getRowClassName?: (item: T, index: number) => string | undefined | null;
  /** Declares selected-row semantics independently from presentation classes. */
  isRowSelected?: (item: T, index: number) => boolean;
  getRowStyle?: (item: T, index: number) => React.CSSProperties | undefined;
  onRowClick?: (item: T) => void;
  /**
   * Called for pointer row activation. Controls inside the row are excluded
   * unless they allow the row click (`allowRowClick`). The click comes along so
   * a view that selects several rows can read its modifier keys.
   */
  onRowPointerClick?: (item: T, event: React.MouseEvent) => void;
  /**
   * Expands or collapses a row (its row detail, or the row in place). Space
   * runs it for the focused row; in a table without it, Space does nothing.
   */
  onRowExpandToggle?: (item: T) => void;
  /**
   * Clears the view's row selection: on a click in unused body space, when the
   * keyboard moves between rows, and when focus enters a nested table's rows.
   */
  onRowSelectionClear?: () => void;
  onSort?: (key: string, targetDirection?: 'asc' | 'desc' | null) => void;
  sortConfig?: { key: string; direction: 'asc' | 'desc' | null };
  embedded?: boolean;
  className?: string;
  tableClassName?: string;
  loading?: boolean;
  hideHeader?: boolean;
  enableContextMenu?: boolean;
  getCustomContextMenuItems?: (item: T, columnKey: string) => ContextMenuItem[];
  useShortNames?: boolean;
  columnWidths?: Record<string, ColumnWidthState> | null;
  onColumnWidthsChange?: (widths: Record<string, ColumnWidthState>) => void;
  enableColumnResizing?: boolean;
  columnVisibility?: Record<string, boolean> | null;
  onColumnVisibilityChange?: (visibility: Record<string, boolean>) => void;
  columnOrder?: string[] | null;
  onColumnOrderChange?: (order: string[]) => void;
  enableColumnVisibilityMenu?: boolean;
  emptyMessage?: React.ReactNode;
  /** Optional view-specific copy and action shown only when active filters produce no rows. */
  filteredEmptyState?: GridTableFilteredEmptyState;
  /** Rendered in the table's pagination footer (e.g. cursor pagination controls). */
  paginationControls?: React.ReactNode;
  /**
   * The view's own facts (such as totals), built from every row the filters
   * keep (all pages) and shown at the start of the footer, apart from the
   * pagination controls on the right.
   */
  renderFooterSummary?: (filteredRows: readonly T[]) => React.ReactNode;
  /** Client-side pagination applied after local table filters and sorting. */
  localPagination?: GridTableLocalPaginationConfig;
  /** Ctrl+ArrowLeft (Command+ArrowLeft on macOS) pages back while the table has focus. */
  onPagePrevious?: () => void;
  /** Ctrl+ArrowRight (Command+ArrowRight on macOS) pages forward while the table has focus. */
  onPageNext?: () => void;
  /** Gates the previous-page shortcut (e.g. first page, request in flight). */
  canPagePrevious?: boolean;
  /** Gates the next-page shortcut (e.g. last page, request in flight). */
  canPageNext?: boolean;
  virtualization?: GridTableVirtualizationOptions;
  rowDetail?: GridTableRowDetail<T>;
  /** Adds the toolbar button that turns on batch-select mode. Needs filters enabled. */
  batchSelection?: GridTableBatchSelection<T>;
  loadingOverlay?: {
    show: boolean;
    message?: string;
  };
  filters?: GridTableFilterConfig<T>;
  /**
   * When true, show a passive vertical boundary at the end of the rendered
   * columns whenever the table content is narrower than the visible viewport.
   * This makes the width of the rightmost column clear without enabling resize.
   * Default: true.
   */
  showTrailingColumnBoundary?: boolean;
}

export interface InternalFilterOptions {
  searchBehavior?: 'local' | 'query';
  kinds: DropdownOption[];
  namespaces: DropdownOption[];
  clusters?: DropdownOption[];
  queryFacets?: GridTableQueryFacetDefinition[];
  searchPlaceholder?: string;
  namespaceDropdownSearchable?: boolean;
  namespaceDropdownBulkActions?: boolean;
  clusterDropdownSearchable?: boolean;
  clusterDropdownBulkActions?: boolean;
  preActions?: IconBarItem[];
  trailingActions?: IconBarItem[];
  totalIsExact?: boolean;
}
