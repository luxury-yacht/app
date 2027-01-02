import { useCallback, useEffect, useRef, useState } from 'react';

export type CursorPageDirection = 'next' | 'previous' | 'current' | 'jump';

interface CursorPageState {
  continueToken: string | null;
  previousToken: string | null;
  pageIndex: number;
}

interface PageLanding {
  direction: CursorPageDirection;
  pageSize: number;
  startRank?: number;
}

interface PageBounds {
  cursorInvalid?: boolean;
  continue?: string;
  orderRevision?: string;
  total?: number;
  totalIsExact?: boolean;
  loading?: boolean;
  pageStartRank?: number;
}

const initialPage: CursorPageState = {
  continueToken: null,
  previousToken: null,
  pageIndex: 1,
};

const settledTotal = (bounds: PageBounds) =>
  bounds.totalIsExact && !bounds.loading ? bounds.total : undefined;

interface CursorPosition {
  total?: number;
  orderRevision?: string;
  counted?: boolean;
}

// A full middle page can have the right size after an earlier insert
// yet skip a row on the way back to page one. Only a correctly sized
// final page proves we are still aligned when the matching order changed.
const needsSeek = (
  position: CursorPosition,
  bounds: PageBounds,
  remaining: number,
  size: number,
  count: number,
  live: boolean
) => {
  // A counted read adopts its self cursor. A second change during
  // this handoff must not start an unbounded seek / handoff loop.
  if (live && position.counted) {
    return false;
  }
  const changed =
    (position.total !== undefined && position.total !== bounds.total) ||
    (position.orderRevision !== undefined && position.orderRevision !== bounds.orderRevision);
  if (!live && !changed) {
    return false;
  }
  if (!bounds.continue) {
    return count !== remaining;
  }
  return changed || remaining <= size || count !== size;
};

const landingPageIndex = (current: number, landing?: PageLanding): number => {
  if (!landing) {
    return current;
  }
  if (typeof landing.startRank === 'number') {
    return Math.floor(landing.startRank / landing.pageSize) + 1;
  }
  switch (landing.direction) {
    case 'next':
      return current + 1;
    case 'previous':
      return Math.max(1, current - 1);
    case 'jump':
      return 1;
    default:
      return current;
  }
};

export const queryPageStartRank = (page: number, pageSize: number): number =>
  (Math.max(1, Math.floor(page)) - 1) * pageSize;

// A back cursor can skip new rows that sort before the old first row.
// Keep it for intermediate pages, but open page one from the start.
export const requestedPageToken = (
  direction: CursorPageDirection | 'first',
  pageIndex: number,
  token?: string | null
) => (direction === 'previous' && pageIndex === 2 ? null : (token ?? null));

// Both query adapters publish one page at a time. Their request and failure
// policies differ, but cursors and the footer position have one owner.
export function useCursorPageSession(hasPage: boolean) {
  const [page, setPage] = useState(initialPage);
  const currentPageRef = useRef(initialPage);
  const position = useRef<CursorPosition>({});

  // Zero restarts a lost page. A positive rank repairs a surviving page
  // whose keyset boundary moved. Never count ranks on ordinary live updates.
  const recoveryRank = useCallback(
    (
      bounds: PageBounds,
      direction: CursorPageDirection | 'first',
      pageSize: number,
      count: number
    ) => {
      if (bounds.cursorInvalid) {
        return 0;
      }
      const total = settledTotal(bounds);
      if (direction === 'first' || bounds.pageStartRank !== undefined || total === undefined) {
        return null;
      }
      const index = landingPageIndex(currentPageRef.current.pageIndex, {
        direction,
        pageSize,
      });
      if (index <= 1) {
        return null;
      }
      const start = queryPageStartRank(index, pageSize);
      const remaining = total - start;
      if (remaining <= 0) {
        return 0;
      }
      return needsSeek(
        position.current,
        bounds,
        remaining,
        pageSize,
        count,
        direction === 'current'
      )
        ? start
        : null;
    },
    []
  );

  const resetPage = useCallback((reason: 'restart' | 'anchor' | 'denied' = 'restart') => {
    // Refresh Now retries the same denied cursor. Keep only the comparison
    // inputs for that retry so a moved boundary can still trigger a seek.
    const { total, orderRevision } = position.current;
    position.current = reason === 'denied' ? { total, orderRevision } : {};
    const next = {
      ...initialPage,
      pageIndex: reason === 'restart' ? 1 : currentPageRef.current.pageIndex,
    };
    currentPageRef.current = next;
    setPage(next);
  }, []);

  const publishPage = useCallback(
    (tokens: Omit<CursorPageState, 'pageIndex'>, bounds: PageBounds, landing?: PageLanding) => {
      const total = settledTotal(bounds);
      position.current = {
        total: total ?? position.current.total,
        orderRevision:
          total === undefined
            ? (position.current.orderRevision ?? bounds.orderRevision)
            : bounds.orderRevision,
        counted: landing?.startRank !== undefined,
      };
      const pageIndex = landingPageIndex(currentPageRef.current.pageIndex, landing);
      const next = { ...tokens, pageIndex };
      const previous = currentPageRef.current;
      if (
        previous.pageIndex !== pageIndex ||
        previous.continueToken !== next.continueToken ||
        previous.previousToken !== next.previousToken
      ) {
        currentPageRef.current = next;
        setPage(next);
      }
      return pageIndex;
    },
    []
  );

  // A cluster switch discards the answer before the next lease starts.
  // Retained rows must never expose the previous cluster's page controls.
  return { ...(hasPage ? page : initialPage), resetPage, publishPage, recoveryRank };
}

// Only typing into an enabled query is delayed. A search set while the query
// is disabled, or held when it becomes enabled (a saved search that hydrated
// meanwhile), applies at once, so the first read never goes out without it.
// Browse can reseed the value when its structural scope changes before commit.
export function useQuerySearch(search: string, enabled: boolean) {
  const [debouncedSearch, setDebouncedSearch] = useState(search);
  const [appliedEnabled, setAppliedEnabled] = useState(enabled);
  if (appliedEnabled !== enabled || (!enabled && debouncedSearch !== search)) {
    setAppliedEnabled(enabled);
    setDebouncedSearch(search);
  }
  useEffect(() => {
    if (search === debouncedSearch) {
      return;
    }
    const timer = window.setTimeout(() => setDebouncedSearch(search), 250);
    return () => window.clearTimeout(timer);
  }, [debouncedSearch, search]);
  return [debouncedSearch, setDebouncedSearch] as const;
}
