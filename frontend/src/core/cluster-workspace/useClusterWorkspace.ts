import { useCallback, useEffect, useMemo, useSyncExternalStore } from 'react';
import { clusterDisplayNames } from './clusterDisplayName';
import { clusterWorkspaceStore } from './clusterWorkspaceStore';

export const useClusterWorkspaceSnapshot = () => {
  useEffect(() => clusterWorkspaceStore.acquire(), []);
  return useSyncExternalStore(
    clusterWorkspaceStore.subscribe,
    clusterWorkspaceStore.getSnapshot,
    clusterWorkspaceStore.getSnapshot
  );
};

export const useClusterNameResolver = () => {
  const { clusters } = useClusterWorkspaceSnapshot();
  const names = useMemo(() => clusterDisplayNames(clusters), [clusters]);
  return useCallback(
    (clusterId: string | null | undefined): string | undefined =>
      names.get(clusterId?.trim() ?? '') || undefined,
    [names]
  );
};
