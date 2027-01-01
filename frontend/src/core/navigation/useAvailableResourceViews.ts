import { useRefreshDomainHandle } from '@core/data-access';
import { buildRefreshScope, CLUSTER_SELECTOR } from '@core/refresh/scopeSelector';
import { useKubeconfig } from '@modules/kubernetes/config/KubeconfigContext';
import { CLUSTER_VIEW_DESCRIPTORS, NAMESPACE_VIEW_DESCRIPTORS } from './viewRegistry';

// Subscribe before any optional view is opened: availability describes discovered
// APIs, including installations whose resource tables are empty or denied. The
// catalog watch returns a single row plus the complete discovery metadata.
function useDiscoveredResourceFamilies(clusterId: string | null | undefined) {
  const { initialClusterSelection } = useKubeconfig();
  const { data: payload } = useRefreshDomainHandle({
    domain: 'catalog',
    scope: clusterId
      ? buildRefreshScope('catalog', { clusterId, selector: CLUSTER_SELECTOR, query: 'limit=1' })
      : '',
    enabled: Boolean(clusterId),
    preserveState: true,
    // A newly visible cluster may not have any discovery snapshot yet.
    // Read once on activation. The catalog stream still obeys auto-refresh.
    fetchOnEnable: initialClusterSelection ? 'startup' : 'foreground',
  });
  return clusterId && payload?.clusterId === clusterId ? payload?.resourceFamilies : undefined;
}

export function useAvailableClusterViews(clusterId: string | null | undefined) {
  const families = useDiscoveredResourceFamilies(clusterId);
  return CLUSTER_VIEW_DESCRIPTORS.filter(
    (view) => !('resourceFamily' in view) || families?.cluster?.includes(view.resourceFamily)
  );
}

export function useAvailableNamespaceViews(clusterId: string | null | undefined) {
  const families = useDiscoveredResourceFamilies(clusterId);
  return NAMESPACE_VIEW_DESCRIPTORS.filter(
    (view) => !('resourceFamily' in view) || families?.namespaced?.includes(view.resourceFamily)
  );
}
