import type { Favorite } from '@/core/persistence/favorites';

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

export const isClusterSpecificFavorite = (favorite: FavoriteClusterTarget): boolean =>
  resolveFavoriteRoute(favorite.viewType, favorite.view).scope !== 'global' &&
  Boolean(favorite.clusterId?.trim() || favorite.clusterSelection);

export const favoriteMatchesCluster = (
  favorite: FavoriteClusterTarget,
  location: { selectedClusterId: string; selectedKubeconfig: string }
): boolean => {
  if (!isClusterSpecificFavorite(favorite)) {
    return true;
  }
  const clusterId = favorite.clusterId?.trim();
  return clusterId
    ? location.selectedClusterId === clusterId
    : location.selectedKubeconfig === favorite.clusterSelection;
};
