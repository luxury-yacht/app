import {
  type ApiResourcePanelRef,
  buildPanelTarget,
  type IdentityPanelRef,
  isNonObjectPanelRef,
  type PanelTarget,
  panelTargetFromSnapshot,
  panelTargetId,
} from '../panelTarget';
/**
 * frontend/src/modules/object-panel/hooks/useObjectPanel.ts
 *
 * Combines dockable panel UI state with object panel business logic from context.
 * Supports the multi-panel model: each object opens as its own tab.
 *
 * Also provides CurrentObjectPanelContext so child components inside an ObjectPanel
 * instance can access the correct objectData for their specific panel.
 */

import { useKubeconfig } from '@modules/kubernetes/config/KubeconfigContext';
import type { ViewType } from '@modules/object-panel/components/ObjectPanel/types';
import { requestYamlEdit } from '@modules/object-panel/components/ObjectPanel/Yaml/yamlEditRequests';
import { useObjectPanelState } from '@modules/object-panel/contexts/ObjectPanelStateContext';
import type { ObjectPanelRef } from '@modules/object-panel/objectPanelRef';
import { assertObjectRefHasRequiredIdentity } from '@shared/utils/objectIdentity';
import { useDockablePanelContext } from '@ui/dockable';
import { getGroupForPanel } from '@ui/dockable/tabGroupState';
import { createContext, useCallback, useContext, useEffect, useRef } from 'react';
import type { panelwindow } from '@/core/backend-api/models';
import { getWindowIdentity } from '@/core/desktop-runtime';
import { requestPanelView } from '@/core/panel-windows';
import { usePanelWindowRole } from '@/core/panel-windows/PanelWindowRoleContext';
import { objectPanelTabSnapshot } from '@/core/panel-windows/tabTransfer';
import { usePanelWorkspaceOpen } from '@/core/panel-windows/WorkspacePanelSync';
import { getPreference } from '@/core/settings/appPreferences';
import type { KubernetesObjectReference } from '@/types/view-state';
import { errorHandler, reportOperationalError } from '@/utils/errorHandler';

export type OpenWithObjectOptions =
  | {
      /**
       * Sub-tab to activate after the panel opens. Used by callers like
       * the workloads "Map" right-click action that want to land on
       * a specific tab instead of Details.
       */
      initialTab?: ViewType;
      editYaml?: never;
    }
  | {
      initialTab: 'yaml';
      /** Edit YAML from object menus: the YAML tab starts editing once it can. */
      editYaml: true;
    };

/** The view an open asks for, in the form a panel shown elsewhere receives it. */
const panelViewRequest = (options?: OpenWithObjectOptions): panelwindow.PanelViewRequest | null =>
  options?.initialTab ? { view: options.initialTab, editYaml: options.editYaml } : null;

// ---------------------------------------------------------------------------
// CurrentObjectPanelContext
// ---------------------------------------------------------------------------

/**
 * Per-instance context provided by each ObjectPanel so its children
 * (e.g., Overview components) can access the correct objectData
 * without relying on a single global selected object.
 */
interface CurrentObjectPanelContextValue {
  objectData: ObjectPanelRef | null;
  panelId: string | null;
  // Object creation time (RFC3339 UTC) for the current object. The shared
  // ResourceHeader formats it into Age for every kind. Empty/absent when the
  // backend can't determine it.
  creationTimestamp?: string | null;
  // Relative "last modified" time for the current object (managedFields-derived,
  // same format as Age). Empty/absent when the backend can't determine it.
  lastModified?: string | null;
}

export const CurrentObjectPanelContext = createContext<CurrentObjectPanelContextValue>({
  objectData: null,
  panelId: null,
  creationTimestamp: null,
  lastModified: null,
});

// Read the current panel's object data. Only meaningful inside a <ObjectPanel> tree.
export const useCurrentObjectPanel = () => useContext(CurrentObjectPanelContext);

// ---------------------------------------------------------------------------
// useObjectPanel
// ---------------------------------------------------------------------------

/**
 * Hook for controlling the object panel system.
 * In the multi-panel model, this hook provides:
 * - openWithObject: opens a new tab (or activates existing) for a given object
 * - close: closes the current panel (when used inside an ObjectPanel)
 * - objectData: the object for the current panel context (when inside an ObjectPanel)
 * - openPanels: all open panels from context
 */
export function useObjectPanel() {
  const openSharedPanel = usePanelWorkspaceOpen();
  const {
    showObjectPanel,
    openPanels,
    onRowClick,
    closePanel,
    onCloseObjectPanel,
    hydrateClusterMeta,
    setObjectPanelActiveTab,
    showObjectPanelView,
    getOwnedPanel,
  } = useObjectPanelState();
  const { selectedClusterId, selectedKubeconfigs, getClusterMeta, setActiveKubeconfig } =
    useKubeconfig();
  const { tabGroups, focusPanel, requestGroupMove } = useDockablePanelContext();
  const panelWindowRole = usePanelWindowRole();

  // Per-instance object data (only set when called inside an ObjectPanel tree).
  const {
    objectData,
    panelId: currentPanelId,
    creationTimestamp,
    lastModified,
  } = useCurrentObjectPanel();
  const pendingFloatPanelIdRef = useRef<string | null>(null);

  useEffect(() => {
    const panelId = pendingFloatPanelIdRef.current;
    if (!panelId) {
      return;
    }
    const groupKey = getGroupForPanel(tabGroups, panelId);
    if (!groupKey || !requestGroupMove?.(groupKey, 'floating')) {
      return;
    }
    pendingFloatPanelIdRef.current = null;
  }, [requestGroupMove, tabGroups]);

  const openClusterSelection = useCallback(
    (clusterId: string) =>
      selectedKubeconfigs.find((selection) => getClusterMeta(selection).id === clusterId),
    [selectedKubeconfigs, getClusterMeta]
  );

  // An object panel opens only for a cluster this window shows; openTarget
  // checks before claiming the panel. A cluster closed while the claim was in
  // flight mounts nothing.
  const activateObjectCluster = useCallback(
    (clusterId: string): boolean => {
      if (clusterId === selectedClusterId) {
        return true;
      }
      const targetSelection = openClusterSelection(clusterId);
      if (!targetSelection) {
        return false;
      }
      setActiveKubeconfig(targetSelection);
      return true;
    },
    [selectedClusterId, openClusterSelection, setActiveKubeconfig]
  );

  // A panel already open takes the requested view where it is shown: here, or
  // in the window the directory just focused it in.
  const showRequestedView = useCallback(
    (clusterId: string, panelId: string, shownHere: boolean, options?: OpenWithObjectOptions) => {
      const request = panelViewRequest(options);
      if (!request) {
        return;
      }
      if (shownHere) {
        showObjectPanelView(clusterId, panelId, request);
        return;
      }
      void requestPanelView(getWindowIdentity(), clusterId, panelId, request).catch((error) =>
        reportOperationalError(error, {
          source: 'useObjectPanel',
          action: 'request-panel-view',
          clusterId,
        })
      );
    },
    [showObjectPanelView]
  );

  const mountSharedPanel = useCallback(
    (
      tab: panelwindow.TabSnapshot,
      enriched: PanelTarget,
      shouldAutoFloat: boolean,
      options?: OpenWithObjectOptions
    ) => {
      const panelId = panelTargetId(enriched);
      const restored = panelTargetFromSnapshot(tab);
      if (!activateObjectCluster(restored.clusterId)) {
        return;
      }
      if (options?.editYaml) {
        requestYamlEdit(panelId);
      }
      onRowClick(isNonObjectPanelRef(restored) ? restored : { ...enriched, ...tab.objectRef }, {
        pendingNativeOpen: shouldAutoFloat,
      });
      // Set the requested initial tab in the same React batch as the open so
      // the panel mounts on that tab instead of flashing Details first.
      setObjectPanelActiveTab(
        restored.clusterId,
        panelId,
        (options?.initialTab ?? tab.activeView) as ViewType
      );
      if (shouldAutoFloat) {
        pendingFloatPanelIdRef.current = panelId;
      }

      focusPanel(panelId, restored.clusterId);
    },
    [activateObjectCluster, onRowClick, setObjectPanelActiveTab, focusPanel]
  );

  const openTarget = useCallback(
    (enriched: PanelTarget, options?: OpenWithObjectOptions) => {
      if (enriched.clusterId !== selectedClusterId && !openClusterSelection(enriched.clusterId)) {
        errorHandler.warn("Open the object's cluster in this window to view it.", {
          title: 'Cluster not open',
          context: {
            source: 'useObjectPanel',
            action: 'open-object-panel',
            clusterId: enriched.clusterId,
          },
        });
        return;
      }
      const panelId = panelTargetId(enriched);
      const ownedPanel = getOwnedPanel(enriched.clusterId, panelId);
      const shouldAutoFloat =
        !panelWindowRole &&
        ownedPanel === null &&
        getPreference('defaultObjectPanelPosition') === 'floating';

      void openSharedPanel(
        objectPanelTabSnapshot(panelId, enriched, options?.initialTab ?? 'details')
      )
        .then((result) => {
          if (!result) {
            return;
          }
          if (!result.render) {
            showRequestedView(
              enriched.clusterId,
              result.panel.tab.panelId,
              ownedPanel !== null,
              options
            );
            return;
          }

          mountSharedPanel(result.panel.tab, enriched, shouldAutoFloat, options);
        })
        .catch((error) =>
          reportOperationalError(error, {
            source: 'useObjectPanel',
            action: 'open-shared-cluster-panel',
            clusterId: enriched.clusterId,
          })
        );
    },
    [
      selectedClusterId,
      openClusterSelection,
      getOwnedPanel,
      panelWindowRole,
      showRequestedView,
      mountSharedPanel,
      openSharedPanel,
    ]
  );

  const openWithObject = useCallback(
    (obj: KubernetesObjectReference, options?: OpenWithObjectOptions) => {
      const enriched = hydrateClusterMeta(obj);
      assertObjectRefHasRequiredIdentity(enriched);
      openTarget(buildPanelTarget(enriched), options);
    },
    [hydrateClusterMeta, openTarget]
  );

  const openWithIdentity = useCallback(
    (ref: IdentityPanelRef) => {
      openTarget(buildPanelTarget(ref));
    },
    [openTarget]
  );

  // Opens the panel that describes a kind (not an object of that kind).
  const openWithApiResource = useCallback(
    (ref: ApiResourcePanelRef, options?: OpenWithObjectOptions) => {
      openTarget(buildPanelTarget(ref), options);
    },
    [openTarget]
  );

  const close = useCallback(() => {
    if (currentPanelId && objectData?.clusterId) {
      // Close just this panel.
      closePanel(objectData.clusterId, currentPanelId);
    } else {
      // No panel context -- close all panels (legacy behavior).
      onCloseObjectPanel();
    }
  }, [currentPanelId, objectData?.clusterId, closePanel, onCloseObjectPanel]);

  return {
    // Object data for the current panel instance (null outside an ObjectPanel tree).
    objectData,
    panelId: currentPanelId,
    // Object creation time (RFC3339 UTC) for the current object (when available);
    // the shared ResourceHeader formats it into Age.
    creationTimestamp,
    // Relative "last modified" time for the current object (when available).
    lastModified,
    // Whether any object panel is open.
    isOpen: showObjectPanel,
    // All open panels.
    openPanels,
    // Open or activate a tab for an object.
    openWithObject,
    openWithIdentity,
    openWithApiResource,
    // Close the current panel (or all panels if outside ObjectPanel tree).
    close,
  };
}
