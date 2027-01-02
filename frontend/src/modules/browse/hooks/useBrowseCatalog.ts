/**
 * frontend/src/modules/browse/hooks/useBrowseCatalog.ts
 *
 * Manages Browse catalog state through scoped refresh domains, including
 * catalog paging, metadata scope synchronization, filter scopes, and manual
 * refresh behavior.
 */

import { walkQueryCursorPages } from '@modules/resource-grid/cursorPageWalk';
import {
  failureOfState,
  type QueryPageRequestResult,
  watchQueryPage,
} from '@modules/resource-grid/queryPageRequest';
import {
  type AnchorableFocusRequest,
  focusConfirmedAnchor,
  focusRequestAnchor,
  pendingAnchorRequest,
  reportMissingFocusTarget,
} from '@modules/resource-grid/resourceQueryFocus';
import {
  type CursorPageDirection,
  queryPageStartRank,
  requestedPageToken,
  useCursorPageSession,
  useQuerySearch,
} from '@modules/resource-grid/useCursorPageSession';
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
import { requestRefreshDomainState, useRefreshDomainHandle } from '@/core/data-access';
import { eventBus } from '@/core/events';
import { useRefreshScopedDomain } from '@/core/refresh';
import { useClusterAccessEpoch } from '@/core/refresh/clusterAccess';
import { useCatalogDiagnostics } from '@/core/refresh/diagnostics/useCatalogDiagnostics';
import { useAutoRefreshLoadingState } from '@/core/refresh/hooks/useAutoRefreshLoadingState';
import { applyPassiveLoadingPolicy } from '@/core/refresh/loadingPolicy';
import {
  isPermissionDenied,
  type RefreshFailure,
  refreshFailureOf,
} from '@/core/refresh/refreshFailure';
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
  deriveBrowseFilterOptions,
  filterBrowseCatalogItems,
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
  | { kind: 'recover'; rank: number }
  | { kind: 'page'; payload: CatalogSnapshotPayload; manualPageRefresh?: number };

const classifyPageResult = (
  result: QueryPageRequestResult,
  address: BrowsePageAddress,
  recoveryRank: (payload: CatalogSnapshotPayload) => number | null
): PageReadOutcome => {
  const failure = result.status === 'executed' ? failureOfState(result.data) : null;
  if (failure) {
    return { kind: 'failed', failure };
  }
  const payload = getCatalogPagePayload(result);
  if (!payload) {
    return { kind: 'warmup' };
  }
  // Keep the existing watch until a focus request receives its decision.
  // Handing off an unanswered request would immediately start it again.
  if (!isRenderableCatalogPayload(payload) || (address.focus && !payload.anchor)) {
    return { kind: 'rebuilding' };
  }
  const rank = recoveryRank(payload);
  if (rank !== null) {
    return { kind: 'recover', rank };
  }
  const manualPageRefresh =
    result.status === 'executed' && result.data?.isManual
      ? result.data.lastManualRefresh
      : undefined;
  return { kind: 'page', payload, manualPageRefresh };
};

// Page one of the current query, or a cursor page of it.
type BrowsePageDirection = 'first' | CursorPageDirection;
type PageFollowUp = 'handoff' | 'rollback' | { startRank: number; navigating: boolean };

interface BrowsePageAddress {
  token?: string | null;
  startRank?: number;
  focus?: AnchorableFocusRequest;
}

const hasBrowsePageAddress = (direction: BrowsePageDirection, address: BrowsePageAddress) =>
  direction === 'first' || Boolean(address.token) || typeof address.startRank === 'number';

const settlePageFocus = (
  request: AnchorableFocusRequest,
  result: ResourceQueryAnchorResult
): GridTableFocusRequest | null => {
  if (peekPendingFocusRequest() !== request) {
    return null;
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
  /** A newly opened page reads its details even when passive updates are paused. */
  foregroundPage: boolean;
  /** A successful manual read can refresh row details without changing membership. */
  manualPageRefresh?: number;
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
  /** True while persisted search text is ahead of the active backend query. */
  queryPending: boolean;
  /**
   * The items are not the current query's page: a new query or page is out, the
   * new query failed, or typed search is waiting for the pause in typing. A
   * doorbell re-read of the page on screen does not set it.
   */
  pageStale: boolean;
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
    foregroundPage: boolean;
    manualPageRefresh?: number;
  } | null>(null);
  const {
    continueToken,
    previousToken,
    pageIndex,
    resetPage,
    publishPage,
    recoveryRank,
    beginRecovery,
    setNavigating,
    isRequestingMore,
    pageStale,
  } = useCursorPageSession(activePage !== null, Boolean(queryError));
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
  const userPageRequestInFlightRef = useRef(false);
  const pageRequestSeqRef = useRef(0);
  const releasePage = useRef<(() => void) | null>(null);
  const ownedFocusRef = useRef<GridTableFocusRequest | null>(null);
  const lastStartedFocusRef = useRef<AnchorableFocusRequest | null>(null);
  const focusNamespace = pinnedNamespaces.length === 1 ? pinnedNamespaces[0] : undefined;
  const requestedQueryRef = useRef<string | null>(null);

  useEffect(() => {
    const focus = ownedFocusRef.current;
    if (activePage && focus && !focus.requiresAnchor) {
      focusConfirmedAnchor(focus);
      ownedFocusRef.current = null;
    }
  }, [activePage]);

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
        pageLimit,
      }),
    [
      pageLimit,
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
  const discardPage = useCallback(() => {
    setItems([]);
    setHasLoadedOnce(false);
    setTotalCount(0);
    setUnfilteredTotal(0);
    setTotalIsExact(true);
    setActivePage(null);
  }, []);
  // A denied page can be retried at its leased address. A change to
  // cluster access invalidates the address as well as the answer.
  const discardAnswer = useCallback(
    (reason: 'restart' | 'denied') => {
      discardPage();
      itemsRef.current = [];
      hasLoadedOnceRef.current = false;
      lastFilterOptionsRef.current = null;
      if (reason === 'restart') {
        currentPageTokenRef.current = null;
      }
      resetPage(reason);
    },
    [discardPage, resetPage]
  );

  // Like typed resource queries, reset structural scope changes before commit:
  // an effect would let the table cache the previous rows under the new view.
  const [appliedScopeIdentity, setAppliedScopeIdentity] = useState(plan.scopeIdentityKey);
  if (appliedScopeIdentity !== plan.scopeIdentityKey) {
    setAppliedScopeIdentity(plan.scopeIdentityKey);
    discardPage();
    setQueryError(null);
    setDebouncedSearch(search);
  }
  const queryPending = search !== debouncedSearch;
  // Cursor-page handler. Fetches a cursor page using a paginated scope and
  // replaces the current row window. The refresh store remains scoped by the
  // request that produced the data; Browse keeps only the current page/window.
  const catalogScopeRef = useRef(catalogScope);
  catalogScopeRef.current = catalogScope;
  // Reads the page the user is on: page one, or the current cursor page.
  const reReadCurrentPageRef = useRef<(followUp?: PageFollowUp) => void>(() => undefined);

  const liveReady = enabled && Boolean(clusterId);
  const [pageScope, setPageScope] = useState('');
  useCatalogDiagnostics(useRefreshScopedDomain('catalog', pageScope), diagnosticLabel);

  const applyPage = useCallback(
    (
      { payload, manualPageRefresh }: Extract<PageReadOutcome, { kind: 'page' }>,
      direction: BrowsePageDirection,
      token: string | null,
      scopeIdentity: string
    ) => {
      const next = applyCatalogBaseline(itemsRef.current, payload);
      itemsRef.current = next.items;
      // A page only lands while its query is current (requestPage isCurrent).
      const query = catalogScopeRef.current;
      setActivePage((previous) => ({
        scopeIdentity,
        query,
        payload,
        // The final answer to a partial landing still belongs to that navigation.
        foregroundPage: direction !== 'current' || previous?.payload.loading === true,
        manualPageRefresh,
      }));
      setItems(next.items);
      setTotalCount(next.totalCount);
      setUnfilteredTotal(next.unfilteredTotal);
      setTotalIsExact(next.totalIsExact);
      const tokens = { continueToken: next.continueToken, previousToken: next.previousToken };
      if (direction === 'first') {
        publishPage(tokens, payload);
        currentPageTokenRef.current = null;
      } else {
        const landedPage = publishPage(tokens, payload, {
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

  const applyFailure = useCallback(
    (failure: RefreshFailure) => {
      // Transient failures can keep stale rows. A denial revokes them.
      if (isPermissionDenied(failure)) {
        discardAnswer('denied');
      }
      setQueryError(failure);
    },
    [discardAnswer]
  );

  const applyPageResult = useCallback(
    (
      result: QueryPageRequestResult,
      direction: BrowsePageDirection,
      address: BrowsePageAddress,
      scopeIdentity: string,
      recoverPage: (rank: number) => void,
      onFailure: (failure: RefreshFailure) => void
    ): boolean => {
      const outcome = classifyPageResult(result, address, (page) =>
        recoveryRank(page, direction, pageLimit, page.items?.length ?? 0)
      );
      switch (outcome.kind) {
        case 'failed':
          onFailure(outcome.failure);
          return false;
        case 'warmup':
        case 'rebuilding':
          return false;
        case 'recover':
          recoverPage(outcome.rank);
          return false;
        case 'page':
          if (address.focus && outcome.payload.anchor) {
            ownedFocusRef.current = settlePageFocus(address.focus, outcome.payload.anchor);
          }
          applyPage(
            outcome,
            address.focus ? 'jump' : direction,
            address.token ?? null,
            scopeIdentity
          );
          return true;
      }
    },
    [applyPage, recoveryRank, pageLimit]
  );

  const settlePageRequest = useCallback(
    (seq: number) => {
      // A superseded request must not clear its successor's gates.
      if (pageRequestSeqRef.current !== seq) {
        return;
      }
      userPageRequestInFlightRef.current = false;
      setNavigating(false);
    },
    [setNavigating]
  );

  const cancelPage = useCallback(() => {
    releasePage.current?.();
    releasePage.current = null;
  }, []);

  const { hasCurrentAccess } = useClusterAccessEpoch(clusterId, () => {
    pageRequestSeqRef.current++;
    cancelPage();
    requestedQueryRef.current = null;
    userPageRequestInFlightRef.current = false;
    setNavigating(false);
    setQueryError(null);
    discardAnswer('restart');
  });

  const followPage = useCallback((seq: number, followUp?: PageFollowUp) => {
    queueMicrotask(() => {
      if (pageRequestSeqRef.current === seq) {
        reReadCurrentPageRef.current(followUp);
      }
    });
  }, []);

  const requestPage = useCallback(
    (address: BrowsePageAddress, direction: BrowsePageDirection, followUp?: PageFollowUp) => {
      if (!hasBrowsePageAddress(direction, address)) {
        return;
      }
      // Cursor handoff after landing an anchor stays quiet. A navigation
      // supersedes it and owns the footer until its own answer lands.
      if (direction !== 'first' && userPageRequestInFlightRef.current) {
        return;
      }
      const seq = ++pageRequestSeqRef.current;
      if (address.focus) {
        ownedFocusRef.current = address.focus;
        lastStartedFocusRef.current = address.focus;
      }
      userPageRequestInFlightRef.current = !followUp;
      // Navigation shows the footer busy; a new query stays quiet (filtering
      // never dims or spins the view).
      setNavigating(!followUp && direction !== 'first');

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
        requestedPageToken(direction, pageIndex, address.token) ?? '',
        address.startRank,
        address.focus && focusRequestAnchor(address.focus)
      );
      const queryAtRequest = catalogScopeRef.current;
      cancelPage();
      setPageScope(normalizedScope);
      const seek = address.startRank !== undefined || Boolean(address.focus);
      // A replacement updates the cursor in place without moving again.
      let position = { direction, address };
      // The first successful answer after rollback restores the old page.
      // Leave the navigation error visible until the next update.
      let keepNavigationError = followUp === 'rollback';
      const onFailure = (failure: RefreshFailure) => {
        keepNavigationError = false;
        applyFailure(failure);
        // Roll back only while the previous page is still on screen.
        // A denial withdraws it even if the next retry fails transiently.
        if (
          !followUp &&
          hasLoadedOnceRef.current &&
          position.direction !== 'first' &&
          position.direction !== 'current'
        ) {
          followPage(seq, 'rollback');
        }
      };
      releasePage.current = watchQueryPage(
        { domain: 'catalog', scope: normalizedScope },
        {
          isCurrent: () =>
            pageRequestSeqRef.current === seq && catalogScopeRef.current === queryAtRequest,
          acceptsError: () => catalogScopeRef.current === queryAtRequest,
          onResult: (result) => {
            const landed = applyPageResult(
              result,
              position.direction,
              position.address,
              plan.scopeIdentityKey,
              (rank) => {
                beginRecovery(rank);
                if (rank === 0) {
                  currentPageTokenRef.current = null;
                }
                followPage(
                  seq,
                  rank
                    ? { startRank: rank, navigating: position.direction !== 'current' }
                    : undefined
                );
              },
              onFailure
            );
            if (!landed) {
              return;
            }
            if (!keepNavigationError) {
              setQueryError(null);
            }
            keepNavigationError = false;
            // A seek is one-shot. Page one has no self cursor, so hand it
            // off to the unanchored query even when the token is empty.
            if (position.direction !== 'current' && seek) {
              followPage(seq, 'handoff');
            }
            position = { direction: 'current', address: { token: currentPageTokenRef.current } };
          },
          onError: (error) => {
            errorHandler.handleInline(error, {
              action: 'loadBrowseCatalogPage',
              source: 'useBrowseCatalog',
              clusterId,
            });
            onFailure(refreshFailureOf(error));
          },
          onSettled: () => settlePageRequest(seq),
        }
      );
    },
    [
      applyPageResult,
      applyFailure,
      pageIndex,
      pageLimit,
      queryFilters,
      sort,
      plan,
      pinnedNamespaces,
      clusterId,
      customOnly,
      settlePageRequest,
      cancelPage,
      followPage,
      beginRecovery,
      setNavigating,
    ]
  );

  const reReadCurrentPage = useCallback(
    (followUp?: PageFollowUp) => {
      if (typeof followUp === 'object') {
        requestPage(followUp, 'jump', followUp.navigating ? undefined : followUp);
        return;
      }
      const focus = pendingAnchorRequest(clusterId, focusViewId, focusNamespace);
      if (focus?.requiresAnchor && !queryPending) {
        requestPage({ focus }, 'first', followUp);
        return;
      }
      const currentPageToken = currentPageTokenRef.current;
      if (currentPageToken) {
        requestPage({ token: currentPageToken }, 'current', followUp);
      } else {
        requestPage({}, 'first', followUp);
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
      cancelPage();
      userPageRequestInFlightRef.current = false;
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
    };
  }, [cancelPage, clusterId, focusNamespace, focusViewId]);

  const metadata = useRefreshDomainHandle({
    fetchOnEnable: 'foreground',
    preserveState: true,
    domain: 'catalog',
    scope: metadataUsesActiveScope ? '' : metadataScope,
    enabled: liveReady && !metadataUsesActiveScope,
  });

  // Read page one of each new query once the live scope is ready.
  const previousScopeIdentityRef = useRef(plan.scopeIdentityKey);
  useEffect(() => {
    if (!enabled) {
      cancelPage();
      pageRequestSeqRef.current++;
      requestedQueryRef.current = null;
      return;
    }
    if (!liveReady || !hasCurrentAccess() || requestedQueryRef.current === catalogScope) {
      return;
    }
    requestedQueryRef.current = catalogScope;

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

    reReadCurrentPageRef.current();
  }, [
    hasCurrentAccess,
    cancelPage,
    catalogScope,
    enabled,
    liveReady,
    plan.scopeIdentityKey,
    resetPage,
  ]);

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
    reReadCurrentPage();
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
  const currentPayload =
    activePage?.scopeIdentity === plan.scopeIdentityKey ? activePage.payload : null;
  const filterOptionsPayload = isPermissionDenied(queryError)
    ? null
    : selectFilterOptionsPayload(metadataUsesActiveScope, currentPayload, metadata.data);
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
      if (isCatalogLoading(payload)) {
        throw new Error(
          `Catalog export failed on page ${page + 1}. Wait for discovery to finish and try again.`
        );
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
    foregroundPage: Boolean(activePage?.foregroundPage),
    manualPageRefresh: activePage?.manualPageRefresh,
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
    queryPending,
    pageStale: queryPending || pageStale || activePage?.query !== catalogScope,
  };
}
