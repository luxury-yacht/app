import type { ResourceFamily } from '@core/navigation/resourceFamilies';
import type { ResourceLink } from '@core/refresh/types';
import {
  createStatusChipColumn,
  createTextColumn,
  withAutoWidthColumns,
} from '@shared/components/tables/columnFactories';
import { createDetailSegmentsColumn } from '@shared/components/tables/detailSegmentsColumn';
import type { GridColumnDefinition } from '@shared/components/tables/GridTable';
import { shortRevision } from '@shared/utils/shortRevision';
import { formatFullDate } from '@/utils/ageFormatter';
import type { CustomResourceGridRow, useCustomResourceGridParts } from './CustomResourceGridView';

type Parts = Pick<
  ReturnType<typeof useCustomResourceGridParts>,
  'baseColumns' | 'openReference' | 'navigateReference' | 'selectedClusterName'
>;

function referenceColumn(
  parts: Parts,
  key: string,
  header: string,
  getLink: (row: CustomResourceGridRow) => ResourceLink | undefined,
  getName?: (row: CustomResourceGridRow) => string | undefined
) {
  return createDetailSegmentsColumn<CustomResourceGridRow>({
    key,
    header,
    getSegments: (row) => {
      const link = getLink(row);
      const value = link?.ref?.name ?? link?.display?.name ?? getName?.(row);
      return value ? [{ value, link }] : undefined;
    },
    openReference: parts.openReference,
    navigateReference: parts.navigateReference,
  });
}

// Whether Flux reconciles the object, shown like Argo CD's Auto Sync chip: green
// while active, informational while suspended, and blank for an object Flux
// keeps no reconciler for.
const reconcileStatus = (row: CustomResourceGridRow): { value?: string; presentation?: string } => {
  const reconcile = row.flux?.reconcile;
  if (!reconcile) {
    return {};
  }
  return reconcile === 'Suspended'
    ? { value: reconcile }
    : { value: reconcile, presentation: 'ready' };
};

function fluxColumns(parts: Parts): GridColumnDefinition<CustomResourceGridRow>[] {
  return [
    createStatusChipColumn<CustomResourceGridRow>('reconcile', 'Reconcile', reconcileStatus, {
      sortable: false,
    }),
    createTextColumn<CustomResourceGridRow>(
      'revision',
      'Revision',
      (row) => (row.flux?.revision ? shortRevision(row.flux.revision) : undefined),
      {
        sortable: false,
        getTitle: (row) =>
          row.flux?.revision && shortRevision(row.flux.revision) !== row.flux.revision
            ? row.flux.revision
            : undefined,
      }
    ),
    // Where the object comes from: the source a deployer or HelmChart reads, or the
    // address a source fetches.
    createDetailSegmentsColumn<CustomResourceGridRow>({
      key: 'source',
      header: 'Source',
      getSegments: (row) => {
        const link = row.flux?.source;
        const value = link?.ref?.name ?? link?.display?.name ?? row.flux?.url;
        return value ? [{ value, link }] : undefined;
      },
      openReference: parts.openReference,
      navigateReference: parts.navigateReference,
    }),
    text('interval', 'Interval', (row) => row.flux?.interval),
  ];
}

const text = (
  key: string,
  header: string,
  get: (row: CustomResourceGridRow) => string | undefined
) => createTextColumn(key, header, get, { sortable: false });

export function operatorColumns(
  family: Exclude<ResourceFamily, 'karpenter' | 'argocd'>,
  parts: Parts,
  clusterScoped = false
) {
  let columns: GridColumnDefinition<CustomResourceGridRow>[];
  switch (family) {
    case 'cert-manager':
      columns = [
        referenceColumn(parts, 'issuer', 'Issuer', (row) => row.certManager?.issuer),
        referenceColumn(parts, 'secret', 'Secret', (row) => row.certManager?.secret),
        text('expires', 'Expires', (row) =>
          row.certManager?.notAfter ? formatFullDate(row.certManager.notAfter) : undefined
        ),
      ];
      if (clusterScoped) {
        columns = [
          text('issuerType', 'Type', (row) => row.certManager?.issuerType),
          text('server', 'Server', (row) => row.certManager?.server),
        ];
      }
      break;
    case 'external-secrets':
      columns = [
        text('provider', 'Provider', (row) => row.externalSecrets?.provider),
        referenceColumn(
          parts,
          'store',
          'Store',
          (row) => row.externalSecrets?.store,
          (row) => row.externalSecrets?.storeName
        ),
        referenceColumn(
          parts,
          'target',
          'Target Secret',
          (row) => row.externalSecrets?.target,
          (row) => row.externalSecrets?.targetName
        ),
        text('refreshInterval', 'Refresh', (row) => row.externalSecrets?.refreshInterval),
      ];
      break;
    case 'flux':
      columns = fluxColumns(parts);
      break;
    default:
      columns = [
        text('endpoints', 'Endpoints', (row) => row.prometheus?.endpoints?.toString()),
        text('rules', 'Rules', (row) => row.prometheus?.rules?.toString()),
        text('version', 'Version', (row) => row.prometheus?.version),
        text('replicas', 'Replicas', (row) => row.prometheus?.replicas?.toString()),
      ];
  }
  return withAutoWidthColumns([
    ...parts.baseColumns.filter((column) => ['kind', 'name', 'status'].includes(column.key)),
    ...columns,
    ...parts.baseColumns.filter((column) => column.key === 'age'),
  ]);
}
