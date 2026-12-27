/**
 * frontend/src/core/panel-windows/useFocusPanelBlocker.ts
 *
 * Brings forward the panel that keeps its cluster, window, or tab from closing
 * or moving. The panel can belong to a cluster that is not the one shown.
 */

import { useCallback, useEffect, useState } from 'react';
import { useViewState } from '@/core/contexts/ViewStateContext';
import { useKubeconfig } from '@/modules/kubernetes/config/KubeconfigContext';
import { useObjectPanelState } from '@/modules/object-panel/contexts/ObjectPanelStateContext';
import { useDockablePanelContext } from '@/ui/dockable';
import type { PanelLifecycleBlocker } from './panelLifecycleGuards';
import { useActivateCluster } from './useActivateCluster';

export const useFocusPanelBlocker = () => {
  const { managedClusterIds } = useKubeconfig();
  const { activateClusterWorkspace } = useViewState();
  const { panelIdsForCluster } = useObjectPanelState();
  const { focusPanel } = useDockablePanelContext();
  const activateCluster = useActivateCluster();
  const [pending, setPending] = useState<{ panelId: string; clusterId: string } | null>(null);

  // A cluster whose close was just refused stays hidden until that close has
  // unwound; it is shown once its tab is back.
  useEffect(() => {
    if (!pending || !activateCluster(pending.clusterId)) {
      return;
    }
    activateClusterWorkspace();
    focusPanel(pending.panelId, pending.clusterId);
    setPending(null);
  }, [pending, activateCluster, activateClusterWorkspace, focusPanel]);

  return useCallback(
    (blocker: PanelLifecycleBlocker) => {
      const { panelId } = blocker;
      const clusterId = managedClusterIds.find(
        (id) => panelId && panelIdsForCluster(id).includes(panelId)
      );
      if (panelId && clusterId) {
        setPending({ panelId, clusterId });
      }
      blocker.focus();
    },
    [managedClusterIds, panelIdsForCluster]
  );
};
