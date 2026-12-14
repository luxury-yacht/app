/**
 * frontend/src/modules/browse/components/CustomResourceGridView.tsx
 *
 * Shared skeleton for the catalog-backed custom-resource grid views
 * (ClusterViewCustom / NsViewCustom). Both views drive the same
 * catalog-rows adapter, columns (kind/name/CRD/status/age), object
 * actions, pagination footer, and lifecycle source; only the persistence
 * hook, catalog scope, and labels differ per scope and stay in the views.
 */

import CatalogPaginationFooter, {
  catalogPaginationPageKeyProps,
  shouldRenderCatalogPaginationFooter,
} from '@modules/browse/components/CatalogPaginationFooter';
import {
  type CatalogBackedCustomResourceRow,
  customCatalogCRDReference,
  customCatalogObjectReference,
  customCatalogRowKey,
} from '@modules/browse/hooks/customCatalogRowAdapter';
import type { useCatalogBackedCustomResourceRows } from '@modules/browse/hooks/useCatalogBackedCustomResourceRows';
import { useKubeconfig } from '@modules/kubernetes/config/KubeconfigContext';
import { useObjectPanel } from '@modules/object-panel/hooks/useObjectPanel';
import { backendQuerySource } from '@modules/resource-grid/backendQuerySource';
import ResourceInventoryTable from '@modules/resource-grid/ResourceInventoryTable';
import { objectFamilyActions } from '@shared/actions/objectActionPolicy';
import type { ContextMenuItem } from '@shared/components/ContextMenu';
import * as cf from '@shared/components/tables/columnFactories';
import type { GridColumnDefinition, GridTableProps } from '@shared/components/tables/GridTable';
import { useBatchObjectActions } from '@shared/hooks/useBatchObjectActions';
import { useNavigateToView } from '@shared/hooks/useNavigateToView';
import { useObjectActionController } from '@shared/hooks/useObjectActionController';
import { kindDisplayName } from '@shared/kinds/kindDisplay';
import type React from 'react';
import { useCallback, useMemo } from 'react';
import type { RefreshFailure } from '@/core/refresh/refreshFailure';
import { usePreference } from '@/core/settings/usePreference';
import { resolveEmptyStateMessage } from '@/utils/emptyState';
import { errorHandler } from '@/utils/errorHandler';

export type CustomResourceGridRow = CatalogBackedCustomResourceRow;

type CatalogRowsResult = ReturnType<typeof useCatalogBackedCustomResourceRows>;

/**
 * useCustomResourceGridParts wires the scope-independent pieces: row/CRD click
 * handlers, the row key, the kind/name/CRD/status/age columns, object actions,
 * and the context menu. `kindFallback` reproduces NsViewCustom's display
 * fallback for rows with no kind; the cluster view passes none.
 */
// Status is whatever the backend projected for the object. Kinds whose API defines no status
// arrive without one and fall through to the factory's placeholder rather than a made-up label.
export const customResourceStatusColumn = cf.createStatusChipColumn<CustomResourceGridRow>(
  'status',
  'Status',
  (resource) => ({
    value: resource.status || undefined,
    presentation: resource.statusPresentation,
  }),
  { sortable: false }
);

export function useCustomResourceGridParts({ kindFallback }: { kindFallback?: string } = {}) {
  const { openWithObject } = useObjectPanel();
  const { navigateToView } = useNavigateToView();
  const { selectedClusterId, selectedClusterName } = useKubeconfig();
  const useShortResourceNames = usePreference('useShortResourceNames');

  const handleResourceClick = useCallback(
    (resource: CustomResourceGridRow) => {
      // Preserve metadata and age so the object panel shows labels/annotations and Age.
      // CRITICAL: pass group/version so downstream scope/capability
      // resolution can disambiguate colliding Kinds (e.g. two DBInstance
      // CRDs from different operators). Without these, the object panel
      // falls back to first-match-wins discovery and opens the wrong
      // resource.
      openWithObject(
        customCatalogObjectReference(resource, selectedClusterId, {
          fallbackClusterName: selectedClusterName,
        })
      );
    },
    [openWithObject, selectedClusterId, selectedClusterName]
  );

  // Click handler for the CRD column. Opens the owning
  // CustomResourceDefinition in the object panel — the CRD itself is
  // a built-in (apiextensions.k8s.io/v1) so its GVK comes from the
  // built-in lookup table, not from row data.
  const handleCRDClick = useCallback(
    (resource: CustomResourceGridRow) => {
      const ref = customCatalogCRDReference(resource, selectedClusterId, {
        includeRowMetadata: true,
        fallbackClusterName: selectedClusterName,
      });
      if (!ref) {
        return;
      }
      openWithObject(ref);
    },
    [openWithObject, selectedClusterId, selectedClusterName]
  );

  const keyExtractor = useCallback(
    (resource: CustomResourceGridRow) => customCatalogRowKey(resource, selectedClusterId),
    [selectedClusterId]
  );

  const baseColumns: GridColumnDefinition<CustomResourceGridRow>[] = useMemo(
    () => [
      cf.createKindColumn<CustomResourceGridRow>({
        key: 'kind',
        getKind: (resource) =>
          kindFallback
            ? resource.ref.kind || resource.kindAlias || kindFallback
            : resource.ref.kind,
        getAlias: (resource) => resource.kindAlias,
        getDisplayText: (resource) =>
          kindDisplayName(
            {
              group: resource.ref.group,
              kind: kindFallback
                ? resource.ref.kind || resource.kindAlias || kindFallback
                : resource.ref.kind,
            },
            useShortResourceNames
          ),
        onClick: handleResourceClick,
        onAltClick: (resource) =>
          navigateToView(
            customCatalogObjectReference(resource, selectedClusterId, {
              fallbackClusterName: selectedClusterName,
            })
          ),
      }),
      cf.createResourceNameColumn<CustomResourceGridRow>((resource) => resource.ref.name, {
        sortable: true,
        onClick: handleResourceClick,
        onAltClick: (resource) =>
          navigateToView(
            customCatalogObjectReference(resource, selectedClusterId, {
              fallbackClusterName: selectedClusterName,
            })
          ),
        getClassName: () => 'object-panel-link',
      }),
      customResourceStatusColumn,
      // CRD column: each cell is a clickable link back to the CRD
      // that defines the row's Kind. The cell hides itself (renders
      // as the column factory's default placeholder) for rows that
      // happen to have no `crdName` — e.g. legacy snapshots from
      // before the field was added.
      //
      // Catalog-backed custom-resource queries only support global sorting
      // on catalog fields. CRD/status are hydrated after the catalog page is
      // selected, so exposing them as sortable would imply a global sort the
      // backend cannot perform.
      (() => {
        const crdColumn = cf.createTextColumn<CustomResourceGridRow>(
          'crd',
          'CRD',
          (resource) => resource.crdName ?? undefined,
          {
            sortable: false,
            onClick: handleCRDClick,
            onAltClick: (resource) => {
              if (!resource.crdName) {
                return;
              }
              const ref = customCatalogCRDReference(resource, selectedClusterId, {
                fallbackClusterName: selectedClusterName,
              });
              if (ref) {
                navigateToView(ref);
              }
            },
            isInteractive: (resource) => Boolean(resource.crdName),
            getClassName: (resource) => (resource.crdName ? 'object-panel-link' : undefined),
            getTitle: (resource) => (resource.crdName ? `Open ${resource.crdName}` : undefined),
          }
        );
        crdColumn.sortValue = (resource) => (resource.crdName ?? '').toLowerCase();
        return crdColumn;
      })(),
      cf.createAgeColumn(),
    ],
    [
      handleResourceClick,
      handleCRDClick,
      kindFallback,
      navigateToView,
      selectedClusterId,
      selectedClusterName,
      useShortResourceNames,
    ]
  );

  const objectActions = useObjectActionController({
    context: 'gridtable',
    onOpen: (object) => openWithObject(object),
  });

  const getContextMenuItems = useCallback(
    (resource: CustomResourceGridRow): ContextMenuItem[] => {
      try {
        return objectActions.getMenuItems({
          ...customCatalogObjectReference(resource, selectedClusterId, {
            requiresExplicitVersion: true,
            fallbackClusterName: selectedClusterName,
          }),
          // Judged on the live object the row was hydrated from, whose UID the row carries.
          familyActions: objectFamilyActions(resource.ref.uid, resource.familyActions),
          familyWebLinks: resource.familyWebLinks,
        });
      } catch (error) {
        errorHandler.handle(error, {
          source: 'CustomResourceGrid',
          action: 'getContextMenuItems',
          clusterId: resource.ref.clusterId,
          ref: resource.ref,
        });
        return [];
      }
    },
    [objectActions, selectedClusterId, selectedClusterName]
  );

  // A row without complete identity is simply left out of a batch.
  const getActionObject = useCallback(
    (resource: CustomResourceGridRow) => {
      try {
        return customCatalogObjectReference(resource, selectedClusterId, {
          requiresExplicitVersion: true,
          fallbackClusterName: selectedClusterName,
        });
      } catch {
        return null;
      }
    },
    [selectedClusterId, selectedClusterName]
  );

  return {
    selectedClusterId,
    selectedClusterName,
    openReference: openWithObject,
    navigateReference: navigateToView,
    useShortResourceNames,
    handleResourceClick,
    keyExtractor,
    baseColumns,
    objectActions,
    getContextMenuItems,
    getActionObject,
  };
}

/**
 * CustomResourceGridFrame renders the shared table shell: the lifecycle source,
 * the catalog pagination footer, the context menu, and the action modals.
 */
export function CustomResourceGridFrame({
  parts,
  catalog,
  gridTableProps,
  favModal,
  columns,
  idPrefix,
  cacheKeySuffix,
  exportFilename,
  spinnerMessage,
  diagnosticsLabel,
  tableClassName,
  emptyError,
  emptyText,
  extraLoading = false,
  extraLoaded = false,
}: Readonly<{
  parts: ReturnType<typeof useCustomResourceGridParts>;
  catalog: CatalogRowsResult;
  gridTableProps: Partial<GridTableProps<CustomResourceGridRow>> &
    Pick<GridTableProps<CustomResourceGridRow>, 'keyExtractor'>;
  favModal: React.ReactNode;
  columns: GridColumnDefinition<CustomResourceGridRow>[];
  idPrefix: string;
  cacheKeySuffix: string;
  exportFilename: string;
  spinnerMessage: string;
  diagnosticsLabel: string;
  tableClassName: string;
  emptyError?: RefreshFailure | null;
  emptyText: string;
  extraLoading?: boolean;
  extraLoaded?: boolean;
}>) {
  const {
    rows,
    loading: catalogLoading,
    hasLoadedOnce: catalogLoaded,
    error: catalogError,
    fetchAllRows,
    pagination,
    pageStale,
  } = catalog;

  const batchActions = useBatchObjectActions<CustomResourceGridRow>({
    getObject: parts.getActionObject,
    scopeKey: `${idPrefix}|${parts.selectedClusterId ?? ''}|${cacheKeySuffix}`,
  });

  const emptyMessage = useMemo(
    () => resolveEmptyStateMessage(emptyError, emptyText),
    [emptyError, emptyText]
  );
  const paginationControls = useMemo(
    () =>
      shouldRenderCatalogPaginationFooter(pagination) ? (
        <CatalogPaginationFooter
          idPrefix={idPrefix}
          visibleItemCount={rows.length}
          pagination={pagination}
        />
      ) : null,
    [idPrefix, pagination, rows.length]
  );

  // Catalog provider → the shared controller contract. The rich catalog
  // pagination footer stays on gridTableProps (below), so the source carries
  // only the lifecycle the controller needs for boundary/empty/overlay.
  const source = backendQuerySource<CustomResourceGridRow>({
    enabled: true,
    rows,
    loading: catalogLoading || extraLoading,
    loaded: catalogLoaded || extraLoaded,
    error: catalogError ?? emptyError ?? null,
    // Per-view identity so a revisit replays the last page instead of a spinner.
    cacheKey: {
      view: JSON.stringify([idPrefix, cacheKeySuffix]),
      clusterIds: parts.selectedClusterId ? [parts.selectedClusterId] : [],
    },
    pageStale,
  });

  return (
    <>
      <ResourceInventoryTable
        source={source}
        gridTableProps={{
          ...gridTableProps,
          fetchAllRows,
          exportFilename,
        }}
        spinnerMessage={spinnerMessage}
        favModal={favModal}
        columns={columns}
        diagnosticsLabel={diagnosticsLabel}
        onRowClick={parts.handleResourceClick}
        tableClassName={tableClassName}
        enableContextMenu={true}
        getCustomContextMenuItems={parts.getContextMenuItems}
        useShortNames={parts.useShortResourceNames}
        emptyMessage={emptyMessage}
        paginationControls={paginationControls}
        {...catalogPaginationPageKeyProps(pagination)}
        batchSelection={batchActions.batchSelection}
      />

      {parts.objectActions.modals}
      {batchActions.modals}
    </>
  );
}
