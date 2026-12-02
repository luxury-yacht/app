/**
 * frontend/src/shared/components/tables/hooks/useGridTableController.tsx
 *
 * Orchestration hook for GridTable. Wires together all sub-hooks (filters,
 * hover, focus, context menu, shortcuts, column widths, virtualization,
 * pagination, row rendering, header row, etc.) and returns the minimal set
 * of values the render section needs.
 *
 * Extracted from GridTable.tsx — no behavioral change, purely mechanical.
 */

import CustomMetadataColumnEditor, {
  type CustomMetadataColumnEditorState,
} from '@shared/components/tables/CustomMetadataColumnEditor';
import {
  buildCustomMetadataGridColumns,
  collectAvailableCustomMetadataKeys,
} from '@shared/components/tables/customMetadataColumns';
import type { GridTableProps } from '@shared/components/tables/GridTable.types';
import { getTextContent } from '@shared/components/tables/GridTable.utils';
import { useGridTableKeyboardScopes } from '@shared/components/tables/GridTableKeys';
import { hasNarrowingGridTableFilters } from '@shared/components/tables/gridTableFilterState';
import { useColumnOrderController } from '@shared/components/tables/hooks/useColumnOrderController';
import { useColumnVisibilityController } from '@shared/components/tables/hooks/useColumnVisibilityController';
import {
  type GridTableBatchContextValue,
  useGridTableBatchSelection,
} from '@shared/components/tables/hooks/useGridTableBatchSelection';
import { useGridTableCellCache } from '@shared/components/tables/hooks/useGridTableCellCache';
import { useGridTableColumnLayout } from '@shared/components/tables/hooks/useGridTableColumnLayout';
import { useGridTableColumnsDropdown } from '@shared/components/tables/hooks/useGridTableColumnsDropdown';
import { useGridTableExternalWidths } from '@shared/components/tables/hooks/useGridTableExternalWidths';
import {
  useGridTableFilterModel,
  useGridTableFiltersPresentation,
} from '@shared/components/tables/hooks/useGridTableFiltersWiring';
import { useGridTableHeaderActions } from '@shared/components/tables/hooks/useGridTableHeaderActions';
import { useGridTableHeaderRow } from '@shared/components/tables/hooks/useGridTableHeaderRow';
import type { HoverState } from '@shared/components/tables/hooks/useGridTableHoverSync';
import { useGridTableInteractionWiring } from '@shared/components/tables/hooks/useGridTableInteractionWiring';
import { useGridTableKeyboardNavigation } from '@shared/components/tables/hooks/useGridTableKeyboardNavigation';
import { useGridTableLocalPagination } from '@shared/components/tables/hooks/useGridTableLocalPagination';
import { useGridTableProfiler } from '@shared/components/tables/hooks/useGridTableProfiler';
import {
  type RenderRowDetailFn,
  useGridTableRowDetailRenderer,
  useGridTableRowDetailState,
} from '@shared/components/tables/hooks/useGridTableRowDetail';
import { useGridTableRowDetailNavigation } from '@shared/components/tables/hooks/useGridTableRowDetailNavigation';
import type { RenderRowContentFn } from '@shared/components/tables/hooks/useGridTableRowRenderer';
import { useGridTableRowRenderer } from '@shared/components/tables/hooks/useGridTableRowRenderer';
import { useGridTableScreenOrderNavigation } from '@shared/components/tables/hooks/useGridTableScreenOrderNavigation';
import { useGridTableSelectAllKey } from '@shared/components/tables/hooks/useGridTableSelectAllKey';
import { useGridTableShortcuts } from '@shared/components/tables/hooks/useGridTableShortcuts';
import { useGridTableVirtualization } from '@shared/components/tables/hooks/useGridTableVirtualization';
import {
  recordGridTablePerformanceSample,
  recordGridTablePerformanceSnapshot,
  recordGridTableScrollFrameSample,
} from '@shared/components/tables/performance/gridTablePerformanceStore';
import type { MutableRefObject, ReactElement, ReactNode, RefObject } from 'react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';

type GridTableProfilerOptions = NonNullable<Parameters<typeof useGridTableProfiler>[0]>;

const getProfilerOptions = (diagnosticsLabel: string | undefined): GridTableProfilerOptions => {
  const sampleLabel = diagnosticsLabel ? `${diagnosticsLabel} scroll` : 'GridTable scroll';
  if (!diagnosticsLabel) {
    return { sampleLabel, sampleWindowMs: 2000, minSampleCount: 10 };
  }
  return {
    sampleLabel,
    sampleWindowMs: 2000,
    minSampleCount: 10,
    onFrameSample: (sample) => {
      recordGridTableScrollFrameSample(diagnosticsLabel, sample);
    },
    onRenderSample: (phase, actualDuration) => {
      recordGridTablePerformanceSample(diagnosticsLabel, 'render', actualDuration, {
        renderPhase: phase,
      });
    },
  };
};

interface LoadingOverlayState {
  show: boolean;
  message: string;
}

const resolveLoadingOverlay = (
  loading: boolean,
  displayedRowCount: number,
  loadingOverlay: { show: boolean; message?: string } | undefined
): LoadingOverlayState => ({
  show: loadingOverlay?.show ?? (loading && displayedRowCount > 0),
  message: loadingOverlay?.message ?? 'Refreshing...',
});

interface ClusterKeyCheckOptions<T> {
  data: T[];
  keyExtractor: (item: T, index: number) => string;
  keyExtractorRef: MutableRefObject<(item: T, index: number) => string>;
  clusterKeyCheckRef: MutableRefObject<boolean>;
  warnDevOnce: (message: string) => void;
}

function checkClusterScopedKey<T>({
  data,
  keyExtractor,
  keyExtractorRef,
  clusterKeyCheckRef,
  warnDevOnce,
}: ClusterKeyCheckOptions<T>): void {
  if (keyExtractorRef.current !== keyExtractor) {
    keyExtractorRef.current = keyExtractor;
    clusterKeyCheckRef.current = false;
  }
  if (!import.meta.env.DEV || clusterKeyCheckRef.current || data.length === 0) {
    return;
  }
  clusterKeyCheckRef.current = true;
  const sampleKey = keyExtractor(data[0], 0);
  if (!sampleKey.includes('|')) {
    warnDevOnce(
      `GridTable: keyExtractor returned "${sampleKey}" which does not appear ` +
        `cluster-scoped (missing "|" separator). Use buildClusterScopedKey() ` +
        'to prevent key collisions in multi-cluster views.'
    );
  }
}

// ---------------------------------------------------------------------------
// Return type — every value the render section of GridTable consumes
// ---------------------------------------------------------------------------

export interface GridTableControllerResult<T> {
  // Refs needed by sub-components
  wrapperRef: RefObject<HTMLDivElement | null>;
  gridRef: RefObject<HTMLTableElement | null>;
  tableRef: RefObject<HTMLTableSectionElement | null>;
  headerInnerRef: RefObject<HTMLTableElement | null>;

  // Filtered data
  tableData: T[];
  filtersNode: ReactNode;
  paginationControls: ReactNode;

  // Focus
  focusedRowKey: string | null;
  handleWrapperFocus: (e: React.FocusEvent<HTMLElement>) => void;
  handleWrapperBlur: (e: React.FocusEvent<HTMLElement>) => void;
  /** The table body's own key handling; absent when it has none. */
  handleBodyKeyDown?: (e: React.KeyboardEvent<HTMLElement>) => void;
  handleWrapperBackgroundClick: () => void;

  // Hover
  hoverState: HoverState;

  // Context menu
  contextMenuNode: ReactNode;
  headerContextMenuNode: ReactNode;

  // Virtualization
  shouldVirtualize: boolean;
  virtualRows: T[];
  virtualRange: { start: number; end: number };
  totalVirtualHeight: number;
  getRowTop: (index: number) => number;
  scrollbarWidth: number;

  // Columns
  tableContentWidth: number;
  tableViewportWidth: number;

  // Rendering
  renderRowContent: RenderRowContentFn<T>;
  rowDetailIndexes: readonly number[];
  /** False while a table nested in a row detail holds the keyboard. */
  bodyInTabOrder: boolean;
  renderRowDetail: RenderRowDetailFn<T>;
  headerRow: ReactNode;

  // Loading
  showLoadingOverlay: boolean;
  loadingOverlayMessage: string;

  // Filters
  hasActiveFilters: boolean;
  onClearFilters: () => void;

  // Profiler
  wrapWithProfiler: (node: ReactElement) => ReactElement;

  // Batch select
  batchContext: GridTableBatchContextValue | null;
  batchBar: ReactNode;
}

// ---------------------------------------------------------------------------
// The hook
// ---------------------------------------------------------------------------

export function useGridTableController<T>({
  data: inputData,
  columns: declaredColumns,
  customMetadataColumns,
  keyExtractor,
  getRowClassName,
  isRowSelected,
  getRowStyle,
  onRowClick,
  onRowPointerClick,
  onSelectAllRows,
  onRowExpandToggle,
  onRowSelectionClear,
  onSort,
  sortConfig,
  loading = false,
  hideHeader = false,
  enableContextMenu = false,
  getCustomContextMenuItems,
  useShortNames = false,
  columnWidths: controlledColumnWidths = null,
  onColumnWidthsChange,
  enableColumnResizing = true,
  columnVisibility = null,
  onColumnVisibilityChange,
  columnOrder = null,
  onColumnOrderChange,
  enableColumnVisibilityMenu = true,
  paginationControls: externalPaginationControls,
  localPagination,
  onPagePrevious,
  onPageNext,
  canPagePrevious = false,
  canPageNext = false,
  virtualization,
  loadingOverlay,
  filters,
  fetchAllRows,
  exportFilename,
  diagnosticsLabel,
  diagnosticsMode = 'local',
  rowDetail,
  batchSelection,
}: GridTableProps<T>): GridTableControllerResult<T> {
  const sourceData = useMemo<T[]>(
    () => (Array.isArray(inputData) ? inputData : ([] as T[])),
    [inputData]
  );
  const totalDataCount = sourceData.length;
  const wrapperRef = useRef<HTMLDivElement>(null);
  const gridRef = useRef<HTMLTableElement>(null);
  const tableRef = useRef<HTMLTableSectionElement>(null);
  const headerInnerRef = useRef<HTMLTableElement | null>(null);
  const previousInputDataRef = useRef(inputData);
  const contextMenuActiveRef = useRef(false);
  const clusterKeyCheckRef = useRef(false);
  const keyExtractorRef = useRef(keyExtractor);
  const [customColumnEditorState, setCustomColumnEditorState] =
    useState<CustomMetadataColumnEditorState | null>(null);
  const externalColumnWidths = useGridTableExternalWidths(controlledColumnWidths);
  const columns = useMemo(
    () => [
      ...declaredColumns,
      ...buildCustomMetadataGridColumns<T>(customMetadataColumns?.definitions ?? []),
    ],
    [customMetadataColumns?.definitions, declaredColumns]
  );
  const customMetadataColumnKeys = useMemo(
    () => new Set(customMetadataColumns?.definitions.map((definition) => definition.key) ?? []),
    [customMetadataColumns?.definitions]
  );
  const availableCustomMetadataKeys = useMemo(
    () => (customColumnEditorState === null ? [] : collectAvailableCustomMetadataKeys(sourceData)),
    [customColumnEditorState, sourceData]
  );
  const handleAddCustomMetadataColumn = useCallback(() => {
    setCustomColumnEditorState({ mode: 'create' });
  }, []);
  const handleEditCustomMetadataColumn = useCallback(
    (key: string) => {
      const definition = customMetadataColumns?.definitions.find((column) => column.key === key);
      if (definition) {
        setCustomColumnEditorState({ mode: 'edit', definition });
      }
    },
    [customMetadataColumns?.definitions]
  );
  const handleRemoveCustomMetadataColumn = useCallback(
    (key: string) => {
      customMetadataColumns?.onChange(
        customMetadataColumns.definitions.filter((definition) => definition.key !== key)
      );
    },
    [customMetadataColumns]
  );
  const handleCloseCustomMetadataColumnEditor = useCallback(() => {
    setCustomColumnEditorState(null);
  }, []);

  const { wrapWithProfiler, warnDevOnce, startFrameSampler, stopFrameSampler } =
    useGridTableProfiler(getProfilerOptions(diagnosticsLabel));

  const {
    orderedColumns,
    moveColumn,
    reorderColumn,
    reorderVisibleColumn,
    canResetColumnOrder,
    resetColumnOrder,
  } = useColumnOrderController({
    columns,
    columnOrder,
    onColumnOrderChange,
  });

  const { renderedColumns, isColumnVisible, applyVisibilityChanges, lockedColumns } =
    useColumnVisibilityController<T>({
      columns: orderedColumns,
      columnVisibility,
      onColumnVisibilityChange,
    });

  const filterModel = useGridTableFilterModel<T>({
    data: sourceData,
    filters,
    diagnosticsLabel,
  });
  const {
    filteringEnabled,
    tableData: filteredData,
    activeFilters,
    filterSignature,
    filtersContainerRef,
    filterFocusIndexRef,
    handleFilterReset,
  } = filterModel;

  const localPage = useGridTableLocalPagination({
    data: filteredData,
    config: localPagination,
    resetIdentity: `${filterSignature}|${sortConfig?.key ?? ''}|${sortConfig?.direction ?? ''}`,
  });
  const {
    data: tableData,
    controls: paginationControls,
    onPrevious: resolvedPagePrevious,
    onNext: resolvedPageNext,
    canPagePrevious: resolvedCanPagePrevious,
    canPageNext: resolvedCanPageNext,
  } = localPagination
    ? localPage
    : {
        data: localPage.data,
        controls: externalPaginationControls,
        onPrevious: onPagePrevious,
        onNext: onPageNext,
        canPagePrevious,
        canPageNext,
      };

  const batch = useGridTableBatchSelection<T>({
    batchSelection,
    tableData,
    keyExtractor,
    orderedColumns,
    renderedColumns,
    onColumnWidthsChange,
    isRowSelected,
  });

  useEffect(() => {
    if (!diagnosticsLabel) {
      previousInputDataRef.current = inputData;
      return;
    }

    const inputReferenceChanged = previousInputDataRef.current !== inputData;
    recordGridTablePerformanceSnapshot(diagnosticsLabel, {
      mode: diagnosticsMode,
      inputRows: totalDataCount,
      sourceRows: totalDataCount,
      displayedRows: tableData.length,
      inputReferenceChanged,
    });
    previousInputDataRef.current = inputData;
  }, [diagnosticsLabel, diagnosticsMode, inputData, tableData.length, totalDataCount]);

  // Whether any filter is actively narrowing results (search text, kind, or namespace selections).
  const hasActiveFilters = filteringEnabled && hasNarrowingGridTableFilters(activeFilters);

  const { message: loadingOverlayMessage, show: showLoadingOverlay } = resolveLoadingOverlay(
    loading,
    tableData.length,
    loadingOverlay
  );

  const rowDetailState = useGridTableRowDetailState(rowDetail, tableData, keyExtractor);
  // The keyboard (and the one row highlight) is either in this table's rows or
  // in a table nested in one of its row details.
  const rowDetailNavigation = useGridTableRowDetailNavigation({
    wrapperRef,
    openRows: rowDetailState.openRows,
    onRowSelectionClear,
  });
  const { holdsKeyboard } = rowDetailNavigation;

  const {
    hoverState,
    hoverRowRef,
    updateHoverForElement,
    scheduleHeaderSync,
    focusedRowIndex,
    focusedRowKey,
    focusByIndex,
    suppressFocusedRowHighlight,
    shortcutsActive,
    lastNavigationMethodRef,
    handleWrapperFocus,
    handleWrapperBlur,
    handleWrapperBackgroundClick,
    handleRowClick,
    getRowClassNameWithFocus,
    contextMenuNode,
    handleCellContextMenu,
    openFocusedRowContextMenu,
    isContextMenuVisible,
    handleRowMouseEnter,
    handleRowMouseLeave,
    activateFocusedRow,
  } = useGridTableInteractionWiring<T>({
    tableData,
    columns: orderedColumns,
    keyExtractor,
    getRowClassName,
    onRowClick,
    onRowPointerClick,
    onBatchRowPointerClick: batch.handleRowPointerClick,
    onRowSelectionClear,
    enableContextMenu,
    getCustomContextMenuItems,
    sortConfig,
    onSort,
    wrapperRef,
    gridRef,
    headerInnerRef,
    hideHeader,
    contextMenuActiveRef,
    keyboardDetailKey: rowDetailNavigation.keyboardDetailKey,
    holdsKeyboard,
  });

  const {
    columnVirtualizationConfig,
    columnRenderModels,
    columnWindowRange,
    updateColumnWindowRange,
    tableContentWidth,
    handleResizeStart,
    handleResizeKeyDown,
    autoSizeColumn,
    markVisibleAutoColumnsDirty,
    canResetAutoWidthColumns: layoutCanResetAutoWidthColumns,
    resetAutoWidthColumns: resetLayoutAutoWidthColumns,
  } = useGridTableColumnLayout<T>({
    columns: batch.layoutColumns,
    renderedColumns: batch.layoutRenderedColumns,
    tableRef,
    wrapperRef,
    tableData,
    controlledColumnWidths,
    externalColumnWidths,
    enableColumnResizing,
    onColumnWidthsChange: batch.saveColumnWidths,
    useShortNames,
    virtualization,
  });

  const columnsDropdownConfig = useGridTableColumnsDropdown({
    columns: orderedColumns,
    lockedColumns,
    isColumnVisible,
    applyVisibilityChanges,
    enableColumnVisibilityMenu,
    canReorderColumns: columnOrder === null || onColumnOrderChange !== undefined,
    moveColumn,
    reorderColumn,
    canResetColumnOrder,
    resetColumnOrder,
    canResetAutoWidthColumns: layoutCanResetAutoWidthColumns,
    resetAutoWidthColumns: resetLayoutAutoWidthColumns,
    customMetadataColumnKeys,
    onAddCustomMetadataColumn: customMetadataColumns ? handleAddCustomMetadataColumn : undefined,
    onEditCustomMetadataColumn: customMetadataColumns ? handleEditCustomMetadataColumn : undefined,
    onRemoveCustomMetadataColumn: customMetadataColumns
      ? handleRemoveCustomMetadataColumn
      : undefined,
  });

  const filtersPresentation = useGridTableFiltersPresentation<T>({
    filterModel,
    data: sourceData,
    totalDataCount,
    filters,
    columnsDropdown: columnsDropdownConfig ?? undefined,
    exportColumns: renderedColumns,
    getTextContent,
    fetchAllRows,
    exportFilename,
    // The filter shortcut finds the filter of the table holding the keyboard.
    holdsKeyboard,
    batchToolbarItems: batch.toolbarItems,
  });
  const filtersNode = (
    <>
      {filtersPresentation}
      {!!customMetadataColumns && (
        <CustomMetadataColumnEditor
          state={customColumnEditorState}
          definitions={customMetadataColumns.definitions}
          availableKeys={availableCustomMetadataKeys}
          onChange={customMetadataColumns.onChange}
          onClose={handleCloseCustomMetadataColumnEditor}
        />
      )}
    </>
  );

  const { getCachedCellContent } = useGridTableCellCache<T>({
    renderedColumns: batch.layoutRenderedColumns,
    getTextContent,
    data: tableData,
  });

  const {
    shouldVirtualize,
    virtualRows,
    virtualRange,
    virtualRowHeight,
    totalVirtualHeight,
    measureRowRef,
    getRowTop,
    scrollbarWidth,
    viewportWidth: tableViewportWidth,
    viewportHeight,
  } = useGridTableVirtualization({
    data: tableData,
    virtualization,
    wrapperRef,
    warnDevOnce,
    keyExtractor,
    filterSignature,
    filteringEnabled,
    scheduleHeaderSync,
    updateHoverForElement,
    hoverRowRef,
    startFrameSampler,
    stopFrameSampler,
    updateColumnWindowRange,
    hideHeader,
    detailHeights: rowDetailState.heights,
  });

  const renderRowDetail = useGridTableRowDetailRenderer({
    rowDetail,
    state: rowDetailState,
    getRowTop,
    viewportWidth: tableViewportWidth,
    viewportHeight,
    gridRef,
    focusByIndex,
    lastNavigationMethodRef,
    getNavigation: rowDetailNavigation.getNavigation,
  });
  // An open row also carries its detail's group class, so the two read as one block.
  const openDetailRows = rowDetailState.openRows;
  const getGroupClassName = rowDetail?.getGroupClassName;
  const getRowClassNameWithDetail = useCallback(
    (item: T, index: number) => {
      const base = getRowClassNameWithFocus(item, index);
      if (openDetailRows.get(index) !== keyExtractor(item, index)) {
        return base;
      }
      return [base, 'gridtable-row--detail-open', getGroupClassName?.(item)]
        .filter(Boolean)
        .join(' ');
    },
    [getGroupClassName, getRowClassNameWithFocus, keyExtractor, openDetailRows]
  );
  const rowDetailIndexes = useMemo(() => Array.from(openDetailRows.keys()), [openDetailRows]);

  // The dirty queue hashes rendered cells before measuring. Row virtualization changes that
  // visible signature without changing the callback identity, so both range bounds must invalidate
  // this effect after the new virtual rows commit.
  useEffect(() => {
    void virtualRange.start;
    void virtualRange.end;
    markVisibleAutoColumnsDirty();
  }, [markVisibleAutoColumnsDirty, virtualRange.end, virtualRange.start]);

  // A keyboard move carries the only row highlight: it clears the view's row
  // selection, which would otherwise stay lit on the row it was made on.
  const focusByKeyboard = useCallback(
    (index: number) => {
      onRowSelectionClear?.();
      focusByIndex(index);
    },
    [focusByIndex, onRowSelectionClear]
  );
  const { getPageSizeRef, moveSelectionByDelta, jumpToIndex } = useGridTableKeyboardNavigation({
    tableDataLength: tableData.length,
    focusedRowIndex,
    focusedRowKey,
    shortcutsActive,
    focusByIndex: focusByKeyboard,
    lastNavigationMethodRef,
    wrapperRef,
    updateHoverForElement,
    shouldVirtualize,
    virtualRowHeight,
    viewportHeight,
    getRowTop,
  });

  const { moveRow, jumpToStart, jumpToEnd, moveParentRow } = useGridTableScreenOrderNavigation({
    tableData,
    keyExtractor,
    focusedRowIndex,
    openRows: rowDetailState.openRows,
    rowDetailNavigation,
    hasRowDetail: Boolean(rowDetail),
    focusByIndex,
    focusByKeyboard,
    moveSelectionByDelta,
    jumpToIndex,
    gridRef,
    lastNavigationMethodRef,
  });

  // Space only ever expands or collapses a row; a table whose rows do not
  // expand claims it with no action.
  useGridTableKeyboardScopes({
    filteringEnabled,
    filtersContainerRef,
    filterFocusIndexRef,
    wrapperRef,
    gridRef,
    hasRowExpandToggle: Boolean(onRowExpandToggle),
    suppressFocusedRowHighlight,
  });

  const toggleFocusedRow = useCallback(() => {
    const item = focusedRowIndex === null ? undefined : tableData[focusedRowIndex];
    if (onRowExpandToggle && item !== undefined) {
      onRowExpandToggle(item);
    }
    return true;
  }, [focusedRowIndex, onRowExpandToggle, tableData]);

  const handleBodyKeyDown = useGridTableSelectAllKey(onSelectAllRows);

  useGridTableShortcuts({
    shortcutsActive,
    enableContextMenu,
    onOpenFocusedRow: activateFocusedRow,
    onToggleFocusedRow: onRowExpandToggle ? toggleFocusedRow : undefined,
    onOpenContextMenu: openFocusedRowContextMenu,
    moveRow,
    moveSelectionByDelta,
    jumpToStart,
    jumpToEnd,
    moveParentRow,
    getPageSizeRef,
    onPagePrevious: resolvedPagePrevious,
    onPageNext: resolvedPageNext,
    canPagePrevious: resolvedCanPagePrevious,
    canPageNext: resolvedCanPageNext,
    isContextMenuVisible,
  });

  checkClusterScopedKey({
    data: tableData,
    keyExtractor,
    keyExtractorRef,
    clusterKeyCheckRef,
    warnDevOnce,
  });

  const { renderSortIndicator, handleHeaderClick, handleHeaderContextMenu, headerContextMenuNode } =
    useGridTableHeaderActions<T>({
      columns: batch.layoutColumns,
      sortConfig,
      onSort,
      applyVisibilityChanges,
      contextMenuActiveRef,
    });

  const renderRowContent = useGridTableRowRenderer({
    keyExtractor,
    getRowClassName: getRowClassNameWithDetail,
    isRowSelected: batch.isRowSelected,
    getRowStyle,
    handleRowClick,
    handleRowMouseEnter,
    handleRowMouseLeave,
    columnRenderModels,
    columnVirtualizationConfig,
    columnWindowRange,
    handleContextMenu: handleCellContextMenu,
    getCachedCellContent,
    measureRowRef,
  });

  const headerRow = useGridTableHeaderRow({
    columnRenderModels,
    enableColumnResizing,
    handleHeaderContextMenu,
    handleHeaderClick,
    renderSortIndicator,
    handleResizeStart,
    handleResizeKeyDown,
    autoSizeColumn,
    canReorderColumns:
      filteringEnabled && Boolean(columnsDropdownConfig?.onReorderColumn) && !batch.active,
    reorderVisibleColumn,
    sortConfig,
  });

  return {
    wrapperRef,
    gridRef,
    tableRef,
    headerInnerRef,
    tableData,
    filtersNode,
    paginationControls,
    focusedRowKey,
    handleWrapperFocus,
    handleWrapperBlur,
    handleBodyKeyDown,
    handleWrapperBackgroundClick,
    hoverState,
    contextMenuNode,
    headerContextMenuNode,
    shouldVirtualize,
    virtualRows,
    virtualRange,
    totalVirtualHeight,
    getRowTop,
    scrollbarWidth,
    tableContentWidth,
    tableViewportWidth,
    renderRowContent,
    rowDetailIndexes,
    bodyInTabOrder: rowDetailNavigation.keyboardDetailKey === null,
    renderRowDetail,
    headerRow,
    showLoadingOverlay,
    loadingOverlayMessage,
    hasActiveFilters,
    onClearFilters: handleFilterReset,
    wrapWithProfiler,
    batchContext: batch.contextValue,
    batchBar: batch.bar,
  };
}
