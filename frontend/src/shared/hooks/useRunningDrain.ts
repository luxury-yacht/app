/**
 * frontend/src/shared/hooks/useRunningDrain.ts
 *
 * The drain that the backend runs on a node. Unlike the node's maintenance state, this
 * does not depend on the cluster: one that is reconnecting serves no new state, while
 * its drain goes on.
 */

import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { readRuntimeOperations, requestAppState } from '@/core/app-state-access';
import { onEvent } from '@/core/desktop-runtime';
import { errorHandler } from '@/utils/errorHandler';

type RuntimeOperations = Awaited<ReturnType<typeof readRuntimeOperations>>;

export type RunningDrain = RuntimeOperations[number];

export const useRunningDrain = (
  clusterId: string,
  nodeName: string
): { runningDrain: RunningDrain | null; readRunningDrain: () => Promise<void> } => {
  const [operations, setOperations] = useState<RuntimeOperations>([]);
  const eventCountRef = useRef(0);

  const readRunningDrain = useCallback(async () => {
    const eventCount = eventCountRef.current;
    try {
      const listed = await requestAppState({
        resource: 'runtime-operations',
        adapter: 'runtime-read',
        read: readRuntimeOperations,
      });
      // The latest list always comes as an event, so a read must not replace one.
      if (eventCount === eventCountRef.current) {
        setOperations(listed);
      }
    } catch (error) {
      errorHandler.handle(error instanceof Error ? error : new Error(String(error)), {
        source: 'running-drain-read',
      });
    }
  }, []);

  useEffect(() => {
    const unsubscribe = onEvent('runtime-operations:list', (listed) => {
      eventCountRef.current += 1;
      setOperations(listed ?? []);
    });
    void readRunningDrain();
    return unsubscribe;
  }, [readRunningDrain]);

  const runningDrain = useMemo(() => {
    // The backend keeps node names of drains in lower case.
    const name = nodeName.trim().toLowerCase();
    return (
      operations.find(
        ({ type, target }) =>
          type === 'drain' && target?.clusterId === clusterId.trim() && target.name === name
      ) ?? null
    );
  }, [clusterId, nodeName, operations]);

  return { runningDrain, readRunningDrain };
};
