/**
 * frontend/src/shared/components/tables/persistence/gridTableViewRegistry.ts
 *
 * UI component for gridTableViewRegistry.
 * Handles rendering and interactions for the shared components.
 */

const VIEW_IDS = new Set<string>([
  'browse',
  'all-namespaces-browse',
  'cluster-nodes',
  'cluster-node-pods',
  'cluster-fleet',
  'global-namespaces',
  'cluster-attention',
  'cluster-best-practices',
  'cluster-identities',
  'cluster-api-resources',
  'cluster-cost-nodes',
  'cluster-cost-namespaces',
  'cluster-cost-workloads',
  'cluster-cost-pods',
  'cluster-namespaces',
  'cluster-rbac',
  'cluster-storage',
  'cluster-config',
  'cluster-events',
  'cluster-custom',
  'cluster-karpenter',
  'cluster-cert-manager',
  'cluster-external-secrets',
  'namespace-workloads',
  'namespace-pods',
  'namespace-workload-pods',
  'namespace-events',
  'namespace-network',
  'namespace-storage',
  'namespace-autoscaling',
  'namespace-quotas',
  'namespace-config',
  'namespace-custom',
  'namespace-argocd',
  'namespace-cert-manager',
  'namespace-external-secrets',
  'namespace-flux',
  'namespace-prometheus',
  'namespace-rbac',
  'namespace-helm',
  'namespace-browse',
  'object-panel-pods',
  'object-panel-jobs',
  'object-panel-identity-bindings',
  // Not a view: the per-cluster Namespaces selection that All Namespaces
  // tables share (useGridTablePersistence shareNamespaceFilter).
  'shared-namespace-filter',
]);

export const isRegisteredGridTableView = (viewId: string): boolean => VIEW_IDS.has(viewId);

export const registerGridTableView = (viewId: string): void => {
  const normalized = viewId?.trim();
  if (!normalized) {
    return;
  }
  VIEW_IDS.add(normalized);
};

export const listRegisteredGridTableViews = (): string[] => Array.from(VIEW_IDS);

export const resetGridTableViewRegistryForTests = (viewIds?: string[]): void => {
  VIEW_IDS.clear();
  (viewIds ?? []).forEach((id) => {
    VIEW_IDS.add(id);
  });
};
