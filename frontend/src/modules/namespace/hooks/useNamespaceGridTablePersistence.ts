// Namespace Browse and custom tables use their default sort until the
// active scope has a saved sort. Only persistence owns changes and resets.
import type { SortConfig } from '@hooks/useTableSort';
import { useKubeconfig } from '@modules/kubernetes/config/KubeconfigContext';
import { ALL_NAMESPACES_SCOPE } from '@modules/namespace/constants';
import type {
  ResourceGridPersistence,
  ResourceGridTableRow,
} from '@modules/resource-grid/resourceGridTableTypes';
import type { GridColumnDefinition } from '@shared/components/tables/GridTable.types';
import type { GridTableFilterPersistenceOptions } from '@shared/components/tables/persistence/gridTablePersistence';
import { useGridTablePersistence } from '@shared/components/tables/persistence/useGridTablePersistence';
import { useMemo } from 'react';

export interface NamespaceGridTablePersistenceParams<T> {
  viewId: string;
  namespace: string;
  columns: GridColumnDefinition<T>[];
  defaultSort?: SortConfig;
  filterOptions?: GridTableFilterPersistenceOptions;
  pageSizeOptions?: readonly number[];
  enabled?: boolean;
}

export function useNamespaceGridTablePersistence<T extends ResourceGridTableRow>({
  viewId,
  namespace,
  columns,
  defaultSort = { key: '', direction: null },
  filterOptions,
  pageSizeOptions,
  enabled = true,
}: NamespaceGridTablePersistenceParams<T>): ResourceGridPersistence<T> {
  const { selectedClusterId } = useKubeconfig();
  const isNamespaceScoped = namespace !== ALL_NAMESPACES_SCOPE;
  const state = useGridTablePersistence<T>({
    viewId,
    clusterIdentity: selectedClusterId,
    namespace,
    isNamespaceScoped,
    columns,
    filterOptions,
    pageSizeOptions,
    enabled,
    shareNamespaceFilter: !isNamespaceScoped,
  });

  const { key, direction } = defaultSort;
  return useMemo(
    () => ({ ...state, sortConfig: state.sortConfig ?? { key, direction } }),
    [state, key, direction]
  );
}
