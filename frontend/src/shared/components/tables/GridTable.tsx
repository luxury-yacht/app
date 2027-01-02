/**
 * frontend/src/shared/components/tables/GridTable.tsx
 *
 * UI component for GridTable.
 * Handles rendering and interactions for the shared components.
 *
 * All hook orchestration lives in useGridTableController — this file is
 * a thin render shell.
 */

import LoadingSpinner from '@shared/components/LoadingSpinner';
import type React from 'react';
import { memo } from 'react';
import '@styles/components/gridtables.css';
import type {
  GridTablePartialData,
  GridTableProps,
} from '@shared/components/tables/GridTable.types';
import GridTableBody from '@shared/components/tables/GridTableBody';
import GridTableHeader from '@shared/components/tables/GridTableHeader';
import GridTableInitialLoading from '@shared/components/tables/GridTableInitialLoading';
import GridTableLayout from '@shared/components/tables/GridTableLayout';
import { GridTableBatchContext } from '@shared/components/tables/hooks/useGridTableBatchSelection';
import { useGridTableController } from '@shared/components/tables/hooks/useGridTableController';
import PartialDataNote from '@shared/components/tables/PartialDataNote';

export type {
  ColumnWidthInput,
  ColumnWidthState,
  GridColumnAlignmentOptions,
  GridColumnDefinition,
  GridTableBatchAction,
  GridTableDiagnosticsMode,
  GridTableFilterConfig,
  GridTableFilterOptions,
  GridTableFilterState,
  GridTableProps,
  GridTableRowDetail,
  GridTableVirtualizationOptions,
} from '@shared/components/tables/GridTable.types';
export { GRIDTABLE_VIRTUALIZATION_DEFAULT } from '@shared/components/tables/GridTable.types';

/** The note about missing data, the view's own summary, and the page controls, if any. */
function renderFooter(
  partialData: GridTablePartialData | undefined,
  viewSummary: React.ReactNode,
  paginationControls: React.ReactNode
): React.ReactNode {
  const hasSummary = Boolean(partialData || viewSummary);
  if (!hasSummary && !paginationControls) {
    return null;
  }
  return (
    <div className="gridtable-pagination">
      {hasSummary && (
        <div className="gridtable-footer-summary">
          {partialData ? <PartialDataNote {...partialData} /> : null}
          {viewSummary}
        </div>
      )}
      {paginationControls}
    </div>
  );
}

const GridTable = memo(function GridTableComponent<T>(props: GridTableProps<T>) {
  const {
    // Destructure render-only props that aren't passed to the controller
    embedded = false,
    className = '',
    tableClassName = '',
    loading = false,
    hideHeader = false,
    useShortNames = false,
    emptyMessage = 'No data available',
    filteredEmptyState,
    renderFooterSummary,
    showTrailingColumnBoundary = true,
    keyExtractor,
  } = props;

  const {
    wrapperRef,
    gridRef,
    tableRef,
    headerInnerRef,
    tableData,
    filteredData,
    filtersNode,
    handleWrapperFocus,
    handleWrapperBlur,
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
    bodyInTabOrder,
    renderRowDetail,
    headerRow,
    showLoadingOverlay,
    loadingOverlayMessage,
    hasActiveFilters,
    onClearFilters,
    paginationControls,
    wrapWithProfiler,
    batchContext,
    batchBar,
  } = useGridTableController<T>(props);

  const trailingBoundaryOffset =
    showTrailingColumnBoundary &&
    tableContentWidth > 0 &&
    tableViewportWidth > 0 &&
    tableContentWidth < tableViewportWidth - 0.5
      ? tableContentWidth
      : null;

  const headerNode = (
    <GridTableHeader
      headerInnerRef={headerInnerRef}
      tableClassName={tableClassName}
      useShortNames={useShortNames}
      scrollbarWidth={scrollbarWidth}
      headerRow={headerRow}
      hideHeader={hideHeader}
      trailingBoundaryOffset={trailingBoundaryOffset}
    />
  );

  const bodyNode = (
    <GridTableBody
      wrapperRef={wrapperRef}
      gridRef={gridRef}
      tableRef={tableRef}
      tableClassName={tableClassName}
      useShortNames={useShortNames}
      hoverState={hoverState}
      tableData={tableData}
      keyExtractor={keyExtractor}
      emptyMessage={emptyMessage}
      filteredEmptyState={filteredEmptyState || undefined}
      shouldVirtualize={shouldVirtualize}
      virtualRows={virtualRows}
      virtualRangeStart={virtualRange.start}
      totalVirtualHeight={totalVirtualHeight}
      getRowTop={getRowTop}
      renderRowContent={renderRowContent}
      rowDetailIndexes={rowDetailIndexes}
      bodyInTabOrder={bodyInTabOrder}
      renderRowDetail={renderRowDetail}
      onWrapperFocus={handleWrapperFocus}
      onWrapperBlur={handleWrapperBlur}
      onWrapperBackgroundClick={handleWrapperBackgroundClick}
      contentWidth={tableContentWidth}
      viewportWidth={tableViewportWidth}
      loading={loading}
      hasActiveFilters={hasActiveFilters && filteredEmptyState !== false}
      onClearFilters={onClearFilters}
    />
  );

  const footerNode = renderFooter(
    props.filters?.options?.partialData,
    renderFooterSummary?.(filteredData),
    paginationControls
  );

  const loadingOverlayNode = showLoadingOverlay ? (
    <div className="gridtable-loading-overlay" role="status" aria-live="polite">
      <LoadingSpinner message={loadingOverlayMessage} />
    </div>
  ) : null;

  if (loading && tableData.length === 0) {
    return wrapWithProfiler(
      <GridTableInitialLoading
        embedded={embedded}
        className={className}
        message="Loading resources..."
      />
    );
  }

  const mainContent = (
    <GridTableLayout
      embedded={embedded}
      className={className}
      loading={loading}
      loadingOverlay={loadingOverlayNode}
      filters={filtersNode}
      header={headerNode}
      body={bodyNode}
      batchBar={batchBar}
      footer={footerNode}
      contextMenu={
        <>
          {contextMenuNode}
          {headerContextMenuNode}
        </>
      }
    />
  );

  return wrapWithProfiler(
    <GridTableBatchContext.Provider value={batchContext}>
      {mainContent}
    </GridTableBatchContext.Provider>
  );
}) as <T>(props: GridTableProps<T>) => React.ReactElement;

export default GridTable;
