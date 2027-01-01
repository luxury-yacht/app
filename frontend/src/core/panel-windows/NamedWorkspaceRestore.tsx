import { useCallback, useEffect, useRef, useState } from 'react';
import { AcknowledgeNamedWorkspaceRestore } from '@/core/backend-api';
import type { panelwindow } from '@/core/backend-api/models';
import { getWindowIdentity, onEvent } from '@/core/desktop-runtime';
import { useDockablePanelContext } from '@/ui/dockable';
import { reportOperationalError } from '@/utils/errorHandler';
import { workspaceGroupsMounted } from './tabTransfer';
import { workspaceFailureReason } from './useNamedWorkspaceCapture';
import { useNamedWorkspaceNotice } from './useNamedWorkspaceNotice';

interface RestoreProps {
  clusterIds: readonly string[];
  groups: panelwindow.WorkspaceGroup[];
  flush: () => Promise<void>;
}

// The directory mounts the saved panels through the regular reload path.
// The restore event only sizes the docks and asks for a mount confirmation.
export function NamedWorkspaceRestore({ clusterIds, groups, flush }: Readonly<RestoreProps>) {
  const name = getWindowIdentity();
  useNamedWorkspaceNotice(name);
  const { updateClusterGroupLayout } = useDockablePanelContext();
  const [expected, setExpected] = useState<panelwindow.WorkspaceGroup[] | null>(null);
  const started = useRef(false);
  const restoreDock = useCallback(
    (dock: panelwindow.NamedWorkspaceDockedGroup) => {
      const { group, width, height } = dock;
      const edge = group.groupId === 'bottom' ? 'bottom' : 'right';
      updateClusterGroupLayout(group.clusterId, edge, {
        ...(edge === 'right'
          ? { rightSize: { width, height } }
          : { bottomSize: { width, height } }),
        isMaximized: dock.maximized,
        isInitialized: true,
      });
    },
    [updateClusterGroupLayout]
  );
  useEffect(
    () =>
      onEvent('named-workspace:restore', (event) => {
        if (event.windowName !== name || started.current) {
          return;
        }
        started.current = true;
        try {
          if (event.clusterIds?.some((id) => !clusterIds.includes(id))) {
            throw new Error('A saved cluster could not be opened');
          }
          const docks = event.dockedGroups ?? [];
          docks.forEach(restoreDock);
          setExpected(docks.map(({ group }) => group));
        } catch (error) {
          void AcknowledgeNamedWorkspaceRestore(name, workspaceFailureReason(error)).catch(
            (ackError) =>
              reportOperationalError(ackError, { source: 'NamedWorkspace', action: 'restore' })
          );
        }
      }),
    [clusterIds, restoreDock, name]
  );

  useEffect(() => {
    if (!expected || !workspaceGroupsMounted(expected, groups)) {
      return;
    }
    setExpected(null);
    void flush()
      .then(
        () => AcknowledgeNamedWorkspaceRestore(name, ''),
        (error) => AcknowledgeNamedWorkspaceRestore(name, workspaceFailureReason(error))
      )
      .catch((error) =>
        reportOperationalError(error, { source: 'NamedWorkspace', action: 'acknowledgeRestore' })
      );
  }, [expected, groups, name, flush]);

  return null;
}
