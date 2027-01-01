import { useScopedRefreshDomainLifecycle } from '@core/data-access';
import { useRefreshScopedDomain } from '@core/refresh';
import { buildRefreshScope, CLUSTER_SELECTOR } from '@core/refresh/scopeSelector';
import { useKubeconfig } from '@modules/kubernetes/config/KubeconfigContext';
import { useClusterWorkspaceVisible } from '@/core/contexts/ViewStateContext';
import { CLUSTER_VIEW_DESCRIPTORS, NAMESPACE_VIEW_DESCRIPTORS } from './viewRegistry';

// A single catalog row carries all discovered APIs, including installations
// whose own resource tables are empty or denied.
const discoveryScope = (clusterId: string | null | undefined) =>
  clusterId
    ? buildRefreshScope('catalog', { clusterId, selector: CLUSTER_SELECTOR, query: 'limit=1' })
    : '';

// The layout owns one foreground read even when its sidebar and command
// palette mount at different times.
export function useResourceViewDiscovery() {
  const { initialClusterSelection, selectedClusterId } = useKubeconfig();
  const clusterVisible = useClusterWorkspaceVisible();
  useScopedRefreshDomainLifecycle({
    domain: 'catalog',
    scope: discoveryScope(selectedClusterId),
    enabled: clusterVisible && Boolean(selectedClusterId),
    preserveState: true,
    fetchOnEnable: initialClusterSelection ? 'startup' : 'foreground',
  });
}

function useDiscoveredResourceFamilies(clusterId: string | null | undefined) {
  const { data: payload } = useRefreshScopedDomain('catalog', discoveryScope(clusterId));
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
