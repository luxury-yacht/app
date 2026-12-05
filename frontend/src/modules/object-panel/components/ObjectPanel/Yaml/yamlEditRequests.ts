/**
 * frontend/src/modules/object-panel/components/ObjectPanel/Yaml/yamlEditRequests.ts
 *
 * Edit YAML requests from object menus, keyed by the cluster-prefixed panelId
 * like helmValuesViewCache. A request is recorded only in the window that
 * shows the panel on its YAML tab (useObjectPanel opening it here,
 * ObjectPanelStateContext.showObjectPanelView for one already shown here or
 * asked for by another window); the YAML tab starts editing once it can and
 * spends the request. A panel floated before its tab spent the request takes
 * it to its new window (WorkspacePanelCoordinator). ObjectPanelStateContext
 * evicts the entry with the panel's other caches when the panel closes or
 * moves to another window.
 */

import { useEffect, useSyncExternalStore } from 'react';

const requests = new Set<string>();
const listeners = new Set<() => void>();

const notify = (): void => {
  listeners.forEach((listener) => {
    listener();
  });
};

const subscribe = (listener: () => void): (() => void) => {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
};

export const requestYamlEdit = (panelId: string): void => {
  requests.add(panelId);
  notify();
};

export const hasYamlEditRequest = (panelId: string): boolean => requests.has(panelId);

export const clearYamlEditRequest = (panelId: string): void => {
  if (requests.delete(panelId)) {
    notify();
  }
};

/** Test helper to drop pending requests between runs. */
export const resetYamlEditRequestsForTesting = (): void => {
  requests.clear();
};

interface YamlEditRequestState {
  panelId: string | null;
  /** The YAML tab is the one showing. */
  isActive: boolean;
  isEditing: boolean;
  canEdit: boolean;
  /** The object's YAML is shown, so the Edit button would be. */
  yamlShown: boolean;
  startEditing: () => void;
}

/**
 * Starts editing for a pending request once the tab shows the YAML and may
 * edit it, as the Edit button would. A request made while already editing is
 * spent without restarting the edit. One the tab cannot honor yet (permission
 * still being checked, YAML still loading) waits.
 */
export const useYamlEditRequest = ({
  panelId,
  isActive,
  isEditing,
  canEdit,
  yamlShown,
  startEditing,
}: YamlEditRequestState): void => {
  const requested = useSyncExternalStore(subscribe, () =>
    panelId ? requests.has(panelId) : false
  );

  useEffect(() => {
    if (!requested || !panelId || !isActive) {
      return;
    }
    if (isEditing) {
      clearYamlEditRequest(panelId);
      return;
    }
    if (canEdit && yamlShown) {
      clearYamlEditRequest(panelId);
      startEditing();
    }
  }, [requested, panelId, isActive, isEditing, canEdit, yamlShown, startEditing]);
};
