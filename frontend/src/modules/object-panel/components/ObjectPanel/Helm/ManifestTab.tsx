/**
 * frontend/src/modules/object-panel/components/ObjectPanel/Helm/ManifestTab.tsx
 */

import ClusterDataPausedState from '@shared/components/ClusterDataPausedState';
import { ErrorSurface } from '@shared/components/errors/ErrorSurface';
import LoadingSpinner from '@shared/components/LoadingSpinner';
import { YamlEditor } from '@shared/components/yaml';
import type React from 'react';
import { useRefreshDomainHandle } from '@/core/data-access';
import { useObjectTabLoading } from '../hooks/useObjectTabLoading';
import '../Yaml/YamlTab.css';
import { failureMessage } from '@/core/refresh/refreshFailure';

interface ManifestTabProps {
  scope: string | null;
  isActive?: boolean;
}

const ManifestTab: React.FC<ManifestTabProps> = ({ scope, isActive = false }) => {
  const { state: snapshot } = useRefreshDomainHandle({
    domain: 'object-helm-manifest',
    scope,
    enabled: Boolean(isActive && scope),
    preserveState: true,
    fetchOnEnable: isActive && scope ? 'startup' : false,
  });

  const manifestContent = snapshot.data?.manifest ?? '';
  const { loading: manifestLoading, showPausedEmptyState: showPausedManifestState } =
    useObjectTabLoading(
      snapshot,
      snapshot.status === 'loading' ||
        snapshot.status === 'initialising' ||
        (snapshot.status === 'updating' && !manifestContent)
    );
  const manifestError = failureMessage(snapshot.error);

  if (manifestLoading) {
    return (
      <div className="object-panel-tab-content">
        <LoadingSpinner message="Loading manifest..." />
      </div>
    );
  }

  if (showPausedManifestState) {
    return (
      <div className="object-panel-tab-content">
        <div className="yaml-display-empty">
          <ClusterDataPausedState />
        </div>
      </div>
    );
  }

  if (manifestError) {
    return (
      <div className="object-panel-tab-content">
        <div className="yaml-display-error">
          <div className="error-message">
            Error loading manifest: <ErrorSurface kind="reported" message={manifestError} />
          </div>
        </div>
      </div>
    );
  }

  if (!manifestContent) {
    return (
      <div className="object-panel-tab-content">
        <div className="yaml-display-empty">
          <p>No manifest content available</p>
        </div>
      </div>
    );
  }

  return (
    <div className="object-panel-tab-content">
      <div className="yaml-display">
        <YamlEditor
          value={manifestContent}
          editable={false}
          active={isActive}
          shortcutLabel="Helm manifest search"
          shortcutPriority={20}
          ariaLabel="Helm manifest YAML"
        />
      </div>
    </div>
  );
};

export default ManifestTab;
