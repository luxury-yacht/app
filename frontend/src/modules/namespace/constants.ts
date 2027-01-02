/**
 * frontend/src/modules/namespace/constants.ts
 *
 * Module source for constants.
 * Defines constants related to Kubernetes namespaces.
 */
import type { NamespaceSummary } from '@/core/refresh/types';

export const ALL_NAMESPACES_SCOPE = 'namespace:all';
export const ALL_NAMESPACES_DISPLAY_NAME = 'All Namespaces';
export const ALL_NAMESPACES_RESOURCE_VERSION = 'synthetic-all';
export const ALL_NAMESPACES_DETAILS = 'Includes objects from every namespace';

export const isAllNamespaces = (value?: string | null): boolean => value === ALL_NAMESPACES_SCOPE;

// A RoleBinding can grant access to resources inside a namespace even when
// the identity cannot GET the cluster-scoped Namespace object.
export const canNavigateNamespace = ({ scopeStatus }: Pick<NamespaceSummary, 'scopeStatus'>) =>
  scopeStatus !== 'not-found';
