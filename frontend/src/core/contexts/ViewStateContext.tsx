/**
 * frontend/src/core/contexts/ViewStateContext.tsx
 *
 * Unified view state management. Composes specialized contexts for:
 * - Sidebar state (SidebarStateContext)
 * - Object panel state (ObjectPanelStateContext)
 * - Modal state (ModalStateContext)
 * - Navigation state (view type, tabs, navigation actions)
 *
 * Projects the window navigation model through useViewState().
 *
 * For better performance, use the specialized hooks directly:
 * - useSidebarState() - sidebar visibility, width, selection
 * - useObjectPanelState() - object panel, navigation history
 * - useModalState() - settings and about modals
 */

import { useKubeconfig } from '@modules/kubernetes/config/KubeconfigContext';
import {
  ObjectPanelStateProvider,
  useObjectPanelState,
} from '@modules/object-panel/contexts/ObjectPanelStateContext';
import type React from 'react';
import { createContext, useCallback, useContext, useEffect, useLayoutEffect, useMemo } from 'react';
import { eventBus } from '@/core/events';
import { useWorkspaceViews } from '@/core/navigation/useWorkspaceViews';
import {
  type ClusterNavigationTarget,
  clusterView,
  resolveNavigationWorkspace,
  workspaceViews,
} from '@/core/navigation/workspaceViews';
import { setActiveViewContext } from '@/core/telemetry/sentry';
import type {
  ClusterViewType,
  GlobalViewType,
  NamespaceViewType,
  ViewType,
} from '@/types/navigation/views';
import { ModalStateProvider, useModalState } from './ModalStateContext';
// Import specialized contexts
import { SidebarStateProvider, useSidebarState } from './SidebarStateContext';

/**
 * Navigation state - core view type and tab management
 */
interface NavigationStateContextType {
  viewType: ViewType;
  previousView: ViewType;
  activeNamespaceTab: NamespaceViewType;
  activeClusterTab: ClusterViewType | null;
  activeGlobalTab: GlobalViewType;

  setViewType: (view: ViewType) => void;
  setPreviousView: (view: ViewType) => void;
  setActiveNamespaceTab: (tab: NamespaceViewType) => void;
  setActiveClusterView: (tab: ClusterViewType | null) => void;
  setClusterNavigationTarget: (clusterId: string, target: ClusterNavigationTarget) => void;
  navigateToGlobal: (view?: GlobalViewType) => void;
  activateClusterWorkspace: () => void;

  // Complex navigation actions
  navigateToClusterView: (viewType: ViewType) => void;
  navigateToNamespace: () => void;
  onNamespaceSelect: (namespace: string) => void;
  onClusterObjectsClick: () => void;
}

const NavigationStateContext = createContext<NavigationStateContextType | undefined>(undefined);

// Global keeps the selected kubeconfig but hides its cluster views. Detached
// panel windows have no workspace navigation and always show their cluster.
export const useClusterWorkspaceVisible = () =>
  useContext(NavigationStateContext)?.viewType !== 'global';

const useNavigationState = () => {
  const context = useContext(NavigationStateContext);
  if (!context) {
    throw new Error('useNavigationState must be used within NavigationStateProvider');
  }
  return context;
};

interface NavigationStateProviderProps {
  children: React.ReactNode;
}

const NavigationStateProvider: React.FC<NavigationStateProviderProps> = ({ children }) => {
  const { selectedClusterId, selectedClusterIds, setActiveClusterHidden } = useKubeconfig();
  const { showObjectPanel } = useObjectPanelState();
  const snapshot = useWorkspaceViews();
  const { workspace, activeGlobalView } = snapshot;
  const clusterId = selectedClusterId ?? '';
  const activeState = clusterView(snapshot, clusterId).navigation;
  const {
    viewType: activeClusterViewType,
    previousView,
    activeNamespaceView,
    activeClusterView,
  } = activeState;
  const resolvedWorkspace = resolveNavigationWorkspace(workspace, selectedClusterIds.length);
  const viewType: ViewType = resolvedWorkspace === 'global' ? 'global' : activeClusterViewType;

  // Global shows no cluster of its own, but the active cluster's panels stay open over
  // it. Before the views' own effects, so that a cluster that comes back into view holds
  // their requests until the backend serves it.
  // On reload membership is still unknown. Keep a restored Global window
  // hidden from the first activation until selection confirms its tabs.
  const visibilityWorkspace = clusterId ? resolvedWorkspace : workspace;
  const activeClusterHidden = visibilityWorkspace === 'global' && !showObjectPanel;
  useLayoutEffect(() => {
    setActiveClusterHidden(activeClusterHidden);
  }, [activeClusterHidden, setActiveClusterHidden]);

  const navigateToGlobal = useCallback(
    (view?: GlobalViewType) => {
      workspaceViews.navigateToGlobal(selectedClusterIds.length, view);
    },
    [selectedClusterIds.length]
  );
  const setViewType = useCallback(
    (view: ViewType) => {
      if (view === 'global') {
        navigateToGlobal();
      } else {
        workspaceViews.navigate(clusterId, view);
      }
    },
    [clusterId, navigateToGlobal]
  );
  const navigateToClusterView = useCallback(
    (view: ViewType) => {
      if (view === 'global') {
        navigateToGlobal();
      } else {
        workspaceViews.navigate(clusterId, view, true);
      }
    },
    [clusterId, navigateToGlobal]
  );
  const setPreviousView = useCallback(
    (view: ViewType) => {
      workspaceViews.patchNavigation(clusterId, {
        previousView: view === 'global' ? workspaceViews.getNavigation(clusterId).viewType : view,
      });
    },
    [clusterId]
  );
  const setActiveClusterView = useCallback(
    (tab: ClusterViewType | null) => {
      workspaceViews.patchNavigation(clusterId, { activeClusterView: tab });
    },
    [clusterId]
  );
  const setActiveNamespaceView = useCallback(
    (tab: NamespaceViewType) => {
      workspaceViews.patchNavigation(clusterId, { activeNamespaceView: tab });
    },
    [clusterId]
  );
  const navigateToNamespace = useCallback(
    () => navigateToClusterView('namespace'),
    [navigateToClusterView]
  );
  const onNamespaceSelect = useCallback(
    (namespace: string) => {
      workspaceViews.selectNamespace(clusterId, namespace);
    },
    [clusterId]
  );
  const onClusterObjectsClick = useCallback(() => {
    workspaceViews.navigate(clusterId, 'cluster', true, { type: 'cluster', value: 'cluster' });
  }, [clusterId]);

  useEffect(() => eventBus.on('view:reset', () => workspaceViews.reset(clusterId)), [clusterId]);

  const value = useMemo(
    () => ({
      viewType,
      previousView,
      activeNamespaceTab: activeNamespaceView,
      activeClusterTab: activeClusterView,
      activeGlobalTab: activeGlobalView,
      setViewType,
      setPreviousView,
      setActiveNamespaceTab: setActiveNamespaceView,
      setActiveClusterView,
      setClusterNavigationTarget: workspaceViews.prepareTarget,
      navigateToGlobal,
      activateClusterWorkspace: workspaceViews.activateCluster,
      navigateToClusterView,
      navigateToNamespace,
      onNamespaceSelect,
      onClusterObjectsClick,
    }),
    [
      viewType,
      previousView,
      activeNamespaceView,
      activeClusterView,
      activeGlobalView,
      setViewType,
      setPreviousView,
      setActiveNamespaceView,
      setActiveClusterView,
      navigateToGlobal,
      navigateToClusterView,
      navigateToNamespace,
      onNamespaceSelect,
      onClusterObjectsClick,
    ]
  );

  return (
    <NavigationStateContext.Provider value={value}>{children}</NavigationStateContext.Provider>
  );
};

/**
 * Publishes the active view and object-panel state to the active view context.
 */
const ActiveViewSyncProvider: React.FC<{ children: React.ReactNode }> = ({ children }) => {
  const { selectedClusterId } = useKubeconfig();
  const { viewType, activeNamespaceTab, activeClusterTab, activeGlobalTab } = useNavigationState();
  const { showObjectPanel } = useObjectPanelState();

  useEffect(() => {
    let tab: string | undefined;
    if (viewType === 'namespace') {
      tab = activeNamespaceTab;
    } else if (viewType === 'cluster') {
      tab = activeClusterTab ?? undefined;
    } else if (viewType === 'global') {
      tab = activeGlobalTab;
    }
    setActiveViewContext({
      view: viewType,
      ...(tab ? { tab } : {}),
      ...(viewType !== 'global' && selectedClusterId ? { clusterId: selectedClusterId } : {}),
      objectPanelOpen: showObjectPanel,
    });
  }, [
    viewType,
    activeNamespaceTab,
    activeClusterTab,
    activeGlobalTab,
    selectedClusterId,
    showObjectPanel,
  ]);

  return <>{children}</>;
};

/**
 * Unified ViewStateContext for backwards compatibility
 * Combines all specialized contexts into a single interface
 */
interface ViewStateContextType
  extends NavigationStateContextType,
    ReturnType<typeof useSidebarState>,
    ReturnType<typeof useObjectPanelState>,
    ReturnType<typeof useModalState> {}

const ViewStateContext = createContext<ViewStateContextType | undefined>(undefined);

/**
 * Unified hook for backwards compatibility.
 * For better performance, consider using specialized hooks:
 * - useSidebarState()
 * - useObjectPanelState()
 * - useModalState()
 */
export const useViewState = () => {
  const context = useContext(ViewStateContext);
  if (!context) {
    throw new Error('useViewState must be used within ViewStateProvider');
  }
  return context;
};

export const useOptionalViewState = () => useContext(ViewStateContext);

/**
 * Internal provider that combines all contexts
 */
const CombinedViewStateProvider: React.FC<{ children: React.ReactNode }> = ({ children }) => {
  const navigationState = useNavigationState();
  const sidebarState = useSidebarState();
  const objectPanelState = useObjectPanelState();
  const modalState = useModalState();

  const combinedValue = useMemo(
    () => ({
      ...navigationState,
      ...sidebarState,
      ...objectPanelState,
      ...modalState,
    }),
    [navigationState, sidebarState, objectPanelState, modalState]
  );

  return <ViewStateContext.Provider value={combinedValue}>{children}</ViewStateContext.Provider>;
};

interface ViewStateProviderProps {
  children: React.ReactNode;
}

/**
 * Main ViewStateProvider that composes all specialized providers
 */
export const ViewStateProvider: React.FC<ViewStateProviderProps> = ({ children }) => {
  return (
    <SidebarStateProvider>
      <ObjectPanelStateProvider>
        <ModalStateProvider>
          <NavigationStateProvider>
            <ActiveViewSyncProvider>
              <CombinedViewStateProvider>{children}</CombinedViewStateProvider>
            </ActiveViewSyncProvider>
          </NavigationStateProvider>
        </ModalStateProvider>
      </ObjectPanelStateProvider>
    </SidebarStateProvider>
  );
};
