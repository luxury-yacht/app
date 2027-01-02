/**
 * frontend/src/shared/components/tables/persistence/gridTablePersistence.ts
 *
 * UI component for gridTablePersistence.
 * Handles rendering and interactions for the shared components.
 */

import {
  ALL_MULTISELECT_FILTER,
  type MultiSelectFilterSelection,
  normalizeExactMultiSelectFilterSelection,
  normalizeMultiSelectFilterSelection,
  readExactMultiSelectFilterSelection,
  readMultiSelectFilterSelection,
} from '@shared/components/dropdowns/multiSelectFilterSelection';
import {
  type CustomMetadataColumnDefinition,
  normalizeCustomMetadataColumnDefinitions,
} from '@shared/components/tables/customMetadataColumns';
import type {
  ColumnWidthState,
  GridColumnDefinition,
  GridTableFilterState,
} from '@shared/components/tables/GridTable.types';
import { isSortableColumn } from '@shared/components/tables/GridTable.utils';
import { reconcileColumnOrder } from '@shared/components/tables/gridTableColumnOrder';
import {
  DEFAULT_GRID_TABLE_FILTER_STATE,
  hasNonDefaultGridTableFilters,
  normalizeGridTableFilterState,
  normalizeGridTableQueryFacets,
} from '@shared/components/tables/gridTableFilterState';
import { requestAppState } from '@/core/app-state-access';
import {
  DeleteGridTablePersistence,
  DeleteGridTablePersistenceEntries,
  GetGridTablePersistence,
  SetGridTablePersistence,
} from '@/core/backend-api';
import { desktopRuntimeAvailable } from '@/core/desktop-runtime';
import { reportOperationalError } from '@/utils/errorHandler';

export interface GridTablePersistedState {
  version: 3;
  customColumns?: CustomMetadataColumnDefinition[];
  columnVisibility?: Record<string, boolean>;
  columnOrder?: string[];
  columnWidths?: Record<string, ColumnWidthState>;
  sort?: { key: string; direction: 'asc' | 'desc' | null };
  filters?: GridTableFilterState;
  pageSize?: number;
}

export interface GridTablePersistenceKeyParts {
  clusterHash: string;
  viewId: string;
  namespace?: string | null;
}

export interface GridTableFilterPersistenceOptions {
  kinds?: string[];
  namespaces?: string[];
  clusters?: string[];
  queryFacets?: Record<string, string[]>;
  isNamespaceScoped?: boolean;
}

export interface GridTablePruneContext<T> {
  columns: GridColumnDefinition<T>[];
  filterOptions?: GridTableFilterPersistenceOptions;
  pageSizeOptions?: readonly number[];
}

export interface GridTableSaveContext<T> extends GridTablePruneContext<T> {
  customColumns?: CustomMetadataColumnDefinition[];
  columnVisibility?: Record<string, boolean> | null;
  columnOrder?: string[] | null;
  columnWidths?: Record<string, ColumnWidthState> | null;
  sort?: { key: string; direction: 'asc' | 'desc' | null } | null;
  filters?: GridTableFilterState | null;
  pageSize?: number | null;
}

const STORAGE_PREFIX = 'gridtable';
const STORAGE_KEY_VERSION = 1;
const STORAGE_VERSION = 3;

const normalizeNamespaceKey = (namespace?: string | null): string | null => {
  if (namespace === null || namespace === undefined) {
    return null;
  }
  const trimmed = namespace.trim();
  return trimmed.length === 0 ? null : trimmed;
};

const encodeKeySegment = (value: string): string => encodeURIComponent(value);

export const buildGridTableStorageKey = (parts: GridTablePersistenceKeyParts): string | null => {
  const namespaceKey = normalizeNamespaceKey(parts.namespace);
  const clusterHash = parts.clusterHash?.trim();
  const viewId = parts.viewId?.trim();
  if (!clusterHash || !viewId) {
    return null;
  }
  const namespaceSegment = namespaceKey ? `:${encodeKeySegment(namespaceKey)}` : '';
  return `${STORAGE_PREFIX}:v${STORAGE_KEY_VERSION}:${clusterHash}:${encodeKeySegment(viewId)}${namespaceSegment}`;
};

const toHexString = (buffer: ArrayBuffer): string =>
  Array.from(new Uint8Array(buffer))
    .map((b) => b.toString(16).padStart(2, '0'))
    .join('');

const fallbackHash = (input: string): string => {
  let h1 = 0xdeadbeef ^ input.length;
  let h2 = 0x41c6ce57 ^ input.length;

  for (const character of input) {
    const ch = character.codePointAt(0) ?? 0;
    h1 = Math.imul(h1 ^ ch, 2654435761);
    h2 = Math.imul(h2 ^ ch, 1597334677);
  }

  h1 = Math.imul(h1 ^ (h1 >>> 16), 2246822507) ^ Math.imul(h2 ^ (h2 >>> 13), 3266489909);
  h2 = Math.imul(h2 ^ (h2 >>> 16), 2246822507) ^ Math.imul(h1 ^ (h1 >>> 13), 3266489909);

  const result = (
    (h2 >>> 0).toString(16).padStart(8, '0') + (h1 >>> 0).toString(16).padStart(8, '0')
  ).slice(0, 12);
  return result;
};

export const computeClusterHash = async (clusterIdentity: string): Promise<string> => {
  const normalized = clusterIdentity?.trim() ?? '';
  if (!normalized) {
    return '';
  }

  if (typeof crypto !== 'undefined' && crypto.subtle && typeof TextEncoder !== 'undefined') {
    try {
      const encoder = new TextEncoder();
      const data = encoder.encode(normalized);
      const digest = await crypto.subtle.digest('SHA-256', data);
      return toHexString(digest).slice(0, 12);
    } catch {
      // fall back to deterministic hash
    }
  }

  return fallbackHash(normalized);
};

type GridTablePersistenceMap = Record<string, GridTablePersistedState>;

let persistenceCache: GridTablePersistenceMap = {};
let tableRevision = 0;
export const currentTableRevision = () => tableRevision;
// Only explicitly opening a named workspace adopts its layouts as new defaults.
// Reloaded and transferred windows keep their local layouts until a user edit.
const restoredKeys = new Set<string>();
const layoutListeners = new Set<(key: string) => void>();
export function subscribeTableLayouts(listener: (key: string) => void) {
  layoutListeners.add(listener);
  return () => {
    layoutListeners.delete(listener);
  };
}
function changedLayout(key: string) {
  for (const listener of layoutListeners) {
    listener(key);
  }
}
const pendingTableSaves = new Map<string, () => void>();

export function registerPendingGridTableSave(key: string, save: () => void): () => void {
  pendingTableSaves.set(key, save);
  return () => {
    if (pendingTableSaves.get(key) === save) {
      pendingTableSaves.delete(key);
    }
  };
}

// A window capture must drain debounced changes before taking the cursor
// that identifies all the layouts in the snapshot.
export function flushPendingGridTableSaves(prefix = '') {
  for (const [key, save] of pendingTableSaves) {
    if (key.startsWith(prefix)) {
      pendingTableSaves.delete(key);
      save();
    }
  }
}

let hydrated = false;
let hydrationPromise: Promise<void> | null = null;

const readPersistedQueryFacets = (
  value: unknown
): Record<string, MultiSelectFilterSelection> | undefined => {
  if (!value || typeof value !== 'object' || Array.isArray(value)) {
    return undefined;
  }
  const facets: Record<string, MultiSelectFilterSelection> = {};
  for (const [rawKey, rawSelection] of Object.entries(value)) {
    const key = rawKey.trim();
    if (!key) {
      continue;
    }
    const selection = readMultiSelectFilterSelection(rawSelection);
    if (selection.mode !== 'all') {
      facets[key] = selection;
    }
  }
  return Object.keys(facets).length > 0 ? facets : undefined;
};

const readPersistedFilters = (value: unknown): GridTableFilterState | undefined => {
  if (!value || typeof value !== 'object' || Array.isArray(value)) {
    return undefined;
  }
  const saved = value as Record<string, unknown>;
  return normalizeGridTableFilterState({
    search: typeof saved.search === 'string' ? saved.search : '',
    kinds: readMultiSelectFilterSelection(saved.kinds),
    namespaces: readMultiSelectFilterSelection(saved.namespaces),
    clusters: readExactMultiSelectFilterSelection(saved.clusters),
    queryFacets: readPersistedQueryFacets(saved.queryFacets),
    includeMetadata: saved.includeMetadata === true,
  });
};

const readPersistedState = (value: unknown): GridTablePersistedState | null => {
  if (!value || typeof value !== 'object' || Array.isArray(value)) {
    return null;
  }
  const saved = value as GridTablePersistedState;
  if (saved.version !== STORAGE_VERSION) {
    return null;
  }
  const filters = readPersistedFilters(saved.filters);
  return filters ? { ...saved, filters } : saved;
};

const normalizePersistenceMap = (entries: Record<string, unknown>): GridTablePersistenceMap => {
  const normalized: GridTablePersistenceMap = {};
  Object.entries(entries).forEach(([key, value]) => {
    const state = readPersistedState(value);
    if (state) {
      normalized[key] = state;
    }
  });
  return normalized;
};

const fetchGridTablePersistence = async (): Promise<GridTablePersistenceMap> => {
  if (!desktopRuntimeAvailable()) {
    return {};
  }
  try {
    const entries = await requestAppState({
      resource: 'grid-table-persistence',
      adapter: 'persistence-read',
      read: () => GetGridTablePersistence(),
    });
    if (!entries || typeof entries !== 'object') {
      return {};
    }
    return normalizePersistenceMap(entries as Record<string, unknown>);
  } catch (error) {
    reportOperationalError(error, { source: 'GridTablePersistence', action: 'fetchState' });
    return {};
  }
};

export const hydrateGridTablePersistence = async (options?: { force?: boolean }): Promise<void> => {
  if (hydrated && !options?.force) {
    return;
  }
  if (hydrationPromise) {
    // Wait for the existing fetch to finish before deciding whether to re-fetch.
    // Without this, force: true would start a concurrent fetch and the last
    // to resolve would win non-deterministically.
    await hydrationPromise;
    if (!options?.force) {
      return;
    }
  }

  hydrationPromise = (async () => {
    if (!desktopRuntimeAvailable()) {
      hydrated = true;
      return;
    }
    // A peer can reset all views while this first read is still in flight.
    const initialCache = persistenceCache;
    const entries = await fetchGridTablePersistence();
    if (initialCache === persistenceCache) {
      persistenceCache = entries;
      restoredKeys.clear();
    }
    hydrated = true;
  })();

  try {
    await hydrationPromise;
  } finally {
    hydrationPromise = null;
  }
};

export const getGridTablePersistenceSnapshot = (): GridTablePersistenceMap => ({
  ...persistenceCache,
});

export const loadPersistedState = (key: string | null): GridTablePersistedState | null => {
  if (!key) {
    return null;
  }
  const state = persistenceCache[key];
  if (state?.version !== STORAGE_VERSION) {
    return null;
  }
  return state;
};

// Whether the saved table state still differs from what this window shows.
export const isRestoredStateUnsaved = (key: string): boolean => restoredKeys.has(key);

export const savePersistedState = (
  key: string | null,
  state: GridTablePersistedState | null
): void => {
  if (!key || !state) {
    return;
  }

  persistenceCache[key] = state;
  restoredKeys.delete(key);
  changedLayout(key);

  if (!desktopRuntimeAvailable()) {
    return;
  }
  void SetGridTablePersistence(key, state, tableRevision).catch((error: unknown) => {
    reportOperationalError(error, { source: 'GridTablePersistence', action: 'persistState' });
  });
};

export const clearPersistedState = (key: string | null): void => {
  if (!key) {
    return;
  }

  delete persistenceCache[key];
  restoredKeys.delete(key);
  changedLayout(key);

  if (!desktopRuntimeAvailable()) {
    return;
  }
  void DeleteGridTablePersistence(key, tableRevision).catch((error: unknown) => {
    reportOperationalError(error, { source: 'GridTablePersistence', action: 'deleteState' });
  });
};

export const deletePersistedStates = (keys: string[]): void => {
  if (keys.length === 0) {
    return;
  }
  keys.forEach((key) => {
    delete persistenceCache[key];
    restoredKeys.delete(key);
    changedLayout(key);
  });

  if (!desktopRuntimeAvailable()) {
    return;
  }
  void DeleteGridTablePersistenceEntries(keys, tableRevision).catch((error: unknown) => {
    reportOperationalError(error, { source: 'GridTablePersistence', action: 'deleteStates' });
  });
};

export const clearTableLayoutCache = (revision: number): number => {
  const removed = Object.keys(persistenceCache).length;
  tableRevision = revision;
  persistenceCache = {};
  pendingTableSaves.clear();
  restoredKeys.clear();

  return removed;
};

// Test helper to clear cached values between runs.
export const resetGridTablePersistenceCacheForTesting = (): void => {
  tableRevision = 0;
  persistenceCache = {};
  restoredKeys.clear();
  hydrated = false;
  hydrationPromise = null;
};

// Test helper to seed the cache without calling the backend.
export const setGridTablePersistenceCacheForTesting = (
  entries: Record<string, GridTablePersistedState>
): void => {
  persistenceCache = normalizePersistenceMap(entries);
  hydrated = true;
};

const intersectsAllowed = (values: string[], allowed?: string[]): string[] => {
  if (!allowed || allowed.length === 0) {
    return values;
  }
  const allowedSet = new Set(allowed.map((value) => value.toLowerCase()));
  return values.filter((value) => allowedSet.has(value.toLowerCase()));
};

const intersectsAllowedIdentities = (values: string[], allowed?: string[]): string[] => {
  if (!allowed || allowed.length === 0) {
    return values;
  }
  const allowedSet = new Set(allowed);
  return values.filter((value) => allowedSet.has(value));
};

const pruneFilterSelection = (
  selection: MultiSelectFilterSelection,
  allowed: string[] | undefined,
  identitySensitive = false
): MultiSelectFilterSelection => {
  const normalized = identitySensitive
    ? normalizeExactMultiSelectFilterSelection(selection)
    : normalizeMultiSelectFilterSelection(selection);
  if (normalized.mode !== 'some') {
    return normalized;
  }
  const values = identitySensitive
    ? intersectsAllowedIdentities(normalized.values, allowed)
    : intersectsAllowed(normalized.values, allowed);
  return values.length > 0 ? { mode: 'some', values } : ALL_MULTISELECT_FILTER;
};

const pruneQueryFacets = (
  facets: Record<string, MultiSelectFilterSelection>,
  allowed?: Record<string, string[]>
): Record<string, MultiSelectFilterSelection> => {
  const pruned: Record<string, MultiSelectFilterSelection> = {};
  const allowedKeys = allowed ? new Set(Object.keys(allowed)) : null;
  for (const [key, selection] of Object.entries(facets)) {
    if (allowedKeys && !allowedKeys.has(key)) {
      continue;
    }
    const selected = pruneFilterSelection(selection, allowed?.[key]);
    if (selected.mode !== 'all') {
      pruned[key] = selected;
    }
  }
  return pruned;
};

const isAllowedPageSize = (value: number, options?: readonly number[]): boolean => {
  if (!Number.isInteger(value) || value <= 0) {
    return false;
  }
  return !options || options.length === 0 || options.includes(value);
};

const buildColumnMap = <T>(
  columns: GridColumnDefinition<T>[]
): Map<string, GridColumnDefinition<T>> =>
  new Map(columns.map((column) => [column.key, column] as const));

const pruneColumnVisibility = <T>(
  visibility: Record<string, boolean> | null | undefined,
  columnMap: Map<string, GridColumnDefinition<T>>
): Record<string, boolean> | undefined => {
  if (!visibility) {
    return undefined;
  }
  const pruned: Record<string, boolean> = {};
  for (const [key, value] of Object.entries(visibility)) {
    const column = columnMap.get(key);
    if (column && column.hideable !== false && typeof value === 'boolean') {
      pruned[key] = value;
    }
  }
  return Object.keys(pruned).length > 0 ? pruned : undefined;
};

const pruneColumnOrder = <T>(
  order: string[] | null | undefined,
  columns: GridColumnDefinition<T>[]
): string[] | undefined => (order ? reconcileColumnOrder(columns, order) : undefined);

const isValidColumnWidthState = (value: ColumnWidthState | undefined): value is ColumnWidthState =>
  Boolean(value && typeof value.width === 'number' && Number.isFinite(value.width));

const pruneColumnWidths = <T>(
  widths: Record<string, ColumnWidthState> | null | undefined,
  columnMap: Map<string, GridColumnDefinition<T>>
): Record<string, ColumnWidthState> | undefined => {
  if (!widths) {
    return undefined;
  }
  const pruned: Record<string, ColumnWidthState> = {};
  for (const [key, value] of Object.entries(widths)) {
    if (columnMap.has(key) && isValidColumnWidthState(value)) {
      pruned[key] = value;
    }
  }
  return Object.keys(pruned).length > 0 ? pruned : undefined;
};

const pruneSort = <T>(
  sort: GridTablePersistedState['sort'] | null | undefined,
  columnMap: Map<string, GridColumnDefinition<T>>
): GridTablePersistedState['sort'] | undefined => {
  if (!sort?.key || !isSortableColumn(columnMap.get(sort.key))) {
    return undefined;
  }
  return { key: sort.key, direction: sort.direction ?? null };
};

const pruneFilters = (
  filters: GridTableFilterState | null | undefined,
  filterOptions: GridTableFilterPersistenceOptions | undefined
): GridTableFilterState | undefined => {
  if (!filters) {
    return undefined;
  }
  const normalized = normalizeGridTableFilterState(filters);
  const queryFacets = pruneQueryFacets(
    normalizeGridTableQueryFacets(normalized.queryFacets),
    filterOptions?.queryFacets
  );
  const pruned: GridTableFilterState = {
    search: normalized.search,
    kinds: pruneFilterSelection(normalized.kinds, filterOptions?.kinds),
    namespaces: filterOptions?.isNamespaceScoped
      ? ALL_MULTISELECT_FILTER
      : pruneFilterSelection(normalized.namespaces, filterOptions?.namespaces),
    clusters: pruneFilterSelection(normalized.clusters, filterOptions?.clusters, true),
    ...(Object.keys(queryFacets).length > 0 ? { queryFacets } : {}),
    includeMetadata: normalized.includeMetadata,
  };
  return hasNonDefaultGridTableFilters(pruned) ? pruned : undefined;
};

const prunePageSize = (
  pageSize: number | null | undefined,
  pageSizeOptions: readonly number[] | undefined
): number | undefined =>
  typeof pageSize === 'number' && isAllowedPageSize(pageSize, pageSizeOptions)
    ? pageSize
    : undefined;

interface PersistedStateParts {
  customColumns?: CustomMetadataColumnDefinition[];
  columnVisibility?: Record<string, boolean>;
  columnOrder?: string[];
  columnWidths?: Record<string, ColumnWidthState>;
  sort?: NonNullable<GridTablePersistedState['sort']>;
  filters?: GridTableFilterState;
  pageSize?: number;
}

const hasPersistedStateParts = (parts: PersistedStateParts): boolean =>
  Boolean(
    parts.customColumns ||
      parts.columnVisibility ||
      parts.columnOrder ||
      parts.columnWidths ||
      parts.sort ||
      parts.filters ||
      parts.pageSize !== undefined
  );

const assemblePersistedState = (parts: PersistedStateParts): GridTablePersistedState | null => {
  if (!hasPersistedStateParts(parts)) {
    return null;
  }
  const state: GridTablePersistedState = { version: STORAGE_VERSION };
  if (parts.customColumns) {
    state.customColumns = parts.customColumns;
  }
  if (parts.columnVisibility) {
    state.columnVisibility = parts.columnVisibility;
  }
  if (parts.columnOrder) {
    state.columnOrder = parts.columnOrder;
  }
  if (parts.columnWidths) {
    state.columnWidths = parts.columnWidths;
  }
  if (parts.sort) {
    state.sort = parts.sort;
  }
  if (parts.filters) {
    state.filters = parts.filters;
  }
  if (parts.pageSize !== undefined) {
    state.pageSize = parts.pageSize;
  }
  return state;
};

// Restored and newly saved preferences use the same column and filter policy.
const normalizeStateForPersistence = <T>(
  state: Pick<
    GridTableSaveContext<T>,
    | 'customColumns'
    | 'columnVisibility'
    | 'columnOrder'
    | 'columnWidths'
    | 'sort'
    | 'filters'
    | 'pageSize'
  >,
  context: GridTablePruneContext<T>
): GridTablePersistedState | null => {
  const customColumns = normalizeCustomMetadataColumnDefinitions(state.customColumns);
  const columns: GridColumnDefinition<T>[] = [
    ...context.columns,
    ...customColumns.map((definition) => ({
      key: definition.key,
      header: definition.header,
      sortable: false,
      render: () => null,
    })),
  ];
  const columnMap = buildColumnMap(columns);
  return assemblePersistedState({
    customColumns: customColumns.length > 0 ? customColumns : undefined,
    columnVisibility: pruneColumnVisibility(state.columnVisibility, columnMap),
    columnOrder: pruneColumnOrder(state.columnOrder, columns),
    columnWidths: pruneColumnWidths(state.columnWidths, columnMap),
    sort: pruneSort(state.sort, columnMap),
    filters: pruneFilters(state.filters, context.filterOptions),
    pageSize: prunePageSize(state.pageSize, context.pageSizeOptions),
  });
};

export const prunePersistedState = <T>(
  persisted: GridTablePersistedState | null | undefined,
  context: GridTablePruneContext<T>
): GridTablePersistedState | null => {
  const state = readPersistedState(persisted);
  return state ? normalizeStateForPersistence(state, context) : null;
};

export const buildPersistedStateForSave = <T>(
  context: GridTableSaveContext<T>
): GridTablePersistedState | null => normalizeStateForPersistence(context, context);

// A shared Namespaces selection is stored as an ordinary persisted state that
// holds only that filter, so cluster transfer, reset-all, and GC treat it like
// any other table entry.
export const loadSharedNamespaceFilter = (key: string): MultiSelectFilterSelection =>
  loadPersistedState(key)?.filters?.namespaces ?? ALL_MULTISELECT_FILTER;

export const saveSharedNamespaceFilter = (
  key: string,
  namespaces: MultiSelectFilterSelection
): void => {
  const next = buildPersistedStateForSave({
    columns: [],
    filters: { ...DEFAULT_GRID_TABLE_FILTER_STATE, namespaces },
  });
  const current = persistenceCache[key] ?? null;
  if (!isRestoredStateUnsaved(key) && JSON.stringify(next) === JSON.stringify(current)) {
    return;
  }
  if (next) {
    savePersistedState(key, next);
  } else {
    clearPersistedState(key);
  }
};

export const tableOwnerPrefix = async (owner: string) =>
  `${STORAGE_PREFIX}:v${STORAGE_KEY_VERSION}:${await computeClusterHash(owner)}:`;
export const tableLayoutsForPrefix = (prefix: string) =>
  Object.fromEntries(Object.entries(persistenceCache).filter(([key]) => key.startsWith(prefix)));

export const captureClusterTableState = async (
  clusterId: string
): Promise<GridTablePersistenceMap> => {
  await hydrateGridTablePersistence();
  const prefix = await tableOwnerPrefix(clusterId);
  flushPendingGridTableSaves(prefix);
  return structuredClone(tableLayoutsForPrefix(prefix));
};

// An existing transfer target keeps its own layout. Publish even an empty
// prefix to the window checkpoint without adopting it as a shared default.
export async function checkpointClusterTableState(clusterId: string, signal: AbortSignal) {
  await hydrateGridTablePersistence();
  const prefix = await tableOwnerPrefix(clusterId);
  if (!signal.aborted) {
    changedLayout(prefix);
  }
}

// A moved view restores only its renderer's cache. Persistence remains owned by
// the ordinary table save path, and other open app views keep their own filters.
export const restoreClusterTableState = async (
  clusterId: string,
  entries: Record<string, unknown>,
  revision = tableRevision,
  signal?: AbortSignal
): Promise<void> => {
  const prefix = await tableOwnerPrefix(clusterId);
  if (Object.keys(entries).some((key) => !key.startsWith(prefix))) {
    throw new Error('Table state belongs to another cluster');
  }
  const normalized = normalizePersistenceMap(entries);
  if (Object.keys(normalized).length !== Object.keys(entries).length) {
    throw new Error('Invalid transferred table state');
  }
  await installClusterTableState(prefix, normalized, 'window', revision, signal);
};

type LayoutSource = 'named' | 'window';

function retainPreviousLayouts(prefix: string, revision: number, signal: AbortSignal) {
  const previous = tableLayoutsForPrefix(prefix);
  const unsaved = [...restoredKeys].filter((key) => key.startsWith(prefix));
  signal.addEventListener(
    'abort',
    () => {
      if (revision !== tableRevision) {
        return;
      }
      // The backend already dropped the provisional tab. Restore only this
      // window's cache for the next open, without publishing another edit.
      replaceClusterTableState(prefix, previous, 'window');
      for (const key of unsaved) {
        restoredKeys.add(key);
      }
    },
    { once: true }
  );
}

const installClusterTableState = async (
  prefix: string,
  normalized: GridTablePersistenceMap,
  source: LayoutSource,
  revision: number,
  signal?: AbortSignal
) => {
  await hydrateGridTablePersistence();
  // Reset or cancellation can overtake key hashing and first hydration.
  if (revision !== tableRevision || signal?.aborted) {
    return;
  }
  if (signal) {
    retainPreviousLayouts(prefix, revision, signal);
  }
  replaceClusterTableState(prefix, normalized, source);
  changedLayout(prefix);
};

function replaceClusterTableState(
  prefix: string,
  normalized: GridTablePersistenceMap,
  source: LayoutSource
) {
  const replaced = new Set(Object.keys(normalized));
  for (const key of Object.keys(persistenceCache)) {
    if (key.startsWith(prefix)) {
      replaced.add(key);
      delete persistenceCache[key];
    }
  }
  for (const key of replaced) {
    if (source === 'named') {
      restoredKeys.add(key);
    } else {
      restoredKeys.delete(key);
    }
  }
  Object.assign(persistenceCache, structuredClone(normalized));
}

export const restoreSavedClusterTableState = async (
  clusterId: string,
  entries: Record<string, unknown>,
  source: LayoutSource = 'named',
  revision = tableRevision
): Promise<void> => {
  const prefix = await tableOwnerPrefix(clusterId);
  const scoped = Object.fromEntries(
    Object.entries(entries).filter(([key]) => key.startsWith(prefix))
  );
  await installClusterTableState(prefix, normalizePersistenceMap(scoped), source, revision);
};

export const restoreWorkspaceTableState = async (
  owners: readonly string[],
  entries: Record<string, unknown>,
  source: LayoutSource,
  revision: number
): Promise<void> => {
  await Promise.all(
    owners.map((id) => restoreSavedClusterTableState(id, entries, source, revision))
  );
};
