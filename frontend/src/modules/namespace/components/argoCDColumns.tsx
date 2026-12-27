import type {
  CustomResourceGridRow,
  useCustomResourceGridParts,
} from '@modules/browse/components/CustomResourceGridView';
import {
  createStatusChipColumn,
  createTextColumn,
  withAutoWidthColumns,
} from '@shared/components/tables/columnFactories';

// Whether Argo CD syncs an Application on its own, shown like the Details tab's Automated Sync
// chip: green when enabled, informational when not. Other Argo CD kinds have no sync policy.
const autoSyncStatus = (autoSync?: boolean): { value?: string; presentation?: string } => {
  if (autoSync === undefined) {
    return {};
  }
  return autoSync ? { value: 'Enabled', presentation: 'ready' } : { value: 'Disabled' };
};

export function argoCDColumns(
  parts: Pick<ReturnType<typeof useCustomResourceGridParts>, 'baseColumns'>
) {
  return withAutoWidthColumns([
    ...parts.baseColumns.filter((column) => column.key === 'kind' || column.key === 'name'),
    // Health and sync status are separate signals (a synced Application can still be degraded),
    // so each gets its own chip. An ApplicationSet reports only health and an AppProject neither;
    // what is missing shows the empty placeholder. The sync column keeps its key so saved column settings still apply.
    createStatusChipColumn<CustomResourceGridRow>(
      'health',
      'Health',
      (row) => ({ value: row.argoCD?.health, presentation: row.argoCD?.healthPresentation }),
      { sortable: false }
    ),
    createStatusChipColumn<CustomResourceGridRow>(
      'sync',
      'Status',
      (row) => ({ value: row.argoCD?.sync, presentation: row.argoCD?.syncPresentation }),
      { sortable: false }
    ),
    createStatusChipColumn<CustomResourceGridRow>(
      'autoSync',
      'Auto Sync',
      (row) => autoSyncStatus(row.argoCD?.autoSync),
      { sortable: false }
    ),
    createTextColumn<CustomResourceGridRow>('project', 'Project', (row) => row.argoCD?.project, {
      sortable: false,
    }),
    createTextColumn<CustomResourceGridRow>(
      'destination',
      'Destination',
      (row) => row.argoCD?.destination,
      { sortable: false }
    ),
    createTextColumn<CustomResourceGridRow>(
      'destinationNamespace',
      'Target Namespace',
      (row) => row.argoCD?.destinationNamespace,
      { sortable: false }
    ),
    ...parts.baseColumns.filter((column) => column.key === 'age'),
  ]);
}
