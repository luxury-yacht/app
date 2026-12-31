import { useCallback, useEffect, useRef, useState } from 'react';
import { AcknowledgeNamedWorkspaceRestore } from '@/core/backend-api';
import type { panelwindow } from '@/core/backend-api/models';
import { getWindowIdentity, onEvent } from '@/core/desktop-runtime';
import { useObjectPanelState } from '@/modules/object-panel/contexts/ObjectPanelStateContext';
import { useDockablePanelContext } from '@/ui/dockable';
import { reportOperationalError } from '@/utils/errorHandler';
import { workspaceFailureReason } from './useNamedWorkspaceCapture';
import { useNamedWorkspaceNotice } from './useNamedWorkspaceNotice';
import { useRestoreWorkspacePanels } from './useRestoreWorkspacePanels';
import { usePanelWorkspaceSync } from './WorkspacePanelSync';

type SavedWindow = panelwindow.NamedWorkspaceAppWindow;

// The directory restores routes, tab order and table settings before
// bootstrap. This handler only rebuilds dock geometry and confirms mounts.
export function NamedWorkspaceRestore() {
  const name = getWindowIdentity();
  const sync = usePanelWorkspaceSync();
  useNamedWorkspaceNotice(name);
  const { updateClusterGroupLayout } = useDockablePanelContext();
  const { panelIdsForCluster } = useObjectPanelState();
  const restorePanels = useRestoreWorkspacePanels();
  const [mounted, setMounted] = useState<SavedWindow | null>(null);
  const started = useRef(false);
  const restoreDock = useCallback(
    (dock: panelwindow.NamedWorkspaceDockedGroup) => {
      const { group, width, height } = dock;
      const edge = group.groupId === 'bottom' ? 'bottom' : 'right';
      restorePanels(group, edge);
      updateClusterGroupLayout(group.clusterId, edge, {
        ...(edge === 'right'
          ? { rightSize: { width, height } }
          : { bottomSize: { width, height } }),
        isMaximized: dock.maximized,
        isInitialized: true,
      });
    },
    [restorePanels, updateClusterGroupLayout]
  );
  useEffect(
    () =>
      onEvent('named-workspace:restore', (event) => {
        if (event.windowName !== name || started.current) {
          return;
        }
        started.current = true;
        try {
          event.window.dockedGroups?.forEach(restoreDock);
          setMounted(event.window);
        } catch (failure) {
          void AcknowledgeNamedWorkspaceRestore(name, workspaceFailureReason(failure)).catch(
            (error) =>
              reportOperationalError(error, { source: 'NamedWorkspace', action: 'restore' })
          );
        }
      }),
    [restoreDock, name]
  );

  useEffect(() => {
    if (!mounted) {
      return;
    }
    const panelsReady = (mounted.dockedGroups ?? []).every(({ group }) => {
      const ids = panelIdsForCluster(group.clusterId);
      return (group.tabs ?? []).every(({ panelId }) => ids.includes(panelId));
    });
    if (!panelsReady) {
      return;
    }
    setMounted(null);
    void sync
      .flush()
      .then(
        () => AcknowledgeNamedWorkspaceRestore(name, ''),
        (error) => AcknowledgeNamedWorkspaceRestore(name, workspaceFailureReason(error))
      )
      .catch((error) =>
        reportOperationalError(error, { source: 'NamedWorkspace', action: 'acknowledgeRestore' })
      );
  }, [mounted, name, panelIdsForCluster, sync]);

  return null;
}
