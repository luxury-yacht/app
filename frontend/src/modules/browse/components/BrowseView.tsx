/**
 * frontend/src/modules/browse/components/BrowseView.tsx
 *
 * Browse component that supports cluster-scoped, namespace-scoped,
 * and All Namespaces browse views.
 *
 * Key design choice:
 * - Do NOT rely on the catalog change stream to drive renders. The catalog stream can emit
 *   frequent updates (especially while the catalog warms) which can cause nested store
 *   updates via `useSyncExternalStore` and trip React's "maximum update depth" guard.
 *
 * Instead, this view:
 * - Drives the backend catalog snapshot via the refresh orchestrator scope, and uses
 *   explicit manual refreshes for query changes.
 * - Keeps the current cursor page locally and replaces it on page navigation.
 *
 * The shared catalog hook owns query, pagination and metadata refresh policy.
 */

import { useViewState } from '@core/contexts/ViewStateContext';
import { useBrowseCatalog } from '@modules/browse/hooks/useBrowseCatalog';
import {
  type BrowseTableRow,
  toTableRows,
  useBrowseColumns,
} from '@modules/browse/hooks/useBrowseColumns';
import { useKubeconfig } from '@modules/kubernetes/config/KubeconfigContext';
import { isAllNamespaces } from '@modules/namespace/constants';
import { useNamespace } from '@modules/namespace/contexts/NamespaceContext';
import { useNamespaceGridTablePersistence } from '@modules/namespace/hooks/useNamespaceGridTablePersistence';
import { useObjectPanel } from '@modules/object-panel/hooks/useObjectPanel';
import { backendQuerySource } from '@modules/resource-grid/backendQuerySource';
import ResourceInventoryTable from '@modules/resource-grid/ResourceInventoryTable';
import { hasExplicitNoneResourceQueryFilter } from '@modules/resource-grid/typedResourceQueryScope';
import { useQueryResourceGridTable } from '@modules/resource-grid/useResourceGridTable';
import type { ContextMenuItem } from '@shared/components/ContextMenu';
import {
  ALL_MULTISELECT_FILTER,
  filterSelectionValues,
} from '@shared/components/dropdowns/multiSelectFilterSelection';
import { GRIDTABLE_VIRTUALIZATION_DEFAULT } from '@shared/components/tables/GridTable';
import { TABLE_PAGE_SIZE_OPTIONS } from '@shared/components/tables/pageSizeOptions';
import { useGridTablePersistence } from '@shared/components/tables/persistence/useGridTablePersistence';
import { useObjectActionController } from '@shared/hooks/useObjectActionController';
import {
  buildRequiredCanonicalObjectRowKey,
  buildRequiredObjectReference,
} from '@shared/utils/objectIdentity';
import type React from 'react';
import { useCallback, useEffect, useMemo } from 'react';
import { usePreference } from '@/core/settings/usePreference';
import type { BrowseScope, BrowseViewProps } from './BrowseView.types';
import CatalogPaginationFooter, {
  catalogPaginationPageKeyProps,
  shouldRenderCatalogPaginationFooter,
} from './CatalogPaginationFooter';

const VIRTUALIZATION_THRESHOLD = 80;

/**
 * Derives the browse scope from the namespace prop.
 */
const deriveBrowseScope = (namespace: string | null | undefined): BrowseScope => {
  if (namespace === undefined || namespace === null) {
    return 'cluster';
  }
  if (isAllNamespaces(namespace)) {
    return 'all-namespaces';
  }
  return 'namespace';
};

const BROWSE_SCOPE_PRESENTATION = {
  cluster: {
    viewId: 'browse',
    diagnosticsLabel: 'Cluster Browse',
    tableClassName: 'gridtable-browse',
    emptyMessage: 'No cluster-scoped objects found',
    loadingMessage: 'Loading browse catalog...',
  },
  'all-namespaces': {
    viewId: 'all-namespaces-browse',
    diagnosticsLabel: 'All Namespaces Browse',
    tableClassName: 'gridtable-browse',
    emptyMessage: 'No objects found in any namespaces',
    loadingMessage: 'Loading browse catalog...',
  },
  namespace: {
    viewId: 'namespace-browse',
    diagnosticsLabel: 'Namespace Browse',
    tableClassName: 'gridtable-namespace-browse',
    emptyMessage: 'No objects found in this namespace',
    loadingMessage: 'Loading resources...',
  },
} satisfies Record<BrowseScope, object>;

const browsePresentation = (scope: BrowseScope, overrides: BrowseViewProps) => {
  const defaults = BROWSE_SCOPE_PRESENTATION[scope];
  return {
    ...defaults,
    viewId: overrides.viewId ?? defaults.viewId,
    tableClassName: overrides.tableClassName ?? defaults.tableClassName,
    emptyMessage: overrides.emptyMessage ?? defaults.emptyMessage,
    loadingMessage: overrides.loadingMessage ?? defaults.loadingMessage,
  };
};

/**
 * BrowseView component that handles all browse view scopes.
 *
 * Usage:
 * - Cluster scope: <BrowseView /> or <BrowseView namespace={undefined} />
 * - Namespace scope: <BrowseView namespace="my-namespace" />
 * - All Namespaces: <BrowseView namespace={ALL_NAMESPACES_SCOPE} />
 */
const BrowseView: React.FC<BrowseViewProps> = ({
  namespace,
  viewId,
  tableClassName,
  emptyMessage,
  loadingMessage,
}) => {
  const { selectedClusterId } = useKubeconfig();
  const useShortResourceNames = usePreference('useShortResourceNames');
  const { openWithObject } = useObjectPanel();
  const namespaceContext = useNamespace();
  const viewState = useViewState();

  // Derive the scope from the namespace prop
  const scope = deriveBrowseScope(namespace);
  const isNamespaceScoped = scope === 'namespace';
  const isClusterScoped = scope === 'cluster';
  // Show namespace column only for all-namespaces scope (not for cluster or single namespace)
  const showNamespaceColumn = scope === 'all-namespaces';
  // For cluster scope, only show cluster-scoped objects (not namespace-scoped)
  const clusterScopedOnly = isClusterScoped;
  const presentation = browsePresentation(scope, {
    viewId,
    tableClassName,
    emptyMessage,
    loadingMessage,
  });
  const { diagnosticsLabel, viewId: resolvedViewId } = presentation;

  // Build pinned namespaces array: empty for cluster/all-namespaces, single item for namespace scope
  const pinnedNamespaces = useMemo(() => {
    if (isNamespaceScoped && namespace) {
      return [namespace.trim()];
    }
    return [];
  }, [isNamespaceScoped, namespace]);

  // Keep persistence isolated per Browse scope so cluster and
  // all-namespaces views do not share filters/state.

  // Virtualization options - kept stable to avoid retrigger effects
  const virtualizationOptions = useMemo(
    () => ({
      ...GRIDTABLE_VIRTUALIZATION_DEFAULT,
      threshold: VIRTUALIZATION_THRESHOLD,
      overscan: 8,
      estimateRowHeight: 44,
    }),
    []
  );

  // Handler to open a namespace in the namespace view
  const handleOpenNamespace = useCallback(
    (namespaceName?: string | null, clusterId?: string | null) => {
      if (!namespaceName || namespaceName.trim().length === 0) {
        return;
      }
      namespaceContext.setSelectedNamespace(namespaceName, clusterId ?? undefined);
      viewState.onNamespaceSelect(namespaceName);
      viewState.setActiveNamespaceTab('workloads');
    },
    [namespaceContext, viewState]
  );

  // Handler to open an object in the object panel
  const handleOpen = useCallback(
    (row: BrowseTableRow) => {
      openWithObject(buildRequiredObjectReference(row.ref));
    },
    [openWithObject]
  );

  const objectActions = useObjectActionController({
    context: 'gridtable',
    onOpen: (object) => {
      openWithObject(buildRequiredObjectReference(object));
    },
    onOpenObjectMap: (object) => {
      openWithObject(buildRequiredObjectReference(object), { initialTab: 'map' });
    },
  });

  // Context menu items builder
  const getContextMenuItems = useCallback(
    (row: BrowseTableRow): ContextMenuItem[] => {
      const actionFacts = row.actionFacts;
      return objectActions.getMenuItems(
        buildRequiredObjectReference(row.ref, undefined, {
          status: actionFacts?.status,
          unschedulable: actionFacts?.unschedulable,
          portForwardAvailable: actionFacts?.portForwardAvailable,
          hpaManaged: typeof actionFacts?.hpaManaged === 'boolean' ? actionFacts.hpaManaged : null,
          desiredReplicas: actionFacts?.desiredReplicas,
        })
      );
    },
    [objectActions]
  );

  // Get columns based on scope
  const columns = useBrowseColumns({
    showNamespaceColumn,
    onRowClick: handleOpen,
    onNamespaceClick: showNamespaceColumn ? handleOpenNamespace : undefined,
  });

  // Key extractor for the table
  const keyExtractor = useCallback(
    (row: BrowseTableRow) => buildRequiredCanonicalObjectRowKey(row.ref),
    []
  );

  // Use cluster-scoped persistence for cluster and all-namespaces, namespace-scoped for namespace
  const clusterPersistence = useGridTablePersistence<BrowseTableRow>({
    viewId: resolvedViewId,
    clusterIdentity: selectedClusterId,
    namespace: null,
    isNamespaceScoped: false,
    columns,
    // We'll populate this after we have catalog data

    filterOptions: {
      kinds: [],
      namespaces: [],
      queryFacets: { apiGroups: [] },
      isNamespaceScoped: false,
    },
    pageSizeOptions: TABLE_PAGE_SIZE_OPTIONS,
    enabled: !isNamespaceScoped,
    shareNamespaceFilter: scope === 'all-namespaces',
    // A view that cannot list an object hands it here, narrowed to that object
    // (API Resources does, for a definition whose kind the cluster does not serve).
    filterRequestClusterId: selectedClusterId ?? undefined,
  });

  const namespacePersistence = useNamespaceGridTablePersistence<BrowseTableRow>({
    viewId: resolvedViewId,
    namespace: namespace ?? '',
    defaultSort: { key: 'kind', direction: 'asc' },
    columns,
    // We'll populate this after we have catalog data

    filterOptions: {
      kinds: [],
      namespaces: [],
      queryFacets: { apiGroups: [] },
      isNamespaceScoped: true,
    },
    pageSizeOptions: TABLE_PAGE_SIZE_OPTIONS,
    enabled: isNamespaceScoped,
  });

  // Select the appropriate persistence based on scope. The cluster hook already
  // returns the standard shape; the namespace hook exposes it as `persistence`.
  const persistence = isNamespaceScoped ? namespacePersistence.persistence : clusterPersistence;

  // Get catalog data
  const {
    items,
    loading,
    hasLoadedOnce,
    error: catalogError,
    filterOptions,
    filterOptionsResolved,
    totalCount,
    unfilteredTotal,
    totalIsExact,
    pagination,
    fetchAllRows: fetchAllCatalogItems,
  } = useBrowseCatalog({
    enabled: persistence.hydrated,
    clusterId: selectedClusterId,
    focusViewId: resolvedViewId,
    pinnedNamespaces,
    clusterScopedOnly,
    filters: {
      search: persistence.filters.search ?? '',
      kinds: filterSelectionValues(persistence.filters.kinds),
      namespaces: filterSelectionValues(persistence.filters.namespaces),
      apiGroups: filterSelectionValues(
        persistence.filters.queryFacets?.apiGroups ?? ALL_MULTISELECT_FILTER
      ),
      matchNone: hasExplicitNoneResourceQueryFilter(persistence.filters),
    },
    sort: persistence.sortConfig,
    pageLimit: persistence.pageSize ?? undefined,
    onPageLimitChange: persistence.setPageSize,
    diagnosticLabel: scope === 'namespace' ? 'Namespace Browse' : 'Browse',
  });

  const selectedApiGroups = persistence.filters.queryFacets?.apiGroups ?? ALL_MULTISELECT_FILTER;
  const selectedKinds = persistence.filters.kinds;
  useEffect(() => {
    if (
      !filterOptionsResolved ||
      selectedApiGroups.mode !== 'some' ||
      selectedKinds.mode !== 'some'
    ) {
      return;
    }
    const availableKinds = new Set(filterOptions.kinds.map((kind) => kind.toLowerCase()));
    const nextKinds = selectedKinds.values.filter((kind) => availableKinds.has(kind.toLowerCase()));
    if (nextKinds.length === selectedKinds.values.length) {
      return;
    }
    persistence.setFilters({
      ...persistence.filters,
      kinds: nextKinds.length > 0 ? { mode: 'some', values: nextKinds } : ALL_MULTISELECT_FILTER,
    });
  }, [
    filterOptions.kinds,
    filterOptionsResolved,
    persistence.filters,
    persistence.setFilters,
    selectedApiGroups,
    selectedKinds,
  ]);

  // Convert items to table rows
  const rows = useMemo(
    () => toTableRows(items, useShortResourceNames),
    [items, useShortResourceNames]
  );

  // Download source: every matching catalog item (all pages) mapped to table rows, so
  // Download writes the same columns shown on screen.
  const fetchAllTableRows = useCallback(
    async () => toTableRows(await fetchAllCatalogItems(), useShortResourceNames),
    [fetchAllCatalogItems, useShortResourceNames]
  );

  const paginationControls = useMemo(
    () =>
      shouldRenderCatalogPaginationFooter(pagination) ? (
        <CatalogPaginationFooter
          idPrefix={resolvedViewId}
          visibleItemCount={rows.length}
          pagination={pagination}
        />
      ) : null,
    [pagination, resolvedViewId, rows.length]
  );

  const gridFilterOptions = useMemo(
    () => ({
      searchBehavior: 'query' as const,
      kinds: filterOptions.kinds,
      namespaces: filterOptions.namespaces,
      queryFacets: [
        {
          key: 'apiGroups',
          label: 'API groups',
          placeholder: 'All API groups',
          options: filterOptions.apiGroups,
          searchable: true,
          bulkActions: true,
          placement: 'before-kinds' as const,
          invalidates: ['kinds'] as const,
        },
      ],
      showKindDropdown: true,
      showNamespaceDropdown: showNamespaceColumn,
      namespaceDropdownSearchable: true,
      includeClusterScopedSyntheticNamespace: false,
      // Show the "Showing N of M items" filter chip like every other view (the bar only
      // renders it while a narrowing filter is active). totalCount is N; unfilteredTotal is M.
      totalCount,
      unfilteredTotal,
      totalIsExact,
      partialDataLabel: filterOptions.partialDataLabel,
    }),
    [
      filterOptions.kinds,
      filterOptions.namespaces,
      filterOptions.apiGroups,
      filterOptions.partialDataLabel,
      showNamespaceColumn,
      totalCount,
      unfilteredTotal,
      totalIsExact,
    ]
  );

  const { gridTableProps, favModal } = useQueryResourceGridTable<BrowseTableRow>({
    tableMode: 'Query Backed Static',
    supportsCustomMetadataColumns: true,
    data: rows,
    columns,
    persistence,
    defaultSortKey: 'kind',
    defaultSortDirection: 'asc',
    diagnosticsLabel,
    filterOptions: gridFilterOptions,
    keyExtractor,
    virtualization: virtualizationOptions,
  });

  // Catalog provider → the shared controller contract; the catalog pagination
  // footer stays on gridTableProps below.
  const source = backendQuerySource<BrowseTableRow>({
    enabled: true,
    rows,
    loading,
    loaded: hasLoadedOnce,
    error: catalogError,
    // Per-view identity so a revisit replays the last browse page instead of a spinner.
    cacheKey: {
      view: JSON.stringify([resolvedViewId, namespace]),
      clusterIds: selectedClusterId ? [selectedClusterId] : [],
    },
  });

  return (
    <>
      <ResourceInventoryTable
        source={source}
        gridTableProps={{
          ...gridTableProps,
          fetchAllRows: fetchAllTableRows,
          exportFilename: 'browse',
        }}
        spinnerMessage={presentation.loadingMessage}
        allowPartial
        suppressEmptyWarning
        favModal={favModal}
        columns={columns}
        diagnosticsLabel={diagnosticsLabel}
        diagnosticsMode="query"
        onRowClick={handleOpen}
        tableClassName={presentation.tableClassName}
        useShortNames={useShortResourceNames}
        enableContextMenu
        getCustomContextMenuItems={getContextMenuItems}
        emptyMessage={presentation.emptyMessage}
        paginationControls={paginationControls}
        {...catalogPaginationPageKeyProps(pagination)}
      />
      {objectActions.modals}
    </>
  );
};

export default BrowseView;
