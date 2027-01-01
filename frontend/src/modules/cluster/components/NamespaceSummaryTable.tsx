import { canNavigateNamespace } from '@modules/namespace/constants';
import type { NamespaceSummaryWithMetrics } from '@modules/namespace/contexts/namespaceMetrics';
import { useObjectPanel } from '@modules/object-panel/hooks/useObjectPanel';
import { type BoundedRowsMode, boundedRowsSource } from '@modules/resource-grid/boundedRowsSource';
import ResourceInventoryTable from '@modules/resource-grid/ResourceInventoryTable';
import { useClusterResourceGridTable } from '@modules/resource-grid/useResourceGridTable';
import type { ResourceInventoryCacheKey } from '@modules/resource-grid/useResourceInventoryTable';
import type { ContextMenuItem } from '@shared/components/ContextMenu';
import type { DropdownOption } from '@shared/components/dropdowns/Dropdown';
import { PauseIcon } from '@shared/components/icons/SharedIcons';
import { LiveAgeAgo } from '@shared/components/LiveAgeText';
import { StatusChip } from '@shared/components/StatusChip';
import * as cf from '@shared/components/tables/columnFactories';
import type { GridColumnDefinition } from '@shared/components/tables/GridTable';
import type { GridTablePartialData } from '@shared/components/tables/GridTable.types';
import { TABLE_PAGE_SIZE_OPTIONS } from '@shared/components/tables/pageSizeOptions';
import { useGridTablePersistence } from '@shared/components/tables/persistence/useGridTablePersistence';
import { useObjectActionController } from '@shared/hooks/useObjectActionController';
import {
  buildRequiredCanonicalObjectRowKey,
  buildRequiredObjectReference,
  type ClusterObjectReference,
} from '@shared/utils/objectIdentity';
import React, { useCallback, useMemo } from 'react';
import { useClusterNameResolver } from '@/core/cluster-workspace/useClusterWorkspace';
import type { RefreshFailure } from '@/core/refresh/refreshFailure';
import type { NamespaceSignalState } from '@/core/refresh/types';
import { usePreference } from '@/core/settings/usePreference';
import './NamespaceSummaryTable.css';

export interface NamespaceTableRow extends NamespaceSummaryWithMetrics {
  ageTimestamp?: number;
  metricsState: NamespaceSignalState;
  /** When the row stopped updating because its cluster is paused, in Unix ms; 0 while live. */
  clusterPausedAt?: number;
}

interface NamespaceSummaryTableProps {
  rows: NamespaceTableRow[];
  goToNamespace: (namespace: ClusterObjectReference) => void;
  navigateAttention?: (row: NamespaceTableRow, signal: 'unhealthy' | 'warnings') => void;
  navigateCluster?: (row: NamespaceTableRow) => void;
  showClusterColumn?: boolean;
  clusterOptions?: DropdownOption[];
  clusterIdentity: string;
  persistenceEnabled: boolean;
  loading: boolean;
  loaded: boolean;
  error?: RefreshFailure | null;
  blocked?: boolean;
  tableMode: BoundedRowsMode;
  partialData?: GridTablePartialData | null;
  cacheKey?: ResourceInventoryCacheKey;
  emptyMessage: string;
}

export const projectNamespaceSummary = (
  namespace: NamespaceSummaryWithMetrics,
  metricsState: NamespaceSignalState
): NamespaceTableRow => ({
  ...namespace,
  ageTimestamp: namespace.creationTimestamp > 0 ? namespace.creationTimestamp * 1000 : undefined,
  metricsState,
});

const unavailableSignalText = (state: NamespaceSignalState): string =>
  state === 'loading' ? 'Loading' : 'Unavailable';

const workloadText = (row: NamespaceTableRow): string => {
  if (row.workloadsUnknown) {
    return 'Unknown';
  }
  return row.hasWorkloads ? '✓' : '-';
};

const workloadSearchText = (row: NamespaceTableRow): string => {
  if (row.workloadsUnknown) {
    return 'Unknown';
  }
  return row.hasWorkloads ? 'Present' : 'None';
};

const warningEventText = (row: NamespaceTableRow): string => {
  if (row.warningEventsState === 'available') {
    if ((row.warningEvents ?? 0) > 0) {
      return String(row.warningEvents);
    } else {
      return '-';
    }
  } else {
    return unavailableSignalText(row.warningEventsState);
  }
};

const quotaPressureText = (row: NamespaceTableRow): string => {
  if (row.quotaPressureState !== 'available') {
    return unavailableSignalText(row.quotaPressureState);
  }
  if ((row.quotaCount ?? 0) === 0) {
    return 'No quotas';
  }
  return `${row.quotaHighestUsedPercentage ?? 0}%`;
};

const createNamespaceResourceColumn = (
  type: 'cpu' | 'memory'
): GridColumnDefinition<NamespaceTableRow> => {
  const usageNumber = (row: NamespaceTableRow): number =>
    type === 'cpu' ? (row.cpuUsageMilli ?? 0) : (row.memoryUsageBytes ?? 0);
  const requestNumber = (row: NamespaceTableRow): number =>
    type === 'cpu' ? (row.cpuRequestsMilli ?? 0) : (row.memoryRequestsBytes ?? 0);
  const limitNumber = (row: NamespaceTableRow): number =>
    type === 'cpu' ? (row.cpuLimitsMilli ?? 0) : (row.memoryLimitsBytes ?? 0);
  const column = cf.createResourceBarColumn<NamespaceTableRow>({
    key: type,
    header: type === 'cpu' ? 'CPU' : 'Memory',
    type,
    getUsage: usageNumber,
    getRequest: (row) => (requestNumber(row) > 0 ? requestNumber(row) : undefined),
    getLimit: (row) => (limitNumber(row) > 0 ? limitNumber(row) : undefined),
    getAnimationKey: (row) => `${buildRequiredCanonicalObjectRowKey(row.ref)}:${type}`,
    sortable: true,
    sortValue: (row) => (row.metricsState === 'available' ? usageNumber(row) : undefined),
  });

  return {
    ...column,
    render: (row) => {
      if (row.metricsState !== 'available') {
        return unavailableSignalText(row.metricsState);
      }
      return usageNumber(row) > 0 || requestNumber(row) > 0 || limitNumber(row) > 0
        ? column.render(row)
        : '-';
    },
  };
};

/** Links to the row's cluster, marked while that cluster is paused and the row is out of date. */
const createClusterColumn = (
  getClusterName: (row: NamespaceTableRow) => string,
  navigateCluster: NamespaceSummaryTableProps['navigateCluster']
): GridColumnDefinition<NamespaceTableRow> => {
  const column = cf.createTextColumn<NamespaceTableRow>('cluster', 'Cluster', getClusterName, {
    onClick: navigateCluster,
    getClassName: () => 'object-panel-link',
  });
  return {
    ...column,
    render: (row) =>
      row.clusterPausedAt ? (
        <span data-gridtable-export-text={getClusterName(row)}>
          <span className="paused-cluster-mark">
            <StatusChip
              variant="info"
              className="paused-cluster-chip"
              tooltip={
                <>
                  Paused <LiveAgeAgo timestamp={row.clusterPausedAt} />. This row shows what the
                  cluster had then. Open the cluster to update it.
                </>
              }
            >
              <PauseIcon width={10} height={10} />
              <span className="sr-only">Paused</span>
            </StatusChip>
          </span>
          {column.render(row)}
        </span>
      ) : (
        column.render(row)
      ),
  };
};

const NamespaceSummaryTable: React.FC<NamespaceSummaryTableProps> = ({
  rows,
  goToNamespace,
  navigateAttention,
  navigateCluster,
  showClusterColumn = false,
  clusterOptions = [],
  clusterIdentity,
  persistenceEnabled,
  loading,
  loaded,
  error = null,
  blocked = false,
  tableMode,
  partialData = null,
  cacheKey,
  emptyMessage,
}) => {
  const defaultPageSize = usePreference('defaultTablePageSize');
  const resolveClusterName = useClusterNameResolver();
  const { openWithObject } = useObjectPanel();
  // A configured namespace that is missing or inaccessible has no object to open.
  const openNamespaceObject = useCallback(
    (row: NamespaceTableRow) => {
      if (!row.scopeStatus) {
        openWithObject(buildRequiredObjectReference(row.ref));
      }
    },
    [openWithObject]
  );
  // Global rows span clusters whose cluster-scoped permissions were not
  // batch-queried, so missing delete permissions resolve lazily per row.
  const objectActions = useObjectActionController({
    context: 'gridtable',
    onOpen: (object) => openWithObject(object),
    onGoToNamespace: (object) => goToNamespace(buildRequiredObjectReference(object)),
  });
  const getContextMenuItems = useCallback(
    (row: NamespaceTableRow): ContextMenuItem[] =>
      row.scopeStatus ? [] : objectActions.getMenuItems(buildRequiredObjectReference(row.ref)),
    [objectActions]
  );
  const columns = useMemo<GridColumnDefinition<NamespaceTableRow>[]>(() => {
    const result: GridColumnDefinition<NamespaceTableRow>[] = [
      cf.createKindColumn<NamespaceTableRow>({
        getKind: (row) => row.ref.kind,
        onClick: openNamespaceObject,
        isInteractive: (row) => !row.scopeStatus,
      }),
      cf.createTextColumn<NamespaceTableRow>('name', 'Namespace', (row) => row.ref.name, {
        hideable: false,
        onClick: openNamespaceObject,
        getClassName: () => 'object-panel-link',
        isInteractive: (row) => !row.scopeStatus,
        rowAction: true,
      }),
    ];
    if (showClusterColumn) {
      result.push(
        createClusterColumn(
          (row) => resolveClusterName(row.ref.clusterId) ?? row.ref.clusterId,
          navigateCluster
        )
      );
    }
    result.push(
      cf.createStatusChipColumn('status', 'Status', (row) => ({
        value: row.status ?? row.phase ?? 'Unknown',
        presentation: row.statusPresentation,
      })),
      cf.createTextColumn('workloads', 'Workloads', workloadText, {
        alignHeader: 'center',
        alignData: 'center',
      }),
      cf.createTextColumn(
        'unhealthyWorkloads',
        'Unhealthy',
        (row) => {
          const count = row.unhealthyWorkloads ?? 0;
          return count > 0 ? count : '-';
        },
        {
          alignHeader: 'center',
          alignData: 'center',
          sortValue: (row) => row.unhealthyWorkloads ?? 0,
          onClick: (row) => navigateAttention?.(row, 'unhealthy'),
          isInteractive: (row) =>
            Boolean(navigateAttention) &&
            canNavigateNamespace(row) &&
            (row.unhealthyWorkloads ?? 0) > 0,
          getClassName: (row) =>
            (row.unhealthyWorkloads ?? 0) > 0 ? 'status-text warning' : 'status-text',
          allowRowClick: false,
        }
      ),
      cf.createTextColumn('warningEvents', 'Warnings', warningEventText, {
        alignHeader: 'center',
        alignData: 'center',
        sortValue: (row) =>
          row.warningEventsState === 'available' ? (row.warningEvents ?? 0) : undefined,
        getClassName: (row) =>
          row.warningEventsState === 'available' && (row.warningEvents ?? 0) > 0
            ? 'status-text warning'
            : 'status-text',
        onClick: (row) => navigateAttention?.(row, 'warnings'),
        isInteractive: (row) =>
          Boolean(navigateAttention) &&
          canNavigateNamespace(row) &&
          row.warningEventsState === 'available' &&
          (row.warningEvents ?? 0) > 0,
        allowRowClick: false,
      }),
      createNamespaceResourceColumn('cpu'),
      createNamespaceResourceColumn('memory'),
      cf.createTextColumn('quotaPressure', 'Quota pressure', quotaPressureText, {
        sortValue: (row) =>
          row.quotaPressureState === 'available'
            ? (row.quotaHighestUsedPercentage ?? 0)
            : undefined,
        getClassName: (row) => {
          if (row.quotaPressure === 'critical') {
            return 'status-text error';
          } else if (row.quotaPressure === 'warning') {
            return 'status-text warning';
          } else {
            return 'status-text';
          }
        },
      }),
      cf.createAgeColumn<NamespaceTableRow>()
    );
    return cf.withColumnSizing(result, {
      kind: { autoWidth: true },
      name: { autoWidth: true },
      cluster: { autoWidth: true },
      status: { autoWidth: true },
      workloads: { autoWidth: true },
      unhealthyWorkloads: { autoWidth: true },
      warningEvents: { autoWidth: true },
      cpu: { width: 200, minWidth: 200 },
      memory: { width: 200, minWidth: 200 },
      quotaPressure: { autoWidth: true },
      age: { autoWidth: true },
    });
  }, [
    navigateAttention,
    navigateCluster,
    openNamespaceObject,
    resolveClusterName,
    showClusterColumn,
  ]);

  const keyExtractor = useCallback(
    (row: NamespaceTableRow) => buildRequiredCanonicalObjectRowKey(row.ref),
    []
  );
  const resolvedViewId = showClusterColumn ? 'global-namespaces' : 'cluster-namespaces';
  const persistence = useGridTablePersistence({
    viewId: resolvedViewId,
    clusterIdentity,
    isNamespaceScoped: false,
    columns,

    enabled: persistenceEnabled,
    filterOptions: showClusterColumn
      ? { clusters: clusterOptions.map(({ value }) => value) }
      : undefined,
    pageSizeOptions: TABLE_PAGE_SIZE_OPTIONS,
  });
  const { gridTableProps, favModal } = useClusterResourceGridTable({
    viewId: resolvedViewId,
    tableMode: tableMode === 'Local Partial' ? 'Local Partial' : 'Local Complete',
    supportsCustomMetadataColumns: true,
    data: rows,
    columns,
    keyExtractor,
    persistenceOverride: persistence,
    defaultSortKey: 'name',
    defaultSortDirection: 'asc',
    diagnosticsLabel: 'Namespaces',
    showKindDropdown: false,
    filterOptionOverrides: showClusterColumn
      ? {
          clusters: clusterOptions,
          showClusterDropdown: true,
          clusterDropdownSearchable: true,
          clusterDropdownBulkActions: true,
        }
      : undefined,
    filterAccessors: {
      getCluster: (row) => row.ref.clusterId,
      getSearchText: (row) => [
        row.ref.kind,
        row.ref.name,
        ...(showClusterColumn ? [resolveClusterName(row.ref.clusterId) ?? row.ref.clusterId] : []),
        row.status ?? row.phase,
        workloadSearchText(row),
        warningEventText(row),
        quotaPressureText(row),
      ],
    },
  });
  const source = boundedRowsSource({
    rows,
    loading,
    loaded,
    error,
    blocked,
    mode: tableMode,
    partialData,
    cacheKey,
  });

  return (
    <>
      <ResourceInventoryTable
        source={source}
        gridTableProps={gridTableProps}
        columns={columns}
        spinnerMessage="Loading namespaces..."
        updatingMessage="Updating namespaces…"
        emptyMessage={emptyMessage}
        diagnosticsLabel="Namespaces"
        diagnosticsMode="local"
        localPagination={{
          idPrefix: `${resolvedViewId}-${clusterIdentity}`,
          pageSize: persistence.pageSize ?? defaultPageSize,
          pageSizeOptions: TABLE_PAGE_SIZE_OPTIONS,
          onPageSizeChange: persistence.setPageSize,
        }}
        enableColumnVisibilityMenu
        enableContextMenu
        getCustomContextMenuItems={getContextMenuItems}
        onRowClick={openNamespaceObject}
        favModal={favModal}
      />
      {objectActions.modals}
    </>
  );
};

export default React.memo(NamespaceSummaryTable);
