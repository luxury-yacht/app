import type { types } from '@core/backend-api/models';
import type { NodeDrainOperationPermissions } from '@shared/hooks/nodeActionPermissions';
import type { RunningDrain } from '@shared/hooks/useRunningDrain';
import type { NodeMaintenanceDrainJob } from '@/core/refresh/types';

export const MAX_NODE_DRAIN_GRACE_SECONDS = 900;
export const DEFAULT_NODE_DRAIN_TIMEOUT_SECONDS = 300;

export type DrainOptionsState = Omit<
  types.DrainNodeOptions,
  'gracePeriodSeconds' | 'timeoutSeconds'
> & {
  gracePeriodSeconds?: number;
  timeoutSeconds?: number;
};

export interface DrainJobPresentation {
  activeDrainJob: NodeMaintenanceDrainJob | null;
  primaryDrainJob: NodeMaintenanceDrainJob | null;
  earlierDrains: NodeMaintenanceDrainJob[];
  isRetry: boolean;
  closeLabel: 'Cancel' | 'Close';
}

export const normalizeGraceSeconds = (value: number): number => {
  if (!Number.isFinite(value)) {
    return 30;
  }
  return Math.min(MAX_NODE_DRAIN_GRACE_SECONDS, Math.max(1, Math.floor(value)));
};

export const normalizeTimeoutSeconds = (value: number): number => {
  if (!Number.isFinite(value)) {
    return DEFAULT_NODE_DRAIN_TIMEOUT_SECONDS;
  }
  return Math.max(1, Math.floor(value));
};

export const hasPositiveDrainOption = (value: number | null | undefined): boolean =>
  value !== null && value !== undefined && value > 0;

export const buildDrainOptionsPayload = (options: DrainOptionsState): types.DrainNodeOptions => {
  const payload: types.DrainNodeOptions = {
    ignoreDaemonSets: options.ignoreDaemonSets,
    deleteEmptyDirData: options.deleteEmptyDirData,
    force: options.force,
    disableEviction: options.disableEviction,
    skipWaitForPodsToTerminate: options.skipWaitForPodsToTerminate,
  };
  if (options.gracePeriodSeconds !== null && options.gracePeriodSeconds !== undefined) {
    payload.gracePeriodSeconds = normalizeGraceSeconds(options.gracePeriodSeconds);
  }
  if (hasPositiveDrainOption(options.timeoutSeconds)) {
    payload.timeoutSeconds = normalizeTimeoutSeconds(options.timeoutSeconds as number);
  }
  return payload;
};

const resolveNodeMutationPermissionReason = (
  permissions: NodeDrainOperationPermissions
): string | null => {
  if (!permissions.nodeMutation || permissions.nodeMutation.pending) {
    return 'Checking Node maintenance permissions…';
  }
  if (!permissions.nodeMutation.allowed) {
    return 'You need permission to get and patch this Node before starting a drain.';
  }
  return null;
};

export const resolveDrainStartPermissionReason = (
  permissions: NodeDrainOperationPermissions | undefined,
  disableEviction: boolean
): string | null => {
  if (!permissions) {
    return null;
  }
  const nodeReason = resolveNodeMutationPermissionReason(permissions);
  if (nodeReason) {
    return nodeReason;
  }

  const selectedPodPermission = disableEviction
    ? permissions.podDelete
    : permissions.podEvictionCreate;
  if (!selectedPodPermission || selectedPodPermission.pending) {
    return disableEviction
      ? 'Checking Pod delete permission…'
      : 'Checking Pod eviction permission…';
  }
  if (selectedPodPermission.allowed) {
    return null;
  }
  return disableEviction
    ? 'You need permission to delete Pods before using Delete instead of evict.'
    : 'You need permission to create Pod evictions before starting a drain.';
};

/**
 * Adds a drain that runs but that the node's maintenance state does not list yet. No more
 * is known about it than that it runs.
 */
export const withRunningDrain = (
  drains: NodeMaintenanceDrainJob[],
  running: RunningDrain | null
): NodeMaintenanceDrainJob[] => {
  if (!running?.target || drains.some(({ id }) => id === running.id)) {
    return drains;
  }
  const job: NodeMaintenanceDrainJob = {
    clusterId: running.clusterId,
    id: running.id,
    nodeName: running.target.name ?? '',
    status: 'running',
    startedAt: Date.parse(running.startedAt),
    // Its options only word its progress, which is not known either.
    options: {
      ignoreDaemonSets: false,
      deleteEmptyDirData: false,
      force: false,
      disableEviction: false,
      skipWaitForPodsToTerminate: false,
    },
  };
  return [job, ...drains];
};

/**
 * Shows a drain whose cancel was accepted as canceling, as the backend does. Its next
 * state can be a while: a cluster that is reconnecting serves none.
 */
export const withAcceptedCancel = (
  drains: NodeMaintenanceDrainJob[],
  jobId: string | null
): NodeMaintenanceDrainJob[] =>
  drains.map((job) =>
    job.id === jobId && job.status === 'running' ? { ...job, status: 'canceling' } : job
  );

export const buildDrainJobPresentation = (
  drains: NodeMaintenanceDrainJob[]
): DrainJobPresentation => {
  const activeDrainJob =
    drains.find((job) => job.status === 'running' || job.status === 'canceling') ?? null;
  const mostRecentJob = drains[0] ?? null;
  const primaryDrainJob = activeDrainJob ?? mostRecentJob;
  const earlierDrains = primaryDrainJob
    ? drains.filter((job) => job.id !== primaryDrainJob.id)
    : drains;
  const terminalStatus = activeDrainJob ? null : (mostRecentJob?.status ?? null);
  return {
    activeDrainJob,
    primaryDrainJob,
    earlierDrains,
    isRetry: terminalStatus === 'failed' || terminalStatus === 'cancelled',
    closeLabel: mostRecentJob ? 'Close' : 'Cancel',
  };
};

export const resolveDrainStartLabel = (pending: boolean, isRetry: boolean): string => {
  if (pending) {
    return 'Starting…';
  }
  return isRetry ? 'Retry' : 'Drain';
};
