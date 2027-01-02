/**
 * frontend/src/shared/components/tables/hooks/useGridTableColumnWidths.helpers.ts
 *
 * React hook for useGridTableColumnWidths.helpers.
 * Encapsulates state and side effects for the shared components.
 */

import type {
  ColumnWidthState,
  GridColumnDefinition,
} from '@shared/components/tables/GridTable.types';
import { parseWidthInputToNumber } from '@shared/components/tables/GridTable.utils';
import {
  buildInitialMeasuredColumnWidthPlan,
  clampAutoSizeColumnWidth,
  isUserOwnedColumnWidth,
  selectColumnWidths,
} from '@shared/components/tables/hooks/gridTableColumnWidthMath';
import type { ColumnWidthPhase } from '@shared/components/tables/hooks/useGridTableColumnWidths';
import type { RefObject } from 'react';
import { useCallback, useEffect, useRef, useState } from 'react';

// Helper hooks extracted from useGridTableColumnWidths to reduce file size and clarify intent.
// They cover local state init, syncing rendered columns, reacting to data changes,
// reconciling external widths, and notifying parents/persistence.

// Include hidden columns because a reset can precede restoring visibility.
const widthsChanged = (prev: Record<string, number>, next: Record<string, number>) => {
  const keys = new Set([...Object.keys(prev), ...Object.keys(next)]);
  for (const key of keys) {
    if (Math.abs((prev[key] ?? 0) - (next[key] ?? 0)) > 0.1) {
      return true;
    }
  }
  return false;
};

const defaultColumnWidth = <T>(column: GridColumnDefinition<T>) =>
  parseWidthInputToNumber(column.width) ?? 150;

// Manages local column width state.
// Picks a starting width for every column (controlled state, column default, then fallback),
// and whenever a user manually resizes a column we remember that width as the new “natural” size.
export function useColumnWidthState<T>({
  columns,
  controlledColumnWidths,
  naturalWidthsRef,
  manuallyResizedColumnsRef,
}: {
  columns: GridColumnDefinition<T>[];
  controlledColumnWidths?: Record<string, ColumnWidthState> | null;
  naturalWidthsRef: RefObject<Record<string, number>>;
  manuallyResizedColumnsRef: RefObject<Set<string>>;
}): {
  columnWidths: Record<string, number>;
  setColumnWidths: (updater: React.SetStateAction<Record<string, number>>) => void;
} {
  const [columnWidths, setColumnWidthsState] = useState<Record<string, number>>(() => {
    manuallyResizedColumnsRef.current = new Set();
    const initialWidths: Record<string, number> = {};

    // Seed widths from controlled state, column defaults, or the shared fallback.
    columns.forEach((col) => {
      const controlledState = controlledColumnWidths?.[col.key];
      const controlled = controlledState?.width;
      if (typeof controlled === 'number' && !Number.isNaN(controlled)) {
        initialWidths[col.key] = controlled;
        naturalWidthsRef.current[col.key] = controlled;
        return;
      }

      const width = defaultColumnWidth(col);
      initialWidths[col.key] = width;
      naturalWidthsRef.current[col.key] = width;
    });

    return initialWidths;
  });

  const setColumnWidths = useCallback((updater: React.SetStateAction<Record<string, number>>) => {
    setColumnWidthsState((prev) => {
      const next = typeof updater === 'function' ? updater(prev) : updater;
      return next !== prev && widthsChanged(prev, next) ? next : prev;
    });
  }, []);

  useEffect(() => {
    const manualKeys = manuallyResizedColumnsRef.current;
    if (manualKeys.size > 0) {
      const nextNatural = { ...naturalWidthsRef.current };
      manualKeys.forEach((key) => {
        const width = columnWidths[key];
        if (typeof width === 'number' && !Number.isNaN(width)) {
          nextNatural[key] = width;
        }
      });
      naturalWidthsRef.current = nextNatural;
    }
  }, [columnWidths, manuallyResizedColumnsRef, naturalWidthsRef]);

  return { columnWidths, setColumnWidths };
}

// Keeps renderedColumns aligned with our refs, prunes stale manual flags/hashes,
// and marks all rendered columns dirty when the set changes so auto-sizing can catch up.
export function useSyncRenderedColumns<T>({
  renderedColumns,
  columnsRef,
  controlledColumnWidths,
  manuallyResizedColumnsRef,
  columnHashesRef,
  allowShrinkColumnsRef,
  dirtyColumnsRef,
  markColumnsDirty,
}: {
  renderedColumns: GridColumnDefinition<T>[];
  columnsRef: RefObject<GridColumnDefinition<T>[]>;
  controlledColumnWidths?: Record<string, ColumnWidthState> | null;
  manuallyResizedColumnsRef: RefObject<Set<string>>;
  columnHashesRef: RefObject<Map<string, string>>;
  allowShrinkColumnsRef: RefObject<Set<string>>;
  dirtyColumnsRef: RefObject<Set<string>>;
  markColumnsDirty: (keys: Iterable<string>) => void;
}) {
  useEffect(() => {
    columnsRef.current = renderedColumns;

    // Track controlled/manual widths so we don't override user intent when columns change.
    const controlledManualKeys = new Set<string>();
    renderedColumns.forEach((column) => {
      const state = controlledColumnWidths?.[column.key];
      if (!state) {
        return;
      }
      const manual = isUserOwnedColumnWidth(state, column);
      if (manual) {
        controlledManualKeys.add(column.key);
      }
    });

    const currentManual = manuallyResizedColumnsRef.current;
    const renderedKeys = new Set(renderedColumns.map((column) => column.key));

    Array.from(currentManual).forEach((key) => {
      if (!renderedKeys.has(key) && !controlledManualKeys.has(key)) {
        currentManual.delete(key);
      }
    });
    controlledManualKeys.forEach((key) => {
      currentManual.add(key);
    });

    const currentHashes = columnHashesRef.current;
    Array.from(currentHashes.keys()).forEach((key) => {
      if (!renderedKeys.has(key)) {
        currentHashes.delete(key);
        allowShrinkColumnsRef.current.delete(key);
        dirtyColumnsRef.current.delete(key);
      }
    });

    // When columns change, trigger remeasurement for all visible columns.
    markColumnsDirty(renderedColumns.map((column) => column.key));
  }, [
    allowShrinkColumnsRef,
    columnHashesRef,
    columnsRef,
    controlledColumnWidths,
    dirtyColumnsRef,
    manuallyResizedColumnsRef,
    markColumnsDirty,
    renderedColumns,
  ]);
}

const resetWidths = <T>(
  columns: GridColumnDefinition<T>[],
  measureColumnWidth: (column: GridColumnDefinition<T>) => number
) =>
  Object.fromEntries(
    columns.map((column) => [
      column.key,
      column.autoWidth
        ? clampAutoSizeColumnWidth(column, measureColumnWidth(column))
        : defaultColumnWidth(column),
    ])
  );

// Applies external width payloads while respecting manual/controlled intent, and de-dupes via a simple signature.
export function useExternalWidthsSync<T>({
  columnsRef,
  controlledColumnWidths,
  externalColumnWidths,
  measureColumnWidth,
  setColumnWidths,
  manuallyResizedColumnsRef,
  isApplyingExternalUpdateRef,
  lastNotifiedWidthsRef,
}: {
  columnsRef: RefObject<GridColumnDefinition<T>[]>;
  controlledColumnWidths?: Record<string, ColumnWidthState> | null;
  externalColumnWidths: Record<string, number> | null;
  measureColumnWidth: (column: GridColumnDefinition<T>) => number;
  setColumnWidths: (updater: React.SetStateAction<Record<string, number>>) => void;
  manuallyResizedColumnsRef: RefObject<Set<string>>;
  isApplyingExternalUpdateRef: RefObject<boolean>;
  lastNotifiedWidthsRef: RefObject<string>;
}) {
  // Tracks whether the external width sync actually changed any widths.
  // Using a ref instead of a local variable avoids a potential stale-closure
  // issue if React defers the state updater execution.
  const lastAppliedExternalWidthsRef = useRef('');
  const didChangeRef = useRef(false);

  useEffect(() => {
    const widths =
      externalColumnWidths && selectColumnWidths(columnsRef.current, externalColumnWidths);
    const serializedPayload = widths ? JSON.stringify(widths) : '';
    if (serializedPayload === lastAppliedExternalWidthsRef.current) {
      return;
    }

    lastAppliedExternalWidthsRef.current = serializedPayload;

    // Clearing saved widths is an update too. Restore this mounted table
    // before it can send the previous user widths back to persistence.
    const payloadForColumns = widths ?? resetWidths(columnsRef.current, measureColumnWidth);
    didChangeRef.current = false;
    isApplyingExternalUpdateRef.current = true;

    // A deferred updater must not overwrite ownership claimed by a later resize.
    columnsRef.current.forEach((col) => {
      if (typeof payloadForColumns[col.key] !== 'number') {
        return;
      }
      const controlled = controlledColumnWidths?.[col.key];
      if (controlled && isUserOwnedColumnWidth(controlled, col)) {
        manuallyResizedColumnsRef.current.add(col.key);
      } else {
        manuallyResizedColumnsRef.current.delete(col.key);
      }
    });

    setColumnWidths((prev) => {
      const next = { ...prev };
      for (const [key, width] of Object.entries(payloadForColumns)) {
        if (Math.abs((prev[key] ?? 0) - width) > 0.5) {
          next[key] = width;
          didChangeRef.current = true;
        }
      }
      return didChangeRef.current ? next : prev;
    });

    const resetFlag = () => {
      if (
        !isApplyingExternalUpdateRef.current ||
        lastAppliedExternalWidthsRef.current !== serializedPayload
      ) {
        return;
      }
      isApplyingExternalUpdateRef.current = false;
      if (didChangeRef.current) {
        lastNotifiedWidthsRef.current = JSON.stringify(payloadForColumns);
      }
    };

    if (typeof window !== 'undefined' && typeof window.requestAnimationFrame === 'function') {
      window.requestAnimationFrame(resetFlag);
    } else {
      setTimeout(resetFlag, 0);
    }
  }, [
    columnsRef,
    controlledColumnWidths,
    externalColumnWidths,
    measureColumnWidth,
    isApplyingExternalUpdateRef,
    lastNotifiedWidthsRef,
    manuallyResizedColumnsRef,
    setColumnWidths,
  ]);
}

// Emits width change notifications only when the signature changes and no external update is in progress.
export function useWidthsChangeNotifier<T>({
  enableColumnResizing,
  onColumnWidthsChange,
  suspendNotifications,
  isApplyingExternalUpdateRef,
  columnsRef,
  columnWidths,
  buildColumnWidthState,
  lastNotifiedWidthsRef,
}: {
  enableColumnResizing: boolean;
  onColumnWidthsChange?: (payload: Record<string, ColumnWidthState>) => void;
  suspendNotifications: boolean;
  isApplyingExternalUpdateRef: RefObject<boolean>;
  columnsRef: RefObject<GridColumnDefinition<T>[]>;
  columnWidths: Record<string, number>;
  buildColumnWidthState: (key: string, width: number) => ColumnWidthState;
  lastNotifiedWidthsRef: RefObject<string>;
}) {
  useEffect(() => {
    if (
      !enableColumnResizing ||
      !onColumnWidthsChange ||
      suspendNotifications ||
      isApplyingExternalUpdateRef.current
    ) {
      return;
    }

    // Emit only when the width signature changes to avoid noisy callers.
    const payload: Record<string, ColumnWidthState> = {};
    const widthSignaturePayload = selectColumnWidths(columnsRef.current, columnWidths);
    for (const [key, width] of Object.entries(widthSignaturePayload)) {
      payload[key] = buildColumnWidthState(key, width);
    }

    const serialized = JSON.stringify(widthSignaturePayload);
    if (serialized === lastNotifiedWidthsRef.current) {
      return;
    }

    lastNotifiedWidthsRef.current = serialized;
    onColumnWidthsChange(payload);
  }, [
    buildColumnWidthState,
    columnWidths,
    columnsRef,
    enableColumnResizing,
    isApplyingExternalUpdateRef,
    lastNotifiedWidthsRef,
    onColumnWidthsChange,
    suspendNotifications,
  ]);
}

// Measures automatic columns after render on initialization, column changes, label-mode changes,
// and every replacement data page. Page measurement reads the full data page directly, so it does
// not depend on whether virtualization or a loading transition has committed visible cells yet.
export function useGridTableAutoWidthMeasurement<T>({
  tableRef,
  renderedColumns,
  measureColumnWidth,
  manuallyResizedColumnsRef,
  columnWidths,
  naturalWidthsRef,
  externalColumnWidths,
  setColumnWidths,
  useShortNames,
  phaseRef,
  transitionPhase,
  tableData,
}: {
  tableRef: RefObject<HTMLElement | null>;
  renderedColumns: GridColumnDefinition<T>[];
  measureColumnWidth: (column: GridColumnDefinition<T>) => number;
  manuallyResizedColumnsRef: RefObject<Set<string>>;
  columnWidths: Record<string, number>;
  naturalWidthsRef: RefObject<Record<string, number>>;
  externalColumnWidths: Record<string, number> | null;
  setColumnWidths: (updater: React.SetStateAction<Record<string, number>>) => void;
  useShortNames: boolean;
  phaseRef: RefObject<ColumnWidthPhase>;
  transitionPhase: (to: ColumnWidthPhase) => void;
  tableData: T[];
}) {
  const prevColumnsSignatureRef = useRef<string | null>(null);
  const prevShortNamesRef = useRef(useShortNames);
  const lastMeasuredTableDataRef = useRef<T[] | null>(null);
  useEffect(() => {
    if (!tableRef.current || renderedColumns.length === 0) {
      return;
    }

    const columnsSignature = renderedColumns
      .map(
        (col) =>
          `${col.key}:${col.width ?? ''}:${col.minWidth ?? ''}:${col.maxWidth ?? ''}:${col.autoSizeMaxWidth ?? ''}`
      )
      .join('|');

    const needsInitialization = phaseRef.current === 'initializing';
    const columnsChanged = prevColumnsSignatureRef.current !== columnsSignature;
    const shortNamesChanged = prevShortNamesRef.current !== useShortNames;
    const replacementDataNeedsMeasurement =
      lastMeasuredTableDataRef.current !== tableData && tableData.length > 0;

    if (
      !needsInitialization &&
      !columnsChanged &&
      !shortNamesChanged &&
      !replacementDataNeedsMeasurement
    ) {
      return;
    }

    const rafHandle = requestAnimationFrame(() => {
      const measuredAutoWidths: Record<string, number> = {};
      renderedColumns
        .filter((col) => col.autoWidth)
        .forEach((col) => {
          if (manuallyResizedColumnsRef.current.has(col.key)) {
            return;
          }
          measuredAutoWidths[col.key] = clampAutoSizeColumnWidth(col, measureColumnWidth(col));
        });

      const plan = buildInitialMeasuredColumnWidthPlan({
        renderedColumns,
        columnWidths,
        measuredAutoWidths,
        externalColumnWidths,
        manuallyResizedColumnKeys: manuallyResizedColumnsRef.current,
        measureColumnWidth,
      });
      naturalWidthsRef.current = plan.naturalWidths;
      setColumnWidths(plan.widths);

      prevColumnsSignatureRef.current = columnsSignature;
      prevShortNamesRef.current = useShortNames;
      lastMeasuredTableDataRef.current = tableData;
      if (phaseRef.current === 'initializing') {
        transitionPhase('idle');
      }
    });

    return () => cancelAnimationFrame(rafHandle);
  }, [
    columnWidths,
    externalColumnWidths,
    manuallyResizedColumnsRef,
    measureColumnWidth,
    naturalWidthsRef,
    phaseRef,
    renderedColumns,
    setColumnWidths,
    tableData,
    tableRef,
    transitionPhase,
    useShortNames,
  ]);
}
