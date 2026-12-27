import {
  type PanelBlockReason,
  useWindowPanelGuard,
} from '@/core/panel-windows/panelLifecycleGuards';
import { useKubeconfig } from '@/modules/kubernetes/config/KubeconfigContext';
import { useObjectPanelState } from '@/modules/object-panel/contexts/ObjectPanelStateContext';
import { findYamlEditSession } from './yamlEditSession';
import { sanitizeYamlForSemanticCompare } from './yamlFieldPolicy';

interface YamlPanelGuardState {
  isEditing: boolean;
  isSaving: boolean;
  /** The draft holds edits Save would apply (hasUnsavedYamlEdits). */
  hasUnsavedEdits: boolean;
}

const normalizeYamlText = (value: string): string =>
  sanitizeYamlForSemanticCompare(value).replace(/\r\n/g, '\n').trimEnd();

/**
 * The draft differs from the YAML editing began from, ignoring the fields the
 * editable draft leaves out (status, managedFields, and other server-owned
 * fields). A change someone else makes to the live object is not an edit.
 */
export const hasUnsavedYamlEdits = (draftYaml: string, baselineYaml: string): boolean =>
  normalizeYamlText(draftYaml) !== normalizeYamlText(baselineYaml);

export const getYamlPanelBlockReason = ({
  isEditing,
  isSaving,
  hasUnsavedEdits,
}: YamlPanelGuardState): PanelBlockReason | null => {
  if (isSaving) {
    return 'mutation-in-flight';
  }
  if (isEditing && hasUnsavedEdits) {
    return 'unsaved-yaml';
  }
  return null;
};

/**
 * Blocks closing or moving any panel of this window that has an unsaved YAML
 * edit or a save running, including one whose YAML tab is not mounted because
 * another cluster is shown.
 */
export const useYamlPanelGuard = (): void => {
  const { managedClusterIds } = useKubeconfig();
  const { panelIdsForCluster, setObjectPanelActiveTab } = useObjectPanelState();
  useWindowPanelGuard((panelId) => {
    const session = findYamlEditSession(panelId);
    if (!session) {
      return null;
    }
    const { isEditing, isSaving, isMerging, draftYaml, editBaseline } = session.getState();
    const reason = getYamlPanelBlockReason({
      isEditing,
      isSaving: isSaving || isMerging,
      hasUnsavedEdits: isEditing && hasUnsavedYamlEdits(draftYaml, editBaseline?.yaml ?? ''),
    });
    if (!reason) {
      return null;
    }
    return {
      reason,
      focus: () => {
        const clusterId = managedClusterIds.find((id) => panelIdsForCluster(id).includes(panelId));
        if (clusterId) {
          setObjectPanelActiveTab(clusterId, panelId, 'yaml');
        }
        window.requestAnimationFrame(() => session.focusEditor?.());
      },
    };
  });
};
