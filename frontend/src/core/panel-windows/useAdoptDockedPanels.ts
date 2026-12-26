import { useCallback, useEffect, useRef } from 'react';
import type { panelwindow } from '@/core/backend-api/models';
import type { ClusterPanelActivity } from './clusterPanelActivity';
import type { PanelPublicationQueue } from './publicationQueue';
import { hasUnlandedPanelClose } from './useClosedPanelIntents';

interface AdoptionOwner {
  windowName: string;
  activity: ClusterPanelActivity;
  queue: PanelPublicationQueue;
  local: Record<string, panelwindow.TabSnapshot[]>;
  isShown: (clusterId: string) => boolean;
  mount: (clusterId: string, panels: panelwindow.WorkspacePanel[]) => void;
}

// The directory outlives this renderer: after a reload or a crash it still docks
// the window's panels here, and opening one only focuses it. Panels it docks here
// that this renderer never had are therefore mounted where they were.
export function useAdoptDockedPanels({
  windowName,
  activity,
  queue,
  local,
  isShown,
  mount,
}: AdoptionOwner) {
  // Every panel this renderer has had. One it closed or gave up can still be in a
  // read made before the directory heard, and must not come back.
  const had = useRef(new Set<string>());
  // The panels shown here only because the directory lists them.
  const adopted = useRef(new Set<string>());
  useEffect(() => {
    for (const tab of Object.values(local).flat()) {
      had.current.add(tab.panelId);
    }
  }, [local]);

  const noteOpened = useCallback((panelId: string) => {
    had.current.add(panelId);
    adopted.current.delete(panelId);
  }, []);

  // The directory docks opened panels here even when a closing cluster's view did not
  // mount them. If the cluster stays open after all, a later read must find them.
  const noteUnmounted = useCallback((panels: panelwindow.WorkspacePanel[]) => {
    for (const { tab } of panels) {
      had.current.delete(tab.panelId);
    }
  }, []);

  // An adopted panel goes when the directory stops listing it, as when a workspace
  // switch gives up on this window. Forgotten, it can return with a later read.
  const releaseUnlisted = useCallback((panelId: string): boolean => {
    if (!adopted.current.delete(panelId)) {
      return false;
    }
    had.current.delete(panelId);
    return true;
  }, []);

  const adoptDockedPanels = useCallback(
    async (clusterId: string, panels: panelwindow.WorkspacePanel[]) => {
      const unknown = () =>
        panels.filter(
          ({ tab, location, transfer }) =>
            location.kind === 'docked' &&
            location.windowName === windowName &&
            !transfer &&
            !had.current.has(tab.panelId) &&
            // Closed before a crash of this renderer; the close outlived it.
            !hasUnlandedPanelClose(queue, clusterId, tab.panelId)
        );
      if (!unknown().length) {
        return;
      }
      // An open under way places its panel here before this renderer hears of it.
      await activity.settled(clusterId);
      const found = unknown().sort((a, b) => a.location.index - b.location.index);
      if (!found.length || !isShown(clusterId)) {
        return;
      }
      for (const { tab } of found) {
        had.current.add(tab.panelId);
        adopted.current.add(tab.panelId);
      }
      mount(clusterId, found);
    },
    [windowName, activity, queue, isShown, mount]
  );

  return { noteOpened, noteUnmounted, releaseUnlisted, adoptDockedPanels };
}
