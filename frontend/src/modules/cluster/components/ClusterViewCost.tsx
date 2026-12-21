/**
 * The Cost views: one GridTable per breakdown (nodes, namespaces, workloads,
 * pods) of the selected cluster's cost report, with hourly, daily, and monthly
 * cost columns and the view's hourly totals on the left of the footer. The
 * toolbar changes the same settings as Settings → Cost Data.
 */

import './ClusterViewCost.css';
import type { backend } from '@core/backend-api/models';
import type { ClusterCostReportState } from '@core/data-access/clusterCostReports';
import { usePreference } from '@core/settings/usePreference';
import { useKubeconfig } from '@modules/kubernetes/config/KubeconfigContext';
import { useObjectPanel } from '@modules/object-panel/hooks/useObjectPanel';
import { boundedRowsSource } from '@modules/resource-grid/boundedRowsSource';
import ResourceInventoryTable from '@modules/resource-grid/ResourceInventoryTable';
import { useClusterResourceGridTable } from '@modules/resource-grid/useResourceGridTable';
import { ErrorSurface } from '@shared/components/errors/ErrorSurface';
import type { IconBarItem } from '@shared/components/IconBar/IconBar';
import {
  RefreshIcon,
  SeparateIdleCostIcon,
  TwoDecimalPlacesIcon,
} from '@shared/components/icons/SharedIcons';
import { StatusChip } from '@shared/components/StatusChip';
import * as cf from '@shared/components/tables/columnFactories';
import type { GridColumnDefinition } from '@shared/components/tables/GridTable';
import { TABLE_PAGE_SIZE_OPTIONS } from '@shared/components/tables/pageSizeOptions';
import { useGridTablePersistence } from '@shared/components/tables/persistence/useGridTablePersistence';
import { useNavigateToView } from '@shared/hooks/useNavigateToView';
import { kindDisplayName } from '@shared/kinds/kindDisplay';
import {
  buildRequiredCanonicalObjectRowKey,
  buildRequiredObjectReference,
} from '@shared/utils/objectIdentity';
import { AddCostProviderMessage } from '@ui/settings/AddCostProviderMessage';
import { useCostDisplaySettings } from '@ui/settings/useCostDisplaySettings';
import type React from 'react';
import { useCallback, useMemo } from 'react';
import {
  COST_PERIODS,
  type CostBreakdown,
  costRows,
  costStateMessage,
  costUpdateFailure,
  formatPeriodCost,
  isCostReportLoading,
  needsCostProvider,
  readyCostReport,
  unpricedNodeCount,
  unpricedNodesReason,
} from './clusterCostPresentation';
import { formatShare } from './RankedBreakdown';
import { useClusterCostReport } from './useClusterCostReport';

type CostRow = backend.ClusterCostRow;

interface CostViewConfig {
  /** GridTable persistence id. */
  viewId: string;
  label: string;
  /** Node prices do not depend on how they are allocated to pods. */
  allocated: boolean;
  namespaced: boolean;
  kindFilter: boolean;
}

const COST_VIEWS: Record<CostBreakdown, CostViewConfig> = {
  nodes: {
    viewId: 'cluster-cost-nodes',
    label: 'Node Cost',
    allocated: false,
    namespaced: false,
    kindFilter: false,
  },
  namespaces: {
    viewId: 'cluster-cost-namespaces',
    label: 'Namespace Cost',
    allocated: true,
    namespaced: false,
    kindFilter: false,
  },
  workloads: {
    viewId: 'cluster-cost-workloads',
    label: 'Workload Cost',
    allocated: true,
    namespaced: true,
    kindFilter: true,
  },
  pods: {
    viewId: 'cluster-cost-pods',
    label: 'Pod Cost',
    allocated: true,
    namespaced: true,
    kindFilter: false,
  },
};

const NO_ROWS: CostRow[] = [];
// A cluster-scoped owner (a Node controlling mirror pods) has a row in each
// namespace its pods run in, so a row is its object and the namespace it prices.
const costRowKey = ({ ref, namespace }: CostRow) =>
  `${buildRequiredCanonicalObjectRowKey(ref)}|${namespace}`;
const costRowKind = ({ ref }: CostRow) => ref.kind;
const costRowNamespace = ({ namespace }: CostRow) => namespace;
const costRowSearchText = ({ ref, namespace }: CostRow) => [ref.name ?? '', namespace];

function useCostViewActions({
  config,
  settings: { separateIdle, roundToTwoDecimals, changeSeparateIdle, changeRoundToTwoDecimals },
  refreshing,
  refresh,
}: {
  config: CostViewConfig;
  settings: ReturnType<typeof useCostDisplaySettings>;
  refreshing: boolean;
  refresh: () => void;
}): IconBarItem[] {
  return useMemo(
    () => [
      ...(config.allocated
        ? [
            {
              type: 'toggle' as const,
              id: 'cost-separate-idle',
              icon: <SeparateIdleCostIcon width={16} height={16} />,
              active: separateIdle,
              title: 'Separate idle costs',
              onClick: () => void changeSeparateIdle(!separateIdle),
            },
          ]
        : []),
      {
        type: 'toggle',
        id: 'cost-round-two-decimals',
        icon: <TwoDecimalPlacesIcon width={18} height={18} />,
        active: roundToTwoDecimals,
        title: 'Round to two decimal places',
        onClick: () => void changeRoundToTwoDecimals(!roundToTwoDecimals),
      },
      {
        type: 'action',
        id: 'cost-refresh',
        icon: <RefreshIcon width={16} height={16} />,
        title: 'Recalculate estimates',
        onClick: refresh,
        disabled: refreshing,
      },
    ],
    [
      changeRoundToTwoDecimals,
      changeSeparateIdle,
      config.allocated,
      refresh,
      refreshing,
      roundToTwoDecimals,
      separateIdle,
    ]
  );
}

function useCostColumns({
  config,
  report,
  exact,
}: {
  config: CostViewConfig;
  report: backend.ClusterCostReport | undefined;
  exact: boolean;
}) {
  const { openWithObject } = useObjectPanel();
  const { navigateToView } = useNavigateToView();
  const useShortResourceNames = usePreference('useShortResourceNames');
  const openCostObject = useCallback(
    ({ ref }: CostRow) => openWithObject(buildRequiredObjectReference(ref)),
    [openWithObject]
  );
  const showCostObjectView = useCallback(
    ({ ref }: CostRow) => navigateToView(buildRequiredObjectReference(ref)),
    [navigateToView]
  );
  const totalHourlyUSD = report?.totalHourlyUSD ?? 0;
  const columns = useMemo<GridColumnDefinition<CostRow>[]>(() => {
    const costOptions = {
      sortValue: ({ hourlyUSD }: CostRow) => hourlyUSD,
      alignHeader: 'right',
      alignData: 'right',
      autoWidth: true,
    } as const;
    return [
      cf.createKindColumn<CostRow>({
        getKind: costRowKind,
        getDisplayText: ({ ref }) => kindDisplayName(ref, useShortResourceNames),
        onClick: openCostObject,
        onAltClick: showCostObjectView,
        isInteractive: () => true,
      }),
      cf.createResourceNameColumn<CostRow>(({ ref }) => ref.name, {
        onClick: openCostObject,
        onAltClick: showCostObjectView,
        getClassName: () => 'object-panel-link',
        isInteractive: () => true,
      }),
      ...(config.namespaced
        ? [cf.createTextColumn<CostRow>('namespace', 'Namespace', costRowNamespace)]
        : []),
      ...COST_PERIODS.map(({ key, header, hours }) =>
        cf.createTextColumn<CostRow>(
          key,
          header,
          ({ hourlyUSD }) => formatPeriodCost(hourlyUSD, hours, exact),
          costOptions
        )
      ),
      cf.createTextColumn<CostRow>(
        'share',
        'Share',
        ({ hourlyUSD }) => formatShare(hourlyUSD, totalHourlyUSD),
        costOptions
      ),
    ];
  }, [
    config.namespaced,
    openCostObject,
    exact,
    showCostObjectView,
    totalHourlyUSD,
    useShortResourceNames,
  ]);
  return { columns, openCostObject };
}

/** A footer amount in every period, matching the table's cost columns. */
function CostAmounts({
  label,
  hourlyUSD,
  exact,
}: Readonly<{
  label: string;
  hourlyUSD: number;
  exact: boolean;
}>) {
  return (
    <>
      <dt className="cost-totals__label">{label}</dt>
      {COST_PERIODS.map(({ unit, hours }) => (
        <dd key={unit} className="cost-totals__amount">
          <span className="cost-totals__value" data-cost-period={unit}>
            {formatPeriodCost(hourlyUSD, hours, exact)}
          </span>
          <span>/{unit}</span>
        </dd>
      ))}
    </>
  );
}

/** The view's totals, pricing coverage, and report warnings for the footer. */
function CostTotals({
  config,
  report,
  state,
  rows,
  filtered,
  separateIdle,
  exact,
}: Readonly<{
  config: CostViewConfig;
  report: backend.ClusterCostReport;
  state: ClusterCostReportState;
  /** The rows the table's filters keep. */
  rows: readonly CostRow[];
  /** Whether the filters hide any of the report's rows. */
  filtered: boolean;
  separateIdle: boolean;
  exact: boolean;
}>) {
  const totalHourlyUSD = rows.reduce((sum, row) => sum + row.hourlyUSD, 0);
  // Only separate idle cost is worth showing: the capacity no pod requested.
  // Sharing idle cost charges every occupied node in full, leaving just empty
  // nodes. Idle cost belongs to no row, so a filtered total leaves it out.
  const idleHourlyUSD =
    config.allocated && separateIdle && !filtered ? report.capacityBased.idleHourlyUSD : null;
  const unpriced = unpricedNodeCount(report);
  const updateFailure = costUpdateFailure(state);
  return (
    <div className="cost-totals">
      <dl className="cost-totals__facts">
        <CostAmounts label="Total" hourlyUSD={totalHourlyUSD} exact={exact} />
        {idleHourlyUSD === null ? null : (
          <CostAmounts label="Idle" hourlyUSD={idleHourlyUSD} exact={exact} />
        )}
      </dl>
      {unpriced > 0 ? (
        <StatusChip variant="warning" tooltip={unpricedNodesReason(report)}>
          {unpriced === 1 ? '1 node not priced' : `${unpriced} nodes not priced`}
        </StatusChip>
      ) : null}
      {config.kindFilter && report.ownerResolutionLimited ? (
        <StatusChip
          variant="info"
          tooltip="Some workload totals use ReplicaSets or Jobs because their Deployment or CronJob owners are unavailable."
        >
          Owners unavailable
        </StatusChip>
      ) : null}
      {updateFailure ? (
        <StatusChip variant="warning" tooltip={updateFailure}>
          Not updated
        </StatusChip>
      ) : null}
    </div>
  );
}

// What the table says when it has no rows: why the report has none, or the
// read error (shown through ErrorSurface so it is reported).
function costEmptyMessage(state: ClusterCostReportState, hasReport: boolean): React.ReactNode {
  if (hasReport) {
    return 'No priced resources in this breakdown.';
  }
  if (state.status === 'error') {
    return <ErrorSurface kind="operational" error={state.error} />;
  }
  if (needsCostProvider(state)) {
    return <AddCostProviderMessage />;
  }
  return costStateMessage(state);
}

function ClusterCostTable({
  breakdown,
  clusterId,
}: Readonly<{
  breakdown: CostBreakdown;
  clusterId: string;
}>) {
  const config = COST_VIEWS[breakdown];
  const { state, refresh } = useClusterCostReport(clusterId);
  const settings = useCostDisplaySettings();
  const { separateIdle, exact } = settings;
  const preferredPageSize = usePreference('defaultTablePageSize');
  const report = readyCostReport(state);
  const loading = isCostReportLoading(state);
  const rows = useMemo(
    () => (report ? costRows(report, breakdown, separateIdle) : NO_ROWS),
    [breakdown, report, separateIdle]
  );
  const { columns, openCostObject } = useCostColumns({ config, report, exact });
  const viewActions = useCostViewActions({
    config,
    settings,
    refreshing: loading,
    refresh,
  });
  const availableKinds = useMemo(
    () =>
      config.kindFilter
        ? [...new Set(rows.map(costRowKind))].sort((a, b) => a.localeCompare(b))
        : undefined,
    [config.kindFilter, rows]
  );
  const persistence = useGridTablePersistence({
    viewId: config.viewId,
    clusterIdentity: clusterId,
    isNamespaceScoped: false,
    columns,
    pageSizeOptions: TABLE_PAGE_SIZE_OPTIONS,
  });
  const { gridTableProps, favModal } = useClusterResourceGridTable({
    viewId: config.viewId,
    tableMode: 'Local Complete',
    supportsCustomMetadataColumns: false,
    data: rows,
    columns,
    keyExtractor: costRowKey,
    persistenceOverride: persistence,
    defaultSortKey: 'name',
    defaultSortDirection: 'asc',
    diagnosticsLabel: config.label,
    filterAccessors: {
      getKind: costRowKind,
      getNamespace: costRowNamespace,
      getSearchText: costRowSearchText,
    },
    availableKinds,
    showKindDropdown: config.kindFilter,
    showNamespaceFilters: config.namespaced,
    viewActions,
  });
  const waiting = loading && !report;

  return (
    <ResourceInventoryTable
      source={boundedRowsSource({ rows, loading: waiting, loaded: !waiting })}
      gridTableProps={gridTableProps}
      columns={columns}
      spinnerMessage="Calculating compute costs…"
      emptyMessage={costEmptyMessage(state, Boolean(report))}
      diagnosticsLabel={config.label}
      diagnosticsMode="local"
      favModal={favModal}
      localPagination={{
        idPrefix: `${config.viewId}:${clusterId}`,
        pageSize: persistence.pageSize ?? preferredPageSize,
        pageSizeOptions: TABLE_PAGE_SIZE_OPTIONS,
        onPageSizeChange: persistence.setPageSize,
      }}
      renderFooterSummary={(filteredRows) =>
        report ? (
          <CostTotals
            config={config}
            report={report}
            state={state}
            rows={filteredRows}
            filtered={filteredRows.length < rows.length}
            separateIdle={separateIdle}
            exact={exact}
          />
        ) : null
      }
      onRowClick={openCostObject}
    />
  );
}

/** One Cost view for the selected cluster. */
export default function ClusterViewCost({ breakdown }: { breakdown: CostBreakdown }) {
  const { selectedClusterId } = useKubeconfig();
  return selectedClusterId ? (
    <ClusterCostTable
      key={`${selectedClusterId}:${breakdown}`}
      breakdown={breakdown}
      clusterId={selectedClusterId}
    />
  ) : null;
}
