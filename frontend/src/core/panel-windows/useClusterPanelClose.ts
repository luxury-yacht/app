import { useEffect, useRef } from 'react';
import { reportOperationalError } from '@/utils/errorHandler';
import {
  acknowledgeClusterPanelClose,
  onClusterPanelCloseRequested,
  onClusterPanelCloseSettled,
} from './index';
import { usePanelLifecycleGuardRegistry } from './panelLifecycleGuards';

export function useClusterPanelClose(
  windowName: string,
  prepare: (transactionId: string, status: string, clusterId: string) => Promise<boolean>,
  panelClusterId?: string
) {
  const guards = usePanelLifecycleGuardRegistry();
  const pending = useRef(new Set<string>());
  useEffect(() => {
    const stopRequest = onClusterPanelCloseRequested((event) => {
      const { transactionId, clusterId } = event;
      if (event.windowName !== windowName || (panelClusterId && panelClusterId !== clusterId)) {
        return;
      }
      pending.current.add(transactionId);
      void prepare(transactionId, 'Closing cluster…', clusterId)
        .catch((error) => {
          reportOperationalError(error, {
            source: 'ClusterPanelClose',
            action: 'cluster-close-preflight',
            clusterId,
          });
          return false;
        })
        .then((approved) => {
          // A peer may have vetoed while we were flushing.
          return pending.current.has(transactionId)
            ? acknowledgeClusterPanelClose(windowName, transactionId, approved)
            : undefined;
        })
        .catch((error) => {
          if (!pending.current.has(transactionId)) {
            return;
          }
          guards.releaseTransfer(transactionId);
          reportOperationalError(error, {
            source: 'ClusterPanelClose',
            action: 'acknowledge-cluster-close',
            clusterId,
          });
        })
        .finally(() => pending.current.delete(transactionId));
    });
    const stopSettled = onClusterPanelCloseSettled((event) => {
      if (
        event.windowName === windowName &&
        (!panelClusterId || panelClusterId === event.clusterId)
      ) {
        pending.current.delete(event.transactionId);
        guards.releaseTransfer(event.transactionId);
      }
    });
    return () => {
      stopRequest();
      stopSettled();
    };
  }, [windowName, panelClusterId, guards, prepare]);
}
