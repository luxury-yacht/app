import { backend } from '@core/backend-api/models';
import { useClusterWorkspaceSnapshot } from '@core/cluster-workspace/useClusterWorkspace';
import {
  type ClusterCostReportState,
  getClusterCostReportState,
  loadClusterCostReport,
  subscribeClusterCostReport,
} from '@core/data-access/clusterCostReports';
import type { CostDisplayPrecision } from '@core/settings/appPreferences';
import { describePricingIssue, formatCostUSD } from '@core/settings/costDisplay';
import { usePreference } from '@core/settings/usePreference';
import { useKubeconfig } from '@modules/kubernetes/config/KubeconfigContext';
import { useObjectPanel } from '@modules/object-panel/hooks/useObjectPanel';
import { boundedRowsSource } from '@modules/resource-grid/boundedRowsSource';
import ResourceInventoryTable from '@modules/resource-grid/ResourceInventoryTable';
import { useClusterResourceGridTable } from '@modules/resource-grid/useResourceGridTable';
import { ErrorSurface } from '@shared/components/errors/ErrorSurface';
import SegmentedButton from '@shared/components/SegmentedButton';
import { createTextColumn } from '@shared/components/tables/columnFactories';
import type { GridColumnDefinition } from '@shared/components/tables/GridTable';
import { TABLE_PAGE_SIZE_OPTIONS } from '@shared/components/tables/pageSizeOptions';
import { useGridTablePersistence } from '@shared/components/tables/persistence/useGridTablePersistence';
import { assertNever } from '@shared/utils/assertNever';
import {
  buildRequiredCanonicalObjectRowKey,
  buildRequiredObjectReference,
} from '@shared/utils/objectIdentity';
import { useCallback, useEffect, useMemo, useState, useSyncExternalStore } from 'react';
import './ClusterViewCosts.css';

const algorithms = [
  { value: 'requestBased', label: 'Request-based' },
  { value: 'capacityBased', label: 'Capacity-based' },
] as const;
const groups = [
  { value: 'namespaces', label: 'Namespaces' },
  { value: 'workloads', label: 'Workloads' },
  { value: 'pods', label: 'Pods' },
  { value: 'nodes', label: 'Nodes' },
] as const;
type Algorithm = (typeof algorithms)[number]['value'];
type Group = (typeof groups)[number]['value'];

const HOURS_PER_DAY = 24;
const HOURS_PER_MONTH = 730;

function createCostColumn(
  key: string,
  header: string,
  hours: number,
  precision: CostDisplayPrecision
) {
  const projectedCost = ({ hourlyUSD }: backend.ClusterCostRow) => hourlyUSD * hours;
  return createTextColumn<backend.ClusterCostRow>(
    key,
    header,
    (row) => formatCostUSD(projectedCost(row), precision),
    {
      sortValue: projectedCost,
      alignHeader: 'right',
      alignData: 'right',
      autoWidth: true,
    }
  );
}

const detailColumns: GridColumnDefinition<backend.ClusterCostRow>[] = [
  createTextColumn('namespace', 'Namespace', ({ ref }) => ref.namespace),
  createTextColumn('kind', 'Kind', ({ ref }) => ref.kind),
];
const costRowKey = ({ ref }: backend.ClusterCostRow) => buildRequiredCanonicalObjectRowKey(ref);

const Status = backend.ClusterCostReportStatus;

function reportStatusMessage({ status, pricingIssue }: backend.ClusterCostReport): string {
  switch (status) {
    case Status.ClusterCostReportStatusUnconfigured:
      return 'Add an AWS provider in Settings → Cost Data.';
    case Status.ClusterCostReportStatusScoped:
      return 'Cluster-wide pod visibility is required to allocate node costs.';
    case Status.ClusterCostReportStatusEmpty:
      return 'No nodes are available to price.';
    case Status.ClusterCostReportStatusUnsupported:
      return 'No Linux EC2 or EKS Fargate nodes were found.';
    // A ready report shows its breakdown instead of a message.
    case Status.ClusterCostReportStatusReady:
    case Status.ClusterCostReportStatusUnavailable:
    case Status.$zero:
      return describePricingIssue(pricingIssue);
    default:
      return assertNever(status, 'cost report status');
  }
}

function CostStatusMessage({ state }: { state: ClusterCostReportState }) {
  switch (state.status) {
    case 'idle':
    case 'loading':
      return 'Calculating compute costs…';
    case 'paused':
      return 'Automatic refresh is paused.';
    case 'unavailable':
      return describePricingIssue(state.issue);
    case 'error':
      return <ErrorSurface kind="operational" error={state.error} />;
    case 'loaded':
      return reportStatusMessage(state.report);
    default:
      return assertNever(state, 'cost report state');
  }
}

// Explains why the report on screen is the previous one.
function updateFailureMessage(state: ClusterCostReportState): string | null {
  switch (state.status) {
    case 'unavailable':
      return `Could not update estimates. ${describePricingIssue(state.issue)} Showing the previous report.`;
    case 'error':
      return 'Could not update estimates. Showing the previous report.';
    default:
      return null;
  }
}

function useClusterCostReport(clusterId: string, scopeRevision: number) {
  const subscribe = useCallback(
    (onChange: () => void) => subscribeClusterCostReport(clusterId, onChange),
    [clusterId]
  );
  const snapshot = useCallback(
    () => getClusterCostReportState(clusterId, scopeRevision),
    [clusterId, scopeRevision]
  );
  const state = useSyncExternalStore(subscribe, snapshot);
  useEffect(() => {
    const reason =
      snapshot().report?.status === Status.ClusterCostReportStatusReady ? 'foreground' : 'startup';
    void loadClusterCostReport(clusterId, scopeRevision, reason);
  }, [clusterId, scopeRevision, snapshot]);
  return { state, refresh: () => void loadClusterCostReport(clusterId, scopeRevision, 'user') };
}

function CostBreakdown({
  report,
  algorithm,
  setAlgorithm,
  group,
  setGroup,
}: {
  report: backend.ClusterCostReport;
  algorithm: Algorithm;
  setAlgorithm: (value: Algorithm) => void;
  group: Group;
  setGroup: (value: Group) => void;
}) {
  const { openWithObject } = useObjectPanel();
  const preferredPageSize = usePreference('defaultTablePageSize');
  const precision = usePreference('costDisplayPrecision');
  const openCostObject = useCallback(
    ({ ref }: backend.ClusterCostRow) => openWithObject(buildRequiredObjectReference(ref)),
    [openWithObject]
  );
  const columns = useMemo(
    () => [
      createTextColumn<backend.ClusterCostRow>('name', 'Name', ({ ref }) => ref.name, {
        hideable: false,
        onClick: openCostObject,
        getClassName: () => 'object-panel-link',
        rowAction: true,
      }),
      ...detailColumns,
      createCostColumn('cost', 'USD/hour', 1, precision),
      createCostColumn('dailyCost', 'USD/day', HOURS_PER_DAY, precision),
      createCostColumn('monthlyCost', 'USD/month', HOURS_PER_MONTH, precision),
    ],
    [openCostObject, precision]
  );
  const breakdown = report[algorithm];
  const rows = (group === 'nodes' ? report.nodes : breakdown[group]) ?? [];
  const persistence = useGridTablePersistence({
    viewId: 'cluster-costs',
    clusterIdentity: report.clusterId,
    isNamespaceScoped: false,
    columns,
    pageSizeOptions: TABLE_PAGE_SIZE_OPTIONS,
  });
  const { gridTableProps, favModal } = useClusterResourceGridTable({
    viewId: 'cluster-costs',
    tableMode: 'Local Complete',
    supportsCustomMetadataColumns: false,
    data: rows,
    columns,
    keyExtractor: costRowKey,
    persistenceOverride: persistence,
    defaultSortKey: 'cost',
    defaultSortDirection: 'desc',
    diagnosticsLabel: 'Costs',
    showKindDropdown: false,
  });
  const tableId = `cluster-costs:${report.clusterId}:${group}`;

  return (
    <>
      <dl className="cluster-costs-summary">
        <div>
          <dt>Priced compute</dt>
          <dd>{formatCostUSD(report.totalHourlyUSD, precision)} / hour</dd>
        </div>
        <div>
          <dt>Idle compute</dt>
          <dd>{formatCostUSD(breakdown.idleHourlyUSD, precision)} / hour</dd>
        </div>
        <div>
          <dt>Nodes priced</dt>
          <dd>
            {report.pricedNodes} of {report.totalNodes}
          </dd>
        </div>
      </dl>
      {report.pricingIssue ? (
        <p className="cluster-costs-pricing-issue">
          Some nodes are not priced. {describePricingIssue(report.pricingIssue)}
        </p>
      ) : null}
      {report.ownerResolutionLimited ? (
        <p>
          Some workload totals use ReplicaSets or Jobs because their Deployment or CronJob owners
          are unavailable.
        </p>
      ) : null}
      <div className="cluster-costs-controls">
        <div className="cluster-costs-choice">
          <span>Breakdown</span>
          <SegmentedButton
            ariaLabel="Cost breakdown"
            value={group}
            options={[...groups]}
            onChange={setGroup}
          />
        </div>
        <div className="cluster-costs-choice">
          <span>Allocation</span>
          <SegmentedButton
            ariaLabel="Allocation algorithm"
            value={algorithm}
            options={[...algorithms]}
            onChange={setAlgorithm}
          />
        </div>
      </div>
      <div className="view-content">
        <ResourceInventoryTable
          key={group}
          source={boundedRowsSource({
            rows,
            mode: 'Local Complete',
          })}
          gridTableProps={gridTableProps}
          columns={columns}
          spinnerMessage="Calculating compute costs…"
          emptyMessage="No priced resources in this breakdown."
          diagnosticsLabel="Costs"
          diagnosticsMode="local"
          favModal={favModal}
          localPagination={{
            idPrefix: tableId,
            pageSize: persistence.pageSize ?? preferredPageSize,
            pageSizeOptions: TABLE_PAGE_SIZE_OPTIONS,
            onPageSizeChange: persistence.setPageSize,
          }}
          onRowClick={openCostObject}
        />
      </div>
    </>
  );
}

function ClusterCosts({ clusterId, scopeRevision }: { clusterId: string; scopeRevision: number }) {
  const { state, refresh } = useClusterCostReport(clusterId, scopeRevision);
  const [algorithm, setAlgorithm] = useState<Algorithm>('requestBased');
  const [group, setGroup] = useState<Group>('namespaces');
  const report =
    state.report?.status === Status.ClusterCostReportStatusReady ? state.report : undefined;
  const isLoading = state.status === 'idle' || state.status === 'loading';
  const updateFailure = updateFailureMessage(state);
  return (
    <section className="cluster-costs" aria-label="Cluster compute costs">
      <div className="cluster-costs-controls">
        <h2>Compute estimates</h2>
        <button type="button" className="button generic" disabled={isLoading} onClick={refresh}>
          Refresh estimates
        </button>
        {report && isLoading ? <span role="status">Updating estimates…</span> : null}
        {report && updateFailure ? <span role="status">{updateFailure}</span> : null}
      </div>
      {report ? (
        <CostBreakdown
          report={report}
          algorithm={algorithm}
          setAlgorithm={setAlgorithm}
          group={group}
          setGroup={setGroup}
        />
      ) : (
        <div role="status">
          <CostStatusMessage state={state} />
        </div>
      )}
    </section>
  );
}

export default function ClusterViewCosts() {
  const { selectedClusterId } = useKubeconfig();
  const { clusters } = useClusterWorkspaceSnapshot();
  return selectedClusterId ? (
    <ClusterCosts
      key={selectedClusterId}
      clusterId={selectedClusterId}
      scopeRevision={clusters.get(selectedClusterId)?.scopeRevision ?? 0}
    />
  ) : null;
}
