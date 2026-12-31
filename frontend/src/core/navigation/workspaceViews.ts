/**
 * One synchronous owner for the logical views of a workspace window. Selection
 * of the active cluster belongs to the cluster workspace, and panel placement
 * belongs to the panel directory. Neither is inferred from the current route.
 */
import type {
  ClusterViewType,
  GlobalViewType,
  NamespaceViewType,
  ViewType,
} from '@/types/navigation/views';

export interface NavigationTabState {
  viewType: Exclude<ViewType, 'global'>;
  previousView: Exclude<ViewType, 'global'>;
  activeNamespaceView: NamespaceViewType;
  activeClusterView: ClusterViewType | null;
}

export type ClusterNavigationTarget =
  | { viewType: 'overview' | 'cluster'; activeClusterView: ClusterViewType | null }
  | { viewType: 'namespace'; activeNamespaceView: NamespaceViewType };

export type SidebarSelectionType =
  | { type: 'cluster'; value: 'cluster' }
  | { type: 'namespace'; value: string }
  | { type: 'overview'; value: 'overview' }
  | null;

export interface ClusterView {
  navigation: NavigationTabState;
  sidebar: SidebarSelectionType;
  namespace?: string;
}

export type ClusterRoute = ClusterView & { clusterId: string };
export type NavigationWorkspace = 'cluster' | 'global';

export interface WorkspaceSnapshot {
  readonly revision: number;
  readonly workspace: NavigationWorkspace;
  readonly activeGlobalView: GlobalViewType;
  readonly activeClusterId: string;
  readonly clusters: ReadonlyMap<string, ClusterView>;
}

export const DEFAULT_NAVIGATION_STATE: NavigationTabState = {
  viewType: 'overview',
  previousView: 'overview',
  activeNamespaceView: 'workloads',
  activeClusterView: null,
};

const OVERVIEW: ClusterView = {
  navigation: DEFAULT_NAVIGATION_STATE,
  sidebar: { type: 'overview', value: 'overview' },
};

const EMPTY: WorkspaceSnapshot = {
  revision: 0,
  workspace: 'cluster',
  activeGlobalView: 'fleet',
  activeClusterId: '',
  clusters: new Map(),
};

export const resolveNavigationWorkspace = (
  workspace: NavigationWorkspace,
  openClusterCount: number
): NavigationWorkspace => (workspace === 'global' && openClusterCount > 1 ? 'global' : 'cluster');

export const clusterView = (snapshot: WorkspaceSnapshot, clusterId: string): ClusterView =>
  snapshot.clusters.get(clusterId) ?? OVERVIEW;

// A tab transfer or a saved window also includes table persistence. Project
// just the navigation fields so no transferred payload enters a checkpoint.
function localView({ navigation, namespace, sidebar }: ClusterView): ClusterView {
  const { viewType, previousView, activeNamespaceView, activeClusterView } = navigation;
  return {
    navigation: { viewType, previousView, activeNamespaceView, activeClusterView },
    namespace: namespace?.trim() || undefined,
    sidebar: sidebarSelection(sidebar),
  };
}

function sidebarSelection(selection: SidebarSelectionType): SidebarSelectionType {
  switch (selection?.type) {
    case 'namespace':
      return { type: 'namespace', value: selection.value };
    case 'cluster':
      return { type: 'cluster', value: 'cluster' };
    default:
      return OVERVIEW.sidebar;
  }
}

export function routeMap(routes: readonly ClusterRoute[]): Map<string, ClusterView> {
  return new Map(routes.map((route) => [route.clusterId, localView(route)]));
}

export class WorkspaceViews {
  private state = EMPTY;
  private readonly listeners = new Set<() => void>();

  getSnapshot = () => this.state;
  subscribe = (listener: () => void) => {
    this.listeners.add(listener);
    return () => {
      this.listeners.delete(listener);
    };
  };

  // Called by window bootstrap before rendering, never during a React remount.
  initialize(snapshot: WorkspaceSnapshot = EMPTY) {
    this.state = snapshot;
  }

  private commit(changes: Partial<Omit<WorkspaceSnapshot, 'revision'>>) {
    this.state = { ...this.state, ...changes, revision: this.state.revision + 1 };
    this.listeners.forEach((listener) => {
      listener();
    });
  }

  private update(
    clusterId: string,
    changes: Partial<ClusterView>,
    workspace = this.state.workspace
  ) {
    const id = clusterId.trim();
    if (!id) {
      return;
    }
    const current = clusterView(this.state, id);
    const next = { ...current, ...changes };
    if (workspace === this.state.workspace && sameView(current, next)) {
      return;
    }
    this.commit({ clusters: new Map(this.state.clusters).set(id, next), workspace });
  }

  // Only a committed close removes state. An optimistically hidden tab may
  // come back if its dirty-panel guard vetoes the close.
  reconcileSelection(clusterIds: readonly string[], activeClusterId: string) {
    const allowed = new Set(clusterIds);
    const workspace = resolveNavigationWorkspace(this.state.workspace, allowed.size);
    const clusters = new Map([...this.state.clusters].filter(([id]) => allowed.has(id)));
    if (
      clusters.size !== this.state.clusters.size ||
      workspace !== this.state.workspace ||
      activeClusterId !== this.state.activeClusterId
    ) {
      this.commit({ clusters, workspace, activeClusterId });
    }
  }

  selectCluster(activeClusterId: string) {
    if (activeClusterId !== this.state.activeClusterId) {
      this.commit({ activeClusterId });
    }
  }

  restoreTab(route: ClusterRoute) {
    this.update(route.clusterId, localView(route));
  }

  getNavigation = (clusterId: string) => clusterView(this.state, clusterId).navigation;
  getNamespace = (clusterId: string) => clusterView(this.state, clusterId).namespace;

  setNamespace = (clusterId: string, namespace?: string) => {
    this.update(clusterId, { namespace: namespace?.trim() || undefined });
  };

  setSidebar = (clusterId: string, sidebar: SidebarSelectionType) => {
    this.update(clusterId, { sidebar: sidebarSelection(sidebar) });
  };

  patchNavigation(clusterId: string, patch: Partial<NavigationTabState>) {
    this.update(clusterId, { navigation: { ...this.getNavigation(clusterId), ...patch } });
  }

  prepareTarget = (clusterId: string, target: ClusterNavigationTarget) => {
    const id = clusterId.trim();
    this.patchNavigation(id, { ...target, previousView: this.getNavigation(id).viewType });
  };

  activateCluster = () => {
    if (this.state.workspace !== 'cluster') {
      this.commit({ workspace: 'cluster' });
    }
  };

  navigateToGlobal(count: number, activeGlobalView = this.state.activeGlobalView) {
    if (
      count < 2 ||
      (this.state.workspace === 'global' && this.state.activeGlobalView === activeGlobalView)
    ) {
      return;
    }
    this.commit({ workspace: 'global', activeGlobalView });
  }

  navigate(
    clusterId: string,
    viewType: NavigationTabState['viewType'],
    remember = false,
    sidebar?: SidebarSelectionType
  ) {
    const current = this.getNavigation(clusterId);
    const previousView = remember ? current.viewType : current.previousView;
    this.update(
      clusterId,
      {
        navigation: { ...current, viewType, previousView },
        ...(sidebar !== undefined ? { sidebar } : {}),
      },
      'cluster'
    );
  }

  selectNamespace(clusterId: string, namespace: string) {
    const current = this.getNavigation(clusterId);
    const activeNamespaceView =
      this.state.workspace === 'cluster' && current.viewType === 'namespace'
        ? current.activeNamespaceView
        : 'workloads';
    this.update(
      clusterId,
      {
        navigation: { ...current, viewType: 'namespace', activeNamespaceView },
        sidebar: { type: 'namespace', value: namespace },
        namespace: namespace.trim() || undefined,
      },
      'cluster'
    );
  }

  reset(clusterId: string) {
    const clusters = new Map(this.state.clusters);
    clusters.delete(clusterId);
    this.commit({ clusters, workspace: 'cluster', activeGlobalView: 'fleet' });
  }
}

function sameView(a: ClusterView, b: ClusterView): boolean {
  return (
    a.namespace === b.namespace &&
    // Selecting the same destination again reveals a collapsed namespace
    // or extension group. Preserve that explicit selection event.
    a.sidebar === b.sidebar &&
    a.navigation.viewType === b.navigation.viewType &&
    a.navigation.previousView === b.navigation.previousView &&
    a.navigation.activeNamespaceView === b.navigation.activeNamespaceView &&
    a.navigation.activeClusterView === b.navigation.activeClusterView
  );
}

// Each Wails renderer has a separate JavaScript realm.
export const workspaceViews = new WorkspaceViews();
