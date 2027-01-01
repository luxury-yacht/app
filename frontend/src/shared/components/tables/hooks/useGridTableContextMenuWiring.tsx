/**
 * frontend/src/shared/components/tables/hooks/useGridTableContextMenuWiring.tsx
 *
 * React hook for useGridTableContextMenuWiring.
 * Encapsulates state and side effects for the shared components.
 */

import type { ContextMenuItem } from '@shared/components/ContextMenu';
import ContextMenu from '@shared/components/ContextMenu';
import type { GridColumnDefinition } from '@shared/components/tables/GridTable.types';
import {
  findGridTableCellByColumnKey,
  findGridTableRowByKey,
} from '@shared/components/tables/GridTable.utils';
import { useGridTableContextMenu } from '@shared/components/tables/hooks/useGridTableContextMenu';
import { useGridTableContextMenuItems } from '@shared/components/tables/hooks/useGridTableContextMenuItems';
import type { MouseEvent, RefObject } from 'react';
import { useCallback, useLayoutEffect, useMemo, useRef } from 'react';

// Owns GridTable's context menu lifecycle: builds items, opens from pointer or
// keyboard, tracks active state/restore target, and exposes the rendered node
// plus handlers so the main component only has to wire callbacks.

type ContextMenuWiringOptions<T> = {
  enableContextMenu: boolean;
  columns: GridColumnDefinition<T>[];
  tableData: T[];
  keyExtractor: (item: T, index: number) => string;
  sortConfig: { key: string; direction: 'asc' | 'desc' | null } | undefined;
  getCustomContextMenuItems?: (item: T, columnKey: string) => ContextMenuItem[];
  onSort?: (key: string, targetDirection?: 'asc' | 'desc' | null) => void;
  focusedRowIndex: number | null;
  focusedRowKey: string | null;
  wrapperRef: RefObject<HTMLDivElement | null>;
  focusRef: RefObject<HTMLTableElement | null>;
  contextMenuActiveRef?: RefObject<boolean>;
  /** Runs when a right-click opens a row's menu, so the row can be marked. */
  onRowContextMenu?: (item: T, rowIndex: number, event: MouseEvent) => void;
};

function menuAnchor(wrapper: HTMLElement, rowKey: string, columnKey?: string) {
  const row = findGridTableRowByKey(wrapper, rowKey);
  if (!row) {
    return null;
  }
  const cell =
    (columnKey ? findGridTableCellByColumnKey(row, columnKey) : null) ??
    row.querySelector<HTMLElement>('.grid-cell');
  return { element: cell ?? row, columnKey: cell?.dataset.column ?? columnKey };
}

// Builds all context-menu wiring for GridTable (items, open/close handlers, node rendering)
// so the main component doesn't have to juggle the refs and lifecycle details inline.
export function useGridTableContextMenuWiring<T>(options: ContextMenuWiringOptions<T>) {
  const {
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
    focusRef,
    contextMenuActiveRef: externalContextMenuActiveRef,
    onRowContextMenu,
  } = options;

  const internalContextMenuActiveRef = useRef(false);
  const contextMenuActiveRef = externalContextMenuActiveRef ?? internalContextMenuActiveRef;
  const contextMenuRestoreTargetRef = useRef<HTMLElement | null>(null);

  const getContextMenuItems = useGridTableContextMenuItems({
    columns,
    getCustomContextMenuItems,
    onSort,
    sortConfig,
  });

  const {
    contextMenu: openedMenu,
    openCellContextMenu,
    openCellContextMenuFromKeyboard,
    closeContextMenu,
  } = useGridTableContextMenu<T>({
    enableContextMenu,
    columns,
    getCustomContextMenuItems,
    onSort,
  });

  const beginContextMenuInteraction = useCallback(
    (fallbackTarget?: HTMLElement | null) => {
      contextMenuActiveRef.current = true;
      const activeEl =
        fallbackTarget ??
        (typeof document !== 'undefined' && document.activeElement instanceof HTMLElement
          ? document.activeElement
          : null);
      contextMenuRestoreTargetRef.current = activeEl ?? focusRef.current;
    },
    [contextMenuActiveRef, focusRef]
  );

  const clearMenu = useCallback(() => {
    closeContextMenu();
    contextMenuActiveRef.current = false;
    contextMenuRestoreTargetRef.current = null;
  }, [closeContextMenu, contextMenuActiveRef]);

  // Another window can switch this table's cluster without an outside click.
  // Drop a menu whose original row lost focus or left the page, without
  // redirecting focus away from the destination.
  const currentRowKey = focusedRowIndex === null ? null : focusedRowKey;
  const contextMenu =
    openedMenu && (openedMenu.rowKey === null || openedMenu.rowKey === currentRowKey)
      ? openedMenu
      : null;
  useLayoutEffect(() => {
    if (openedMenu && !contextMenu) {
      clearMenu();
    }
  }, [openedMenu, contextMenu, clearMenu]);

  const handleCloseContextMenu = useCallback(() => {
    const target = contextMenuRestoreTargetRef.current ?? focusRef.current;
    clearMenu();
    target?.focus();
  }, [clearMenu, focusRef]);

  const handleCellContextMenu = useCallback(
    (event: MouseEvent, columnKey: string, item: T | null, rowIndex: number) => {
      if (!enableContextMenu) {
        return;
      }
      const rowKey = item === null ? null : keyExtractor(item, rowIndex);
      const opened = openCellContextMenu(event, columnKey, item, rowKey);
      if (!opened) {
        return;
      }
      if (item !== null) {
        onRowContextMenu?.(item, rowIndex, event);
      }
      beginContextMenuInteraction(focusRef.current);
    },
    [
      beginContextMenuInteraction,
      enableContextMenu,
      focusRef,
      keyExtractor,
      onRowContextMenu,
      openCellContextMenu,
    ]
  );

  const openFocusedRowContextMenu = useCallback(() => {
    if (
      !enableContextMenu ||
      focusedRowKey === null ||
      focusedRowKey === undefined ||
      focusedRowIndex === null ||
      focusedRowIndex === undefined ||
      focusedRowIndex >= tableData.length
    ) {
      return false;
    }
    const item = tableData[focusedRowIndex];
    const wrapper = wrapperRef.current;
    if (!wrapper) {
      return false;
    }
    const anchor = menuAnchor(wrapper, focusedRowKey, contextMenu?.columnKey);
    if (!anchor?.columnKey) {
      return false;
    }

    const opened = openCellContextMenuFromKeyboard(
      anchor.columnKey,
      item,
      focusedRowKey,
      anchor.element
    );
    if (opened) {
      beginContextMenuInteraction(focusRef.current);
    }
    return opened;
  }, [
    beginContextMenuInteraction,
    contextMenu?.columnKey,
    enableContextMenu,
    focusedRowIndex,
    focusedRowKey,
    focusRef,
    openCellContextMenuFromKeyboard,
    tableData,
    wrapperRef,
  ]);

  const contextMenuNode = useMemo(
    () =>
      contextMenu ? (
        <ContextMenu
          items={getContextMenuItems(contextMenu.columnKey, contextMenu.item)}
          position={contextMenu.position}
          onClose={handleCloseContextMenu}
        />
      ) : null,
    [contextMenu, getContextMenuItems, handleCloseContextMenu]
  );

  return {
    contextMenuNode,
    handleCellContextMenu,
    openFocusedRowContextMenu,
    contextMenuActiveRef,
    isContextMenuVisible: contextMenu !== null,
  };
}
