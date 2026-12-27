/**
 * frontend/src/core/capabilities/useActivePermissionCluster.ts
 *
 * Keeps this window's permission store on the window's cluster. Every window has a
 * store of its own, so the app window and each panel window use this.
 */

import { useClusterLifecycle } from '@core/contexts/ClusterLifecycleContext';
import { useEffect } from 'react';
import { isClusterOperationalState } from '@/core/contexts/clusterLifecycleState';
import { setActivePermissionCluster } from './permissionStore';

export const useActivePermissionCluster = (clusterId: string): void => {
  const { getClusterState } = useClusterLifecycle();
  const operational = clusterId ? isClusterOperationalState(getClusterState(clusterId)) : false;
  useEffect(() => {
    setActivePermissionCluster(clusterId, { operational });
  }, [clusterId, operational]);
};
