/**
 * frontend/src/shared/components/tables/persistence/useGridTablePersistence.ts
 *
 * React hook for useGridTablePersistence.
 * Encapsulates state and side effects for the shared components.
 */

import type { SortConfig } from '@hooks/useTableSort';
import {
  ALL_MULTISELECT_FILTER,
  type MultiSelectFilterSelection,
} from '@shared/components/dropdowns/multiSelectFilterSelection';
import type { CustomMetadataColumnDefinition } from '@shared/components/tables/customMetadataColumns';
import type {
  ColumnWidthState,
  GridColumnDefinition,
  GridTableFilterState,
} from '@shared/components/tables/GridTable.types';
import {
  DEFAULT_GRID_TABLE_FILTER_STATE,
  normalizeGridTableFilterState,
} from '@shared/components/tables/gridTableFilterState';
import { takeGridTableFilterRequest } from '@shared/components/tables/hooks/gridTableFilterRequest';
import {
  buildGridTableStorageKey,
  buildPersistedStateForSave,
  clearPersistedState,
  computeClusterHash,
  type GridTableFilterPersistenceOptions,
  type GridTablePersistenceKeyParts,
  hydrateGridTablePersistence,
  isRestoredStateUnsaved,
  loadPersistedState,
  loadSharedNamespaceFilter,
  prunePersistedState,
  registerPendingGridTableSave,
  savePersistedState,
  saveSharedNamespaceFilter,
} from '@shared/components/tables/persistence/gridTablePersistence';
import { subscribeGridTableResetAll } from '@shared/components/tables/persistence/gridTablePersistenceReset';
import { useStableSelectedValue } from '@shared/hooks/useStableSelectedValue';

import { useCallback, useEffect, useMemo, useReducer, useRef, useState } from 'react';
import { eventBus } from '@/core/events';
import { usePreference } from '@/core/settings/usePreference';

export interface UseGridTablePersistenceParams<T> {
  viewId: string;
  clusterIdentity: string; // the cluster ID
  namespace?: string | null;
  isNamespaceScoped: boolean;
  columns: GridColumnDefinition<T>[];
  filterOptions?: GridTableFilterPersistenceOptions;
  pageSizeOptions?: readonly number[];
  enabled?: boolean;
  /**
   * Keep the table's state in memory only: it starts from defaults, is ready at
   * once, and is never saved (for example a table attached under a parent row).
   */
  transient?: boolean;
  /**
   * Keep the Namespaces filter in one per-cluster entry shared by every table
   * that sets this, instead of in this table's own entry.
   */
  shareNamespaceFilter?: boolean;
  /**
   * Apply filter requests (requestGridTableFilters) addressed to this view in
   * this cluster. One pending when the table hydrates becomes its hydrated
   * filters, so the table never reads with the filters it replaces; a later one
   * replaces the filters. Persisted tables only: a transient table has no
   * hydration step to take a pending request.
   */
  filterRequestClusterId?: string;
}

export interface UseGridTablePersistenceResult {
  storageKey: string | null;
  sortConfig: SortConfig | null;
  setSortConfig: (config: SortConfig | null) => void;
  columnVisibility: Record<string, boolean> | null;
  setColumnVisibility: (visibility: Record<string, boolean>) => void;
  columnOrder: string[] | null;
  setColumnOrder: (order: string[]) => void;
  columnWidths: Record<string, ColumnWidthState> | null;
  setColumnWidths: (widths: Record<string, ColumnWidthState>) => void;
  customColumns: CustomMetadataColumnDefinition[];
  setCustomColumns: (columns: CustomMetadataColumnDefinition[]) => void;
  filters: GridTableFilterState;
  setFilters: (next: GridTableFilterState) => void;
  pageSize: number | null;
  setPageSize: (next: number | null) => void;
  hydrated: boolean;
  resetState: () => void;
}

const SAVE_DEBOUNCE_MS = 250;
// Key segment of the per-cluster entry holding the shared Namespaces filter.
const SHARED_NAMESPACE_FILTER_VIEW_ID = 'shared-namespace-filter';

interface GridTablePersistenceState {
  sortConfig: SortConfig | null;
  columnVisibility: Record<string, boolean> | null;
  columnOrder: string[] | null;
  columnWidths: Record<string, ColumnWidthState> | null;
  customColumns: CustomMetadataColumnDefinition[];
  filters: GridTableFilterState;
  pageSize: number | null;
  // The entry this state was loaded from. A render that still holds another
  // entry's state is not hydrated, and must not be saved into the new one.
  hydratedKey: string | null;
  // The shared Namespaces entry this state was hydrated from. A render that
  // still holds another cluster's state must not write into the new entry.
  sharedNamespaceKey: string | null;
}

type GridTablePersistenceUpdate = Partial<
  Omit<GridTablePersistenceState, 'hydratedKey' | 'sharedNamespaceKey'>
>;

interface SharedNamespaceFilter {
  key: string;
  namespaces: MultiSelectFilterSelection;
}

type GridTablePersistenceAction =
  | { type: 'scopeChanged' }
  | {
      type: 'hydrated';
      storageKey: string;
      persisted: ReturnType<typeof prunePersistedState>;
      sharedNamespaceFilter: SharedNamespaceFilter | null;
      requestedFilters: GridTableFilterState | null;
    }
  | { type: 'reset' }
  | { type: 'update'; update: GridTablePersistenceUpdate };

const createPendingPersistenceState = (): GridTablePersistenceState => ({
  sortConfig: null,
  columnVisibility: null,
  columnOrder: null,
  columnWidths: null,
  customColumns: [],
  filters: DEFAULT_GRID_TABLE_FILTER_STATE,
  pageSize: null,
  hydratedKey: null,
  sharedNamespaceKey: null,
});

const PENDING_TABLE_STATE = createPendingPersistenceState();

const hydratePersistenceState = (
  storageKey: string,
  persisted: ReturnType<typeof prunePersistedState>,
  sharedNamespaceFilter: SharedNamespaceFilter | null
): GridTablePersistenceState => {
  const filters = persisted?.filters ?? DEFAULT_GRID_TABLE_FILTER_STATE;
  return {
    ...createPendingPersistenceState(),
    sortConfig: persisted?.sort ?? null,
    columnVisibility: persisted?.columnVisibility ?? null,
    columnOrder: persisted?.columnOrder ?? null,
    columnWidths: persisted?.columnWidths ?? null,
    customColumns: persisted?.customColumns ?? [],
    filters: sharedNamespaceFilter
      ? { ...filters, namespaces: sharedNamespaceFilter.namespaces }
      : filters,
    pageSize: persisted?.pageSize ?? null,
    hydratedKey: storageKey,
    sharedNamespaceKey: sharedNamespaceFilter?.key ?? null,
  };
};

const gridTablePersistenceReducer = (
  state: GridTablePersistenceState,
  action: GridTablePersistenceAction
): GridTablePersistenceState => {
  switch (action.type) {
    case 'scopeChanged':
      return createPendingPersistenceState();
    case 'hydrated': {
      const hydratedState = hydratePersistenceState(
        action.storageKey,
        action.persisted,
        action.sharedNamespaceFilter
      );
      return action.requestedFilters
        ? { ...hydratedState, filters: action.requestedFilters }
        : hydratedState;
    }
    case 'reset':
      return {
        ...createPendingPersistenceState(),
        customColumns: state.customColumns,
        columnVisibility: {},
        columnWidths: {},
        hydratedKey: state.hydratedKey,
        sharedNamespaceKey: state.sharedNamespaceKey,
      };
    case 'update':
      return { ...state, ...action.update };
  }
};

// Takes the filters a pending request asks this table to show, if it accepts
// requests and one is addressed to it.
const takeRequestedFilters = (
  clusterId: string | undefined,
  viewId: string
): GridTableFilterState | null => {
  const request = clusterId ? takeGridTableFilterRequest(clusterId, viewId) : null;
  return request ? normalizeGridTableFilterState(request.filters) : null;
};

export function useGridTablePersistence<T>({
  viewId,
  clusterIdentity,
  namespace,
  isNamespaceScoped,
  columns,
  filterOptions: requestedFilterOptions,
  pageSizeOptions,
  enabled = true,
  transient = false,
  shareNamespaceFilter = false,
  filterRequestClusterId,
}: UseGridTablePersistenceParams<T>): UseGridTablePersistenceResult {
  const filterOptions = useStableSelectedValue(requestedFilterOptions);
  const [hashedCluster, setHashedCluster] = useState({ identity: '', hash: '' });
  const persistenceMode = usePreference('gridTablePersistenceMode');
  const [persistenceState, dispatchPersistence] = useReducer(
    gridTablePersistenceReducer,
    undefined,
    createPendingPersistenceState
  );
  const persistenceSetters = useMemo(
    () => ({
      setSortConfig: (value: SortConfig | null) =>
        dispatchPersistence({ type: 'update', update: { sortConfig: value } }),
      setColumnVisibility: (value: Record<string, boolean>) =>
        dispatchPersistence({ type: 'update', update: { columnVisibility: value } }),
      setColumnOrder: (value: string[]) =>
        dispatchPersistence({ type: 'update', update: { columnOrder: value } }),
      setColumnWidths: (value: Record<string, ColumnWidthState>) =>
        dispatchPersistence({ type: 'update', update: { columnWidths: value } }),
      setCustomColumns: (value: CustomMetadataColumnDefinition[]) =>
        dispatchPersistence({ type: 'update', update: { customColumns: value } }),
      setFilters: (value: GridTableFilterState) =>
        dispatchPersistence({ type: 'update', update: { filters: value } }),
      setPageSize: (value: number | null) =>
        dispatchPersistence({ type: 'update', update: { pageSize: value } }),
    }),
    []
  );

  // The save waiting out its delay, for the entry it was made in.
  const pendingSaveRef = useRef<(() => void) | null>(null);
  // What the entry holds, as loaded or last saved; an unchanged table is not
  // saved again. Null for a restored entry, which is not saved yet.
  const storedPayloadRef = useRef<string | null>('');

  useEffect(() => {
    let cancelled = false;
    const computeHash = async () => {
      const identity = clusterIdentity ?? '';
      const hash = await computeClusterHash(identity);
      if (!cancelled) {
        setHashedCluster({ identity, hash });
      }
    };
    void computeHash();
    return () => {
      cancelled = true;
    };
  }, [clusterIdentity]);

  // The key always belongs to this render's cluster, view, and namespace, so
  // nothing is saved under one entry with another's columns or filters.
  const clusterHash = hashedCluster.identity === (clusterIdentity ?? '') ? hashedCluster.hash : '';
  const storageKey = useMemo(() => {
    const sharedEntry = isNamespaceScoped && persistenceMode === 'shared';
    const keyParts: GridTablePersistenceKeyParts = {
      clusterHash,
      viewId,
      namespace: sharedEntry ? '__shared__' : namespace,
    };
    return enabled && !transient ? buildGridTableStorageKey(keyParts) : null;
  }, [clusterHash, viewId, namespace, isNamespaceScoped, enabled, transient, persistenceMode]);

  const sharedNamespaceKey = useMemo(
    () =>
      enabled && !transient && shareNamespaceFilter
        ? buildGridTableStorageKey({ clusterHash, viewId: SHARED_NAMESPACE_FILTER_VIEW_ID })
        : null,
    [clusterHash, enabled, transient, shareNamespaceFilter]
  );

  // A retained page can render before hydration. Never pair it with
  // another cluster's search, columns or filters, even for that first frame.
  const currentEntry = persistenceState.hydratedKey === storageKey;
  const {
    sortConfig,
    columnVisibility,
    columnOrder,
    columnWidths,
    customColumns,
    filters,
    pageSize,
    sharedNamespaceKey: hydratedSharedNamespaceKey,
  } = currentEntry ? persistenceState : PENDING_TABLE_STATE;
  // In-memory state has nothing to load, so it is ready immediately.
  const hydrated = transient || (storageKey !== null && currentEntry);

  useEffect(() => {
    void storageKey;
    void sharedNamespaceKey;
    void transient;
    // Force re-hydration when the storage key changes (e.g., namespace switch).
    storedPayloadRef.current = '';
    dispatchPersistence({ type: 'scopeChanged' });
    // Leaving the entry, or the view, saves a choice still waiting out its delay.
    return () => pendingSaveRef.current?.();
  }, [storageKey, sharedNamespaceKey, transient]);

  useEffect(() => {
    let active = true;
    if (!storageKey || hydrated) {
      return () => {
        active = false;
      };
    }

    const loadPersisted = async () => {
      await hydrateGridTablePersistence();
      if (!active) {
        return;
      }
      const persisted = loadPersistedState(storageKey);
      const pruned = prunePersistedState(persisted, {
        columns,
        filterOptions: {
          ...filterOptions,
          isNamespaceScoped,
        },
        pageSizeOptions,
      });

      const storedPayload = pruned ? JSON.stringify(pruned) : '';
      storedPayloadRef.current = isRestoredStateUnsaved(storageKey) ? null : storedPayload;
      dispatchPersistence({
        type: 'hydrated',
        storageKey,
        persisted: pruned,
        sharedNamespaceFilter: sharedNamespaceKey
          ? { key: sharedNamespaceKey, namespaces: loadSharedNamespaceFilter(sharedNamespaceKey) }
          : null,
        requestedFilters: takeRequestedFilters(filterRequestClusterId, viewId),
      });
    };

    void loadPersisted();
    return () => {
      active = false;
    };
  }, [
    storageKey,
    sharedNamespaceKey,
    hydrated,
    columns,
    filterOptions,
    isNamespaceScoped,
    pageSizeOptions,
    filterRequestClusterId,
    viewId,
  ]);

  // Once hydrated, each request addressed to the table replaces its filters;
  // before that, requests stay pending for hydration to take. A request can
  // arrive after hydration took one but before this listener subscribes, so
  // take any still pending first. Both happen in this one effect run, leaving
  // no gap between them.
  useEffect(() => {
    if (!filterRequestClusterId || !hydrated) {
      return;
    }
    const applyPendingRequest = () => {
      const requested = takeRequestedFilters(filterRequestClusterId, viewId);
      if (requested) {
        persistenceSetters.setFilters(requested);
      }
    };
    applyPendingRequest();
    return eventBus.on('gridtable:filter-request', applyPendingRequest);
  }, [filterRequestClusterId, hydrated, persistenceSetters, viewId]);

  const resetLocalState = useCallback(() => {
    if (storageKey) {
      clearPersistedState(storageKey);
    }
    pendingSaveRef.current = null;
    storedPayloadRef.current = '';
    dispatchPersistence({ type: 'reset' });
  }, [storageKey]);

  useEffect(() => {
    const unsubscribe = subscribeGridTableResetAll(resetLocalState);
    return unsubscribe;
  }, [resetLocalState]);

  // Saved immediately rather than debounced, so the next table to share the
  // selection reads this one.
  const namespaceFilter = filters.namespaces;
  useEffect(() => {
    if (sharedNamespaceKey && hydratedSharedNamespaceKey === sharedNamespaceKey) {
      saveSharedNamespaceFilter(sharedNamespaceKey, namespaceFilter);
    }
  }, [sharedNamespaceKey, hydratedSharedNamespaceKey, namespaceFilter]);

  // A shared Namespaces selection lives only in the shared entry.
  const tableFilters = useMemo(
    () => (sharedNamespaceKey ? { ...filters, namespaces: ALL_MULTISELECT_FILTER } : filters),
    [filters, sharedNamespaceKey]
  );

  useEffect(() => {
    if (!storageKey || !hydrated || !enabled) {
      return;
    }

    const save = () => {
      pendingSaveRef.current = null;
      const state = buildPersistedStateForSave({
        columns,
        customColumns,
        columnVisibility,
        columnOrder,
        columnWidths,
        sort: sortConfig,
        filters: tableFilters,
        pageSize,
        filterOptions: {
          ...filterOptions,
          isNamespaceScoped,
        },
        pageSizeOptions,
      });

      if (!state) {
        if (storedPayloadRef.current !== '') {
          clearPersistedState(storageKey);
          storedPayloadRef.current = '';
        }
        return;
      }

      const serialized = JSON.stringify(state);
      if (serialized === storedPayloadRef.current) {
        return;
      }
      storedPayloadRef.current = serialized;
      savePersistedState(storageKey, state);
    };

    pendingSaveRef.current = save;
    const unregisterSave = registerPendingGridTableSave(storageKey, save);
    const saveTimer = setTimeout(save, SAVE_DEBOUNCE_MS);

    return () => {
      pendingSaveRef.current = null;
      unregisterSave();
      clearTimeout(saveTimer);
    };
  }, [
    storageKey,
    hydrated,
    enabled,
    columns,
    columnVisibility,
    columnOrder,
    columnWidths,
    customColumns,
    sortConfig,
    tableFilters,
    pageSize,
    filterOptions,
    pageSizeOptions,
    isNamespaceScoped,
  ]);

  const result = useMemo<UseGridTablePersistenceResult>(
    () => ({
      storageKey,
      sortConfig,
      setSortConfig: persistenceSetters.setSortConfig,
      columnVisibility,
      setColumnVisibility: persistenceSetters.setColumnVisibility,
      columnOrder,
      setColumnOrder: persistenceSetters.setColumnOrder,
      columnWidths,
      setColumnWidths: persistenceSetters.setColumnWidths,
      customColumns,
      setCustomColumns: persistenceSetters.setCustomColumns,
      filters,
      setFilters: persistenceSetters.setFilters,
      pageSize,
      setPageSize: persistenceSetters.setPageSize,
      hydrated,
      resetState: resetLocalState,
    }),
    [
      storageKey,
      sortConfig,
      columnVisibility,
      columnOrder,
      columnWidths,
      customColumns,
      filters,
      pageSize,
      hydrated,
      persistenceSetters,
      resetLocalState,
    ]
  );

  return result;
}
