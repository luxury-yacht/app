/**
 * frontend/src/core/contexts/SidebarStateContext.tsx
 *
 * Manages sidebar-specific state including visibility, width, and selection.
 * Provides context for components to access and modify sidebar state.
 */

import { useKubeconfig } from '@modules/kubernetes/config/KubeconfigContext';
import type React from 'react';
import { createContext, useCallback, useContext, useEffect, useMemo, useState } from 'react';
import { SetSidebarVisible } from '@/core/backend-api';
import { desktopRuntimeAvailable } from '@/core/desktop-runtime';
import { useClusterView } from '@/core/navigation/useWorkspaceViews';
import { type SidebarSelectionType, workspaceViews } from '@/core/navigation/workspaceViews';

interface SidebarStateContextType {
  isSidebarVisible: boolean;
  sidebarWidth: number;
  isResizing: boolean;
  sidebarSelection: SidebarSelectionType;

  toggleSidebar: () => void;
  setSidebarWidth: (width: number) => void;
  setIsResizing: (resizing: boolean) => void;
  setSidebarSelection: (selection: SidebarSelectionType) => void;
  setSidebarSelectionForCluster: (clusterId: string, selection: SidebarSelectionType) => void;
}

const SidebarStateContext = createContext<SidebarStateContextType | undefined>(undefined);

export const useSidebarState = () => {
  const context = useContext(SidebarStateContext);
  if (!context) {
    throw new Error('useSidebarState must be used within SidebarStateProvider');
  }
  return context;
};

export const useOptionalSidebarState = () => useContext(SidebarStateContext);

interface SidebarStateProviderProps {
  children: React.ReactNode;
}

export const SidebarStateProvider: React.FC<SidebarStateProviderProps> = ({ children }) => {
  const { selectedClusterId } = useKubeconfig();
  const [isSidebarVisible, setIsSidebarVisible] = useState(true);
  const [sidebarWidth, setSidebarWidth] = useState(250);
  const [isResizing, setIsResizing] = useState(false);
  const { sidebar: sidebarSelection } = useClusterView(selectedClusterId ?? '');

  // Sync sidebar state with backend on mount and changes
  useEffect(() => {
    if (!desktopRuntimeAvailable()) {
      return;
    }
    void SetSidebarVisible(isSidebarVisible);
  }, [isSidebarVisible]);

  const toggleSidebar = useCallback(() => {
    setIsSidebarVisible((prev) => !prev);
  }, []);

  const setSidebarSelection = useCallback(
    (selection: SidebarSelectionType) => {
      workspaceViews.setSidebar(selectedClusterId ?? '', selection);
    },
    [selectedClusterId]
  );

  const value = useMemo(
    () => ({
      isSidebarVisible,
      sidebarWidth,
      isResizing,
      sidebarSelection,
      toggleSidebar,
      setSidebarWidth,
      setIsResizing,
      setSidebarSelection,
      setSidebarSelectionForCluster: workspaceViews.setSidebar,
    }),
    [
      isSidebarVisible,
      sidebarWidth,
      isResizing,
      sidebarSelection,
      toggleSidebar,
      setSidebarSelection,
    ]
  );

  return <SidebarStateContext.Provider value={value}>{children}</SidebarStateContext.Provider>;
};
