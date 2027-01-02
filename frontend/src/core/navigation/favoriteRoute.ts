import type { Favorite } from '@/core/persistence/favorites';
import { canNavigateNamespace } from '@/modules/namespace/constants';
import type { NamespaceListItem } from '@/modules/namespace/contexts/NamespaceContext';

export type FavoriteRouteScope = 'global' | 'cluster' | 'namespace';

export interface FavoriteRoute {
  scope: FavoriteRouteScope;
  view: string;
}

/** Reads a saved favorite's route at the navigation boundary. */
export const resolveFavoriteRoute = (viewType: string, view: string): FavoriteRoute => ({
  scope: viewType === 'global' || viewType === 'namespace' ? viewType : 'cluster',
  view,
});

type FavoriteClusterTarget = Pick<Favorite, 'viewType' | 'view' | 'clusterId' | 'clusterSelection'>;
type FavoriteLocation = { selectedClusterId: string; selectedKubeconfig: string };

export const isClusterSpecificFavorite = (favorite: FavoriteClusterTarget): boolean =>
  resolveFavoriteRoute(favorite.viewType, favorite.view).scope !== 'global' &&
  Boolean(favorite.clusterId?.trim() || favorite.clusterSelection);

// Until the list arrives an explicit activation can still load it. Every
// populated list includes the synthetic All Namespaces entry.
export const favoriteNamespaceMissing = (
  favorite: Favorite,
  namespaces: readonly NamespaceListItem[]
): boolean =>
  resolveFavoriteRoute(favorite.viewType, favorite.view).scope === 'namespace' &&
  Boolean(favorite.namespace) &&
  namespaces.length > 0 &&
  !namespaces.some(
    (item) =>
      canNavigateNamespace(item) &&
      (item.scope === favorite.namespace || item.name === favorite.namespace)
  );

export const favoriteMatchesCluster = (
  favorite: FavoriteClusterTarget,
  location: FavoriteLocation
): boolean => {
  if (!isClusterSpecificFavorite(favorite)) {
    return true;
  }
  const clusterId = favorite.clusterId?.trim();
  return clusterId
    ? location.selectedClusterId === clusterId
    : location.selectedKubeconfig === favorite.clusterSelection;
};

// Only the target cluster can confirm that a favorite's namespace is missing.
export const canOpenFavorite = (
  favorite: Favorite,
  location: FavoriteLocation,
  namespaces: readonly NamespaceListItem[]
): boolean =>
  !favoriteMatchesCluster(favorite, location) || !favoriteNamespaceMissing(favorite, namespaces);
