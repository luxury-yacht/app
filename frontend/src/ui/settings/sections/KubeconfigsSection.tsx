/**
 * frontend/src/ui/settings/sections/KubeconfigsSection.tsx
 *
 * Kubeconfigs tab content: directories scanned for kubeconfig files.
 */

import { useKubeconfig } from '@modules/kubernetes/config/KubeconfigContext';
import { KubeconfigFolderIcon } from '@shared/components/icons/SettingsIcons';
import { CloseIcon, PlusIcon } from '@shared/components/icons/SharedIcons';
import { errorHandler } from '@utils/errorHandler';
import { useState } from 'react';
import { OpenKubeconfigSearchPathDialog, SetKubeconfigSearchPath } from '@/core/backend-api';
import { errorStatusOf } from '@/utils/errorStatus';

import { SettingRow } from './SettingsControls';

function KubeconfigsSection() {
  const {
    loadKubeconfigs,
    kubeconfigSearchPaths: kubeconfigPaths,
    kubeconfigsLoading,
  } = useKubeconfig();
  const kubeconfigPathsLoading = kubeconfigsLoading && kubeconfigPaths.length === 0;
  const [kubeconfigPathsSaving, setKubeconfigPathsSaving] = useState(false);
  const [kubeconfigPathsSelecting, setKubeconfigPathsSelecting] = useState(false);

  const setFolder = async (path: string, included: boolean) => {
    setKubeconfigPathsSaving(true);
    try {
      await SetKubeconfigSearchPath(path, included);
    } catch (error) {
      const action = included ? 'addKubeconfigPath' : 'removeKubeconfigPath';
      const status = errorStatusOf(error);
      errorHandler.handle(
        error,
        { action },
        status?.reason === 'Conflict' ? status.message : undefined
      );
    } finally {
      await loadKubeconfigs(true);
      setKubeconfigPathsSaving(false);
    }
  };

  const handleAddKubeconfigPath = async () => {
    setKubeconfigPathsSelecting(true);
    try {
      const selected = await OpenKubeconfigSearchPathDialog();
      if (selected) {
        await setFolder(selected, true);
      }
    } catch (error) {
      errorHandler.handle(error, { action: 'addKubeconfigPath' });
    } finally {
      setKubeconfigPathsSelecting(false);
    }
  };

  return (
    <div className="settings-panel">
      <h2 className="settings-panel-title">Kubeconfigs</h2>

      <div className="settings-subgroup-label">Search paths</div>
      <hr className="settings-subgroup-divider" />

      <SettingRow
        title="Directories"
        help={
          <>
            The list of directories that the app will scan for kubeconfig files. If you store
            kubeconfigs in a custom location, add it here.
          </>
        }
      >
        <div className="settings-items kubeconfig-path-list">
          {kubeconfigPathsLoading ? (
            <div className="setting-item kubeconfig-path-status">Loading kubeconfig paths...</div>
          ) : (
            <>
              {kubeconfigPaths.length === 0 && (
                <div className="setting-item kubeconfig-path-empty">No kubeconfig paths set.</div>
              )}
              {kubeconfigPaths.map((path, index) => {
                const canRemove = kubeconfigPaths.length > 1;
                return (
                  <div className="setting-item setting-item-surface kubeconfig-path-row" key={path}>
                    <span className="kubeconfig-path-icon" aria-hidden="true">
                      <KubeconfigFolderIcon width={16} height={16} />
                    </span>
                    <span className="kubeconfig-path-value">{path}</span>
                    {canRemove && (
                      <button
                        type="button"
                        className="kubeconfig-path-remove-button"
                        onClick={() => setFolder(path, false)}
                        disabled={kubeconfigPathsSaving || kubeconfigPathsSelecting}
                        aria-label={`Remove kubeconfig path ${index + 1}`}
                        title="Remove path"
                      >
                        <CloseIcon width={14} height={14} />
                      </button>
                    )}
                  </div>
                );
              })}
            </>
          )}
          <button
            type="button"
            className="button generic settings-add-button kubeconfig-path-add"
            onClick={handleAddKubeconfigPath}
            disabled={kubeconfigPathsSaving || kubeconfigPathsLoading || kubeconfigPathsSelecting}
          >
            <PlusIcon width={12} height={12} />
            Add path
          </button>
        </div>
      </SettingRow>
    </div>
  );
}

export default KubeconfigsSection;
