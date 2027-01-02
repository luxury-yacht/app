import { useCallback, useEffect, useEffectEvent, useRef, useState } from 'react';
import { eventBus } from '@/core/events';

// Both events follow publication of a new access decision for one cluster.
export function onClusterAccessChange(invalidate: (event: { clusterId: string }) => void) {
  const offPermissions = eventBus.on('cluster:permissions-changed', invalidate);
  const offScope = eventBus.on('cluster:scope-changed', invalidate);
  return () => {
    offPermissions();
    offScope();
  };
}

// Access changes invalidate projected data even when the next read
// has the same address. Fence callbacks synchronously before React rerenders.
export function useClusterAccessEpoch(clusterId: string | null | undefined, discard: () => void) {
  const accessEpoch = useRef(0);
  const [accessRevision, setAccessRevision] = useState(0);
  const invalidate = useEffectEvent((event: { clusterId: string }) => {
    if (event.clusterId !== clusterId) {
      return;
    }
    accessEpoch.current++;
    discard();
    setAccessRevision(accessEpoch.current);
  });
  useEffect(() => onClusterAccessChange(invalidate), []);
  const hasCurrentAccess = useCallback(
    () => accessEpoch.current === accessRevision,
    [accessRevision]
  );
  return { hasCurrentAccess, accessRevision };
}
