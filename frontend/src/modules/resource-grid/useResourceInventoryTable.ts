/**
 * frontend/src/modules/resource-grid/useResourceInventoryTable.ts
 *
 * The single resource-inventory table controller. It converts a normalized
 * source state — produced identically by `boundedRowsSource` (local bounded
 * rows) and, in Phase 3, `backendQuerySource` (typed-resource and catalog
 * query providers) — into a render state that owns every display decision a
 * resource table needs: loading-boundary eligibility, the settled-empty gate,
 * the refresh overlay, partial/degraded labeling, and pagination placement.
 *
 * The point of this controller is that NO cluster or namespace view component
 * derives `boundaryLoading`, `loaded`, table-body `loading`, empty eligibility,
 * or partial labels by hand anymore. Empty state is decided here from the
 * lifecycle, never from a raw `rows.length === 0` at the call site — which is
 * what produced the transient "No nodes found" false-empty.
 *
 * `deriveResourceInventoryRenderState` is a pure function so the full lifecycle
 * matrix is unit-testable without React.
 */
import type { GridTablePartialData } from '@shared/components/tables/GridTable.types';
import * as React from 'react';

import { eventBus } from '@/core/events';
import { isPermissionDenied, type RefreshFailure } from '@/core/refresh/refreshFailure';

/** View identity is opaque. Ownership also covers tables spanning multiple clusters. */
export interface ResourceInventoryCacheKey {
  view: string;
  clusterIds: readonly string[];
}

function replayIdentity(key: ResourceInventoryCacheKey | undefined) {
  if (!key?.clusterIds.length || key.clusterIds.some((id) => !id.trim())) {
    return null;
  }
  return JSON.stringify([key.view, [...key.clusterIds].sort((a, b) => a.localeCompare(b))]);
}

// Survives unmount so a revisit can show the last page while the source loads.
const lastRowsByCacheKey = new Map<string, { clusterIds: readonly string[]; rows: unknown[] }>();
const MAX_CACHED_VIEWS = 64;

function writeRowCache(cacheKey: string, clusterIds: readonly string[], rows: unknown[]): void {
  // Re-insert so recency is tracked by Map insertion order.
  lastRowsByCacheKey.delete(cacheKey);
  lastRowsByCacheKey.set(cacheKey, { clusterIds, rows });
  if (lastRowsByCacheKey.size > MAX_CACHED_VIEWS) {
    const oldest = lastRowsByCacheKey.keys().next().value;
    if (oldest !== undefined) {
      lastRowsByCacheKey.delete(oldest);
    }
  }
}

/** Test-only: clear the revisit replay cache so module state never leaks across specs. */
export function resetResourceInventoryRowCache(): void {
  lastRowsByCacheKey.clear();
}

// Invalidate a whole page when even one of its owners changes access.
const evictCluster = ({ clusterId }: { clusterId: string }) => {
  const id = clusterId.trim();
  for (const [key, entry] of lastRowsByCacheKey) {
    if (entry.clusterIds.includes(id)) {
      lastRowsByCacheKey.delete(key);
    }
  }
};
eventBus.on('refresh:cluster-pruned', evictCluster);
eventBus.on('cluster:permissions-changed', evictCluster);
eventBus.on('cluster:scope-changed', evictCluster);
eventBus.on('kubeconfig:changing', () => {
  resetResourceInventoryRowCache();
});

/** Truthfulness of the row set, mirroring the backend query envelope. */
export type ResourceInventoryCompleteness = 'complete' | 'partial';

/**
 * Derived lifecycle phase. This is the single source of truth for what the
 * surface renders; the boolean render flags below are projections of it.
 *
 * - `initializing` — never settled and idle (no request in flight, no rows).
 * - `loading` — no rows yet and a request is in flight (cold load), OR a warm
 *   reload that is momentarily empty. Both show the loading boundary, NOT empty.
 * - `refreshing` — rows are already visible and a request is in flight.
 * - `ready` — settled with rows.
 * - `degraded` — settled with zero rows, but the source says its result is
 *   partial. This must explain the degradation rather than claim no objects exist.
 * - `empty` — settled with zero rows and no error/blocker. The ONLY state that
 *   renders the empty message.
 * - `blocked` — the source cannot run (no scope, disabled, awaiting context).
 *   Not an error and not empty.
 * - `error` — the source failed.
 */
export type ResourceInventoryStatus =
  'initializing' | 'loading' | 'refreshing' | 'ready' | 'degraded' | 'empty' | 'blocked' | 'error';

/**
 * The normalized input every source produces. `boundedRowsSource` and
 * `backendQuerySource` both emit this exact shape so the controller never has to
 * know which provider it is rendering.
 */
export interface ResourceInventorySourceState<T> {
  rows: T[];
  /** A request is in flight (initial load or refresh). */
  loading: boolean;
  /** At least one settlement has occurred (even if it errored or was empty). */
  loaded: boolean;
  error: RefreshFailure | null;
  /** The source cannot run yet (disabled, no scope/cluster). Not an error. */
  blocked?: boolean;
  completeness: ResourceInventoryCompleteness;
  /** What the rows are missing, and why. */
  partialData?: GridTablePartialData | null;
  /**
   * Stable per-view identity (view + cluster + namespace). When set, the
   * controller caches this view's last non-empty rows and replays them on the
   * next mount, so a revisit renders data immediately instead of a spinner.
   */
  cacheKey?: ResourceInventoryCacheKey;
  /** The rows are retained from an earlier query while the current one is unanswered. */
  pageStale?: boolean;
}

/** The display decisions the wrapper and GridTable consume. */
export interface ResourceInventoryRenderState<T> {
  rows: T[];
  status: ResourceInventoryStatus;
  /** Show the full-surface loading boundary (cold load / warm-empty reload). */
  showLoadingBoundary: boolean;
  /** Value to feed `ResourceLoadingBoundary.hasLoaded`. */
  hasLoaded: boolean;
  /** Show the non-blocking "updating" overlay (refresh while rows are visible). */
  showRefreshOverlay: boolean;
  /** Settled with zero rows → render the empty message. */
  isEmpty: boolean;
  /** Whether the visible rows are a partial/degraded view. */
  isPartial: boolean;
  partialData: GridTablePartialData | null;
  error: RefreshFailure | null;
  blocked: boolean;
}

function deriveStatus<T>(source: ResourceInventorySourceState<T>): ResourceInventoryStatus {
  if (source.error) {
    return 'error';
  }
  if (source.blocked) {
    return 'blocked';
  }
  const hasRows = source.rows.length > 0;
  if (hasRows) {
    return source.loading ? 'refreshing' : 'ready';
  }
  // No rows are currently visible.
  if (!source.loaded) {
    // Never settled: a request in flight is a cold load; otherwise idle.
    return source.loading ? 'loading' : 'initializing';
  }
  // Settled at least once with no rows. A request in flight here is a warm
  // reload that is momentarily empty — show the boundary, not the empty state,
  // so a refresh that briefly returns nothing never flashes "No X found".
  if (source.loading) {
    return 'loading';
  }
  return source.completeness === 'partial' ? 'degraded' : 'empty';
}

/**
 * Pure lifecycle → display projection. Kept free of React so every state in the
 * matrix (initializing, ready, refreshing-with-rows, refreshing-empty, settled
 * empty, degraded, blocked, error, partial, paginated) is directly unit-testable.
 */
export function deriveResourceInventoryRenderState<T>(
  source: ResourceInventorySourceState<T>
): ResourceInventoryRenderState<T> {
  const status = deriveStatus(source);
  const hasRows = source.rows.length > 0;
  const isPartial = source.completeness === 'partial' && !isPermissionDenied(source.error);

  return {
    rows: source.rows,
    status,
    showLoadingBoundary: status === 'initializing' || status === 'loading',
    // `ResourceLoadingBoundary` treats hasLoaded as "the surface has content to
    // trust"; visible rows count even before the first formal settlement, and an
    // error is content too — it must never hide behind the boundary spinner.
    hasLoaded: source.loaded || hasRows || Boolean(source.error),
    showRefreshOverlay: status === 'refreshing',
    isEmpty: status === 'empty',
    isPartial,
    partialData: isPartial ? (source.partialData ?? null) : null,
    error: source.error,
    blocked: status === 'blocked',
  };
}

/**
 * Controller hook: memoizes the render state derivation against the source's
 * meaningful fields so a stable source produces a stable render state.
 */
export function useResourceInventoryTable<T>(
  source: ResourceInventorySourceState<T>
): ResourceInventoryRenderState<T> {
  const { rows, loading, loaded, error, blocked, completeness, partialData, cacheKey } = source;

  // A table keeps its last rows only while the source is in a TRANSIENT empty —
  // a refetch in flight (loading) or a transient error ("returned no data") on a
  // background refresh. Those are the frames that flash a spinner / "no data" mid-
  // session. A SETTLED empty (not loading, no error) is a real result — a genuine
  // empty or a filter that matched nothing — and always shows through. (`loaded`
  // is deliberately not used: bounded/local views report it inconsistently.)
  const denied = isPermissionDenied(error);
  const transientEmpty = !denied && rows.length === 0 && (loading || Boolean(error));

  // Depend on the value of the key. Rebuilding a source on render should not
  // reinsert an evicted page before its rows have changed.
  const cacheId = replayIdentity(cacheKey);
  const rememberPage = React.useEffectEvent((id: string, page: T[]) => {
    if (cacheKey) {
      writeRowCache(id, cacheKey.clusterIds, page);
    }
  });
  React.useEffect(() => {
    if (!cacheId) {
      return;
    }
    if (denied || (rows.length === 0 && !loading && !error)) {
      lastRowsByCacheKey.delete(cacheId);
    } else if (rows.length > 0) {
      rememberPage(cacheId, rows);
    }
  }, [cacheId, denied, rows, loading, error]);

  const cached =
    cacheId && transientEmpty
      ? (lastRowsByCacheKey.get(cacheId)?.rows as T[] | undefined)
      : undefined;
  const replayRows = cached && cached.length > 0 ? cached : null;

  return React.useMemo(
    () =>
      deriveResourceInventoryRenderState(
        replayRows
          ? {
              // Show the cached page as a settled result: the live source's
              // transient loading/blocked is bridged, not shown. Errors are
              // reported through the refresh error toasts; with replayed rows
              // visible the table stays usable.
              rows: replayRows,
              loading: false,
              loaded: true,
              error: null,
              blocked: false,
              completeness,
              partialData,
            }
          : {
              rows: denied ? [] : rows,
              loading,
              loaded,
              error,
              blocked,
              completeness,
              partialData,
            }
      ),
    [replayRows, denied, rows, loading, loaded, error, blocked, completeness, partialData]
  );
}
