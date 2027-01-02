import { useCallback, useEffect } from 'react';
import { focusWindow, getWindowIdentity } from '@/core/desktop-runtime';
import { useKubeconfig } from '@/modules/kubernetes/config/KubeconfigContext';
import { useYamlPanelGuard } from '@/modules/object-panel/components/ObjectPanel/Yaml/yamlPanelGuard';
import { useObjectPanelState } from '@/modules/object-panel/contexts/ObjectPanelStateContext';
import { reportOperationalError } from '@/utils/errorHandler';
import {
  acknowledgeWorkspaceWindowClose,
  closeClusterView,
  onWorkspaceCloseRequested,
} from './index';
import { preparePanelClose, usePanelLifecycleGuardRegistry } from './panelLifecycleGuards';
import { useApplicationQuitPreflight } from './useApplicationQuitPreflight';
import { useClusterPanelClose } from './useClusterPanelClose';
import { useFocusPanelBlocker } from './useFocusPanelBlocker';
import { rendererPage } from './useRendererReadiness';
import { usePanelWorkspaceSync } from './WorkspacePanelSync';

export function WorkspacePanelLifecycle() {
  const windowName = getWindowIdentity();
  const { managedClusterIds, registerClusterClosePreflight } = useKubeconfig();
  const { panelIdsForCluster } = useObjectPanelState();
  const focusPanelBlocker = useFocusPanelBlocker();
  useYamlPanelGuard();
  const guards = usePanelLifecycleGuardRegistry();
  const { flush, quiesceCluster } = usePanelWorkspaceSync();
  const preflight = useCallback(
    (
      clusterIds: readonly string[],
      transactionId: string,
      status: string,
      clusterId?: string,
      prepare = () => flush('close')
    ) => {
      const panelIds = clusterIds.flatMap((id) => panelIdsForCluster(id));
      return preparePanelClose({
        guards,
        transactionId,
        panelIds,
        status,
        clusterId,
        flush: prepare,
        focusBlocker: (blocker) => {
          focusPanelBlocker(blocker);
          void focusWindow(windowName).catch((error) =>
            reportOperationalError(error, {
              source: 'WorkspacePanelLifecycle',
              action: 'focus-close-blocker',
            })
          );
        },
      });
    },
    [panelIdsForCluster, guards, focusPanelBlocker, windowName, flush]
  );

  // Search path removal owns the selection queue and discards this layout.
  // A workspace checkpoint here could wait on the very command asking us.
  const prepareRemoval = useCallback(
    (transactionId: string, status: string, clusterId: string) =>
      preflight([clusterId], transactionId, status, clusterId, () => Promise.resolve()),
    [preflight]
  );
  useClusterPanelClose(windowName, prepareRemoval);

  const closeCluster = useCallback(
    async (clusterId: string, admitted: Promise<void>) => {
      const transactionId = `cluster-close-${globalThis.crypto.randomUUID()}`;
      let resume: ((closed: boolean) => void) | undefined;
      let closed = false;
      const release = () => {
        resume?.(closed);
        guards.releaseTransfer(transactionId);
      };
      try {
        const prepare = async () => {
          resume = await quiesceCluster(clusterId);
        };
        if (!(await preflight([clusterId], transactionId, '', clusterId, prepare))) {
          return null;
        }
        await admitted;
        closed = await closeClusterView(windowName, clusterId, rendererPage);
        // Keep the cluster guarded until its frontend selection has settled.
        return closed ? { committedClusterId: clusterId, release } : null;
      } finally {
        if (!closed) {
          release();
        }
      }
    },
    [preflight, guards, windowName, quiesceCluster]
  );
  useEffect(
    () => registerClusterClosePreflight(closeCluster),
    [registerClusterClosePreflight, closeCluster]
  );
  useEffect(
    () =>
      onWorkspaceCloseRequested((event) => {
        if (event.windowName !== windowName) {
          return;
        }
        const transactionId = `window-close-${globalThis.crypto.randomUUID()}`;
        void preflight(managedClusterIds, transactionId, 'Closing window…')
          .then((allowed) => (allowed ? acknowledgeWorkspaceWindowClose(windowName) : undefined))
          .catch((error) =>
            reportOperationalError(error, {
              source: 'WorkspacePanelLifecycle',
              action: 'close-app-view',
            })
          )
          .finally(() => guards.releaseTransfer(transactionId));
      }),
    [windowName, managedClusterIds, preflight, guards]
  );
  const prepareQuit = useCallback(
    (transactionId: string, status: string) => preflight(managedClusterIds, transactionId, status),
    [managedClusterIds, preflight]
  );
  useApplicationQuitPreflight(windowName, prepareQuit);
  return null;
}
