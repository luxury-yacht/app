/**
 * The Cost views: one GridTable per breakdown (nodes, namespaces, workloads,
 * pods) of the selected cluster's cost report, with hourly, daily, and monthly
 * cost columns, the Allocation choice in the filter bar, and the view's hourly
 * totals on the left of the footer.
 */

import './ClusterViewCost.css';
import type { backend } from '@core/backend-api/models';
import type { ClusterCostReportState } from '@core/data-access/clusterCostReports';
import {
  type CostAllocation,
  type CostDisplayPrecision,
  setCostAllocation,
} from '@core/settings/appPreferences';
import { usePreference } from '@core/settings/usePreference';
import { useKubeconfig } from '@modules/kubernetes/config/KubeconfigContext';
import { useObjectPanel } from '@modules/object-panel/hooks/useObjectPanel';
import { boundedRowsSource } from '@modules/resource-grid/boundedRowsSource';
import ResourceInventoryTable from '@modules/resource-grid/ResourceInventoryTable';
import { useClusterResourceGridTable } from '@modules/resource-grid/useResourceGridTable';
import { ErrorSurface } from '@shared/components/errors/ErrorSurface';
import type { IconBarItem } from '@shared/components/IconBar/IconBar';
import { RefreshIcon, ScaleIcon } from '@shared/components/icons/SharedIcons';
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
import type React from 'react';
import { useCallback, useMemo } from 'react';
import {
  COST_ALLOCATIONS,
  COST_PERIODS,
  type CostBreakdown,
  costRows,
  costStateMessage,
  costUpdateFailure,
  formatCostShare,
  formatPeriodCost,
  isCostReportLoading,
  readyCostReport,
  unpricedNodeCount,
  unpricedNodesReason,
} from './clusterCostPresentation';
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
const costRowKey = ({ ref }: CostRow) => buildRequiredCanonicalObjectRowKey(ref);
const costRowKind = ({ ref }: CostRow) => ref.kind;
const costRowSearchText = ({ ref }: CostRow) => [ref.name ?? '', ref.namespace ?? ''];

const nextChoice = <V,>(values: readonly V[], value: V) =>
  values[(values.indexOf(value) + 1) % values.length];

/** A filter-bar button that steps through a choice, with the full list on its caret. */
function choiceSplit<V extends string>(
  id: string,
  icon: React.ReactNode,
  title: string,
  choices: ReadonlyArray<{ value: V; label: string }>,
  value: V,
  onChange: (value: V) => void
): IconBarItem {
  const current = choices.find((choice) => choice.value === value)?.label ?? value;
  const values = choices.map((choice) => choice.value);
  return {
    type: 'split',
    id,
    icon,
    behavior: 'cycle',
    active: false,
    title: `${title}: ${current}`,
    label: current,
    menuLabel: `Choose ${title.toLowerCase()}`,
    onClick: () => onChange(nextChoice(values, value)),
    menuItems: choices.map((choice) => ({
      label: choice.label,
      checked: choice.value === value,
      onClick: () => onChange(choice.value),
    })),
  };
}

function useCostViewActions({
  allocated,
  allocation,
  refreshing,
  refresh,
}: {
  allocated: boolean;
  allocation: CostAllocation;
  refreshing: boolean;
  refresh: () => void;
}): IconBarItem[] {
  return useMemo(() => {
    const refreshAction: IconBarItem = {
      type: 'action',
      id: 'cost-refresh',
      icon: <RefreshIcon width={16} height={16} />,
      title: 'Recalculate estimates',
      onClick: refresh,
      disabled: refreshing,
    };
    const allocationChoice = choiceSplit(
      'cost-allocation',
      <ScaleIcon width={16} height={16} />,
      'Allocation',
      COST_ALLOCATIONS,
      allocation,
      setCostAllocation
    );
    return allocated ? [allocationChoice, refreshAction] : [refreshAction];
  }, [allocated, allocation, refresh, refreshing]);
}

function useCostColumns({
  config,
  report,
  precision,
}: {
  config: CostViewConfig;
  report: backend.ClusterCostReport | undefined;
  precision: CostDisplayPrecision;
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
        ? [cf.createTextColumn<CostRow>('namespace', 'Namespace', ({ ref }) => ref.namespace)]
        : []),
      ...COST_PERIODS.map(({ key, header, hours }) =>
        cf.createTextColumn<CostRow>(
          key,
          header,
          ({ hourlyUSD }) => formatPeriodCost(hourlyUSD, hours, precision),
          costOptions
        )
      ),
      cf.createTextColumn<CostRow>(
        'share',
        'Share',
        ({ hourlyUSD }) => formatCostShare(hourlyUSD, totalHourlyUSD),
        costOptions
      ),
    ];
  }, [
    config.namespaced,
    openCostObject,
    precision,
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
  precision,
}: {
  label: string;
  hourlyUSD: number;
  precision: CostDisplayPrecision;
}) {
  return (
    <div className="cost-totals__fact">
      <dt className="cost-totals__label">{label}</dt>
      <dd className="cost-totals__amounts">
        {COST_PERIODS.map(({ unit, hours }) => (
          <span key={unit} className="cost-totals__amount">
            <span className="cost-totals__value" data-cost-period={unit}>
              {formatPeriodCost(hourlyUSD, hours, precision)}
            </span>
            <span>/{unit}</span>
          </span>
        ))}
      </dd>
    </div>
  );
}

/** The view's totals, pricing coverage, and report warnings for the footer. */
function CostTotals({
  config,
  report,
  state,
  rows,
  filtered,
  allocation,
  precision,
}: {
  config: CostViewConfig;
  report: backend.ClusterCostReport;
  state: ClusterCostReportState;
  /** The rows the table's filters keep. */
  rows: readonly CostRow[];
  /** Whether the filters hide any of the report's rows. */
  filtered: boolean;
  allocation: CostAllocation;
  precision: CostDisplayPrecision;
}) {
  const totalHourlyUSD = rows.reduce((sum, row) => sum + row.hourlyUSD, 0);
  // Only capacity-based allocation leaves cost unallocated worth showing: the
  // capacity no pod requested. Request-based allocation charges every
  // occupied node in full, leaving just empty nodes. That cost belongs to no
  // row, so a filtered total leaves it out.
  const unallocatedHourlyUSD =
    config.allocated && allocation === 'capacity' && !filtered
      ? report.capacityBased.idleHourlyUSD
      : null;
  const unpriced = unpricedNodeCount(report);
  const updateFailure = costUpdateFailure(state);
  return (
    <div className="cost-totals">
      <dl className="cost-totals__facts">
        <CostAmounts label="Total" hourlyUSD={totalHourlyUSD} precision={precision} />
        {unallocatedHourlyUSD === null ? null : (
          <CostAmounts label="Unallocated" hourlyUSD={unallocatedHourlyUSD} precision={precision} />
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
  return state.status === 'error' ? (
    <ErrorSurface kind="operational" error={state.error} />
  ) : (
    costStateMessage(state)
  );
}

function ClusterCostTable({
  breakdown,
  clusterId,
}: {
  breakdown: CostBreakdown;
  clusterId: string;
}) {
  const config = COST_VIEWS[breakdown];
  const { state, refresh } = useClusterCostReport(clusterId);
  const allocation = usePreference('costAllocation');
  const precision = usePreference('costDisplayPrecision');
  const preferredPageSize = usePreference('defaultTablePageSize');
  const report = readyCostReport(state);
  const loading = isCostReportLoading(state);
  const rows = useMemo(
    () => (report ? costRows(report, breakdown, allocation) : NO_ROWS),
    [allocation, breakdown, report]
  );
  const { columns, openCostObject } = useCostColumns({ config, report, precision });
  const viewActions = useCostViewActions({
    allocated: config.allocated,
    allocation,
    refreshing: loading,
    refresh,
  });
  const availableKinds = useMemo(
    () => (config.kindFilter ? [...new Set(rows.map(costRowKind))].sort() : undefined),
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
    filterAccessors: { getKind: costRowKind, getSearchText: costRowSearchText },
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
      footerSummary={
        report
          ? (filteredRows) => (
              <CostTotals
                config={config}
                report={report}
                state={state}
                rows={filteredRows}
                filtered={filteredRows.length < rows.length}
                allocation={allocation}
                precision={precision}
              />
            )
          : undefined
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
