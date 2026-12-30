import { useEffect, useMemo, useState } from 'react';
import { fetchSnapshot } from '@/core/refresh/client';
import { buildRefreshScope, CLUSTER_SELECTOR } from '@/core/refresh/scopeSelector';
import type { CatalogItem, CatalogSnapshotPayload } from '@/core/refresh/types';
import { reportOperationalError } from '@/utils/errorHandler';
import { errorStatusOf } from '@/utils/errorStatus';

const CATALOG_RESULT_LIMIT = 20;
const SEARCH_DEBOUNCE_MS = 200;
const SEARCH_RETRY_MS = 1000;
export type CatalogStats = { total: number; truncated: boolean } | null;

interface SearchOptions {
  enabled: boolean;
  clusterId: string | null | undefined;
  query: string;
  tokens: { kindTokens: string[]; otherTokens: string[] };
}
interface SearchResult {
  items: CatalogItem[];
  stats: CatalogStats;
  loading: boolean;
  /** Why the objects were not searched. Without it, no items means no match. */
  unsearched: string | null;
}
const EMPTY: SearchResult = { items: [], stats: null, loading: false, unsearched: null };
const PENDING: SearchResult = { ...EMPTY, loading: true };

const NOT_LOADED = 'Objects were not searched because the cluster is paused or still loading.';

interface SearchAnswer {
  result: SearchResult;
  /** The catalog had not loaded yet, so the same search may find more later. */
  partial: boolean;
}

/** Runs one search. A failure is reported here unless the cluster is only not ready. */
const searchCatalog = async (scope: string, signal: AbortSignal): Promise<SearchAnswer> => {
  try {
    const { snapshot } = await fetchSnapshot<CatalogSnapshotPayload>('catalog', { scope, signal });
    const payload = snapshot?.payload;
    const items = payload?.items ?? [];
    const partial = payload?.loading === true;
    const stats = payload
      ? { total: payload.total, truncated: payload.total > items.length }
      : null;
    const unsearched = partial && items.length === 0 ? NOT_LOADED : null;
    return { result: { items, stats, loading: false, unsearched }, partial };
  } catch (error) {
    // A paused cluster has no catalog, which is not a failure.
    if (errorStatusOf(error)?.reason === 'ClusterNotReady') {
      return { result: { ...EMPTY, unsearched: NOT_LOADED }, partial: true };
    }
    if (!signal.aborted && !(error instanceof Error && error.name === 'AbortError')) {
      reportOperationalError(error, { source: 'CommandPalette', action: 'searchCatalog' });
    }
    return { result: { ...EMPTY, unsearched: 'Objects could not be searched.' }, partial: false };
  }
};

export function usePaletteCatalogSearch({ enabled, clusterId, query, tokens }: SearchOptions) {
  const request = useMemo(() => {
    const activeClusterId = clusterId?.trim();
    if (!enabled || !activeClusterId || !query.trim()) {
      return null;
    }
    const params = new URLSearchParams({ limit: String(CATALOG_RESULT_LIMIT) });
    for (const kind of tokens.kindTokens) {
      params.append('kind', kind);
    }
    // The catalog requires every word to match, so the server's page and total
    // cover the whole query, not just its first word.
    if (tokens.otherTokens.length > 0) {
      params.set('search', tokens.otherTokens.join(' '));
    } else if (tokens.kindTokens.length === 0) {
      params.set('search', query.trim());
    }
    if (params.has('search')) {
      // Rank every match before the 20-row limit, so the page holds the best ones.
      params.set('sort', 'relevance');
    }
    // Identity includes the full query and each cluster visit, even when the
    // server's primary search term is unchanged.
    return {
      scope: buildRefreshScope('catalog', {
        clusterId: activeClusterId,
        selector: CLUSTER_SELECTOR,
        query: params.toString(),
      }),
    };
  }, [enabled, clusterId, query, tokens]);
  const [settled, setSettled] = useState<{ request: typeof request; result: SearchResult } | null>(
    null
  );

  useEffect(() => {
    if (!request) {
      return;
    }
    const controller = new AbortController();
    const search = async () => {
      const { result, partial } = await searchCatalog(request.scope, controller.signal);
      if (controller.signal.aborted) {
        return;
      }
      setSettled({ request, result });
      if (partial) {
        timer = window.setTimeout(search, SEARCH_RETRY_MS);
      }
    };
    let timer = window.setTimeout(search, SEARCH_DEBOUNCE_MS);
    return () => {
      window.clearTimeout(timer);
      controller.abort();
    };
  }, [request]);

  if (!request) {
    return EMPTY;
  }
  return settled?.request === request ? settled.result : PENDING;
}
