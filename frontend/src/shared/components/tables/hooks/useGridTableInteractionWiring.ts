import type { ContextMenuItem } from '@shared/components/ContextMenu';
import type { GridColumnDefinition } from '@shared/components/tables/GridTable.types';
import { useGridTableContextMenuWiring } from '@shared/components/tables/hooks/useGridTableContextMenuWiring';
import { useGridTableExternalFocus } from '@shared/components/tables/hooks/useGridTableExternalFocus';
import { useGridTableFocusNavigation } from '@shared/components/tables/hooks/useGridTableFocusNavigation';
import { useGridTableHoverFallback } from '@shared/components/tables/hooks/useGridTableHoverFallback';
import type {
  HoverState,
  UpdateHoverOptions,
} from '@shared/components/tables/hooks/useGridTableHoverSync';
import { useGridTableHoverSync } from '@shared/components/tables/hooks/useGridTableHoverSync';
import type React from 'react';
import type { ReactNode, RefObject } from 'react';
import { useCallback } from 'react';
import {
  GRIDTABLE_INTERACTIVE_STOP_SELECTOR,
  useGridTableRowControls,
} from './useGridTableRowControls';

const GRIDTABLE_SHORTCUT_OPT_OUT_SELECTOR = '[data-gridtable-shortcut-optout="true"]';
const GRIDTABLE_ROWCLICK_SUPPRESS_SELECTOR = '[data-gridtable-rowclick="suppress"]';
const GRIDTABLE_ROWCLICK_ALLOW_SELECTOR = '[data-gridtable-rowclick="allow"]';

interface UseGridTableInteractionWiringOptions<T> {
  tableData: T[];
  columns: GridColumnDefinition<T>[];
  keyExtractor: (item: T, index: number) => string;
  getRowClassName?: (item: T, index: number) => string | undefined | null;
  onRowClick?: (item: T) => void;
  onRowPointerClick?: (item: T, event: React.MouseEvent) => void;
  onBatchRowPointerClick?: (item: T, event: React.MouseEvent) => void;
  onRowSelectionClear?: () => void;
  enableContextMenu: boolean;
  getCustomContextMenuItems?: (item: T, columnKey: string) => ContextMenuItem[];
  sortConfig?: { key: string; direction: 'asc' | 'desc' | null };
  onSort?: (key: string, targetDirection?: 'asc' | 'desc' | null) => void;
  wrapperRef: RefObject<HTMLDivElement | null>;
  gridRef: RefObject<HTMLTableElement | null>;
  headerInnerRef: RefObject<HTMLDivElement | null>;
  hideHeader: boolean;
  contextMenuActiveRef: RefObject<boolean>;
  /** The row detail whose nested table holds the keyboard; null when this table's rows do. */
  keyboardDetailKey: string | null;
  /** Whether this table's rows hold the keyboard (and so the one row highlight). */
  holdsKeyboard: boolean;
}

interface GridTableInteractionWiring<T> {
  hoverState: HoverState;
  hoverRowRef: RefObject<HTMLDivElement | null>;
  updateHoverForElement: (element: HTMLDivElement | null, options?: UpdateHoverOptions) => void;
  scheduleHeaderSync: () => void;
  focusedRowIndex: number | null;
  focusedRowKey: string | null;
  focusByIndex: (index: number) => void;
  suppressFocusedRowHighlight: () => void;
  shortcutsActive: boolean;
  lastNavigationMethodRef: RefObject<'pointer' | 'keyboard'>;
  handleWrapperFocus: (event: React.FocusEvent<HTMLElement>) => void;
  handleWrapperBlur: (event: React.FocusEvent<HTMLElement>) => void;
  handleWrapperBackgroundClick: () => void;
  handleRowClick: (item: T, index: number, event: React.MouseEvent) => void;
  getRowClassNameWithFocus: (item: T, index: number) => string;
  contextMenuNode: ReactNode;
  handleCellContextMenu: (
    event: React.MouseEvent,
    columnKey: string,
    item: T | null,
    rowIndex: number
  ) => void;
  openFocusedRowContextMenu: () => boolean;
  isContextMenuVisible: boolean;
  handleRowMouseEnter: (element: HTMLDivElement) => void;
  handleRowMouseLeave: (element?: HTMLDivElement | null) => void;
  activateFocusedRow: () => boolean;
}

export function useGridTableInteractionWiring<T>({
  tableData,
  columns,
  keyExtractor,
  getRowClassName,
  onRowClick,
  onRowPointerClick,
  onBatchRowPointerClick,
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
  keyboardDetailKey,
  holdsKeyboard,
}: UseGridTableInteractionWiringOptions<T>): GridTableInteractionWiring<T> {
  const isShortcutOptOutTarget = useCallback((target: EventTarget | null) => {
    if (!(target instanceof HTMLElement)) {
      return false;
    }
    return Boolean(
      target.closest(
        `${GRIDTABLE_SHORTCUT_OPT_OUT_SELECTOR}, ${GRIDTABLE_INTERACTIVE_STOP_SELECTOR}`
      )
    );
  }, []);

  const shouldIgnoreRowClick = useCallback((event: React.MouseEvent) => {
    if (event.defaultPrevented || event.isDefaultPrevented?.() || event.isPropagationStopped?.()) {
      return true;
    }
    // Element, not HTMLElement: a click on an icon (SVG) inside a control counts as the control's.
    const target = event.target;
    if (!(target instanceof Element)) {
      return false;
    }
    const isControl = Boolean(target.closest(GRIDTABLE_INTERACTIVE_STOP_SELECTOR));
    // No pointer made this click, so the keyboard did. It reaches a row's controls
    // and the row separately, so Enter on a control never also activates the row.
    if (isControl && event.detail === 0) {
      return true;
    }
    if (target.closest(GRIDTABLE_ROWCLICK_ALLOW_SELECTOR)) {
      return false;
    }
    return isControl || Boolean(target.closest(GRIDTABLE_ROWCLICK_SUPPRESS_SELECTOR));
  }, []);

  const {
    hoverState,
    hoverRowRef,
    updateHoverForElement,
    handleRowMouseEnter,
    handleRowMouseLeave,
    scheduleHeaderSync,
  } = useGridTableHoverSync({
    wrapperRef,
    headerInnerRef,
    hideHeader,
  });

  const {
    focusedRowIndex,
    focusedRowKey,
    setFocusedRowKey,
    focusByIndex,
    suppressFocusedRowHighlight,
    isWrapperFocused,
    shortcutsActive,
    pendingPointerFocusRef,
    lastNavigationMethodRef,
    handleWrapperFocus,
    handleWrapperBlur,
    handleRowClick,
    handleRowContextMenu,
    getRowClassNameWithFocus,
  } = useGridTableFocusNavigation<T>({
    tableData,
    keyExtractor,
    onRowClick,
    onRowPointerClick,
    onBatchRowPointerClick,
    isShortcutOptOutTarget,
    wrapperRef,
    focusRef: gridRef,
    updateHoverForElement,
    getRowClassName,
    shouldIgnoreRowClick,
    holdsKeyboard,
  });

  useGridTableRowControls(
    wrapperRef,
    gridRef,
    focusedRowKey,
    Boolean(onRowClick),
    keyboardDetailKey
  );

  useGridTableExternalFocus<T>({
    tableData,
    keyExtractor,
    setFocusedRowKey,
    wrapperRef,
  });

  const {
    contextMenuNode,
    handleCellContextMenu,
    openFocusedRowContextMenu,
    isContextMenuVisible,
  } = useGridTableContextMenuWiring<T>({
    enableContextMenu,
    columns,
    tableData,
    keyExtractor,
    sortConfig,
    getCustomContextMenuItems,
    onSort,
    focusedRowIndex,
    focusedRowKey,
    wrapperRef,
    focusRef: gridRef,
    contextMenuActiveRef,
    onRowContextMenu: handleRowContextMenu,
  });

  const handleRowMouseEnterWithReset = useCallback(
    (element: HTMLDivElement) => {
      if (
        isWrapperFocused &&
        !shortcutsActive &&
        !contextMenuActiveRef.current &&
        !document.activeElement?.closest('.gridtable-row')
      ) {
        setFocusedRowKey(null);
      }
      handleRowMouseEnter(element);
    },
    [contextMenuActiveRef, handleRowMouseEnter, isWrapperFocused, shortcutsActive, setFocusedRowKey]
  );

  const handleWrapperBackgroundClick = useCallback(() => {
    pendingPointerFocusRef.current = false;
    setFocusedRowKey(null);
    updateHoverForElement(null);
    onRowSelectionClear?.();
  }, [onRowSelectionClear, pendingPointerFocusRef, setFocusedRowKey, updateHoverForElement]);

  const handleRowMouseLeaveWithReset = useCallback(
    (element?: HTMLDivElement | null) => {
      if (contextMenuActiveRef.current) {
        return;
      }
      handleRowMouseLeave(element);
    },
    [contextMenuActiveRef, handleRowMouseLeave]
  );

  const activateFocusedRow = useCallback(() => {
    if (
      focusedRowIndex === null ||
      focusedRowIndex === undefined ||
      focusedRowIndex < 0 ||
      focusedRowIndex >= tableData.length
    ) {
      return false;
    }
    const item = tableData[focusedRowIndex];
    onRowClick?.(item);
    return true;
  }, [focusedRowIndex, onRowClick, tableData]);

  useGridTableHoverFallback({
    hoverStateVisible: hoverState.visible,
    wrapperRef,
    updateHoverForElement,
    tableLength: tableData.length,
  });

  return {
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
    handleRowMouseEnter: handleRowMouseEnterWithReset,
    handleRowMouseLeave: handleRowMouseLeaveWithReset,
    activateFocusedRow,
  };
}
