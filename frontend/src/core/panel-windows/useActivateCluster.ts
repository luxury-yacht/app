import { useCallback } from 'react';
import { useKubeconfig } from '@/modules/kubernetes/config/KubeconfigContext';

/** Shows a cluster this window has open; false when it has none by that id. */
export const useActivateCluster = () => {
  const { selectedKubeconfigs, getClusterMeta, setActiveKubeconfig } = useKubeconfig();
  return useCallback(
    (clusterId: string): boolean => {
      const selection = selectedKubeconfigs.find(
        (candidate) => getClusterMeta(candidate).id === clusterId
      );
      if (!selection) {
        return false;
      }
      setActiveKubeconfig(selection);
      return true;
    },
    [selectedKubeconfigs, getClusterMeta, setActiveKubeconfig]
  );
};
