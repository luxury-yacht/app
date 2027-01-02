/**
 * frontend/src/shared/components/tables/hooks/useGridTableFocusNavigation.ts
 *
 * React hook for useGridTableFocusNavigation.
 * Encapsulates state and side effects for the shared components.
 */

import {
  findGridTableRowByKey,
  isInNestedRowDetail,
} from '@shared/components/tables/GridTable.utils';
import type { RefObject } from 'react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';

// Centralizes focus management for GridTable rows: tracks the focused row,
// handles wrapper focus/blur, pointer vs keyboard navigation, and keeps hover
// alignment in sync so the main component can stay focused on rendering.

type FocusNavigationOptions<T> = {
  tableData: T[];
  keyExtractor: (item: T, index: number) => string;
  onRowClick?: (item: T) => void;
  onRowPointerClick?: (item: T, event: React.MouseEvent) => void;
  /** Takes over pointer clicks while batch-select mode is on. */
  onBatchRowPointerClick?: (item: T, event: React.MouseEvent) => void;
  isShortcutOptOutTarget: (target: EventTarget | null) => boolean;
  wrapperRef: RefObject<HTMLDivElement | null>;
  focusRef: RefObject<HTMLTableElement | null>;
  updateHoverForElement: (element: HTMLDivElement | null) => void;
  getRowClassName?: (item: T, index: number) => string | null | undefined;
  shouldIgnoreRowClick: (event: React.MouseEvent) => boolean;
  /**
   * False while a table nested in one of this table's row details (or another
   * row of the table this one is nested in) holds the keyboard; the focused
   * row then shows no highlight, so one row is lit at a time.
   */
  holdsKeyboard?: boolean;
};

type FocusNavigationResult<T> = {
  focusedRowIndex: number | null;
  focusedRowKey: string | null;
  setFocusedRowKey: React.Dispatch<React.SetStateAction<string | null>>;
  focusByIndex: (index: number) => void;
  suppressFocusedRowHighlight: () => void;
  isWrapperFocused: boolean;
  isShortcutsSuppressed: boolean;
  shortcutsActive: boolean;
  pendingPointerFocusRef: RefObject<boolean>;
  lastNavigationMethodRef: RefObject<'pointer' | 'keyboard'>;
  handleWrapperFocus: (event: React.FocusEvent<HTMLElement>) => void;
  handleWrapperBlur: (event: React.FocusEvent<HTMLElement>) => void;
  handleRowActivation: (
    item: T,
    index: number,
    source: 'pointer' | 'keyboard',
    event?: React.MouseEvent
  ) => void;
  handleRowClick: (item: T, index: number, event: React.MouseEvent) => void;
  handleRowContextMenu: (item: T, index: number, event: React.MouseEvent) => void;
  getRowClassNameWithFocus: (item: T, index: number) => string;
};

// Centralizes focus, selection, and keyboard-friendly row activation logic so
// GridTable doesn't have to juggle it inline. Handles wrapper focus/blur,
// click/keyboard activation, and keeps the focused row in sync with data changes.
export function useGridTableFocusNavigation<T>({
  tableData,
  keyExtractor,
  onRowClick,
  onRowPointerClick,
  onBatchRowPointerClick,
  isShortcutOptOutTarget,
  wrapperRef,
  focusRef,
  updateHoverForElement,
  getRowClassName,
  shouldIgnoreRowClick,
  holdsKeyboard = true,
}: FocusNavigationOptions<T>): FocusNavigationResult<T> {
  const [isWrapperFocused, setIsWrapperFocused] = useState(false);
  const [isShortcutsSuppressed, setIsShortcutsSuppressed] = useState(false);
  const [focusedRowKey, setFocusedRowKey] = useState<string | null>(null);
  const [isFocusedRowHighlightSuppressed, setIsFocusedRowHighlightSuppressed] = useState(false);
  const pendingPointerFocusRef = useRef(false);
  const lastNavigationMethodRef = useRef<'pointer' | 'keyboard'>('pointer');

  // Derive index from key — the key is the source of truth.
  const focusedRowIndex = useMemo(() => {
    if (focusedRowKey === null || focusedRowKey === undefined) {
      return null;
    }
    const idx = tableData.findIndex((item, i) => keyExtractor(item, i) === focusedRowKey);
    return idx === -1 ? null : idx;
  }, [focusedRowKey, keyExtractor, tableData]);

  // Helper to set focus by index — resolves to key immediately.
  const focusByIndex = useCallback(
    (index: number) => {
      if (index < 0 || index >= tableData.length) {
        setFocusedRowKey(null);
        return;
      }
      setFocusedRowKey(keyExtractor(tableData[index], index));
    },
    [keyExtractor, tableData]
  );

  const handleWrapperFocus = useCallback(
    (event: React.FocusEvent<HTMLElement>) => {
      // Focus inside a row detail belongs to the table nested there.
      if (wrapperRef.current && isInNestedRowDetail(wrapperRef.current, event.target)) {
        setIsWrapperFocused(false);
        return;
      }
      const shouldSuppress = isShortcutOptOutTarget(event.target);
      setIsWrapperFocused(true);
      setIsShortcutsSuppressed(shouldSuppress);
      setIsFocusedRowHighlightSuppressed(false);

      if (shouldSuppress) {
        const row = (event.target as HTMLElement).closest<HTMLElement>('.gridtable-row');
        setFocusedRowKey(row?.dataset.rowKey ?? null);
        setIsFocusedRowHighlightSuppressed(true);
        return;
      }

      if (pendingPointerFocusRef.current) {
        pendingPointerFocusRef.current = false;
        return;
      }

      if (tableData.length > 0) {
        lastNavigationMethodRef.current = 'keyboard';
        setFocusedRowKey((prev) => {
          if (prev !== null && prev !== undefined) {
            const stillExists = tableData.some((item, i) => keyExtractor(item, i) === prev);
            if (stillExists) {
              return prev;
            }
          }
          return keyExtractor(tableData[0], 0);
        });
      }
    },
    [isShortcutOptOutTarget, keyExtractor, tableData, wrapperRef]
  );

  const handleWrapperBlur = useCallback((_event: React.FocusEvent<HTMLElement>) => {
    setIsWrapperFocused(false);
    setIsShortcutsSuppressed(false);
    // Keep the focused row visible even when the table loses focus.
    // Keyboard shortcuts are disabled via shortcutsActive when unfocused.
  }, []);

  // A control in a row can suppress its highlight while retaining the key.
  // An explicit navigation must reveal the row even when that key is unchanged.
  const highlightRow = useCallback<FocusNavigationResult<T>['setFocusedRowKey']>((key) => {
    setIsFocusedRowHighlightSuppressed(false);
    setFocusedRowKey(key);
  }, []);

  const focusRow = useCallback(
    (item: T, index: number, source: 'pointer' | 'keyboard') => {
      focusRef.current?.focus();
      lastNavigationMethodRef.current = source;
      highlightRow(keyExtractor(item, index));
    },
    [focusRef, keyExtractor, highlightRow]
  );

  const handleRowActivation = useCallback(
    (item: T, index: number, source: 'pointer' | 'keyboard', event?: React.MouseEvent) => {
      focusRow(item, index, source);

      if (source === 'keyboard') {
        onRowClick?.(item);
      } else if (event) {
        // Batch-select mode takes the click; otherwise it is the view's.
        (onBatchRowPointerClick ?? onRowPointerClick)?.(item, event);
      }
    },
    [focusRow, onBatchRowPointerClick, onRowClick, onRowPointerClick]
  );

  // A row whose menu opens is marked as a click marks it, so the menu's row is
  // obvious. Batch-select mode keeps its checked rows: a right-click never
  // checks or unchecks one.
  const handleRowContextMenu = useCallback(
    (item: T, index: number, event: React.MouseEvent) => {
      focusRow(item, index, 'pointer');
      if (!onBatchRowPointerClick) {
        onRowPointerClick?.(item, event);
      }
    },
    [focusRow, onBatchRowPointerClick, onRowPointerClick]
  );

  const suppressFocusedRowHighlight = useCallback(() => {
    setIsFocusedRowHighlightSuppressed(true);
  }, []);

  const handleRowClick = useCallback(
    (item: T, index: number, event: React.MouseEvent) => {
      if (shouldIgnoreRowClick(event)) {
        return;
      }
      const isKeyboardActivation =
        event.detail === 0 && lastNavigationMethodRef.current === 'keyboard';
      handleRowActivation(item, index, isKeyboardActivation ? 'keyboard' : 'pointer', event);
    },
    [handleRowActivation, shouldIgnoreRowClick]
  );

  const getRowClassNameWithFocus = useCallback(
    (item: T, index: number) => {
      const base = getRowClassName?.(item, index) ?? '';
      if (!focusedRowKey || isFocusedRowHighlightSuppressed || !holdsKeyboard) {
        return base;
      }
      const rowKey = keyExtractor(item, index);
      if (rowKey !== focusedRowKey) {
        return base;
      }
      return [base, 'gridtable-row--focused'].filter(Boolean).join(' ');
    },
    [focusedRowKey, holdsKeyboard, isFocusedRowHighlightSuppressed, keyExtractor, getRowClassName]
  );

  useEffect(() => {
    if (typeof document === 'undefined') {
      return;
    }
    const wrapper = wrapperRef.current;
    if (!wrapper) {
      return;
    }
    const handlePointerDown = (event: PointerEvent) => {
      if (isInNestedRowDetail(wrapper, event.target)) {
        return;
      }
      pendingPointerFocusRef.current = true;
      lastNavigationMethodRef.current = 'pointer';
    };
    wrapper.addEventListener('pointerdown', handlePointerDown, true);
    return () => {
      wrapper.removeEventListener('pointerdown', handlePointerDown, true);
    };
  }, [wrapperRef]);

  useEffect(() => {
    if (
      focusedRowIndex === null ||
      focusedRowIndex === undefined ||
      focusedRowKey === null ||
      focusedRowKey === undefined
    ) {
      return;
    }
    const currentRow = findGridTableRowByKey(wrapperRef.current, focusedRowKey);
    if (currentRow) {
      updateHoverForElement(currentRow);
    }
  }, [focusedRowIndex, focusedRowKey, updateHoverForElement, wrapperRef]);

  const shortcutsActive = isWrapperFocused && !isShortcutsSuppressed;

  return {
    focusedRowIndex,
    focusedRowKey,
    setFocusedRowKey: highlightRow,
    focusByIndex,
    suppressFocusedRowHighlight,
    isWrapperFocused,
    isShortcutsSuppressed,
    shortcutsActive,
    pendingPointerFocusRef,
    lastNavigationMethodRef,
    handleWrapperFocus,
    handleWrapperBlur,
    handleRowActivation,
    handleRowClick,
    handleRowContextMenu,
    getRowClassNameWithFocus,
  };
}
