import { useSyncExternalStore } from 'react';
import { clusterView, workspaceViews } from './workspaceViews';

export const useWorkspaceViews = () =>
  useSyncExternalStore(
    workspaceViews.subscribe,
    workspaceViews.getSnapshot,
    workspaceViews.getSnapshot
  );

export function useClusterView(clusterId: string) {
  const read = () => clusterView(workspaceViews.getSnapshot(), clusterId);
  return useSyncExternalStore(workspaceViews.subscribe, read, read);
}
