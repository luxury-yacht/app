/**
 * frontend/src/ui/command-palette/CommandPaletteCommands.tsx
 *
 * Module source for CommandPaletteCommands.
 * Implements CommandPaletteCommands logic for the UI layer.
 */

import { useAppearanceMode } from '@core/contexts/AppearanceModeContext';
import { useFavorites } from '@core/contexts/FavoritesContext';
import { useViewState } from '@core/contexts/ViewStateContext';
import { useZoom } from '@core/contexts/ZoomContext';
import {
  useAvailableClusterViews,
  useAvailableNamespaceViews,
} from '@core/navigation/useAvailableResourceViews';
import { useKubeconfig } from '@modules/kubernetes/config/KubeconfigContext';
import { KubeconfigContextLabel } from '@modules/kubernetes/config/KubeconfigContextLabel';
import {
  kubeconfigFileName,
  kubeconfigSelectionText,
} from '@modules/kubernetes/config/kubeconfigSelection';
import { canNavigateNamespace, isAllNamespaces } from '@modules/namespace/constants';
import { useNamespace } from '@modules/namespace/contexts/NamespaceContext';
import { FavoriteGenericIcon, FavoritePinIcon } from '@shared/components/icons/FavoriteIcons';
import { ZoomInIcon, ZoomOutIcon } from '@shared/components/icons/ObjectMapIcons';
import {
  AppearanceModeIcon,
  DarkModeIcon,
  KubeconfigsIcon,
  LightModeIcon,
} from '@shared/components/icons/SettingsIcons';
import {
  CategoryIcon,
  CloseIcon,
  CollapseSidebarIcon,
  DiagnosticsIcon,
  DiffIcon,
  ExpandSidebarIcon,
  InfoIcon,
  LogsIcon,
  NamespaceIcon,
  RefreshIcon,
  ResetFiltersIcon,
  SettingsIcon,
  WorkspaceIcon,
} from '@shared/components/icons/SharedIcons';
import { clearAllGridTableState } from '@shared/components/tables/persistence/gridTablePersistenceReset';
import { navigateToFavorite } from '@ui/favorites/navigateToFavorite';
import { closeActiveClusterOrWindow } from '@ui/navigation/closeActiveClusterOrWindow';
import { ClusterViewIcon, NamespaceViewIcon } from '@ui/navigation/viewIcons';
import { type ReactNode, useCallback, useEffect, useMemo, useState } from 'react';
import { CheckForUpdates, OpenNamedWorkspace } from '@/core/backend-api';
import { backend, type panelwindow } from '@/core/backend-api/models';
import { requestContextRefresh } from '@/core/data-access';
import { getWindowIdentity } from '@/core/desktop-runtime';
import { eventBus } from '@/core/events';
import { canOpenFavorite } from '@/core/navigation/favoriteRoute';
import { GLOBAL_VIEW_DESCRIPTORS } from '@/core/navigation/viewRegistry';
import { listNamedWorkspaces } from '@/core/persistence/namedWorkspaces';
import {
  setAutoRefreshEnabled,
  setDimInactiveNamespaces,
  setExclusiveNamespaces,
  setUseShortResourceNames,
} from '@/core/settings/appPreferences';
import { usePreference } from '@/core/settings/usePreference';
import type { ClusterViewType, NamespaceViewType } from '@/types/navigation/views';
import type { ShortcutModifiers } from '@/types/shortcuts';
import { useApplicationMenuCommandExecutor } from '@/ui/layout/ApplicationMenuCommandContext';
import {
  type ApplicationMenuAccelerator,
  buildApplicationMenuSections,
  isApplicationMenuCommandItem,
} from '@/ui/layout/applicationMenuCommands';
import { changeAppearanceMode } from '@/utils/appearanceMode';
import { errorHandler, reportOperationalError } from '@/utils/errorHandler';
import { errorStatusOf } from '@/utils/errorStatus';
import { isMacPlatform } from '@/utils/platform';

export interface Command {
  id: string;
  label: string;
  renderLabel?: ReactNode;
  description?: string;
  icon?: ReactNode;
  category?: string;
  action: () => void;
  keywords?: string[];
  shortcut?: string | string[];
}

const platformShortcut = (mac: string[], other: string[]) => (isMacPlatform() ? mac : other);

const menuCommand = backend.ApplicationMenuCommand;

// The app menu owns the accelerator of each action it shares with the palette;
// reading them from its table keeps the keycaps from drifting apart. Labels stay
// the palette's own: it uses sentence case, the menu uses title case.
const MENU_ACCELERATORS = new Map(
  buildApplicationMenuSections(false)
    .flatMap((section) => section.items.filter(isApplicationMenuCommandItem))
    .flatMap((item) => (item.accelerator ? [[item.command, item.accelerator] as const] : []))
);

// Modifier keycaps in each platform's conventional order (⌃⌥⇧⌘ on macOS).
const MAC_MODIFIER_KEYCAPS: ReadonlyArray<[keyof ShortcutModifiers, string]> = [
  ['ctrl', '⌃'],
  ['alt', '⌥'],
  ['shift', '⇧'],
  ['meta', '⌘'],
];
const OTHER_MODIFIER_KEYCAPS: ReadonlyArray<[keyof ShortcutModifiers, string]> = [
  ['ctrl', 'Ctrl'],
  ['alt', 'Alt'],
  ['shift', 'Shift'],
  ['meta', 'Win'],
];

const acceleratorKeycaps = ({
  key,
  modifiers,
  macModifiers,
}: ApplicationMenuAccelerator): string[] => {
  const mac = isMacPlatform();
  const active = (mac && macModifiers) || modifiers;
  const modifierKeycaps = (mac ? MAC_MODIFIER_KEYCAPS : OTHER_MODIFIER_KEYCAPS)
    .filter(([modifier]) => active[modifier])
    .map(([, keycap]) => keycap);
  return [...modifierKeycaps, key.length === 1 ? key.toUpperCase() : key];
};

const menuShortcut = (command: backend.ApplicationMenuCommand): string[] | undefined => {
  const accelerator = MENU_ACCELERATORS.get(command);
  return accelerator ? acceleratorKeycaps(accelerator) : undefined;
};

const toggleLabel = (enabled: boolean, disableLabel: string, enableLabel: string) =>
  enabled ? disableLabel : enableLabel;

const currentModeDescription = (description: string, isCurrent: boolean) =>
  `${description}${isCurrent ? ' (current)' : ''}`;

const SidebarVisibilityIcon = ({ isVisible }: { isVisible: boolean }) =>
  isVisible ? (
    <CollapseSidebarIcon width={16} height={16} />
  ) : (
    <ExpandSidebarIcon width={16} height={16} />
  );

type GlobalViewId = (typeof GLOBAL_VIEW_DESCRIPTORS)[number]['id'];

const buildGlobalViewCommands = (
  include: boolean,
  openGlobalView: (view: GlobalViewId) => void
): Command[] => {
  if (!include) {
    return [];
  }
  return GLOBAL_VIEW_DESCRIPTORS.map((view) => ({
    id: `global-${view.id}`,
    label: `Global - ${view.label}`,
    icon: <CategoryIcon width={16} height={16} />,
    description: view.description,
    category: 'Navigation',
    action: () => openGlobalView(view.id),
    keywords: [...view.keywords],
  }));
};

const buildClusterViewCommands = (
  openClusterTab: (view: ClusterViewType) => void,
  views: ReturnType<typeof useAvailableClusterViews>
): Command[] =>
  views.map((view) => ({
    id: `cluster-${view.id}`,
    label: `Cluster - ${view.label}`,
    icon: <ClusterViewIcon view={view.id} size={16} />,
    description: view.description,
    category: 'Navigation',
    action: () => openClusterTab(view.id),
    keywords: [...view.keywords],
  }));

const runSettingsCommand = async (action: string, update: () => Promise<void>): Promise<void> => {
  try {
    await update();
  } catch (error) {
    reportOperationalError(error, { source: 'CommandPalette', action });
  }
};

type KubeconfigContextValue = ReturnType<typeof useKubeconfig>;
type KubeconfigEntry = KubeconfigContextValue['kubeconfigs'][number];

const getKubeconfigDescription = (config: KubeconfigEntry, file: string) => {
  if (config.invalid) {
    return `Invalid: ${config.invalidReason || 'unusable context'}`;
  }
  return file !== config.context ? `From ${file}` : 'Switch to this context';
};

// By context (the primary identity users read), then filename to keep duplicate
// context names deterministic. Favorites are split into their own group.
const sortKubeconfigs = (kubeconfigs: KubeconfigEntry[]): KubeconfigEntry[] =>
  [...kubeconfigs].sort(
    (a, b) => a.context.localeCompare(b.context) || a.name.localeCompare(b.name)
  );

const buildKubeconfigCommand = (
  config: KubeconfigEntry,
  file: string,
  selectedKubeconfigs: string[],
  favoriteClusters: readonly string[],
  showCluster: (selection: string) => void
): Command => {
  const configValue = kubeconfigSelectionText(config);
  const isActive = selectedKubeconfigs.includes(configValue);
  const isFavorite = favoriteClusters.includes(configValue);
  return {
    id: `kubeconfig-${configValue}`,
    label: `${file}:${config.context}`,
    renderLabel: <KubeconfigContextLabel config={config} file={file} favorite={isFavorite} />,
    description: getKubeconfigDescription(config, file),
    category: isFavorite ? 'Favorite Clusters' : 'Clusters',
    icon: !config.invalid && isActive ? '✓' : undefined,
    action: () => {
      if (config.invalid) {
        return;
      }
      showCluster(configValue);
    },
    keywords: ['kubeconfig', 'context', file, config.context],
  };
};

export function useCommandPaletteCommands() {
  const viewState = useViewState();
  const namespace = useNamespace();
  // Destructure kubeconfig fields so hook deps stay explicit.
  const {
    selectedKubeconfig,
    selectedClusterId,
    selectedKubeconfigs,
    openKubeconfig,
    closeKubeconfig,
    kubeconfigs,
    setActiveKubeconfig,
    getClusterMeta,
  } = useKubeconfig();
  const { favorites, favoriteClusters, setPendingFavorite } = useFavorites();
  const { mode } = useAppearanceMode();
  const { zoomIn, zoomOut, resetZoom, zoomLevel } = useZoom();
  const autoRefreshEnabled = usePreference('autoRefreshEnabled');
  const availableClusterViews = useAvailableClusterViews(selectedClusterId);
  const availableNamespaceViews = useAvailableNamespaceViews(selectedClusterId);
  const useShortResourceNames = usePreference('useShortResourceNames');
  const dimInactiveNamespaces = usePreference('dimInactiveNamespaces');
  const exclusiveNamespaces = usePreference('exclusiveNamespaces');

  const { activateClusterWorkspace } = viewState;
  // Choosing a cluster leaves Global, as clicking its tab does.
  const showCluster = useCallback(
    (selection: string) => {
      activateClusterWorkspace();
      if (selectedKubeconfigs.includes(selection)) {
        setActiveKubeconfig(selection);
      } else {
        void openKubeconfig(selection);
      }
    },
    [activateClusterWorkspace, openKubeconfig, selectedKubeconfigs, setActiveKubeconfig]
  );

  const openClusterTab = useCallback(
    (tab: ClusterViewType) => {
      viewState.onClusterObjectsClick();
      viewState.setActiveClusterView(tab);
    },
    [viewState]
  );

  const openNamespaceTab = useCallback(
    (tab: NamespaceViewType) => {
      viewState.navigateToNamespace();
      viewState.setActiveNamespaceTab(tab);
    },
    [viewState]
  );

  const openGlobalView = useCallback(
    (view: (typeof GLOBAL_VIEW_DESCRIPTORS)[number]['id']) => {
      viewState.navigateToGlobal(view);
    },
    [viewState]
  );

  const closeCurrentClusterTab = useCallback(() => {
    void closeActiveClusterOrWindow({
      viewType: viewState.viewType,
      selectedKubeconfig,
      selectedKubeconfigs,
      closeKubeconfig,
    }).catch((err) => {
      console.warn('Failed to close cluster tab or window:', err);
    });
  }, [closeKubeconfig, selectedKubeconfig, selectedKubeconfigs, viewState.viewType]);

  const selectNamespace = useCallback(
    (scope: string) => {
      namespace.setSelectedNamespace(scope);
      viewState.onNamespaceSelect(scope);
      if (isAllNamespaces(scope)) {
        viewState.setActiveNamespaceTab('workloads');
      }
    },
    [namespace, viewState]
  );

  const selectNamespaceShortcut = useMemo(
    () => platformShortcut(['⇧', '⌘', 'N'], ['Ctrl', 'Shift', 'N']),
    []
  );
  const executeMenuCommand = useApplicationMenuCommandExecutor();

  const commands = useMemo(
    () => [
      // Application Commands
      {
        id: 'new-window',
        label: 'New window',
        description: 'Open another application window',
        category: 'Application',
        action: () => executeMenuCommand(menuCommand.ApplicationMenuCommandNewWindow),
        keywords: ['window', 'new', 'open'],
        shortcut: menuShortcut(menuCommand.ApplicationMenuCommandNewWindow),
      },
      {
        id: 'open-about',
        label: 'About Luxury Yacht',
        icon: <InfoIcon width={16} height={16} />,
        description: 'Open about dialog',
        category: 'Application',
        action: () => {
          viewState.setIsAboutOpen(true);
        },
        keywords: ['about', 'info', 'version'],
      },
      {
        id: 'check-for-updates',
        label: 'Check for updates…',
        icon: <InfoIcon width={16} height={16} />,
        description: 'Open About and check for a new application version',
        category: 'Application',
        action: () => {
          viewState.setIsAboutOpen(true);
          void CheckForUpdates().catch((error) => {
            reportOperationalError(error, {
              source: 'CommandPalette',
              action: 'checkForUpdates',
            });
          });
        },
        keywords: ['update', 'upgrade', 'version', 'release'],
      },
      {
        id: 'open-settings',
        label: 'Settings…',
        icon: <SettingsIcon width={16} height={16} />,
        description: 'Open application settings',
        category: 'Application',
        action: () => {
          viewState.setIsSettingsOpen(true);
        },
        keywords: ['settings', 'preferences', 'config'],
        shortcut: menuShortcut(menuCommand.ApplicationMenuCommandSettings),
      },
      {
        id: 'toggle-sidebar',
        label: toggleLabel(viewState.isSidebarVisible, 'Hide sidebar', 'Show sidebar'),
        icon: <SidebarVisibilityIcon isVisible={viewState.isSidebarVisible} />,
        description: toggleLabel(
          viewState.isSidebarVisible,
          'Hide the sidebar',
          'Show the sidebar'
        ),
        category: 'Application',
        action: () => {
          viewState.toggleSidebar();
        },
        keywords: ['sidebar', 'toggle', 'hide', 'show'],
        shortcut: menuShortcut(menuCommand.ApplicationMenuCommandToggleSidebar),
      },
      {
        id: 'open-object-diff',
        label: 'Diff objects',
        icon: <DiffIcon width={16} height={16} />,
        description: 'Compare Kubernetes objects in a side-by-side YAML diff',
        category: 'Application',
        action: () => {
          viewState.setIsObjectDiffOpen(true);
        },
        keywords: ['diff', 'compare', 'yaml', 'objects', 'kubernetes'],
        shortcut: menuShortcut(menuCommand.ApplicationMenuCommandToggleObjectDiff),
      },
      {
        id: 'toggle-application-logs',
        label: 'Application logs',
        icon: <LogsIcon width={16} height={16} />,
        description: 'Toggle application logs',
        category: 'Application',
        action: () => {
          eventBus.emit('view:toggle-app-logs-panel');
        },
        keywords: ['logs', 'application', 'debug'],
        shortcut: menuShortcut(menuCommand.ApplicationMenuCommandToggleAppLogs),
      },
      {
        id: 'toggle-diagnostics',
        label: 'Diagnostics panel',
        icon: <DiagnosticsIcon width={16} height={16} />,
        description: 'Show diagnostics (refresh, permissions)',
        category: 'Application',
        action: () => {
          eventBus.emit('view:toggle-diagnostics');
        },
        keywords: ['diagnostics', 'status', 'permissions', 'refresh'],
        shortcut: menuShortcut(menuCommand.ApplicationMenuCommandToggleDiagnostics),
      },

      // Zoom Commands
      {
        id: 'zoom-in',
        label: 'Zoom in',
        icon: <ZoomInIcon width={16} height={16} />,
        description: `Increase zoom level (currently ${zoomLevel}%)`,
        category: 'View',
        action: zoomIn,
        keywords: ['zoom', 'in', 'bigger', 'larger', 'increase', 'magnify'],
        shortcut: menuShortcut(menuCommand.ApplicationMenuCommandZoomIn),
      },
      {
        id: 'zoom-out',
        label: 'Zoom out',
        icon: <ZoomOutIcon width={16} height={16} />,
        description: `Decrease zoom level (currently ${zoomLevel}%)`,
        category: 'View',
        action: zoomOut,
        keywords: ['zoom', 'out', 'smaller', 'decrease', 'reduce'],
        shortcut: menuShortcut(menuCommand.ApplicationMenuCommandZoomOut),
      },
      {
        id: 'zoom-reset',
        label: 'Reset zoom',
        description: `Reset zoom to 100% (currently ${zoomLevel}%)`,
        category: 'View',
        action: resetZoom,
        keywords: ['zoom', 'reset', 'default', 'normal', '100'],
        shortcut: menuShortcut(menuCommand.ApplicationMenuCommandZoomReset),
      },

      // Settings Commands
      {
        id: 'mode-system',
        label: 'Follow the system for light/dark mode',
        icon: <AppearanceModeIcon width={16} height={16} />,
        description: currentModeDescription('Use system appearance mode', mode === 'system'),
        category: 'Settings',
        action: () =>
          runSettingsCommand('setSystemAppearanceMode', () => changeAppearanceMode('system')),
        keywords: ['mode', 'system', 'auto', 'automatic', 'appearance', 'os'],
      },
      {
        id: 'mode-light',
        label: 'Light mode',
        icon: <LightModeIcon width={16} height={16} />,
        description: currentModeDescription('Switch to light mode', mode === 'light'),
        category: 'Settings',
        action: () =>
          runSettingsCommand('setLightAppearanceMode', () => changeAppearanceMode('light')),
        keywords: ['mode', 'light', 'bright', 'white', 'appearance'],
      },
      {
        id: 'mode-dark',
        label: 'Dark mode',
        icon: <DarkModeIcon width={16} height={16} />,
        description: currentModeDescription('Switch to dark mode', mode === 'dark'),
        category: 'Settings',
        action: () =>
          runSettingsCommand('setDarkAppearanceMode', () => changeAppearanceMode('dark')),
        keywords: ['mode', 'dark', 'night', 'black', 'appearance'],
      },
      {
        id: 'toggle-exclusive-namespaces',
        label: toggleLabel(
          exclusiveNamespaces,
          'Disable exclusive namespaces',
          'Enable exclusive namespaces'
        ),
        icon: <SidebarVisibilityIcon isVisible={viewState.isSidebarVisible} />,
        description:
          'When enabled, only one namespace at a time can be expanded in the Sidebar. Expanding a different namespace will collapse the currently expanded one.',
        category: 'Settings',
        action: () =>
          runSettingsCommand('toggleExclusiveNamespaces', () =>
            setExclusiveNamespaces(!exclusiveNamespaces)
          ),
        keywords: ['exclusive', 'namespaces', 'sidebar', 'expand', 'collapse', 'toggle'],
      },
      {
        id: 'toggle-dim-inactive-namespaces',
        label: toggleLabel(
          dimInactiveNamespaces,
          'Disable inactive namespace dimming',
          'Enable inactive namespace dimming'
        ),
        icon: <SidebarVisibilityIcon isVisible={viewState.isSidebarVisible} />,
        description: 'Dim namespaces in the Sidebar that have no Workloads.',
        category: 'Settings',
        action: () =>
          runSettingsCommand('toggleDimInactiveNamespaces', () =>
            setDimInactiveNamespaces(!dimInactiveNamespaces)
          ),
        keywords: ['dim', 'inactive', 'namespaces', 'sidebar', 'workloads', 'toggle'],
      },
      {
        id: 'toggle-auto-refresh',
        label: toggleLabel(autoRefreshEnabled, 'Disable auto-refresh', 'Enable auto-refresh'),
        icon: <RefreshIcon width={16} height={16} />,
        description: 'Enable or disable automatic refresh',
        category: 'Settings',
        action: () => setAutoRefreshEnabled(!autoRefreshEnabled),
        keywords: ['auto', 'refresh', 'toggle', 'pause', 'resume', 'automatic'],
      },
      {
        id: 'refresh-view',
        label: 'Refresh current view',
        icon: <RefreshIcon width={16} height={16} />,
        description: 'Manually refresh the current view',
        category: 'Settings',
        action: () => {
          if (selectedClusterId) {
            void requestContextRefresh({ reason: 'user', clusterId: selectedClusterId });
          }
        },
        keywords: ['refresh', 'reload', 'update'],
        shortcut: platformShortcut(['⌘', 'R'], ['Ctrl', 'R']),
      },
      {
        id: 'reset-all-gridtable-state',
        label: 'Reset all views',
        icon: <ResetFiltersIcon width={16} height={16} />,
        description: 'Clear all persisted GridTable state (columns, sort, filters)',
        category: 'Settings',
        action: () => {
          void clearAllGridTableState();
        },
        keywords: ['reset', 'grid', 'views', 'table', 'columns', 'sort'],
      },
      {
        id: 'toggle-short-names',
        label: toggleLabel(useShortResourceNames, 'Disable short names', 'Enable short names'),
        icon: <SettingsIcon width={16} height={16} />,
        description: 'Toggle between short and full resource type names',
        category: 'Settings',
        action: () =>
          runSettingsCommand('toggleShortResourceNames', () =>
            setUseShortResourceNames(!useShortResourceNames)
          ),
        keywords: ['short', 'names', 'abbreviations', 'types', 'resources', 'toggle'],
      },

      // Navigation Commands
      {
        id: 'select-kubeconfig',
        label: 'Open cluster…',
        icon: <KubeconfigsIcon width={16} height={16} />,
        description: 'Switch to a different kubeconfig',
        category: 'Navigation',
        action: () => {
          // Will be handled specially in CommandPalette component
        },
        keywords: ['kubeconfig', 'context', 'cluster', 'switch'],
        shortcut: menuShortcut(menuCommand.ApplicationMenuCommandOpenCluster),
      },
      {
        id: 'close-cluster-tab',
        label: selectedKubeconfigs.length === 0 ? 'Close window' : 'Close cluster',
        icon: <CloseIcon width={16} height={16} />,
        description:
          selectedKubeconfigs.length === 0
            ? 'Close the current window'
            : 'Close the active cluster tab',
        category: 'Navigation',
        action: closeCurrentClusterTab,
        shortcut: menuShortcut(menuCommand.ApplicationMenuCommandClose),
        keywords: ['cluster', 'tab', 'close', 'kubeconfig', 'window'],
      },
      {
        id: 'select-namespace',
        label: 'Select namespace…',
        icon: <NamespaceIcon width={16} height={16} />,
        description: 'Change to a different namespace',
        category: 'Navigation',
        action: () => {
          // Handled specially in CommandPalette component
        },
        keywords: ['namespace', 'change', 'select'],
        shortcut: selectNamespaceShortcut,
      },
      {
        id: 'open-workspace',
        label: 'Open workspace…',
        description: 'Replace the current windows with a saved layout',
        icon: <WorkspaceIcon width={16} height={16} />,
        category: 'Navigation',
        action: () => {
          // Handled specially in CommandPalette component: opens the workspace picker.
        },
        keywords: ['workspace', 'open', 'restore', 'windows', 'layout'],
        shortcut: menuShortcut(menuCommand.ApplicationMenuCommandOpenWorkspace),
      },
      {
        id: 'save-workspace',
        label: 'Save workspace…',
        description: 'Save the layout of all app and panel windows',
        icon: <WorkspaceIcon width={16} height={16} />,
        category: 'Navigation',
        action: () => eventBus.emit('named-workspace:save-dialog'),
        keywords: ['workspace', 'save', 'windows', 'layout'],
      },
      {
        id: 'manage-workspaces',
        label: 'Manage workspaces…',
        description: 'Rename or delete saved workspaces',
        icon: <WorkspaceIcon width={16} height={16} />,
        category: 'Navigation',
        action: () => eventBus.emit('named-workspace:manage-dialog'),
        keywords: ['workspace', 'manage', 'rename', 'delete', 'layout'],
      },
      ...buildGlobalViewCommands(selectedKubeconfigs.length > 1, openGlobalView),
      ...buildClusterViewCommands(openClusterTab, availableClusterViews),
    ],
    [
      viewState,
      mode,
      openClusterTab,
      availableClusterViews,
      openGlobalView,
      closeCurrentClusterTab,
      selectNamespaceShortcut,
      executeMenuCommand,
      autoRefreshEnabled,
      useShortResourceNames,
      dimInactiveNamespaces,
      exclusiveNamespaces,
      zoomIn,
      zoomOut,
      resetZoom,
      zoomLevel,
      selectedKubeconfigs.length,
      selectedClusterId,
    ]
  );

  // Add namespace view navigation commands (only when a namespace is selected in the sidebar)
  const namespaceviewCommands = useMemo(() => {
    // Only show namespace view commands when a namespace is selected in the sidebar
    // This means the namespace is the active context rather than the cluster overview
    const isNamespaceSelected =
      viewState.sidebarSelection?.type === 'namespace' &&
      viewState.sidebarSelection?.value &&
      viewState.sidebarSelection?.value.trim() !== '';

    if (!isNamespaceSelected) {
      return [];
    }

    return availableNamespaceViews.map((view) => ({
      id: `namespace-${view.id}`,
      label: `Namespace - ${view.label}`,
      icon: <NamespaceViewIcon view={view.id} size={16} />,
      description: view.description,
      category: 'Navigation',
      action: () => openNamespaceTab(view.id),
      keywords: [...view.keywords],
    }));
  }, [viewState, openNamespaceTab, availableNamespaceViews]);

  // Add namespace-specific commands dynamically
  const namespaceCommands = useMemo(() => {
    if (!namespace.namespaces || namespace.namespaces.length === 0) {
      return [];
    }

    // Namespace views use `namespace-<view id>`, and a namespace can share a view's
    // name (cert-manager installs into `cert-manager`). Namespace names are DNS
    // labels and never contain ':', so this separator keeps the two id families apart.
    return namespace.namespaces.filter(canNavigateNamespace).map((ns) => ({
      id: `namespace:${ns.scope}`,
      label: ns.name,
      icon: <NamespaceIcon width={16} height={16} />,
      description: 'Switch to this namespace',
      category: 'Namespaces',
      action: () => selectNamespace(ns.scope),
      keywords: ['namespace', ns.name, ns.scope],
    }));
  }, [namespace.namespaces, selectNamespace]);

  // Add kubeconfig-specific commands dynamically
  const kubeconfigCommands = useMemo(() => {
    if (!kubeconfigs || kubeconfigs.length === 0) {
      return [];
    }

    const selections = kubeconfigs.map(kubeconfigSelectionText);
    return sortKubeconfigs(kubeconfigs).flatMap((config) => {
      const command = buildKubeconfigCommand(
        config,
        kubeconfigFileName(kubeconfigSelectionText(config), selections),
        selectedKubeconfigs,
        favoriteClusters,
        showCluster
      );
      if (command.category !== 'Favorite Clusters') {
        return [command];
      }
      // A favorite also keeps its place in the full list.
      return [command, { ...command, id: `listed-${command.id}`, category: 'Clusters' }];
    });
  }, [favoriteClusters, kubeconfigs, selectedKubeconfigs, showCluster]);

  // Build commands from saved favorites so they appear as a searchable group.
  const favoriteCommands: Command[] = useMemo(
    () =>
      favorites
        .filter((fav) =>
          canOpenFavorite(fav, { selectedClusterId, selectedKubeconfig }, namespace.namespaces)
        )
        .map((fav) => ({
          id: `fav-${fav.id}`,
          label: fav.name,
          icon: fav.clusterSelection ? (
            <FavoritePinIcon width={16} height={16} />
          ) : (
            <FavoriteGenericIcon width={16} height={16} />
          ),
          category: 'Favorites',
          action: () => {
            navigateToFavorite(fav, {
              selectedKubeconfigs,
              selectedClusterId,
              openKubeconfig,
              setActiveKubeconfig,
              getClusterMeta,
              setPendingFavorite,
            });
          },
          keywords: ['favorite', 'bookmark', fav.view, fav.namespace].filter(Boolean),
        })),
    [
      favorites,
      namespace.namespaces,
      selectedKubeconfig,
      selectedKubeconfigs,
      selectedClusterId,
      openKubeconfig,
      setActiveKubeconfig,
      getClusterMeta,
      setPendingFavorite,
    ]
  );

  return [
    ...commands,
    ...namespaceviewCommands,
    ...favoriteCommands,
    ...namespaceCommands,
    ...kubeconfigCommands,
  ];
}

// Opens the snapshot the palette listed: one replaced since then is refused,
// not opened in its place. The palette has closed by then, so a refusal is
// shown as a notification.
const buildSavedWorkspaceCommand = (entry: panelwindow.NamedWorkspaceEntry): Command => ({
  id: `workspace-${entry.name}`,
  label: entry.name,
  icon: <WorkspaceIcon width={16} height={16} />,
  description: 'Replace the current windows with this workspace',
  category: 'Workspaces',
  action: () => {
    OpenNamedWorkspace(getWindowIdentity(), entry.name, entry.revision).catch((error) => {
      // The backend's sentence says what is wrong; the general one for a refused
      // change ("refresh and try again") does not fit.
      const reason = errorStatusOf(error)?.message;
      errorHandler.handle(
        error,
        { source: 'NamedWorkspace', action: 'open' },
        reason && `Could not open the workspace: ${reason}`
      );
    });
  },
  keywords: ['workspace', 'layout', 'windows'],
});

/** The saved workspaces as the palette has them: still reading, unreadable, or listed. */
export type SavedWorkspaceCommands =
  { status: 'loading' } | { status: 'failed' } | { status: 'ready'; commands: Command[] };

const LOADING: SavedWorkspaceCommands = { status: 'loading' };

/**
 * The saved workspaces as palette commands, read each time the palette opens.
 * A failed read is reported without a notification, since every open would
 * show it again; the workspace picker says the list could not be read.
 */
export function useSavedWorkspaceCommands(paletteOpen: boolean): SavedWorkspaceCommands {
  const [saved, setSaved] = useState<SavedWorkspaceCommands>(LOADING);
  useEffect(() => {
    if (!paletteOpen) {
      setSaved(LOADING);
      return;
    }
    // A list that arrives after its palette closed belongs to no open palette.
    let current = true;
    listNamedWorkspaces()
      .then((entries) => {
        if (current) {
          setSaved({ status: 'ready', commands: entries.map(buildSavedWorkspaceCommand) });
        }
      })
      .catch((error) => {
        reportOperationalError(error, { source: 'NamedWorkspace', action: 'list' });
        if (current) {
          setSaved({ status: 'failed' });
        }
      });
    return () => {
      current = false;
    };
  }, [paletteOpen]);
  return saved;
}
