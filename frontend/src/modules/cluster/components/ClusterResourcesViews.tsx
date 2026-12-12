/**
 * frontend/src/modules/cluster/components/ClusterResourcesViews.tsx
 *
 * Component to display various cluster resource views based on the active tab.
 * Each view handles its own data, loading state, and error handling.
 */

import ClusterViewApiResources from '@modules/cluster/components/ClusterViewApiResources';
import ClusterViewAttention from '@modules/cluster/components/ClusterViewAttention';
import ClusterViewBestPractices from '@modules/cluster/components/ClusterViewBestPractices';
import ClusterViewConfig from '@modules/cluster/components/ClusterViewConfig';
import ClusterViewCost from '@modules/cluster/components/ClusterViewCost';
import ClusterViewCustom, {
  ClusterViewCertManager,
  ClusterViewExternalSecrets,
  ClusterViewKarpenter,
} from '@modules/cluster/components/ClusterViewCustom';
import ClusterViewEvents from '@modules/cluster/components/ClusterViewEvents';
import ClusterViewIdentities from '@modules/cluster/components/ClusterViewIdentities';
import ClusterViewNamespaces from '@modules/cluster/components/ClusterViewNamespaces';
import ClusterViewNodes from '@modules/cluster/components/ClusterViewNodes';
import ClusterViewRBAC from '@modules/cluster/components/ClusterViewRBAC';
import ClusterViewStorage from '@modules/cluster/components/ClusterViewStorage';
import type { ClusterViewType } from '@ui/navigation/types';
import React from 'react';
import type { RefreshFailure } from '@/core/refresh/refreshFailure';

interface ClusterResourcesViewsProps {
  // Each resource view is query-backed (sourced from its own typed query + replay
  // cache), so it needs only the per-view error (for the empty-state text) and, for
  // kind-filtered views, the available kinds. Custom is catalog-backed and also takes
  // its loading/loaded.
  nodesError?: RefreshFailure | null;

  configError?: RefreshFailure | null;

  customLoading?: boolean;
  customError?: RefreshFailure | null;
  customLoaded?: boolean;

  eventsError?: RefreshFailure | null;

  rbacError?: RefreshFailure | null;

  storageError?: RefreshFailure | null;

  // Tab control from parent
  activeTab?: ClusterViewType | null;
}

function ClusterResourcesViews({
  nodesError = null,
  configError = null,
  customLoading = false,
  customError = null,
  customLoaded = false,
  eventsError = null,
  rbacError = null,
  storageError = null,
  activeTab: controlledActiveTab,
}: Readonly<ClusterResourcesViewsProps>) {
  const activeTab = controlledActiveTab ?? null;

  // Render content based on active tab
  const renderTabContent = () => {
    if (!activeTab) {
      return null;
    }

    switch (activeTab) {
      case 'attention':
        return <ClusterViewAttention />;
      case 'best-practices':
        return <ClusterViewBestPractices />;
      case 'api-resources':
        return <ClusterViewApiResources />;
      case 'identities':
        return <ClusterViewIdentities />;
      case 'namespaces':
        return <ClusterViewNamespaces />;
      case 'nodes':
        return <ClusterViewNodes error={nodesError} />;
      case 'cost-nodes':
        return <ClusterViewCost breakdown="nodes" />;
      case 'cost-namespaces':
        return <ClusterViewCost breakdown="namespaces" />;
      case 'cost-workloads':
        return <ClusterViewCost breakdown="workloads" />;
      case 'cost-pods':
        return <ClusterViewCost breakdown="pods" />;
      case 'config':
        return <ClusterViewConfig error={configError} />;
      case 'cert-manager':
        return <ClusterViewCertManager />;
      case 'external-secrets':
        return <ClusterViewExternalSecrets />;
      case 'karpenter':
        return <ClusterViewKarpenter />;
      case 'custom':
        return (
          <ClusterViewCustom loading={customLoading} loaded={customLoaded} error={customError} />
        );
      case 'events':
        return <ClusterViewEvents error={eventsError} />;
      case 'rbac':
        return <ClusterViewRBAC error={rbacError} />;
      case 'storage':
        return <ClusterViewStorage error={storageError} />;
      default:
        return null;
    }
  };

  return <div className="view-content">{renderTabContent()}</div>;
}

export default React.memo(ClusterResourcesViews);
