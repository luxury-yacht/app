import {
  type NamespaceResourceFamily,
  RESOURCE_FAMILY_LABELS,
} from '@core/navigation/resourceFamilies';
import { operatorColumns } from '@modules/browse/components/operatorColumns';
/**
 * frontend/src/modules/namespace/components/NsViewCustom.tsx
 *
 * UI component for NsViewCustom.
 * Handles rendering and interactions for the namespace feature.
 */

import {
  CustomResourceGridFrame,
  type CustomResourceGridRow,
  useCustomResourceGridParts,
} from '@modules/browse/components/CustomResourceGridView';
import { useCatalogBackedCustomResourceRows } from '@modules/browse/hooks/useCatalogBackedCustomResourceRows';
import { useNamespaceColumnLink } from '@modules/namespace/components/useNamespaceColumnLink';
import { ALL_NAMESPACES_SCOPE } from '@modules/namespace/constants';
import { useNamespaceGridTablePersistence } from '@modules/namespace/hooks/useNamespaceGridTablePersistence';
import { useQueryResourceGridTable } from '@modules/resource-grid/useResourceGridTable';
import * as cf from '@shared/components/tables/columnFactories';
import { TABLE_PAGE_SIZE_OPTIONS } from '@shared/components/tables/pageSizeOptions';
import React, { useMemo } from 'react';
import { argoCDColumns } from './argoCDColumns';

const CUSTOM_VIEW = {
  viewId: 'namespace-custom',
  label: 'Custom',
  objectLabel: 'custom',
  spinner: 'Loading custom resources...',
  exportFilename: 'custom-resources',
};
const FAMILY_VIEWS = {
  argocd: { viewId: 'namespace-argocd' },
  'cert-manager': { viewId: 'namespace-cert-manager' },
  'external-secrets': { viewId: 'namespace-external-secrets' },
  flux: { viewId: 'namespace-flux' },
  prometheus: { viewId: 'namespace-prometheus' },
} satisfies Record<NamespaceResourceFamily, { viewId: string }>;
// Data interface for custom resources
export type CustomResourceData = CustomResourceGridRow;

interface CustomViewProps {
  namespace: string;
  resourceFamily?: NamespaceResourceFamily;
  showNamespaceColumn?: boolean;
}

/**
 * GridTable component for namespace custom resources (instances of CRDs)
 */
const CustomViewGrid: React.FC<CustomViewProps> = React.memo(
  ({ namespace, resourceFamily, showNamespaceColumn = false }) => {
    const parts = useCustomResourceGridParts({ kindFallback: 'Custom' });
    const {
      keyExtractor,
      selectedClusterId,
      baseColumns: customColumns,
      openReference,
      navigateReference,
      selectedClusterName,
    } = parts;
    const namespaceColumnLink = useNamespaceColumnLink<CustomResourceData>(
      resourceFamily ?? 'custom'
    );

    const label = resourceFamily ? RESOURCE_FAMILY_LABELS[resourceFamily] : '';
    const config = resourceFamily
      ? {
          ...FAMILY_VIEWS[resourceFamily],
          label,
          objectLabel: label,
          spinner: `Loading ${label} resources...`,
          exportFilename: `${resourceFamily}-resources`,
        }
      : CUSTOM_VIEW;
    const columns = useMemo(() => {
      let baseColumns = customColumns;
      const familyParts = {
        baseColumns: customColumns,
        openReference,
        navigateReference,
        selectedClusterName,
      };
      if (resourceFamily === 'argocd') {
        baseColumns = argoCDColumns(familyParts);
      } else if (resourceFamily) {
        baseColumns = operatorColumns(resourceFamily, familyParts);
      }
      if (!showNamespaceColumn) {
        return baseColumns;
      }
      return cf.withNamespaceColumn(baseColumns, {
        afterColumnKey: 'name',
        accessor: (resource) => resource.ref.namespace,
        ...namespaceColumnLink,
      });
    }, [
      namespaceColumnLink,
      customColumns,
      openReference,
      navigateReference,
      selectedClusterName,
      showNamespaceColumn,
      resourceFamily,
    ]);

    const showNamespaceFilter = namespace === ALL_NAMESPACES_SCOPE;
    const diagnosticsLabel = `${namespace === ALL_NAMESPACES_SCOPE ? 'All Namespaces' : 'Namespace'} ${config.label}`;

    const persistenceState = useNamespaceGridTablePersistence<CustomResourceData>({
      viewId: config.viewId,
      namespace,
      columns,

      defaultSort: { key: 'name', direction: 'asc' },

      filterOptions: { isNamespaceScoped: namespace !== ALL_NAMESPACES_SCOPE },
      pageSizeOptions: TABLE_PAGE_SIZE_OPTIONS,
    });
    const persistence = persistenceState.persistence;

    const catalog = useCatalogBackedCustomResourceRows({
      focusViewId: config.viewId,
      clusterId: selectedClusterId,
      resourceFamily,
      namespace,
      allNamespaces: namespace === ALL_NAMESPACES_SCOPE,
      persistence,
      diagnosticLabel: diagnosticsLabel,
    });
    const {
      filterOptions: catalogFilterOptions,
      totalCount,
      unfilteredTotal,
      totalIsExact,
    } = catalog;

    const { gridTableProps, favModal } = useQueryResourceGridTable<CustomResourceData>({
      tableMode: 'Query Backed Static',
      supportsCustomMetadataColumns: true,
      data: catalog.rows,
      columns,
      persistence,
      keyExtractor,
      defaultSortKey: 'name',
      defaultSortDirection: 'asc',
      diagnosticsLabel,
      filterOptions: {
        searchBehavior: 'query',
        kinds: catalogFilterOptions.kinds,
        namespaces: showNamespaceFilter ? catalogFilterOptions.namespaces : undefined,
        showKindDropdown: true,
        showNamespaceDropdown: showNamespaceFilter,
        namespaceDropdownSearchable: showNamespaceFilter,
        namespaceDropdownBulkActions: showNamespaceFilter,
        totalCount,
        unfilteredTotal,
        totalIsExact,
        partialData: catalogFilterOptions.partialData,
      },
    });

    const emptyText = `No ${config.objectLabel} objects found ${
      namespace === ALL_NAMESPACES_SCOPE ? 'in any namespaces' : 'in this namespace'
    }`;

    return (
      <CustomResourceGridFrame
        parts={parts}
        catalog={catalog}
        gridTableProps={gridTableProps}
        favModal={favModal}
        columns={columns}
        idPrefix={config.viewId}
        cacheKeySuffix={namespace}
        exportFilename={config.exportFilename}
        spinnerMessage={config.spinner}
        diagnosticsLabel={diagnosticsLabel}
        tableClassName="ns-custom-table"
        emptyText={emptyText}
      />
    );
  }
);

CustomViewGrid.displayName = 'NsViewCustom';

type NamespaceCustomViewProps = Omit<CustomViewProps, 'resourceFamily'>;

export const NsViewArgoCD = (props: NamespaceCustomViewProps) => (
  <CustomViewGrid {...props} resourceFamily="argocd" />
);

export const NsViewCertManager = (props: NamespaceCustomViewProps) => (
  <CustomViewGrid {...props} resourceFamily="cert-manager" />
);
export const NsViewExternalSecrets = (props: NamespaceCustomViewProps) => (
  <CustomViewGrid {...props} resourceFamily="external-secrets" />
);
export const NsViewFlux = (props: NamespaceCustomViewProps) => (
  <CustomViewGrid {...props} resourceFamily="flux" />
);
export const NsViewPrometheus = (props: NamespaceCustomViewProps) => (
  <CustomViewGrid {...props} resourceFamily="prometheus" />
);

export default CustomViewGrid;
