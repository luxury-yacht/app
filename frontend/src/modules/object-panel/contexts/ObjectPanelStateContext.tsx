import {
  buildPanelTarget,
  isNonObjectPanelRef,
  type NonObjectPanelRef,
  type PanelTarget,
  panelTargetFromSnapshot,
  panelTargetId,
  panelTargetSnapshot,
} from '../panelTarget';
/**
 * frontend/src/modules/object-panel/contexts/ObjectPanelStateContext.tsx
 *
 * Owns object-panel tab state across the app: open object refs, active tabs,
 * canonical panel IDs, and full cache eviction when a panel is closed.
 */

import { useKubeconfig } from '@modules/kubernetes/config/KubeconfigContext';
import { clearHelmValuesView } from '@modules/object-panel/components/ObjectPanel/Helm/helmValuesViewCache';
import { clearLogViewerPrefs } from '@modules/object-panel/components/ObjectPanel/Logs/logViewerPrefsCache';
import type { ViewType } from '@modules/object-panel/components/ObjectPanel/types';
import {
  clearYamlEditRequest,
  requestYamlEdit,
} from '@modules/object-panel/components/ObjectPanel/Yaml/yamlEditRequests';
import { clearYamlEditSession } from '@modules/object-panel/components/ObjectPanel/Yaml/yamlEditSession';
import { getObjectPanelScopeEvictions } from '@modules/object-panel/objectPanelRef';
import type React from 'react';
import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
} from 'react';
import type { panelwindow } from '@/core/backend-api/models';
import { resetRefreshDomain } from '@/core/data-access';
import { clearContainerLogsStreamScopeParams } from '@/core/refresh/streaming/containerLogsStreamScopeParams';
import type { KubernetesObjectReference } from '@/types/view-state';

export { objectPanelId } from '@modules/object-panel/objectPanelRef';

/**
 * Evict every scoped-domain entry that belongs to a single object panel.
 *
 * The object's refresh scopes live in the
 * global refresh store keyed by cluster-prefixed scope strings, so an
 * unmount alone does NOT free them — that's deliberate, so a transient
 * unmount caused by a cluster switch can render from cache on the way
 * back. The cache is freed when the user closes the panel or after the
 * panel commits to another native renderer.
 */
const evictPanelScopes = (ref: PanelTarget): void => {
  // Identity and kind panels own no per-object refresh scopes.
  if (isNonObjectPanelRef(ref)) {
    return;
  }
  getObjectPanelScopeEvictions(ref).forEach(({ domain, scope }) => {
    resetRefreshDomain(domain, scope);
    if (domain === 'container-logs') {
      clearContainerLogsStreamScopeParams(scope);
    }
  });
};

interface ObjectPanelState {
  // Map of panelId → objectRef for all open object panels
  openPanels: Map<string, PanelTarget>;
  // Map of panelId → which sub-tab (Details/YAML/Events/etc.) is active
  // for that panel. Lifted out of ObjectPanel's useReducer so the active
  // sub-tab survives cluster switches: ObjectPanel components unmount
  // when the cluster switches away (because openPanels is per-cluster
  // and AppLayout iterates the active cluster's slice), so any
  // useReducer state inside the panel is lost on remount. Persisting
  // the activeTab here means switching back restores the same sub-tab.
  activeTabs: Map<string, ViewType>;
  pendingNativeOpenPanelIds: Set<string>;
}

// Placement and removal always update a detached copy of all panel indexes.
const copyPanelState = (state: ObjectPanelState): ObjectPanelState => ({
  openPanels: new Map(state.openPanels),
  activeTabs: new Map(state.activeTabs),
  pendingNativeOpenPanelIds: new Set(state.pendingNativeOpenPanelIds),
});

// Only call on a detached state: callers publish once after inserting a panel or group.
const putOwnedPanel = (
  state: ObjectPanelState,
  panelId: string,
  objectRef: PanelTarget,
  activeView: ViewType
): void => {
  state.openPanels.set(panelId, objectRef);
  state.activeTabs.set(panelId, activeView);
  state.pendingNativeOpenPanelIds.delete(panelId);
};

const removePanelFromState = (state: ObjectPanelState, panelId: string): ObjectPanelState => {
  const next = copyPanelState(state);
  next.openPanels.delete(panelId);
  next.activeTabs.delete(panelId);
  next.pendingNativeOpenPanelIds.delete(panelId);
  return next;
};

const evictRemovedPanelCaches = (
  previous: Record<string, ObjectPanelState>,
  current: Record<string, ObjectPanelState>
): void => {
  for (const [clusterId, state] of Object.entries(previous)) {
    for (const [panelId, ref] of state.openPanels) {
      if (!current[clusterId]?.openPanels.has(panelId)) {
        evictPanelScopes(ref);
        clearLogViewerPrefs(panelId);
        clearHelmValuesView(panelId);
        clearYamlEditRequest(panelId);
        clearYamlEditSession(panelId);
      }
    }
  }
};

const DEFAULT_OBJECT_PANEL_STATE: ObjectPanelState = {
  openPanels: new Map(),
  activeTabs: new Map(),
  pendingNativeOpenPanelIds: new Set(),
};

interface ObjectPanelStateContextType {
  // Derived: true if any object panel is open
  showObjectPanel: boolean;
  // The full map of open panels
  openPanels: Map<string, PanelTarget>;
  pendingNativeOpenPanelIds: Set<string>;

  // Open/activate a panel for the given object reference.
  // If the object is already open, activates the existing tab.
  // Returns the panelId for the object.
  onRowClick: (
    data: KubernetesObjectReference | NonObjectPanelRef,
    options?: { pendingNativeOpen?: boolean }
  ) => string;

  // Close a single object panel by its panelId.
  closePanel: (clusterId: string, panelId: string) => void;

  // Close all object panels (backward compat).
  onCloseObjectPanel: () => void;

  // When set to false, closes all panels.
  setShowObjectPanel: (show: boolean) => void;

  // Hydrate cluster metadata onto an object reference.
  hydrateClusterMeta: (data: KubernetesObjectReference) => KubernetesObjectReference;

  /**
   * Persist the active sub-tab for an object panel into its owning cluster's
   * slice. Survives unmount/remount cycles caused by cluster switching.
   *
   * Reading the active tab is intentionally NOT on this context — use the
   * reactive useObjectPanelActiveTab hook. Keeping the read separate stops a
   * tab switch from churning this (otherwise stable) value and re-rendering
   * every consumer.
   */
  setObjectPanelActiveTab: (clusterId: string, panelId: string, tab: ViewType) => void;

  /**
   * Switches a panel this window shows to a requested view (Open Map or Edit
   * YAML here, or another window's request); with editYaml its YAML tab starts
   * editing once it can. A panel this window does not show is left alone: the
   * directory may still place a panel here that this window just closed.
   */
  showObjectPanelView: (
    clusterId: string,
    panelId: string,
    request: panelwindow.PanelViewRequest
  ) => void;

  restorePanelTabs: (snapshot: Pick<panelwindow.GroupSnapshot, 'clusterId' | 'tabs'>) => void;

  getOwnedPanel: (
    clusterId: string,
    panelId: string
  ) => {
    objectRef: PanelTarget;
    activeView: ViewType;
  } | null;
  upsertOwnedPanel: (
    objectRef: KubernetesObjectReference | NonObjectPanelRef,
    activeView: ViewType
  ) => string;
  removeOwnedPanel: (clusterId: string, panelId: string) => void;
  panelIdsForCluster: (clusterId: string) => string[];

  /**
   * Hears panels this renderer closed (`closePanel`, `onCloseObjectPanel`),
   * never panels it gave up because they moved (`removeOwnedPanel`). The
   * panel-window layer turns these into directory close intents.
   */
  subscribeClosedPanels: (listener: ClosedPanelsListener) => () => void;
}

export type ClosedPanelsListener = (clusterId: string, panelIds: string[]) => void;

const ObjectPanelStateContext = createContext<ObjectPanelStateContextType | undefined>(undefined);

export const useObjectPanelState = () => {
  const context = useContext(ObjectPanelStateContext);
  if (!context) {
    throw new Error('useObjectPanelState must be used within ObjectPanelStateProvider');
  }
  return context;
};

/**
 * Volatile context carrying only the per-panel active-tab map. Kept separate
 * from ObjectPanelStateContext so switching a panel's sub-tab does not churn
 * the (otherwise stable) main context value and re-render every
 * useObjectPanelState() consumer. Only components that render tab-dependent
 * content subscribe here, via useObjectPanelActiveTab.
 */
const ObjectPanelActiveTabsContext = createContext<Map<string, ViewType>>(
  DEFAULT_OBJECT_PANEL_STATE.activeTabs
);

const ObjectPanelSnapshotContext = createContext<Record<string, ObjectPanelState>>({});

// Only the workspace publisher subscribes to every cluster's panel state.
// Object views keep their existing per-cluster subscriptions.
export const useLocalPanelSnapshots = () => {
  const states = useContext(ObjectPanelSnapshotContext);
  return useMemo(
    () =>
      Object.fromEntries(
        Object.entries(states).map(([clusterId, state]) => [
          clusterId,
          Array.from(state.openPanels.entries()).map(([panelId, ref]) =>
            panelTargetSnapshot(panelId, ref, state.activeTabs.get(panelId) ?? 'details')
          ),
        ])
      ),
    [states]
  );
};

/**
 * Reactively read the persisted active sub-tab for an object panel. Returns
 * undefined when no tab has been set so the caller can fall back to its own
 * default. Re-renders the caller only when the active-tab map changes.
 */
export const useObjectPanelActiveTab = (panelId: string): ViewType | undefined =>
  useContext(ObjectPanelActiveTabsContext).get(panelId);

export const useObjectPanelActiveTabs = (): Map<string, ViewType> =>
  useContext(ObjectPanelActiveTabsContext);

interface ObjectPanelStateProviderProps {
  children: React.ReactNode;
  // A native window starts with the group the directory places in it.
  initialGroup?: panelwindow.WorkspaceGroup;
}

const EMPTY_CLUSTER_IDS: string[] = [];

const stateFromGroup = (
  group: panelwindow.WorkspaceGroup | undefined
): Record<string, ObjectPanelState> => {
  if (!group) {
    return {};
  }
  const openPanels = new Map<string, PanelTarget>();
  const activeTabs = new Map<string, ViewType>();
  for (const tab of group.tabs ?? []) {
    openPanels.set(tab.panelId, panelTargetFromSnapshot(tab));
    activeTabs.set(tab.panelId, tab.activeView as ViewType);
  }
  return {
    [group.clusterId]: {
      openPanels,
      activeTabs,
      pendingNativeOpenPanelIds: new Set(),
    },
  };
};

export const ObjectPanelStateProvider: React.FC<ObjectPanelStateProviderProps> = ({
  children,
  initialGroup,
}) => {
  const { selectedClusterId, managedClusterIds, selectedKubeconfigs, getClusterMeta } =
    useKubeconfig();
  const activeClusterIds = managedClusterIds ?? EMPTY_CLUSTER_IDS;
  // Keep object panel state scoped per cluster tab to avoid cross-tab state leakage.
  const [objectPanelStateByCluster, setObjectPanelStateByCluster] = useState<
    Record<string, ObjectPanelState>
  >(() => stateFromGroup(initialGroup));
  const clusterKey = selectedClusterId || '__default__';
  const activeState = objectPanelStateByCluster[clusterKey] ?? DEFAULT_OBJECT_PANEL_STATE;
  const { openPanels } = activeState;
  const { pendingNativeOpenPanelIds } = activeState;
  const showObjectPanel = openPanels.size > 0;

  // Mirror the per-cluster state in a ref so imperative callbacks (e.g.
  // onCloseObjectPanel) can read the current slice without depending on
  // objectPanelStateByCluster — that dependency would rebuild the callback,
  // and therefore the whole context value, on every tab switch.
  const stateByClusterRef = useRef(objectPanelStateByCluster);
  stateByClusterRef.current = objectPanelStateByCluster;

  // Cache subscribers may render React components. Notify them only after the
  // removal commits, never inside a replayable state updater. Cluster switches
  // retain their panels, so only actual removals release these caches.
  const committedStateRef = useRef(objectPanelStateByCluster);
  useEffect(() => {
    const previous = committedStateRef.current;
    committedStateRef.current = objectPanelStateByCluster;
    evictRemovedPanelCaches(previous, objectPanelStateByCluster);
  }, [objectPanelStateByCluster]);

  const updateClusterState = useCallback(
    (targetClusterId: string, updater: (prev: ObjectPanelState) => ObjectPanelState) => {
      setObjectPanelStateByCluster((prev) => {
        const current = prev[targetClusterId] ?? DEFAULT_OBJECT_PANEL_STATE;
        const next = updater(current);
        return {
          ...prev,
          [targetClusterId]: next,
        };
      });
    },
    []
  );

  // Clean up state for removed cluster tabs.
  useEffect(() => {
    setObjectPanelStateByCluster((prev) => {
      const allowed = new Set(activeClusterIds);
      if (activeClusterIds.length === 0) {
        return prev.__default__ ? { __default__: prev.__default__ } : {};
      }
      const next: Record<string, ObjectPanelState> = {};
      Object.entries(prev).forEach(([key, storedValue]) => {
        if (key === '__default__' || allowed.has(key)) {
          next[key] = storedValue;
        }
      });
      return next;
    });
  }, [activeClusterIds]);

  // A cluster's name comes from its id: a ref built in another cluster's view
  // (a link to an object elsewhere) can carry that other cluster's name.
  const clusterNamesById = useMemo(
    () =>
      new Map(
        selectedKubeconfigs.map((selection) => {
          const meta = getClusterMeta(selection);
          return [meta.id, meta.name] as const;
        })
      ),
    [selectedKubeconfigs, getClusterMeta]
  );

  const hydrateClusterMeta = useCallback(
    (data: KubernetesObjectReference): KubernetesObjectReference => {
      const clusterId = data.clusterId?.trim() || undefined;
      const clusterName =
        (clusterId && clusterNamesById.get(clusterId)?.trim()) ||
        data.clusterName?.trim() ||
        undefined;
      if (clusterId === data.clusterId && clusterName === data.clusterName) {
        return data;
      }
      return {
        ...data,
        clusterId,
        clusterName,
      };
    },
    [clusterNamesById]
  );

  const onRowClick = useCallback(
    (
      data: KubernetesObjectReference | NonObjectPanelRef,
      options?: { pendingNativeOpen?: boolean }
    ): string => {
      const enriched = isNonObjectPanelRef(data) ? data : hydrateClusterMeta(data);
      const panelRef = buildPanelTarget(enriched);
      const panelId = panelTargetId(panelRef);

      updateClusterState(panelRef.clusterId, (prev) => {
        const shouldMarkPending = options?.pendingNativeOpen === true;
        // If panel already exists and its pending state is unchanged, activation
        // is handled by the dockable system.
        if (
          prev.openPanels.has(panelId) &&
          (!shouldMarkPending || prev.pendingNativeOpenPanelIds.has(panelId))
        ) {
          return prev;
        }
        const nextPanels = new Map(prev.openPanels);
        nextPanels.set(panelId, panelRef);
        const nextPendingNativeOpenPanelIds = new Set(prev.pendingNativeOpenPanelIds);
        if (shouldMarkPending) {
          nextPendingNativeOpenPanelIds.add(panelId);
        }
        return {
          ...prev,
          openPanels: nextPanels,
          pendingNativeOpenPanelIds: nextPendingNativeOpenPanelIds,
        };
      });

      return panelId;
    },
    [hydrateClusterMeta, updateClusterState]
  );

  const closedListeners = useRef(new Set<ClosedPanelsListener>());
  const subscribeClosedPanels = useCallback((listener: ClosedPanelsListener) => {
    closedListeners.current.add(listener);
    return () => {
      closedListeners.current.delete(listener);
    };
  }, []);
  // Announce outside the state updater, which React may replay.
  const announceClosed = useCallback((clusterId: string, panelIds: string[]) => {
    if (!panelIds.length) {
      return;
    }
    for (const listener of closedListeners.current) {
      listener(clusterId, panelIds);
    }
  }, []);

  const closePanel = useCallback(
    (targetClusterId: string, panelId: string) => {
      const wasOpen = stateByClusterRef.current[targetClusterId]?.openPanels.has(panelId) ?? false;
      updateClusterState(targetClusterId, (prev) => {
        if (!prev.openPanels.has(panelId) && !prev.activeTabs.has(panelId)) {
          return prev;
        }
        return removePanelFromState(prev, panelId);
      });
      announceClosed(targetClusterId, wasOpen ? [panelId] : []);
    },
    [updateClusterState, announceClosed]
  );

  const onCloseObjectPanel = useCallback(() => {
    const closed = Array.from(stateByClusterRef.current[clusterKey]?.openPanels.keys() ?? []);
    updateClusterState(clusterKey, () => DEFAULT_OBJECT_PANEL_STATE);
    announceClosed(clusterKey, closed);
  }, [updateClusterState, clusterKey, announceClosed]);

  const setObjectPanelActiveTab = useCallback(
    (targetClusterId: string, panelId: string, tab: ViewType) => {
      updateClusterState(targetClusterId, (prev) => {
        if (prev.activeTabs.get(panelId) === tab) {
          return prev;
        }
        const nextActiveTabs = new Map(prev.activeTabs);
        nextActiveTabs.set(panelId, tab);
        return { ...prev, activeTabs: nextActiveTabs };
      });
    },
    [updateClusterState]
  );

  const showObjectPanelView = useCallback(
    (targetClusterId: string, panelId: string, request: panelwindow.PanelViewRequest) => {
      if (!stateByClusterRef.current[targetClusterId]?.openPanels.has(panelId)) {
        return;
      }
      if (request.editYaml) {
        requestYamlEdit(panelId);
      }
      setObjectPanelActiveTab(targetClusterId, panelId, request.view as ViewType);
    },
    [setObjectPanelActiveTab]
  );

  const restorePanelTabs = useCallback(
    (snapshot: Pick<panelwindow.GroupSnapshot, 'clusterId' | 'tabs'>) => {
      setObjectPanelStateByCluster((previous) => {
        const current = previous[snapshot.clusterId] ?? DEFAULT_OBJECT_PANEL_STATE;
        const next = copyPanelState(current);
        for (const tab of snapshot.tabs ?? []) {
          putOwnedPanel(
            next,
            tab.panelId,
            panelTargetFromSnapshot(tab),
            tab.activeView as ViewType
          );
        }
        return { ...previous, [snapshot.clusterId]: next };
      });
    },
    []
  );

  const getOwnedPanel = useCallback((clusterId: string, panelId: string) => {
    const current = stateByClusterRef.current[clusterId] ?? DEFAULT_OBJECT_PANEL_STATE;
    const objectRef = current.openPanels.get(panelId);
    if (!objectRef) {
      return null;
    }
    return {
      objectRef,
      activeView: current.activeTabs.get(panelId) ?? ('details' as ViewType),
    };
  }, []);

  const upsertOwnedPanel = useCallback(
    (data: KubernetesObjectReference | NonObjectPanelRef, activeView: ViewType): string => {
      const panelRef = buildPanelTarget(data);
      const panelId = panelTargetId(panelRef);
      setObjectPanelStateByCluster((previous) => {
        const current = previous[panelRef.clusterId] ?? DEFAULT_OBJECT_PANEL_STATE;
        const next = copyPanelState(current);
        putOwnedPanel(next, panelId, panelRef, activeView);
        return { ...previous, [panelRef.clusterId]: next };
      });
      return panelId;
    },
    []
  );

  const removeOwnedPanel = useCallback((clusterId: string, panelId: string) => {
    setObjectPanelStateByCluster((previous) => {
      const current = previous[clusterId];
      if (!current?.openPanels.has(panelId)) {
        return previous;
      }
      return { ...previous, [clusterId]: removePanelFromState(current, panelId) };
    });
  }, []);

  const panelIdsForCluster = useCallback(
    (clusterId: string): string[] =>
      Array.from(
        (stateByClusterRef.current[clusterId] ?? DEFAULT_OBJECT_PANEL_STATE).openPanels.keys()
      ),
    []
  );

  const value = useMemo(
    () => ({
      showObjectPanel,
      openPanels,
      pendingNativeOpenPanelIds,
      onRowClick,
      closePanel,
      onCloseObjectPanel,
      setShowObjectPanel: (show: boolean) => {
        if (!show) {
          // Same eviction path as onCloseObjectPanel — anything else
          // would leak the active cluster's panel scopes.
          onCloseObjectPanel();
        }
      },
      hydrateClusterMeta,
      setObjectPanelActiveTab,
      showObjectPanelView,
      restorePanelTabs,
      getOwnedPanel,
      upsertOwnedPanel,
      removeOwnedPanel,
      panelIdsForCluster,
      subscribeClosedPanels,
    }),
    [
      showObjectPanel,
      openPanels,
      pendingNativeOpenPanelIds,
      onRowClick,
      closePanel,
      onCloseObjectPanel,
      hydrateClusterMeta,
      setObjectPanelActiveTab,
      showObjectPanelView,
      restorePanelTabs,
      getOwnedPanel,
      upsertOwnedPanel,
      removeOwnedPanel,
      panelIdsForCluster,
      subscribeClosedPanels,
    ]
  );

  return (
    <ObjectPanelStateContext.Provider value={value}>
      <ObjectPanelSnapshotContext.Provider value={objectPanelStateByCluster}>
        <ObjectPanelActiveTabsContext.Provider value={activeState.activeTabs}>
          {children}
        </ObjectPanelActiveTabsContext.Provider>
      </ObjectPanelSnapshotContext.Provider>
    </ObjectPanelStateContext.Provider>
  );
};
