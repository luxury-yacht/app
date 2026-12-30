/**
 * frontend/src/modules/browse/hooks/useBrowseCatalog.ts
 *
 * Manages Browse catalog state through scoped refresh domains, including
 * catalog paging, metadata scope synchronization, filter scopes, and manual
 * refresh behavior.
 */

import { walkQueryCursorPages } from '@modules/resource-grid/cursorPageWalk';
import {
  executeQueryPageRequest,
  failureOfState,
  type QueryPageRequestResult,
} from '@modules/resource-grid/queryPageRequest';
import {
  type AnchorableFocusRequest,
  focusRequestAnchor,
  pendingAnchorRequest,
  reportMissingFocusTarget,
} from '@modules/resource-grid/resourceQueryFocus';
import {
  type CursorPageDirection,
  queryPageStartRank,
  useCursorPageSession,
  useQuerySearch,
} from '@modules/resource-grid/useCursorPageSession';
import {
  QUERY_WARMUP_RETRY_MS,
  type QueryReadPhase,
  useLiveQueryRead,
  useLiveScope,
} from '@modules/resource-grid/useLiveQueryRead';
import { takeGridTableFilterRequest } from '@shared/components/tables/hooks/gridTableFilterRequest';
import type { GridTableFocusRequest } from '@shared/components/tables/hooks/gridTableFocusRequest';
import {
  peekPendingFocusRequest,
  setPendingFocusRequest,
} from '@shared/components/tables/hooks/useGridTableExternalFocus';
import {
  TABLE_PAGE_SIZE_OPTIONS,
  type TablePageSize,
} from '@shared/components/tables/pageSizeOptions';
import { useStableSelectedValue } from '@shared/hooks/useStableSelectedValue';
import { errorHandler } from '@utils/errorHandler';
import type { MutableRefObject } from 'react';
import { useCallback, useEffect, useEffectEvent, useMemo, useRef, useState } from 'react';
import { type DataRequestReason, requestRefreshDomainState } from '@/core/data-access';
import { eventBus } from '@/core/events';
import { useCatalogDiagnostics } from '@/core/refresh/diagnostics/useCatalogDiagnostics';
import { useAutoRefreshLoadingState } from '@/core/refresh/hooks/useAutoRefreshLoadingState';
import { applyPassiveLoadingPolicy } from '@/core/refresh/loadingPolicy';
import { type RefreshFailure, refreshFailureOf } from '@/core/refresh/refreshFailure';
import { buildClusterRefreshScope } from '@/core/refresh/scopeSelector';
import type {
  CatalogItem,
  CatalogSnapshotPayload,
  ResourceQueryAnchorResult,
} from '@/core/refresh/types';
import { usePreference } from '@/core/settings/usePreference';
import {
  applyCatalogBaseline,
  applyCatalogPage,
  type BrowseFilterOptions,
  type BrowseFilters,
  buildBrowseCatalogPageScope,
  buildBrowseCatalogPlan,
  catalogSortScope,
  deriveBrowseFilterOptions,
  filterBrowseCatalogItems,
  namespacesChanged,
} from './browseCatalogData';

export type { BrowseFilterOptions, BrowseFilters } from './browseCatalogData';

const normalizeInitialPageLimit = (value: number, fallback: TablePageSize): number => {
  if (!Number.isFinite(value)) {
    return fallback;
  }
  return Math.max(1, Math.min(TABLE_PAGE_SIZE_OPTIONS[TABLE_PAGE_SIZE_OPTIONS.length - 1], value));
};

const isCatalogLoading = (payload: CatalogSnapshotPayload): boolean => payload.loading === true;

// While the catalog loads, no rows is not an empty result, and an object it does
// not list yet is not missing.
const isRenderableCatalogPayload = (payload: CatalogSnapshotPayload): boolean =>
  !isCatalogLoading(payload) ||
  ((payload.items?.length ?? 0) > 0 && payload.anchor?.found !== false);

const getCatalogPagePayload = (result: QueryPageRequestResult): CatalogSnapshotPayload | null => {
  if (result.status !== 'executed' || !result.data) {
    return null;
  }
  if (result.data.status !== 'ready' && result.data.status !== 'updating') {
    return null;
  }
  return (result.data.data as CatalogSnapshotPayload | null) ?? null;
};

// What a page read came back with: a failure, nothing yet (warm-up), a
// catalog still rebuilding (no rows yet — it must not replace a previously
// served page; a final empty result still applies), a rejected cursor, or a
// page.
type PageReadOutcome =
  | { kind: 'failed'; failure: RefreshFailure }
  | { kind: 'warmup' }
  | { kind: 'rebuilding' }
  | { kind: 'cursor-invalid' }
  | { kind: 'page'; payload: CatalogSnapshotPayload };

const classifyPageResult = (result: QueryPageRequestResult): PageReadOutcome => {
  const failure = result.status === 'executed' ? failureOfState(result.data) : null;
  if (failure) {
    return { kind: 'failed', failure };
  }
  const payload = getCatalogPagePayload(result);
  if (!payload) {
    return { kind: 'warmup' };
  }
  if (!isRenderableCatalogPayload(payload)) {
    return { kind: 'rebuilding' };
  }
  return payload.cursorInvalid ? { kind: 'cursor-invalid' } : { kind: 'page', payload };
};

// Page one of the current query, or a cursor page of it.
type BrowsePageDirection = 'first' | CursorPageDirection;

interface BrowsePageAddress {
  token?: string | null;
  startRank?: number;
  focus?: AnchorableFocusRequest;
}

const hasBrowsePageAddress = (direction: BrowsePageDirection, address: BrowsePageAddress) =>
  direction === 'first' || Boolean(address.token) || typeof address.startRank === 'number';

const settlePageFocus = (
  request: AnchorableFocusRequest,
  result: ResourceQueryAnchorResult | undefined
): GridTableFocusRequest | null => {
  if (peekPendingFocusRequest() !== request) {
    return null;
  }
  if (!result) {
    return request;
  }
  if (result.found) {
    const confirmed = { ...request, requiresAnchor: false };
    setPendingFocusRequest(confirmed);
    return confirmed;
  }
  setPendingFocusRequest(null);
  reportMissingFocusTarget('catalog', request, result.reason);
  return null;
};

// A numbered jump adopts the backend's self cursor. Walking back to page one
// reads the query's first page instead of retaining a cursor request.
const currentCatalogPageToken = (
  direction: CursorPageDirection,
  pageIndex: number,
  requestToken: string | null,
  selfToken?: string
): string | null => {
  if (direction === 'jump') {
    return selfToken || null;
  }
  return pageIndex > 1 ? requestToken : null;
};

const shouldBlockPageRequest = (
  quiet: boolean,
  anyRequestInFlight: boolean,
  userRequestInFlight: boolean
): boolean => (quiet ? anyRequestInFlight : userRequestInFlight);

const markCatalogLoaded = (
  payload: CatalogSnapshotPayload,
  hasLoadedOnceRef: MutableRefObject<boolean>,
  setHasLoadedOnce: (loaded: boolean) => void
): void => {
  if (!hasLoadedOnceRef.current && isRenderableCatalogPayload(payload)) {
    hasLoadedOnceRef.current = true;
    setHasLoadedOnce(true);
  }
};

const selectFilterOptionsPayload = (
  metadataUsesActiveScope: boolean,
  activePayload: CatalogSnapshotPayload | null,
  metadataPayload: CatalogSnapshotPayload | null
): CatalogSnapshotPayload | null =>
  metadataUsesActiveScope ? activePayload : (metadataPayload ?? activePayload);

/**
 * Options for the useBrowseCatalog hook.
 */
export interface UseBrowseCatalogOptions {
  resourceFamily?: string;
  /** Enables catalog scope lifecycle and startup refresh once owning state is ready. */
  enabled?: boolean;
  /** Cluster ID to filter items by */
  clusterId: string | null | undefined;
  /** Table that receives an exact focus handoff, if this view supports one. */
  focusViewId?: string;
  /** Namespaces to pin (empty for cluster scope, single item for namespace scope) */
  pinnedNamespaces: string[];
  /** When true, only show cluster-scoped objects (not namespace-scoped) */
  clusterScopedOnly?: boolean;
  /** When true, only show custom-resource catalog rows */
  customOnly?: boolean;
  /** Current filter state */
  filters: BrowseFilters;
  /** Current backend-owned sort state */
  sort?: { key: string; direction: 'asc' | 'desc' | null } | null;
  /**
   * Controlled backend cursor page size, normally the persisted table page
   * size. The hook holds no page-size state of its own: `setPageLimit`
   * delegates to `onPageLimitChange`, and the accepted value flows back in
   * through this prop.
   */
  pageLimit?: number;
  /** Persists accepted page-size changes through the owning table state. */
  onPageLimitChange?: (value: TablePageSize) => void;
  /** Diagnostic label for logging */
  diagnosticLabel: string;
}

/** Pagination state shared by the catalog footer and the views' GridTable spread. */
export interface BrowseCatalogPagination {
  pageIndex: number;
  pageLimit: number;
  pageLimitOptions: readonly TablePageSize[];
  setPageLimit: (value: TablePageSize) => void;
  totalCount: number;
  totalIsExact: boolean;
  previousToken: string | null;
  continueToken: string | null;
  queryPending: boolean;
  hasMore: boolean;
  hasPrevious: boolean;
  isRequestingMore: boolean;
  onRequestMore: () => void;
  onRequestPrevious: () => void;
  /** Numbered page jump (1-based); no-ops while totals are approximate. */
  onJumpToPage: (page: number) => void;
}

/**
 * Result of the useBrowseCatalog hook.
 */
export interface UseBrowseCatalogResult {
  /** The filtered and deduplicated catalog items */
  items: CatalogItem[];
  /** Fetch EVERY matching catalog item (all pages) for the current query — used by export. */
  fetchAllRows: () => Promise<CatalogItem[]>;
  /** Whether the catalog is currently loading */
  loading: boolean;
  /** Whether the catalog has loaded at least once */
  hasLoadedOnce: boolean;
  /** Catalog failure: the scoped domain's error, or a failed page navigation. */
  error: RefreshFailure | null;
  /** The continue token for pagination (null if no more pages) */
  continueToken: string | null;
  /** The previous token for pagination (null on the first page) */
  previousToken: string | null;
  /** Whether a "load more" request is in progress */
  isRequestingMore: boolean;
  /** One-based cursor page index for the current backend page */
  pageIndex: number;
  /** Handler to load the next page of items */
  handleLoadMore: () => void;
  /** Handler to load the previous page of items */
  handleLoadPrevious: () => void;
  /** Filter options derived from the catalog snapshot */
  filterOptions: BrowseFilterOptions;
  /** True once catalog metadata has resolved for the current scope. */
  filterOptionsResolved: boolean;
  /** Total count of items matching the current query (before pagination) */
  totalCount: number;
  /** In-scope count before filters — the "of M" in "Showing N of M items". */
  unfilteredTotal: number;
  /** Whether totalCount is exact for the current backend query */
  totalIsExact: boolean;
  /** Current backend cursor page size */
  pageLimit: number;
  /** Supported backend cursor page sizes */
  pageLimitOptions: readonly TablePageSize[];
  /** Updates the backend cursor page size */
  setPageLimit: (value: TablePageSize) => void;
  /**
   * The assembled pagination state for the catalog footer and GridTable spread
   * (`{...pagination}`) — built once here so the three catalog-backed views
   * cannot drift on the assembly.
   */
  pagination: BrowseCatalogPagination;
  /** Refreshes the current query scope without changing filters or page size. */
  refresh: () => void;
  /** Exact debounced backend query descriptor currently used by this table. */
  queryDescriptor: BrowseCatalogQueryDescriptor;
  /** True while persisted search text is ahead of the active backend query. */
  queryPending: boolean;
  /**
   * The items are not the current query's page: a new query or page is out, the
   * new query failed, or typed search is waiting for the pause in typing. A
   * doorbell re-read of the page on screen does not set it.
   */
  pageStale: boolean;
}

export interface BrowseCatalogQueryDescriptor {
  clusterId: string;
  namespaces: string[];
  hasUserNamespaceScope: boolean;
  kinds: string[];
  apiGroups: string[];
  search: string;
  sortField: string;
  sortDirection: string;
  scope: string;
  customOnly: boolean;
}

/**
 * Hook that manages catalog data for Browse components.
 * Handles domain lifecycle, pagination, and scope synchronization.
 */
export function useBrowseCatalog({
  enabled = true,
  clusterId,
  focusViewId,
  pinnedNamespaces,
  clusterScopedOnly = false,
  customOnly = false,
  resourceFamily,
  filters,
  sort,
  pageLimit: pageLimitProp,
  onPageLimitChange,
  diagnosticLabel,
}: UseBrowseCatalogOptions): UseBrowseCatalogResult {
  const search = filters.search ?? '';
  const [items, setItems] = useState<CatalogItem[]>([]);
  const { continueToken, previousToken, pageIndex, resetPage, publishPage } =
    useCursorPageSession();
  const [isRequestingMore, setIsRequestingMore] = useState(false);
  const [hasLoadedOnce, setHasLoadedOnce] = useState(false);
  const [totalCount, setTotalCount] = useState(0);
  const [unfilteredTotal, setUnfilteredTotal] = useState(0);
  const [totalIsExact, setTotalIsExact] = useState(true);
  // The current query's last failed read.
  const [queryError, setQueryError] = useState<RefreshFailure | null>(null);
  // The last applied page, which carries its query's filter facets, with the
  // structural scope it was read for.
  const [activePage, setActivePage] = useState<{
    scopeIdentity: string;
    query: string;
    payload: CatalogSnapshotPayload;
  } | null>(null);
  // Last derived filter options, held across transient no-payload gaps so the
  // filter dropdowns never blank mid-interaction (see the filterOptions memo).
  const lastFilterOptionsRef = useRef<{
    scopeIdentity: string;
    options: BrowseFilterOptions;
  } | null>(null);
  // Controlled page size: normalize the owner-provided value; no local mirror.
  // Views without a persisted page size fall back to the app-wide Default Page
  // Size preference (Settings ▸ Display ▸ Tables).
  const defaultTablePageSize = usePreference('defaultTablePageSize');
  const pageLimit = useMemo(
    () => normalizeInitialPageLimit(pageLimitProp ?? defaultTablePageSize, defaultTablePageSize),
    [defaultTablePageSize, pageLimitProp]
  );
  const [debouncedSearch, setDebouncedSearch] = useQuerySearch(search, enabled);
  const { isPaused, isManualRefreshActive } = useAutoRefreshLoadingState();

  const itemsRef = useRef<CatalogItem[]>([]);
  const hasLoadedOnceRef = useRef(false);
  const currentPageTokenRef = useRef<string | null>(null);
  // Page-request coordination (see requestPage): a SYNC in-flight gate (state
  // is async and can double-fire), a user-only gate (quiet doorbell refetches
  // must not block user clicks), and a sequence so a user request supersedes
  // an in-flight quiet refetch — the superseded response neither applies nor
  // clears its successor's flags.
  const pageRequestInFlightRef = useRef(false);
  const userPageRequestInFlightRef = useRef(false);
  const pageRequestSeqRef = useRef(0);
  const ownedFocusRef = useRef<GridTableFocusRequest | null>(null);
  const lastStartedFocusRef = useRef<AnchorableFocusRequest | null>(null);
  const focusNamespace = pinnedNamespaces.length === 1 ? pinnedNamespaces[0] : undefined;
  // A change signalled while a page read was in flight; the current page is
  // read again once that read settles.
  const signalDuringReadRef = useRef(false);
  // The query whose first page has been requested, and that read's phase
  // (useLiveQueryRead QueryReadPhase).
  const requestedQueryRef = useRef<string | null>(null);
  const queryPhaseRef = useRef<QueryReadPhase>('reading');
  const warmupRetryRef = useRef<number | null>(null);

  const queryFilters = useMemo<BrowseFilters>(
    () => ({
      ...filters,
      search: debouncedSearch,
    }),
    [debouncedSearch, filters]
  );

  const setPageLimit = useCallback(
    (value: TablePageSize) => {
      onPageLimitChange?.(value);
    },
    [onPageLimitChange]
  );

  // Track available namespaces from the catalog snapshot.
  // Used to query all namespaces when no filter is selected in all-namespaces mode.
  const [availableNamespaces, setAvailableNamespaces] = useState<string[]>([]);
  const plan = useMemo(
    () =>
      buildBrowseCatalogPlan({
        clusterId,
        clusterScopedOnly,
        customOnly,
        resourceFamily,
        pinnedNamespaces,
        filters: queryFilters,
        sort,
        availableNamespaces,
        pageLimit,
      }),
    [
      pageLimit,
      availableNamespaces,
      clusterId,
      clusterScopedOnly,
      customOnly,
      resourceFamily,
      queryFilters,
      sort,
      pinnedNamespaces,
    ]
  );
  const { catalogScope, metadataScope, metadataUsesActiveScope } = plan;
  // Like typed resource queries, reset structural scope changes before commit:
  // an effect would let the table cache the previous rows under the new view.
  const [appliedScopeIdentity, setAppliedScopeIdentity] = useState(plan.scopeIdentityKey);
  if (appliedScopeIdentity !== plan.scopeIdentityKey) {
    setAppliedScopeIdentity(plan.scopeIdentityKey);
    setItems([]);
    setHasLoadedOnce(false);
    setTotalCount(0);
    setUnfilteredTotal(0);
    setTotalIsExact(true);
    setAvailableNamespaces([]);
    setActivePage(null);
    setDebouncedSearch(search);
  }
  const activeSort = catalogSortScope(sort);
  const queryPending = search !== debouncedSearch;
  const queryDescriptor = useMemo<BrowseCatalogQueryDescriptor>(
    () => ({
      clusterId: clusterId ?? '',
      namespaces: plan.namespacesToQuery,
      hasUserNamespaceScope: plan.hasUserNamespaceScope,
      kinds: queryFilters.kinds ?? [],
      apiGroups: queryFilters.apiGroups ?? [],
      search: queryFilters.search ?? '',
      sortField: activeSort.sort ?? '',
      sortDirection: activeSort.sortDirection ?? '',
      scope: catalogScope,
      customOnly,
    }),
    [
      activeSort.sort,
      activeSort.sortDirection,
      catalogScope,
      clusterId,
      customOnly,
      plan.hasUserNamespaceScope,
      plan.namespacesToQuery,
      queryFilters.kinds,
      queryFilters.apiGroups,
      queryFilters.search,
    ]
  );

  // Cursor-page handler. Fetches a cursor page using a paginated scope and
  // replaces the current row window. The refresh store remains scoped by the
  // request that produced the data; Browse keeps only the current page/window.
  const catalogScopeRef = useRef(catalogScope);
  catalogScopeRef.current = catalogScope;
  // Reads the page the user is on: page one, or the current cursor page.
  const reReadCurrentPageRef = useRef<(reason: DataRequestReason) => void>(() => undefined);

  // Like typed tables, Browse leases the cluster's catalog base scope, whose
  // stream signals changes, and reads every query page (page one included) as
  // a one-shot read that never joins the stream.
  const handleLiveSignal = useCallback(() => {
    // Before the query's first read is requested, that read covers the
    // change; once it is out, the change is read after it (requestPage
    // latches a signal that arrives mid-read).
    if (requestedQueryRef.current === catalogScopeRef.current) {
      reReadCurrentPageRef.current('stream-signal');
    }
  }, []);
  const live = useLiveScope({
    domain: 'catalog',
    scope: clusterId ? buildClusterRefreshScope('catalog', clusterId) : '',
    enabled,
    onSignal: handleLiveSignal,
  });
  useCatalogDiagnostics(live.state, diagnosticLabel);
  const liveReady = live.ready;

  const applyPage = useCallback(
    (
      payload: CatalogSnapshotPayload,
      direction: BrowsePageDirection,
      token: string | null,
      scopeIdentity: string
    ) => {
      const next = applyCatalogBaseline(itemsRef.current, payload);
      itemsRef.current = next.items;
      setQueryError(null);
      // A page only lands while its query is current (requestPage isCurrent).
      setActivePage({ scopeIdentity, query: catalogScopeRef.current, payload });
      setItems(next.items);
      setTotalCount(next.totalCount);
      setUnfilteredTotal(next.unfilteredTotal);
      setTotalIsExact(next.totalIsExact);
      const tokens = { continueToken: next.continueToken, previousToken: next.previousToken };
      if (direction === 'first') {
        publishPage(tokens);
        currentPageTokenRef.current = null;
      } else {
        const landedPage = publishPage(tokens, {
          direction,
          pageSize: pageLimit,
          startRank: direction === 'jump' ? payload.pageStartRank : undefined,
        });
        currentPageTokenRef.current = currentCatalogPageToken(
          direction,
          landedPage,
          token,
          payload.self
        );
      }
      markCatalogLoaded(payload, hasLoadedOnceRef, setHasLoadedOnce);
    },
    [pageLimit, publishPage]
  );

  const applyPageResult = useCallback(
    (
      result: QueryPageRequestResult,
      direction: BrowsePageDirection,
      address: BrowsePageAddress,
      scopeIdentity: string,
      readFirstPage: () => void
    ): 'landed' | 'warmup' => {
      const outcome = classifyPageResult(result);
      switch (outcome.kind) {
        case 'failed':
          // The refresh layer already reported it; the current page stays
          // and Browse shows the failure.
          setQueryError(outcome.failure);
          return 'landed';
        case 'warmup':
        case 'rebuilding':
          return 'warmup';
        case 'cursor-invalid':
          itemsRef.current = [];
          setItems([]);
          resetPage();
          currentPageTokenRef.current = null;
          readFirstPage();
          return 'landed';
        case 'page':
          if (address.focus) {
            ownedFocusRef.current = settlePageFocus(address.focus, outcome.payload.anchor);
          }
          applyPage(
            outcome.payload,
            address.focus ? 'jump' : direction,
            address.token ?? null,
            scopeIdentity
          );
          return isCatalogLoading(outcome.payload) ? 'warmup' : 'landed';
      }
    },
    [applyPage, resetPage]
  );

  // A first page that came back empty or partial (the cluster is not serviceable
  // yet, its catalog is still loading, or reads are paused) is read again by the
  // next signal or after a pause. No signals arrive while auto-refresh is off.
  const warmUp = useCallback(() => {
    if (queryPhaseRef.current === 'landed') {
      return;
    }
    queryPhaseRef.current = 'warmup';
    warmupRetryRef.current ??= window.setTimeout(() => {
      warmupRetryRef.current = null;
      if (queryPhaseRef.current === 'warmup') {
        reReadCurrentPageRef.current('user');
      }
    }, QUERY_WARMUP_RETRY_MS);
  }, []);

  const settlePageRequest = useCallback((seq: number) => {
    // A superseded request must not clear its successor's gates.
    if (pageRequestSeqRef.current !== seq) {
      return;
    }
    pageRequestInFlightRef.current = false;
    userPageRequestInFlightRef.current = false;
    setIsRequestingMore(false);
    if (signalDuringReadRef.current) {
      signalDuringReadRef.current = false;
      reReadCurrentPageRef.current('stream-signal');
    }
  }, []);

  const requestPage = useCallback(
    (
      address: BrowsePageAddress,
      direction: BrowsePageDirection,
      reason: DataRequestReason = 'user'
    ) => {
      if (!hasBrowsePageAddress(direction, address)) {
        return;
      }
      const token = address.token ?? null;
      // Doorbell-driven re-reads are QUIET: they must not flip the user-facing
      // busy flag (which disables prev/next and spins the footer) — on a
      // churning cluster doorbells ring continuously, and a busy window per
      // ring means a permanently dead footer. A quiet read waits behind any
      // read in flight and runs once it settles; navigation waits only on
      // other navigation; a new query's first page supersedes every read in
      // flight. The sequence guard drops superseded responses.
      const quiet = reason === 'stream-signal';
      const supersedes = direction === 'first' && !quiet;
      if (
        !supersedes &&
        shouldBlockPageRequest(
          quiet,
          pageRequestInFlightRef.current,
          userPageRequestInFlightRef.current
        )
      ) {
        signalDuringReadRef.current ||= quiet;
        return;
      }
      const seq = ++pageRequestSeqRef.current;
      if (address.focus) {
        ownedFocusRef.current = address.focus;
        lastStartedFocusRef.current = address.focus;
      }
      pageRequestInFlightRef.current = true;
      userPageRequestInFlightRef.current = !quiet;
      // Navigation shows the footer busy; a new query stays quiet (filtering
      // never dims or spins the view).
      setIsRequestingMore(!quiet && direction !== 'first');

      const normalizedScope = buildBrowseCatalogPageScope(
        plan,
        {
          clusterId,
          filters: queryFilters,
          sort,
          pageLimit,
          pinnedNamespaces,
          customOnly,
        },
        token ?? '',
        address.startRank,
        address.focus && focusRequestAnchor(address.focus)
      );
      const queryAtRequest = catalogScopeRef.current;
      void executeQueryPageRequest(
        { domain: 'catalog', scope: normalizedScope, reason },
        {
          isCurrent: () =>
            pageRequestSeqRef.current === seq && catalogScopeRef.current === queryAtRequest,
          acceptsError: () => catalogScopeRef.current === queryAtRequest,
          onResult: (result) => {
            const outcome = applyPageResult(result, direction, address, plan.scopeIdentityKey, () =>
              reReadCurrentPageRef.current('user')
            );
            if (outcome === 'landed') {
              queryPhaseRef.current = 'landed';
            } else {
              warmUp();
            }
          },
          onError: (error) => {
            queryPhaseRef.current = 'landed';
            errorHandler.handleInline(error, {
              action: 'loadBrowseCatalogPage',
              source: 'useBrowseCatalog',
              clusterId,
            });
            setQueryError(refreshFailureOf(error));
          },
          onSettled: () => settlePageRequest(seq),
        }
      );
    },
    [
      applyPageResult,
      pageLimit,
      queryFilters,
      sort,
      plan,
      pinnedNamespaces,
      clusterId,
      customOnly,
      settlePageRequest,
      warmUp,
    ]
  );

  const reReadCurrentPage = useCallback(
    (reason: DataRequestReason) => {
      const focus = pendingAnchorRequest(clusterId, focusViewId, focusNamespace);
      if (focus?.requiresAnchor && !queryPending) {
        requestPage({ focus }, 'first', reason);
        return;
      }
      const currentPageToken = currentPageTokenRef.current;
      if (currentPageToken) {
        requestPage({ token: currentPageToken }, 'current', reason);
      } else {
        requestPage({}, 'first', reason);
      }
    },
    [clusterId, focusNamespace, focusViewId, queryPending, requestPage]
  );
  reReadCurrentPageRef.current = reReadCurrentPage;

  const startFocusInActiveQuery = useEffectEvent(() => {
    if (!enabled || !liveReady || queryPending || requestedQueryRef.current !== catalogScope) {
      return;
    }
    const focus = pendingAnchorRequest(clusterId, focusViewId, focusNamespace);
    if (focus?.requiresAnchor && focus !== lastStartedFocusRef.current) {
      requestPage({ focus }, 'first');
    }
  });

  useEffect(() => {
    // Claim intent while preferences, the namespace, or the query are loading.
    const claimFocus = () => {
      const focus = pendingAnchorRequest(clusterId, focusViewId, focusNamespace);
      if (focus?.requiresAnchor) {
        ownedFocusRef.current = focus;
      }
    };
    claimFocus();
    const unsubscribeFilters = eventBus.on('gridtable:filter-request', claimFocus);
    const unsubscribeFocus = eventBus.on('gridtable:focus-request', (request) => {
      if (request.requiresAnchor && request === peekPendingFocusRequest()) {
        claimFocus();
        startFocusInActiveQuery();
      }
    });
    return () => {
      unsubscribeFilters();
      unsubscribeFocus();
      pageRequestSeqRef.current++;
      pageRequestInFlightRef.current = false;
      userPageRequestInFlightRef.current = false;
      signalDuringReadRef.current = false;
      requestedQueryRef.current = null;
      lastStartedFocusRef.current = null;
      const focus = ownedFocusRef.current;
      ownedFocusRef.current = null;
      if (focus && focusViewId) {
        // A StrictMode effect replay immediately reclaims the same request.
        queueMicrotask(() => {
          if (ownedFocusRef.current !== focus && peekPendingFocusRequest() === focus) {
            setPendingFocusRequest(null);
            takeGridTableFilterRequest(focus.clusterId, focusViewId);
          }
        });
      }
      if (warmupRetryRef.current !== null) {
        window.clearTimeout(warmupRetryRef.current);
        warmupRetryRef.current = null;
      }
    };
  }, [clusterId, focusNamespace, focusViewId]);

  const metadata = useLiveQueryRead({
    domain: 'catalog',
    scope: metadataUsesActiveScope ? '' : metadataScope,
    enabled: liveReady && !metadataUsesActiveScope,
    liveDataVersion: live.liveDataVersion,
    label: diagnosticLabel,
    isPartial: isCatalogLoading,
  });

  // Read page one of each new query once the live scope is ready.
  const previousScopeIdentityRef = useRef(plan.scopeIdentityKey);
  useEffect(() => {
    if (!enabled) {
      requestedQueryRef.current = null;
      return;
    }
    if (!liveReady || requestedQueryRef.current === catalogScope) {
      return;
    }
    requestedQueryRef.current = catalogScope;
    queryPhaseRef.current = 'reading';

    const scopeIdentityChanged = previousScopeIdentityRef.current !== plan.scopeIdentityKey;
    previousScopeIdentityRef.current = plan.scopeIdentityKey;

    // Reset pagination state on query change.
    resetPage();
    currentPageTokenRef.current = null;
    setQueryError(null);
    // Preserve the current dataset while filter-only queries refresh so the
    // filter bar/dropdowns stay mounted and open menus don't lose their scroll
    // position. We still clear eagerly when the structural scope changes
    // (cluster/namespace mode) or before the first load.
    if (scopeIdentityChanged || !hasLoadedOnceRef.current) {
      itemsRef.current = [];
      setItems([]);
    }
    if (scopeIdentityChanged) {
      hasLoadedOnceRef.current = false;
      setHasLoadedOnce(false);
      lastFilterOptionsRef.current = null;
    }

    reReadCurrentPageRef.current('user');
  }, [catalogScope, enabled, liveReady, plan.scopeIdentityKey, resetPage]);

  // Returning to the same search while debounce was pending need not load
  // a first page, but it may have delayed an exact focus request.
  useEffect(() => {
    if (!queryPending) {
      startFocusInActiveQuery();
    }
  }, [queryPending]);

  const handleLoadMore = useCallback(() => {
    requestPage({ token: continueToken }, 'next');
  }, [continueToken, requestPage]);

  const handleLoadPrevious = useCallback(() => {
    requestPage({ token: previousToken }, 'previous');
  }, [previousToken, requestPage]);

  const handleJumpToPage = useCallback(
    (page: number) => {
      // Numbered jumps are exact-total territory (approximate totals keep
      // first/prev/next only, per large-data.md); the footer control also
      // hides itself, this guard covers keyboard/programmatic calls.
      if (!totalIsExact) {
        return;
      }
      requestPage({ startRank: queryPageStartRank(page, pageLimit) }, 'jump');
    },
    [pageLimit, requestPage, totalIsExact]
  );

  const refreshCurrentQuery = useCallback(() => {
    reReadCurrentPage('user');
  }, [reReadCurrentPage]);

  // Filter items by scope (cluster-scoped vs namespace-scoped)
  // Note: Cluster isolation is handled by the backend via the scope prefix (e.g., 'cluster-1|...'),
  // so we don't need to filter by clusterId here.
  const filteredItems = useMemo(() => {
    return filterBrowseCatalogItems(items, clusterScopedOnly);
  }, [items, clusterScopedOnly]);
  const stableFilteredItems = useStableSelectedValue(filteredItems);

  // Derive filter options from the catalog snapshot. Across transient gaps —
  // a filter change swaps to a scope with no state for a frame — hold the last
  // derived options so the dropdowns never blank (an empty option list disables
  // them mid-interaction). A real payload always wins, including a genuinely
  // empty one; the ref clears on structural scope changes (see the reset
  // effect) so cluster/namespace switches never leak stale options.
  const filterOptionsPayload = selectFilterOptionsPayload(
    metadataUsesActiveScope,
    activePage?.scopeIdentity === plan.scopeIdentityKey ? activePage.payload : null,
    metadata.payload
  );
  // A saved filter may name a kind that a loading catalog does not list yet.
  const filterOptionsResolved = Boolean(
    filterOptionsPayload && !isCatalogLoading(filterOptionsPayload)
  );
  const filterOptions = useMemo<BrowseFilterOptions>(() => {
    if (
      !filterOptionsPayload &&
      lastFilterOptionsRef.current?.scopeIdentity === plan.scopeIdentityKey
    ) {
      return lastFilterOptionsRef.current.options;
    }
    const derived = deriveBrowseFilterOptions({
      payload: filterOptionsPayload,
      clusterScopedOnly,
      isNamespaceScoped: plan.isNamespaceScoped,
    });
    lastFilterOptionsRef.current = { scopeIdentity: plan.scopeIdentityKey, options: derived };
    return derived;
  }, [clusterScopedOnly, filterOptionsPayload, plan.isNamespaceScoped, plan.scopeIdentityKey]);

  // Update available namespaces when the snapshot includes them.
  // This enables querying all namespaces when no filter is selected in all-namespaces mode.
  useEffect(() => {
    const snapshotNamespaces = filterOptions.namespaces;
    if (snapshotNamespaces.length > 0 && !plan.isNamespaceScoped) {
      // Only update if the list has actually changed to avoid infinite loops
      setAvailableNamespaces((prev) => {
        if (!namespacesChanged(prev, snapshotNamespaces)) {
          return prev;
        }
        return snapshotNamespaces;
      });
    }
  }, [filterOptions.namespaces, plan.isNamespaceScoped]);

  // Compute loading state. Loading is reported ONLY before the first applied
  // result for the current scope (hasLoadedOnce resets on scope identity
  // changes, not on filter changes). Later refreshes — filter-driven, manual,
  // or background — stay visually silent: the table keeps the current rows (or
  // the settled "no matches" state) until the new result lands, so filtering
  // never dims the view, swaps in a spinner, or unmounts the filter input.
  const loading = !hasLoadedOnce && !queryError;
  const passiveLoadingState = applyPassiveLoadingPolicy({
    loading,
    hasLoaded: hasLoadedOnce,
    hasData: items.length > 0,
    isPaused,
    isManualRefreshActive,
  });

  const fetchAllRows = useCallback(async (): Promise<CatalogItem[]> => {
    if (!enabled || !clusterId) {
      return [];
    }
    // Request the backend's max page size (config.ObjectCatalogMaxQueryLimit);
    // it caps the value anyway, so a single request can't return everything and
    // the shared walk follows the cursor. Paging below the cap multiplies the
    // number of full catalog scans per export. Each page is a clean one-off
    // catalog query for the current filters/sort; the shared walk owns the
    // loop, page guard, and failure semantics (failed/empty pages REJECT).
    const exportPageLimit = 10000;
    const walk = await walkQueryCursorPages<CatalogItem>('Catalog', async (cursor, page) => {
      const scope = buildBrowseCatalogPageScope(
        plan,
        {
          clusterId,
          filters: queryFilters,
          sort,
          pageLimit: exportPageLimit,
          pinnedNamespaces,
          customOnly,
        },
        cursor ?? ''
      );
      const result = await requestRefreshDomainState({ domain: 'catalog', scope, reason: 'user' });
      if (result.status !== 'executed') {
        throw new Error(`Catalog export failed: page ${page + 1} request was blocked`);
      }
      const payload = result.data?.data as CatalogSnapshotPayload | null;
      if (!payload) {
        throw new Error(`Catalog export failed: page ${page + 1} returned no data`);
      }
      const applied = applyCatalogPage(payload);
      // The RAW per-source clock, never the scope-folded token (differs per
      // export page by construction) — see the walk's drift guard.
      const sourceVersion =
        (result.data as { sourceVersions?: Partial<Record<string, string>> } | undefined)
          ?.sourceVersions?.object ?? null;
      return { items: applied.items, continueToken: applied.continueToken || null, sourceVersion };
    });
    if (walk.dataChangedDuringWalk) {
      // Loud, not fatal (plan P7/F2): deliver the export but say what happened.
      // A WARNING advisory (amber, auto-dismissing), not an error.
      errorHandler.warn(
        'Some rows changed while the export was being gathered, so the result reflects a mix of before and after states.',
        { title: 'Export', context: { source: 'resource-export', domain: 'catalog' } }
      );
    }
    return filterBrowseCatalogItems(walk.items, clusterScopedOnly);
  }, [
    clusterId,
    clusterScopedOnly,
    customOnly,
    enabled,
    pinnedNamespaces,
    plan,
    queryFilters,
    sort,
  ]);

  const pagination = useMemo<BrowseCatalogPagination>(
    () => ({
      pageIndex,
      pageLimit,
      pageLimitOptions: TABLE_PAGE_SIZE_OPTIONS,
      setPageLimit,
      totalCount,
      totalIsExact,
      previousToken,
      continueToken,
      queryPending,
      hasMore: Boolean(continueToken),
      hasPrevious: Boolean(previousToken),
      isRequestingMore,
      onRequestMore: handleLoadMore,
      onRequestPrevious: handleLoadPrevious,
      onJumpToPage: handleJumpToPage,
    }),
    [
      continueToken,
      handleLoadMore,
      handleLoadPrevious,
      handleJumpToPage,
      isRequestingMore,
      pageIndex,
      pageLimit,
      previousToken,
      queryPending,
      setPageLimit,
      totalCount,
      totalIsExact,
    ]
  );

  return {
    items: stableFilteredItems,
    fetchAllRows,
    loading: passiveLoadingState.loading,
    hasLoadedOnce,
    error: queryError,
    continueToken,
    previousToken,
    isRequestingMore,
    pageIndex,
    handleLoadMore,
    handleLoadPrevious,
    filterOptions,
    filterOptionsResolved,
    totalCount,
    unfilteredTotal,
    totalIsExact,
    pageLimit,
    pageLimitOptions: TABLE_PAGE_SIZE_OPTIONS,
    setPageLimit,
    pagination,
    refresh: refreshCurrentQuery,
    queryDescriptor,
    queryPending,
    pageStale: queryPending || isRequestingMore || activePage?.query !== catalogScope,
  };
}
