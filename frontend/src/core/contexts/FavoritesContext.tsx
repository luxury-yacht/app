/**
 * frontend/src/core/contexts/FavoritesContext.tsx
 *
 * React context that provides the favorites list and mutation functions
 * to the component tree. Manages pendingFavorite for navigation — when a
 * favorite is activated, this context waits for the cluster to be ready
 * then applies the view/namespace/sidebar state.
 */

import { useClusterLifecycle } from '@core/contexts/ClusterLifecycleContext';
import { useViewState } from '@core/contexts/ViewStateContext';
import { useKubeconfig } from '@modules/kubernetes/config/KubeconfigContext';
import { useNamespace } from '@modules/namespace/contexts/NamespaceContext';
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
import { isClusterOperationalState } from '@/core/contexts/clusterLifecycleState';
import { desktopRuntimeAvailable, onBroadcastEvent } from '@/core/desktop-runtime';
import {
  favoriteMatchesCluster,
  favoriteNamespaceMissing,
  isClusterSpecificFavorite,
  resolveFavoriteRoute,
} from '@/core/navigation/favoriteRoute';
import type { Favorite } from '@/core/persistence/favorites';
import {
  getFavoriteClusters,
  hydrateFavorites,
  addFavorite as persistAddFavorite,
  deleteFavorite as persistDeleteFavorite,
  setClusterFavorite as persistSetClusterFavorite,
  updateFavorite as persistUpdateFavorite,
  setFavoriteOrder,
  subscribeFavoriteClusters,
  subscribeFavorites,
} from '@/core/persistence/favorites';
import {
  parseClusterViewType,
  parseGlobalViewType,
  parseNamespaceViewType,
} from '@/types/navigation/views';

// ---------- Types ----------

interface FavoritesContextType {
  favorites: Favorite[];
  addFavorite: (fav: Favorite) => Promise<Favorite>;
  updateFavorite: (fav: Favorite) => Promise<void>;
  deleteFavorite: (id: string) => Promise<void>;
  reorderFavorites: (ids: string[]) => Promise<void>;
  /** Favorite clusters as kubeconfig selections (`<kubeconfig path>:<context>`). */
  favoriteClusters: readonly string[];
  setClusterFavorite: (selection: string, favorite: boolean) => Promise<void>;
  /** Set by navigateToFavorite — the favorite being navigated to. Views read this
   *  on mount to restore saved filter/table state, then clear it. */
  pendingFavorite: Favorite | null;
  /** Available only after navigation has been applied to a ready target. */
  favoriteToRestore: Favorite | null;
  setPendingFavorite: (fav: Favorite | null) => void;
}

// ---------- Context ----------

const FavoritesContext = createContext<FavoritesContextType | undefined>(undefined);

// ---------- Hook ----------

export const useFavorites = (): FavoritesContextType => {
  const context = useContext(FavoritesContext);
  if (!context) {
    throw new Error('useFavorites must be used within FavoritesProvider');
  }
  return context;
};

export const useOptionalFavorites = (): FavoritesContextType | undefined =>
  useContext(FavoritesContext);

// ---------- Provider ----------

interface FavoritesProviderProps {
  children: React.ReactNode;
}

type FavoriteRoute = ReturnType<typeof resolveFavoriteRoute>;
type ClusterLifecycle = ReturnType<typeof useClusterLifecycle>;
type ViewState = ReturnType<typeof useViewState>;
type NamespaceContext = ReturnType<typeof useNamespace>;

interface FavoriteNavigationReadiness {
  favorite: Favorite;
  route: FavoriteRoute;
  selectedKubeconfig: string;
  selectedClusterId: string;
  namespaceReady: boolean;
  getClusterState: ClusterLifecycle['getClusterState'];
}

const isFavoriteClusterOperational = ({
  favorite,
  selectedKubeconfig,
  selectedClusterId,
  getClusterState,
}: FavoriteNavigationReadiness): boolean => {
  if (!favoriteMatchesCluster(favorite, { selectedClusterId, selectedKubeconfig })) {
    return false;
  }
  if (!isClusterSpecificFavorite(favorite)) {
    return !selectedClusterId || isClusterOperationalState(getClusterState(selectedClusterId));
  }
  return isClusterOperationalState(
    getClusterState(favorite.clusterId?.trim() || selectedClusterId)
  );
};

const canApplyFavoriteNavigation = (readiness: FavoriteNavigationReadiness): boolean =>
  isFavoriteClusterOperational(readiness) &&
  (readiness.route.scope !== 'namespace' || readiness.namespaceReady);

const applyNamespaceFavoriteNavigation = (
  favorite: Favorite,
  viewState: ViewState,
  namespaceContext: NamespaceContext
) => {
  viewState.setViewType('namespace');
  if (favorite.namespace) {
    namespaceContext.setSelectedNamespace(favorite.namespace);
    viewState.onNamespaceSelect(favorite.namespace);
  }
  const favoriteTab = parseNamespaceViewType(favorite.view);
  if (favoriteTab) {
    viewState.setActiveNamespaceTab(favoriteTab);
  }
  viewState.setSidebarSelection({ type: 'namespace', value: favorite.namespace || '' });
};

const applyFavoriteNavigation = (
  favorite: Favorite,
  route: FavoriteRoute,
  viewState: ViewState,
  namespaceContext: NamespaceContext
) => {
  if (route.scope === 'global') {
    const globalView = parseGlobalViewType(route.view);
    if (globalView) {
      viewState.navigateToGlobal(globalView);
    }
    return;
  }
  if (route.scope === 'namespace') {
    applyNamespaceFavoriteNavigation(favorite, viewState, namespaceContext);
    return;
  }
  viewState.setViewType('cluster');
  viewState.setActiveClusterView(parseClusterViewType(favorite.view) ?? null);
  viewState.setSidebarSelection({ type: 'cluster', value: 'cluster' });
};

export const FavoritesProvider: React.FC<FavoritesProviderProps> = ({ children }) => {
  const [favorites, setFavorites] = useState<Favorite[]>([]);
  const [favoriteClusters, setFavoriteClusters] = useState<readonly string[]>([]);
  const [pendingNavigation, setPendingNavigation] = useState<{
    favorite: Favorite;
    originClusterId?: string;
    phase: 'waiting' | 'restoring';
  } | null>(null);
  const { selectedKubeconfig, selectedClusterId, setActiveKubeconfig, initialClusterSelection } =
    useKubeconfig();
  // A generic favorite belongs to the tab that invoked it, including
  // while waiting for namespaces and restoring saved table filters.
  if (
    pendingNavigation?.originClusterId !== undefined &&
    pendingNavigation.originClusterId !== selectedClusterId
  ) {
    setPendingNavigation(null);
  }
  const pendingFavorite = pendingNavigation?.favorite ?? null;
  const setPendingFavorite = useCallback(
    (favorite: Favorite | null) => {
      if (!favorite) {
        setPendingNavigation(null);
        return;
      }
      const { scope } = resolveFavoriteRoute(favorite.viewType, favorite.view);
      const originClusterId =
        scope !== 'global' && !isClusterSpecificFavorite(favorite) ? selectedClusterId : undefined;
      if (
        scope === 'namespace' &&
        initialClusterSelection &&
        favoriteMatchesCluster(favorite, { selectedClusterId, selectedKubeconfig })
      ) {
        setActiveKubeconfig(selectedKubeconfig);
      }
      setPendingNavigation({ favorite, originClusterId, phase: 'waiting' });
    },
    [initialClusterSelection, selectedClusterId, selectedKubeconfig, setActiveKubeconfig]
  );
  const { getClusterState } = useClusterLifecycle();
  const viewState = useViewState();
  const namespaceCtx = useNamespace();
  const namespaceReady = namespaceCtx.namespaceReady;
  const pendingClusterId = pendingFavorite?.clusterId?.trim() || selectedClusterId;
  const pendingClusterState = pendingClusterId ? getClusterState(pendingClusterId) : undefined;
  const pendingProgressKey = `${pendingClusterId}\u0000${pendingClusterState ?? ''}`;
  const pendingProgressRef = useRef('');

  const { setPendingNamespaceLookup } = namespaceCtx;
  const lookup = pendingNavigation?.phase === 'waiting' ? pendingNavigation.favorite : null;
  useEffect(() => {
    if (
      viewState.viewType !== 'global' ||
      !lookup ||
      resolveFavoriteRoute(lookup.viewType, lookup.view).scope !== 'namespace' ||
      !favoriteMatchesCluster(lookup, { selectedClusterId, selectedKubeconfig })
    ) {
      return;
    }
    setPendingNamespaceLookup(selectedClusterId);
    return () => setPendingNamespaceLookup();
  }, [
    lookup,
    selectedClusterId,
    selectedKubeconfig,
    setPendingNamespaceLookup,
    viewState.viewType,
  ]);

  useEffect(() => {
    if (!pendingFavorite) {
      return;
    }
    pendingProgressRef.current = pendingProgressKey;
    const timer = window.setTimeout(() => {
      setPendingNavigation((current) =>
        current?.favorite === pendingFavorite && pendingProgressRef.current === pendingProgressKey
          ? null
          : current
      );
    }, 15_000);
    return () => window.clearTimeout(timer);
  }, [pendingFavorite, pendingProgressKey]);

  // Hydrate the favorites cache from the backend on mount.
  useEffect(() => {
    let active = true;
    // hydrateFavorites reports backend failures itself and never rejects.
    void hydrateFavorites().then((favs) => {
      if (active) {
        setFavorites(favs);
        setFavoriteClusters(getFavoriteClusters());
      }
    });
    return () => {
      active = false;
    };
  }, []);

  // Subscribe to persistence-layer change events so React state stays in sync
  // with mutations that happen outside this provider (e.g. another window).
  useEffect(() => {
    return subscribeFavorites((favs) => {
      setFavorites(favs);
    });
  }, []);
  useEffect(() => subscribeFavoriteClusters(setFavoriteClusters), []);

  // A window that saves favorites tells every window to reload favorites.json.
  useEffect(
    () =>
      desktopRuntimeAvailable()
        ? onBroadcastEvent('favorites:library-changed', () => {
            // hydrateFavorites reports backend failures itself and never rejects.
            void hydrateFavorites({ force: true });
          })
        : undefined,
    []
  );

  const readyFavorite =
    pendingFavorite &&
    canApplyFavoriteNavigation({
      favorite: pendingFavorite,
      route: resolveFavoriteRoute(pendingFavorite.viewType, pendingFavorite.view),
      selectedKubeconfig,
      selectedClusterId,
      namespaceReady,
      getClusterState,
    })
      ? pendingFavorite
      : null;
  const favoriteToRestore = pendingNavigation?.phase === 'restoring' ? readyFavorite : null;

  // The table consumer receives the favorite only after navigation has been applied.
  useEffect(() => {
    if (!readyFavorite || pendingNavigation?.phase !== 'waiting') {
      return;
    }
    if (favoriteNamespaceMissing(readyFavorite, namespaceCtx.namespaces)) {
      setPendingNavigation(null);
      return;
    }
    applyFavoriteNavigation(
      readyFavorite,
      resolveFavoriteRoute(readyFavorite.viewType, readyFavorite.view),
      viewState,
      namespaceCtx
    );
    setPendingNavigation((current) =>
      current === pendingNavigation ? { ...current, phase: 'restoring' } : current
    );
  }, [readyFavorite, pendingNavigation, viewState, namespaceCtx]);

  // ---------- Context value ----------

  const value = useMemo<FavoritesContextType>(
    () => ({
      favorites,
      addFavorite: persistAddFavorite,
      updateFavorite: persistUpdateFavorite,
      deleteFavorite: persistDeleteFavorite,
      reorderFavorites: setFavoriteOrder,
      favoriteClusters,
      setClusterFavorite: persistSetClusterFavorite,
      pendingFavorite,
      favoriteToRestore,
      setPendingFavorite,
    }),
    [favorites, favoriteClusters, pendingFavorite, favoriteToRestore, setPendingFavorite]
  );

  return <FavoritesContext.Provider value={value}>{children}</FavoritesContext.Provider>;
};
