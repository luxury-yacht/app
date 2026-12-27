/**
 * frontend/src/shared/hooks/useNodeDrains.ts
 *
 * The drains of a node as the app itself keeps them. Unlike the node's maintenance
 * snapshot, this does not depend on the cluster: one that is reconnecting serves no new
 * snapshot, while its drain goes on, is cancelled, or ends.
 */

import { useCallback, useEffect, useRef, useState } from 'react';
import { readNodeDrains, requestAppState } from '@/core/app-state-access';
import { onEvent } from '@/core/desktop-runtime';
import { errorHandler } from '@/utils/errorHandler';

export type NodeDrains = Awaited<ReturnType<typeof readNodeDrains>>;

const UNREADABLE: NodeDrains = { version: 0, drains: [] };

/** `nodeDrains` is null until they were read. The backend's version tells which is newer. */
export const useNodeDrains = (
  clusterId: string,
  nodeName: string
): { nodeDrains: NodeDrains | null; refreshNodeDrains: () => Promise<void> } => {
  const [nodeDrains, setNodeDrains] = useState<NodeDrains | null>(null);
  const failureReported = useRef(false);

  const refreshNodeDrains = useCallback(async () => {
    try {
      const read = await requestAppState({
        resource: 'node-drains',
        adapter: 'runtime-read',
        read: () => readNodeDrains(clusterId.trim(), nodeName.trim()),
      });
      failureReported.current = false;
      setNodeDrains((current) => (current && current.version > read.version ? current : read));
    } catch (error) {
      // The snapshot still tells, and the backend refuses a second drain of a node.
      setNodeDrains((current) => current ?? UNREADABLE);
      if (failureReported.current) {
        return;
      }
      failureReported.current = true;
      errorHandler.handle(error instanceof Error ? error : new Error(String(error)), {
        source: 'node-drains-read',
      });
    }
  }, [clusterId, nodeName]);

  useEffect(() => {
    // Published when a drain starts, is cancelled or ends, in any window.
    const unsubscribe = onEvent('runtime-operations:list', () => void refreshNodeDrains());
    void refreshNodeDrains();
    return unsubscribe;
  }, [refreshNodeDrains]);

  return { nodeDrains, refreshNodeDrains };
};
