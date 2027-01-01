import type React from 'react';
import { CLUSTER_DATA_AUTO_REFRESH_DISABLED_MESSAGE } from '@/core/refresh/loadingPolicy';

interface ClusterDataPausedStateProps {
  className?: string;
  message?: string;
}

const ClusterDataPausedState: React.FC<ClusterDataPausedStateProps> = ({
  className,
  message = CLUSTER_DATA_AUTO_REFRESH_DISABLED_MESSAGE,
}) => {
  return <output className={className}>{message}</output>;
};

export default ClusterDataPausedState;
