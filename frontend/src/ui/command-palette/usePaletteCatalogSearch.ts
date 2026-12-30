import { useEffect, useMemo, useState } from 'react';
import { fetchSnapshot } from '@/core/refresh/client';
import { buildRefreshScope, CLUSTER_SELECTOR } from '@/core/refresh/scopeSelector';
import type { CatalogItem, CatalogSnapshotPayload } from '@/core/refresh/types';
import { reportOperationalError } from '@/utils/errorHandler';
import { errorStatusOf } from '@/utils/errorStatus';

const CATALOG_RESULT_LIMIT = 20;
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

/** Says why a search did not run, and reports it unless the cluster is only not ready. */
const reasonNotSearched = (error: unknown): string => {
  // A paused cluster has no catalog, which is not a failure.
  if (errorStatusOf(error)?.reason === 'ClusterNotReady') {
    return 'Objects were not searched because the cluster is paused or still loading.';
  }
  if (!(error instanceof Error && error.name === 'AbortError')) {
    reportOperationalError(error, { source: 'CommandPalette', action: 'searchCatalog' });
  }
  return 'Objects could not be searched.';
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
    const timer = window.setTimeout(() => {
      fetchSnapshot<CatalogSnapshotPayload>('catalog', {
        scope: request.scope,
        signal: controller.signal,
      })
        .then(({ snapshot }) => {
          if (controller.signal.aborted) {
            return;
          }
          const payload = snapshot?.payload;
          const items = payload?.items ?? [];
          setSettled({
            request,
            result: {
              items,
              stats: payload
                ? { total: payload.total, truncated: payload.total > items.length }
                : null,
              loading: false,
              unsearched: null,
            },
          });
        })
        .catch((error) => {
          if (controller.signal.aborted) {
            return;
          }
          setSettled({ request, result: { ...EMPTY, unsearched: reasonNotSearched(error) } });
        });
    }, 200);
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
