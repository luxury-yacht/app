import { boundedRowsSource } from '@modules/resource-grid/boundedRowsSource';
import ResourceInventoryTable from '@modules/resource-grid/ResourceInventoryTable';
import { useObjectPanelResourceGridTable } from '@modules/resource-grid/useResourceGridTable';
import { ErrorSurface } from '@shared/components/errors/ErrorSurface';
import * as cf from '@shared/components/tables/columnFactories';
import type { GridTablePartialData } from '@shared/components/tables/GridTable.types';
import PartialDataNote from '@shared/components/tables/PartialDataNote';
import { useObjectLink } from '@shared/hooks/useObjectLink';
import {
  buildRequiredCanonicalObjectRowKey,
  buildRequiredObjectReference,
} from '@shared/utils/objectIdentity';
import { useMemo } from 'react';
import { useClusterNameResolver } from '@/core/cluster-workspace/useClusterWorkspace';
import type { ClusterIdentityBinding } from '@/core/refresh/types';
import { OverviewItem } from '../components/ObjectPanel/Details/Overview/shared/OverviewItem';
import type { IdentityPanelRef } from '../panelTarget';
import { useIdentityDetails } from './useIdentityDetails';
import '../components/ObjectPanel/Details/Overview/shared/OverviewBlocks.css';
import './IdentityDetails.css';
import { failureMessage } from '@/core/refresh/refreshFailure';

const noBindings: ClusterIdentityBinding[] = [];
const SOME_BINDINGS_MISSING: GridTablePartialData = {
  summary: 'Some bindings not shown',
  reasons: ['Some binding sources are unavailable. Only visible bindings are shown.'],
};

// Size columns to their content, like the other object-panel tables, so long
// binding kinds do not push the Role column out of a docked panel.
const columnSizing: cf.ColumnSizingMap = {
  kind: { autoWidth: true },
  name: { autoWidth: true },
  namespace: { autoWidth: true },
  role: { autoWidth: true },
};

function BindingCount({
  count,
  partialData,
}: Readonly<{ count: number | string; partialData: GridTablePartialData | null }>) {
  if (partialData === null) {
    return <>{count}</>;
  }
  return (
    <span className="overview-condition-list">
      {count}
      <PartialDataNote {...partialData} />
    </span>
  );
}

export function IdentityDetails({
  identity,
  enabled,
}: Readonly<{ identity: IdentityPanelRef; enabled: boolean }>) {
  const query = useIdentityDetails(identity, enabled);
  const subject = query.rows[0];
  const bindings = subject?.bindings ?? noBindings;
  const partial = query.payload?.completeness === 'partial';
  const partialData = partial ? (query.filterOptions.partialData ?? SOME_BINDINGS_MISSING) : null;
  const objectLink = useObjectLink();
  const resolveClusterName = useClusterNameResolver();
  const columns = useMemo(
    () =>
      cf.withColumnSizing(
        [
          cf.createKindColumn<ClusterIdentityBinding>({
            getKind: (row) => row.kind,
            ...objectLink<ClusterIdentityBinding>((row) => buildRequiredObjectReference(row)),
          }),
          cf.createTextColumn<ClusterIdentityBinding>('name', 'Name', (row) => row.name, {
            ...objectLink<ClusterIdentityBinding>((row) => buildRequiredObjectReference(row)),
            getClassName: () => 'object-panel-link',
          }),
          cf.createTextColumn<ClusterIdentityBinding>(
            'namespace',
            'Scope',
            (row) => row.namespace || 'Cluster-wide'
          ),
          cf.createTextColumn<ClusterIdentityBinding>(
            'role',
            'Role',
            (row) => (row.role ? `${row.role.kind}/${row.role.name}` : '—'),
            {
              ...objectLink<ClusterIdentityBinding>((row) =>
                row.role ? buildRequiredObjectReference(row.role) : undefined
              ),
              isInteractive: (row) => Boolean(row.role),
              getClassName: (row) => (row.role ? 'object-panel-link' : ''),
            }
          ),
        ],
        columnSizing
      ),
    [objectLink]
  );
  const { gridTableProps } = useObjectPanelResourceGridTable<ClusterIdentityBinding>({
    viewId: 'object-panel-identity-bindings',
    clusterIdentity: identity.clusterId,
    enabled,
    tableMode: partial ? 'Local Partial' : 'Local Complete',
    supportsCustomMetadataColumns: false,
    data: bindings,
    columns,
    keyExtractor: (row) => buildRequiredCanonicalObjectRowKey(row),
    filterAccessors: { getKind: (row) => row.kind, getNamespace: (row) => row.namespace },
    diagnosticsLabel: 'Identity bindings',
  });
  return (
    <div className="details-content">
      {!!query.error && (
        <div className="error-message" role="alert">
          Error loading bindings:{' '}
          <ErrorSurface kind="reported" message={failureMessage(query.error)} />
        </div>
      )}
      <div className="object-panel-section">
        <div className="object-panel-section-title">Overview</div>
        <div className="object-panel-section-grid identity-summary-grid">
          <OverviewItem
            label="Cluster"
            value={resolveClusterName(identity.clusterId) ?? identity.clusterId}
          />
          <OverviewItem
            label="Direct bindings"
            value={
              <BindingCount
                count={query.loaded && !query.error ? bindings.length : '—'}
                partialData={partialData}
              />
            }
          />
          <OverviewItem
            label="Grant scopes"
            value={subject?.grantScopes?.join(', ') || '—'}
            fullWidth
          />
        </div>
      </div>
      <div className="object-panel-section details-section-spaced">
        <h3 className="object-panel-section-title">Direct bindings</h3>
        <ResourceInventoryTable
          embedded
          source={boundedRowsSource({
            rows: bindings,
            loading: query.loading,
            loaded: query.loaded,
            error: query.error,
            mode: partial ? 'Local Partial' : 'Local Complete',
            partialData,
            cacheKey: {
              view: JSON.stringify(['identity', identity.kind, identity.name]),
              clusterIds: [identity.clusterId],
            },
          })}
          gridTableProps={gridTableProps}
          columns={columns}
          spinnerMessage="Loading identity bindings..."
          emptyMessage="No direct bindings found in visible resources"
          diagnosticsLabel="Identity bindings"
        />
      </div>
    </div>
  );
}
