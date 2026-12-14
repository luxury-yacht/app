/**
 * Canonical metadata for the global, cluster, and namespace views exposed by the app shell.
 *
 * Keep this module React-free: refresh infrastructure, persistence boundaries,
 * and UI navigation all consume the same vocabulary.
 */

import type { RefreshDomain } from '@/core/refresh/types';
import type { ResourceFamily } from './resourceFamilies';

export type ViewScope = 'global' | 'cluster' | 'namespace';

interface ViewDescriptor<Scope extends ViewScope, Id extends string> {
  readonly scope: Scope;
  readonly id: Id;
  readonly label: string;
  readonly description: string;
  readonly keywords: readonly string[];
  readonly supportsAllNamespaces?: boolean;
  readonly resourceFamily?: ResourceFamily;
  /**
   * The refresh domain whose table the view lists. Navigation sends an object to
   * the view that lists its kind's list domain (shared/kinds/kindFacets).
   */
  readonly listDomain?: RefreshDomain;
}

// Global views compare data across the app's open clusters. Presentation scope
// is independent from the stable route ids used by dispatch and persistence.
export const GLOBAL_VIEW_DESCRIPTORS = [
  {
    scope: 'global',
    id: 'fleet',
    label: 'Clusters',
    description: 'Compare health, capacity, and metrics across open clusters',
    keywords: ['fleet', 'clusters', 'global', 'compare', 'health', 'capacity', 'metrics'],
  },
  {
    scope: 'global',
    id: 'global-namespaces',
    label: 'Namespaces',
    description:
      'Compare namespace health, workloads, events, utilization, and quotas across open clusters',
    keywords: ['global-namespaces', 'namespaces', 'global', 'clusters', 'compare', 'health'],
  },
] as const satisfies readonly ViewDescriptor<'global', string>[];

const EXTENSIONS_GROUP = { id: 'extensions', label: 'Extensions' } as const;

// Each scope's sidebar groups. The sidebar draws a group where its first view
// falls in the scope's descriptor order; 'primary' views sit outside any group.
export const SIDEBAR_VIEW_GROUPS = {
  cluster: [{ id: 'cost', label: 'Cost' }, EXTENSIONS_GROUP],
  namespace: [EXTENSIONS_GROUP],
} as const;

export type SidebarGroupScope = keyof typeof SIDEBAR_VIEW_GROUPS;
export type SidebarViewGroupId<Scope extends SidebarGroupScope = SidebarGroupScope> =
  (typeof SIDEBAR_VIEW_GROUPS)[Scope][number]['id'];

interface GroupedViewDefinition<Scope extends SidebarGroupScope>
  extends ViewDescriptor<Scope, string> {
  readonly sidebarGroup: 'primary' | SidebarViewGroupId<Scope>;
  /** A shorter name for the sidebar, where the view's group already says what it is. */
  readonly sidebarLabel?: string;
}

// The cluster sidebar's headed sections, in order. Overview leads the first.
export const CLUSTER_SIDEBAR_SECTIONS = [
  { id: 'insights', label: 'Insights' },
  { id: 'cluster', label: 'Cluster' },
] as const;

export type ClusterSidebarSectionId = (typeof CLUSTER_SIDEBAR_SECTIONS)[number]['id'];

interface ClusterViewDefinition extends GroupedViewDefinition<'cluster'> {
  // Every view in a sidebar group shares the group's section.
  readonly sidebarSection: ClusterSidebarSectionId;
}

export const CLUSTER_VIEW_DESCRIPTORS = [
  {
    scope: 'cluster',
    sidebarGroup: 'primary',
    sidebarSection: 'insights',
    id: 'attention',
    label: 'Attention',
    description: 'Review cluster objects that currently need operator attention',
    keywords: ['attention', 'cluster', 'health', 'failures', 'warnings', 'restarts', 'unready'],
  },
  {
    scope: 'cluster',
    sidebarGroup: 'primary',
    sidebarSection: 'insights',
    id: 'best-practices',
    label: 'Best Practices',
    description:
      'Review workloads whose spec misses security, reliability or resource best practices',
    keywords: [
      'best practices',
      'security',
      'pod security',
      'reliability',
      'resources',
      'requests',
      'limits',
      'privileged',
    ],
  },
  {
    scope: 'cluster',
    sidebarGroup: 'primary',
    sidebarSection: 'insights',
    id: 'api-resources',
    // CustomResourceDefinitions are listed here, as the custom kinds they define.
    listDomain: 'cluster-api-resources',
    label: 'API Resources',
    description: 'View every kind the cluster serves, built-in and custom, with its schema',
    keywords: ['api', 'resources', 'kinds', 'crds', 'definitions', 'explain', 'schema'],
  },
  {
    scope: 'cluster',
    sidebarGroup: 'primary',
    sidebarSection: 'insights',
    id: 'identities',
    label: 'Identities',
    description: 'View users and groups referenced by RBAC bindings',
    keywords: ['identities', 'users', 'groups', 'access', 'subjects'],
  },
  {
    scope: 'cluster',
    sidebarGroup: 'cost',
    sidebarSection: 'insights',
    id: 'cost-nodes',
    label: 'Node Cost',
    sidebarLabel: 'Nodes',
    description: 'Estimate the compute cost of each priced node',
    keywords: ['cost', 'pricing', 'aws', 'azure', 'compute', 'nodes'],
  },
  {
    scope: 'cluster',
    sidebarGroup: 'cost',
    sidebarSection: 'insights',
    id: 'cost-namespaces',
    label: 'Namespace Cost',
    sidebarLabel: 'Namespaces',
    description: 'Estimate compute cost by namespace',
    keywords: ['cost', 'pricing', 'aws', 'azure', 'compute', 'allocation', 'namespaces'],
  },
  {
    scope: 'cluster',
    sidebarGroup: 'cost',
    sidebarSection: 'insights',
    id: 'cost-workloads',
    label: 'Workload Cost',
    sidebarLabel: 'Workloads',
    description: 'Estimate compute cost by workload',
    keywords: ['cost', 'pricing', 'aws', 'azure', 'compute', 'allocation', 'workloads'],
  },
  {
    scope: 'cluster',
    sidebarGroup: 'cost',
    sidebarSection: 'insights',
    id: 'cost-pods',
    label: 'Pod Cost',
    sidebarLabel: 'Pods',
    description: 'Estimate compute cost by pod',
    keywords: ['cost', 'pricing', 'aws', 'azure', 'compute', 'allocation', 'pods'],
  },
  {
    scope: 'cluster',
    sidebarGroup: 'primary',
    sidebarSection: 'cluster',
    id: 'browse',
    label: 'Browse',
    description: 'Inspect the inventory of all catalogued Kubernetes objects',
    keywords: ['browse', 'inventory', 'cluster', 'catalog', 'objects'],
  },
  {
    scope: 'cluster',
    sidebarGroup: 'primary',
    sidebarSection: 'cluster',
    id: 'events',
    listDomain: 'cluster-events',
    label: 'Events',
    description: 'Review cluster events associated with recent changes and operations',
    keywords: ['events', 'change', 'changes', 'cluster', 'logs', 'history'],
  },
  {
    scope: 'cluster',
    sidebarGroup: 'primary',
    sidebarSection: 'cluster',
    id: 'config',
    listDomain: 'cluster-config',
    label: 'Config',
    description: 'View cluster configuration resources',
    keywords: ['config', 'cluster', 'ingress', 'classes'],
  },
  {
    scope: 'cluster',
    sidebarGroup: 'primary',
    sidebarSection: 'cluster',
    id: 'namespaces',
    listDomain: 'namespaces',
    label: 'Namespaces',
    description: 'Compare health, workloads, events, utilization, and quotas across namespaces',
    keywords: ['namespaces', 'cluster', 'health', 'workloads', 'events', 'utilization', 'quotas'],
  },
  {
    scope: 'cluster',
    sidebarGroup: 'primary',
    sidebarSection: 'cluster',
    id: 'nodes',
    listDomain: 'nodes',
    label: 'Nodes',
    description: 'Inspect node health, scheduling, and capacity',
    keywords: ['nodes', 'capacity', 'cluster', 'servers', 'machines'],
  },
  {
    scope: 'cluster',
    sidebarGroup: 'primary',
    sidebarSection: 'cluster',
    id: 'rbac',
    listDomain: 'cluster-rbac',
    label: 'RBAC',
    description: 'View cluster RBAC resources',
    keywords: ['rbac', 'cluster', 'security', 'roles', 'bindings', 'admission'],
  },
  {
    scope: 'cluster',
    sidebarGroup: 'primary',
    sidebarSection: 'cluster',
    id: 'storage',
    listDomain: 'cluster-storage',
    label: 'Storage',
    description: 'View persistent volumes and storage classes',
    keywords: ['storage', 'cluster', 'volumes', 'pvs', 'persistent', 'classes'],
  },
  {
    scope: 'cluster',
    sidebarGroup: 'extensions',
    sidebarSection: 'cluster',
    id: 'custom',
    label: 'Custom Resources',
    description: 'View cluster-scoped custom resources',
    keywords: ['custom', 'cluster', 'custom resources', 'crs'],
  },
  {
    scope: 'cluster',
    sidebarGroup: 'extensions',
    sidebarSection: 'cluster',
    id: 'cert-manager',
    resourceFamily: 'cert-manager',
    label: 'Cert Manager',
    description: 'View cert-manager resources',
    keywords: ['cert-manager', 'certificates', 'issuers'],
  },
  {
    scope: 'cluster',
    sidebarGroup: 'extensions',
    sidebarSection: 'cluster',
    id: 'external-secrets',
    resourceFamily: 'external-secrets',
    label: 'External Secrets',
    description: 'View External Secrets resources',
    keywords: ['external-secrets', 'external secrets', 'secret stores'],
  },
  {
    scope: 'cluster',
    sidebarGroup: 'extensions',
    sidebarSection: 'cluster',
    id: 'karpenter',
    resourceFamily: 'karpenter',
    label: 'Karpenter',
    description: 'View Karpenter node pools, node claims, and provider node classes',
    keywords: [
      'karpenter',
      'nodepools',
      'nodeclaims',
      'nodeclasses',
      'provisioners',
      'nodeoverlays',
    ],
  },
] as const satisfies readonly ClusterViewDefinition[];

export const NAMESPACE_VIEW_DESCRIPTORS = [
  {
    scope: 'namespace',
    sidebarGroup: 'primary',
    id: 'browse',
    supportsAllNamespaces: true,
    label: 'Browse',
    description: 'Inspect the inventory of catalogued Kubernetes objects in this namespace',
    keywords: ['browse', 'inventory', 'namespace', 'catalog', 'objects'],
  },
  {
    scope: 'namespace',
    sidebarGroup: 'primary',
    id: 'events',
    listDomain: 'namespace-events',
    supportsAllNamespaces: true,
    label: 'Events',
    description: 'Review namespace events associated with recent changes and operations',
    keywords: ['events', 'change', 'changes', 'namespace', 'logs', 'history'],
  },
  {
    scope: 'namespace',
    sidebarGroup: 'primary',
    id: 'map',
    supportsAllNamespaces: false,
    label: 'Map',
    description: 'Map relationships between objects in this namespace',
    keywords: ['map', 'namespace', 'topology', 'relationships', 'objects'],
  },
  {
    scope: 'namespace',
    sidebarGroup: 'primary',
    id: 'workloads',
    listDomain: 'namespace-workloads',
    supportsAllNamespaces: true,
    label: 'Workloads',
    description: 'View deployments, statefulsets, daemonsets, jobs, and pods',
    keywords: [
      'workloads',
      'namespace',
      'deployments',
      'statefulsets',
      'daemonsets',
      'cronjobs',
      'jobs',
      'pods',
    ],
  },
  {
    scope: 'namespace',
    sidebarGroup: 'primary',
    id: 'pods',
    listDomain: 'pods',
    supportsAllNamespaces: true,
    label: 'Pods',
    description: 'View and filter pods by namespace, owner, and node',
    keywords: ['pods', 'namespace', 'containers', 'owner', 'node'],
    // The pods table holds its own query lease; manual refresh reaches it
    // through the orchestrator's pods-table views.
  },
  {
    scope: 'namespace',
    sidebarGroup: 'primary',
    id: 'autoscaling',
    listDomain: 'namespace-autoscaling',
    supportsAllNamespaces: true,
    label: 'Autoscaling',
    description: 'View horizontal pod autoscalers',
    keywords: ['autoscaling', 'namespace', 'hpa', 'scaling'],
  },
  {
    scope: 'namespace',
    sidebarGroup: 'primary',
    id: 'config',
    listDomain: 'namespace-config',
    supportsAllNamespaces: true,
    label: 'Config',
    description: 'View configmaps and secrets',
    keywords: ['config', 'namespace', 'configmaps', 'secrets'],
  },
  {
    scope: 'namespace',
    sidebarGroup: 'primary',
    id: 'network',
    listDomain: 'namespace-network',
    supportsAllNamespaces: true,
    label: 'Network',
    description: 'View services and ingresses',
    keywords: ['network', 'namespace', 'services', 'ingress'],
  },
  {
    scope: 'namespace',
    sidebarGroup: 'primary',
    id: 'quotas',
    listDomain: 'namespace-quotas',
    supportsAllNamespaces: true,
    label: 'Quotas',
    description: 'View resource quotas and limits',
    keywords: ['quotas', 'namespace', 'limits', 'resources'],
  },
  {
    scope: 'namespace',
    sidebarGroup: 'primary',
    id: 'rbac',
    listDomain: 'namespace-rbac',
    supportsAllNamespaces: true,
    label: 'RBAC',
    description: 'View roles and bindings',
    keywords: ['rbac', 'namespace', 'security', 'roles', 'bindings'],
  },
  {
    scope: 'namespace',
    sidebarGroup: 'primary',
    id: 'storage',
    listDomain: 'namespace-storage',
    supportsAllNamespaces: true,
    label: 'Storage',
    description: 'View persistent volume claims',
    keywords: ['storage', 'namespace', 'pvcs', 'claims'],
  },
  {
    scope: 'namespace',
    sidebarGroup: 'extensions',
    id: 'custom',
    supportsAllNamespaces: true,
    label: 'Custom Resources',
    description: 'View custom resources',
    keywords: ['custom', 'namespace', 'resources', 'crs'],
  },
  {
    scope: 'namespace',
    sidebarGroup: 'extensions',
    id: 'argocd',
    resourceFamily: 'argocd',
    supportsAllNamespaces: true,
    label: 'Argo CD',
    description: 'View Argo CD applications, application sets, and projects',
    keywords: ['argocd', 'argo cd', 'gitops', 'applications', 'applicationsets', 'appprojects'],
  },
  {
    scope: 'namespace',
    sidebarGroup: 'extensions',
    id: 'cert-manager',
    resourceFamily: 'cert-manager',
    label: 'Cert Manager',
    description: 'View cert-manager resources',
    keywords: ['cert-manager', 'certificates', 'issuers'],
    supportsAllNamespaces: true,
  },
  {
    scope: 'namespace',
    sidebarGroup: 'extensions',
    id: 'external-secrets',
    resourceFamily: 'external-secrets',
    label: 'External Secrets',
    description: 'View External Secrets resources',
    keywords: ['external-secrets', 'external secrets', 'secret stores'],
    supportsAllNamespaces: true,
  },
  {
    scope: 'namespace',
    sidebarGroup: 'extensions',
    id: 'flux',
    resourceFamily: 'flux',
    label: 'Flux',
    description: 'View Flux Kustomizations, Helm releases, and sources',
    keywords: ['flux', 'fluxcd', 'gitops', 'kustomizations', 'helmreleases', 'gitrepositories'],
    supportsAllNamespaces: true,
  },
  {
    scope: 'namespace',
    sidebarGroup: 'extensions',
    id: 'helm',
    listDomain: 'namespace-helm',
    supportsAllNamespaces: true,
    label: 'Helm',
    description: 'View Helm releases',
    keywords: ['helm', 'namespace', 'charts', 'releases'],
  },
  {
    scope: 'namespace',
    sidebarGroup: 'extensions',
    id: 'prometheus',
    resourceFamily: 'prometheus',
    label: 'Prometheus Operator',
    description: 'View Prometheus Operator resources',
    keywords: ['prometheus', 'prometheus operator', 'monitors', 'rules', 'alertmanager'],
    supportsAllNamespaces: true,
  },
] as const satisfies readonly GroupedViewDefinition<'namespace'>[];

export type ClusterViewDescriptor = (typeof CLUSTER_VIEW_DESCRIPTORS)[number];
export type GlobalViewDescriptor = (typeof GLOBAL_VIEW_DESCRIPTORS)[number];
export type NamespaceViewDescriptor = (typeof NAMESPACE_VIEW_DESCRIPTORS)[number];
export type GlobalViewType = GlobalViewDescriptor['id'];
export type ClusterViewType = ClusterViewDescriptor['id'];
export type NamespaceViewType = NamespaceViewDescriptor['id'];
export type RegisteredViewDescriptor =
  | GlobalViewDescriptor
  | ClusterViewDescriptor
  | NamespaceViewDescriptor;

export const getViewDescriptor = (
  scope: ViewScope,
  id: string
): RegisteredViewDescriptor | undefined => {
  let descriptors: readonly RegisteredViewDescriptor[];

  if (scope === 'global') {
    descriptors = GLOBAL_VIEW_DESCRIPTORS;
  } else if (scope === 'cluster') {
    descriptors = CLUSTER_VIEW_DESCRIPTORS;
  } else {
    descriptors = NAMESPACE_VIEW_DESCRIPTORS;
  }

  return descriptors.find((descriptor) => descriptor.id === id);
};
