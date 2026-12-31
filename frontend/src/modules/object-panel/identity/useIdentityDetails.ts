import { selectPayloadRows } from '@modules/resource-grid/typedResourceQueryScope';
import { useTypedResourceQuery } from '@modules/resource-grid/useTypedResourceQuery';
import { ALL_MULTISELECT_FILTER } from '@shared/components/dropdowns/multiSelectFilterSelection';
import { useMemo } from 'react';
import { CLUSTER_SELECTOR } from '@/core/refresh/scopeSelector';
import type { ClusterIdentitiesSnapshot, ClusterIdentity } from '@/core/refresh/types';
import type { IdentityPanelRef } from '../panelTarget';

export function useIdentityDetails(ref: IdentityPanelRef, enabled: boolean) {
  const filters = useMemo(
    () => ({
      search: '',
      includeMetadata: false,
      kinds: { mode: 'some' as const, values: [ref.kind] },
      namespaces: ALL_MULTISELECT_FILTER,
      clusters: ALL_MULTISELECT_FILTER,
    }),
    [ref.kind]
  );
  const predicates = useMemo(
    () => ({ identity: JSON.stringify([ref.clusterId, ref.kind, ref.name]) }),
    [ref.clusterId, ref.kind, ref.name]
  );
  return useTypedResourceQuery<ClusterIdentitiesSnapshot, ClusterIdentity>({
    enabled,
    clusterId: ref.clusterId,
    domain: 'cluster-identities',
    label: 'Identity details',
    baseSelector: CLUSTER_SELECTOR,
    filters,
    sortConfig: null,
    pageLimit: 1,
    predicates,
    selectRows: selectPayloadRows,
  });
}
