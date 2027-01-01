import { readHydratedCustomCatalogRows, requestData } from '@core/data-access';
import { useEffect, useEffectEvent, useMemo, useState } from 'react';
import { useClusterAccessEpoch } from '@/core/refresh/clusterAccess';
import type { RefreshIntent } from '@/core/refresh/refreshIntent';
import type { CanonicalResourceRef, CatalogItem } from '@/core/refresh/types';
import { subscribePreference } from '@/core/settings/appPreferences';
import { reportOperationalError } from '@/utils/errorHandler';
import {
  type CatalogBackedCustomResourceRow,
  catalogItemToFallbackCustomRow,
  normalizeHydratedCustomRow,
} from './customCatalogRowAdapter';
import type { UseBrowseCatalogResult } from './useBrowseCatalog';

type HydrationQueryRow = {
  clusterId: string;
  group: string;
  version: string;
  kind: string;
  resource: string;
  namespace?: string;
  name: string;
  uid?: string;
};

const customRowKey = ({
  clusterId,
  group,
  version,
  kind,
  namespace,
  name,
  uid,
}: CanonicalResourceRef): string =>
  [clusterId, group, version, kind, namespace ?? '', name ?? '', uid ?? ''].join('|');

const catalogItemToHydrationQueryRow = (item: CatalogItem): HydrationQueryRow => ({
  clusterId: item.ref.clusterId,
  group: item.ref.group,
  version: item.ref.version,
  kind: item.ref.kind,
  resource: item.ref.resource,
  namespace: item.ref.namespace,
  name: item.ref.name,
  uid: item.ref.uid,
});

// Merge backend-hydrated rows onto the fallback rows by identity, preserving the adapter's
// group/version/resource fields. Shared by the page hook and the imperative export path.
const mergeHydratedRows = (
  fallbackRows: CatalogBackedCustomResourceRow[],
  hydratedRows: readonly CatalogBackedCustomResourceRow[]
): CatalogBackedCustomResourceRow[] => {
  const hydratedByKey = new Map<string, CatalogBackedCustomResourceRow>();
  for (const hydrated of hydratedRows) {
    hydratedByKey.set(customRowKey(hydrated.ref), hydrated);
  }
  return fallbackRows.map((row) => {
    const hydrated = hydratedByKey.get(customRowKey(row.ref));
    return {
      ...row,
      ...hydrated,
      ref: {
        ...(hydrated?.ref ?? row.ref),
        group: row.ref.group,
        version: row.ref.version,
        resource: row.ref.resource,
      },
      age: hydrated?.age || row.age,
      ageTimestamp: hydrated?.ageTimestamp ?? row.ageTimestamp,
      creationTimestamp: hydrated?.creationTimestamp ?? row.creationTimestamp,
    };
  });
};

// Imperatively hydrate catalog items into custom-resource rows via ONE batched backend read,
// falling back to the un-hydrated rows on any failure. Used by the export "all matching rows"
// path, which can't go through the page hook.
export async function hydrateCustomCatalogRows(
  clusterId: string | null | undefined,
  catalogItems: CatalogItem[]
): Promise<CatalogBackedCustomResourceRow[]> {
  const fallbackRows = catalogItems.map(catalogItemToFallbackCustomRow);
  const resolvedClusterId = clusterId?.trim();
  if (!resolvedClusterId || catalogItems.length === 0) {
    return fallbackRows;
  }
  const requestRows = catalogItems.map(catalogItemToHydrationQueryRow);
  try {
    const result = await requestData({
      resource: 'custom-catalog-hydration',
      adapter: 'rpc-read',
      reason: 'user',
      label: 'Custom catalog export hydration',
      scope: `${resolvedClusterId}|export-rows=${requestRows.length}`,
      read: () => readHydratedCustomCatalogRows(resolvedClusterId, requestRows),
    });
    if (result.status !== 'executed') {
      return fallbackRows;
    }
    return mergeHydratedRows(fallbackRows, (result.data ?? []).map(normalizeHydratedCustomRow));
  } catch (error) {
    reportOperationalError(error, {
      source: 'CustomCatalogRows',
      action: 'hydrateCatalogExportRows',
    });
    return fallbackRows;
  }
}

export function useHydratedCustomCatalogRows(
  clusterId: string | null | undefined,
  catalogItems: CatalogItem[],
  {
    foregroundPage,
    manualPageRefresh,
  }: Pick<UseBrowseCatalogResult, 'foregroundPage' | 'manualPageRefresh'>
): CatalogBackedCustomResourceRow[] {
  // A stream replacement with identical rows does not need another read
  // just because it follows the initial foreground page.
  const pageIntent = useEffectEvent(() => (foregroundPage ? 'foreground' : 'startup'));
  const fallbackRows = useMemo(
    () => catalogItems.map(catalogItemToFallbackCustomRow),
    [catalogItems]
  );
  const requestRows = useMemo(
    () => catalogItems.map(catalogItemToHydrationQueryRow),
    [catalogItems]
  );
  const [hydratedRows, setHydratedRows] = useState<CatalogBackedCustomResourceRow[]>([]);
  const { hasCurrentAccess } = useClusterAccessEpoch(clusterId, () => setHydratedRows([]));

  useEffect(() => {
    const resolvedClusterId = clusterId?.trim();
    if (!resolvedClusterId || requestRows.length === 0) {
      return undefined;
    }

    let revision = 0;
    const readPage = (reason: RefreshIntent) => {
      if (!hasCurrentAccess()) {
        return;
      }
      const current = ++revision;
      const isCurrent = () => current === revision && hasCurrentAccess();
      requestData({
        resource: 'custom-catalog-hydration',
        adapter: 'rpc-read',
        reason,
        label: 'Custom catalog page hydration',
        scope: `${resolvedClusterId}|rows=${requestRows.length}`,
        read: () => readHydratedCustomCatalogRows(resolvedClusterId, requestRows),
      })
        .then((result) => {
          if (isCurrent() && result.status === 'executed') {
            setHydratedRows((result.data ?? []).map(normalizeHydratedCustomRow));
          }
        })
        .catch((error) => {
          if (isCurrent()) {
            reportOperationalError(error, {
              source: 'CustomCatalogRows',
              action: 'hydrateCatalogRows',
            });
          }
        });
    };
    readPage(manualPageRefresh !== undefined ? 'user' : pageIntent());
    // A pause leaves the foreground read alone. On resume, refresh details
    // even if catalog membership stayed identical.
    const unsubscribe = subscribePreference('autoRefreshEnabled', (enabled) => {
      if (enabled) {
        readPage('startup');
      }
    });
    return () => {
      revision++;
      unsubscribe();
    };
  }, [clusterId, requestRows, hasCurrentAccess, manualPageRefresh]);

  // Catalog membership wins on every render. Retain details only for the same
  // object while refreshing; a new page, cluster or UID cannot inherit them.
  return useMemo(() => mergeHydratedRows(fallbackRows, hydratedRows), [fallbackRows, hydratedRows]);
}
