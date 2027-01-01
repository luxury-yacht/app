/**
 * frontend/src/shared/components/modals/DrainNodeModal.tsx
 *
 * Modal that owns the drain workflow for a single Node. Renders a drain
 * options form when the node has no active drain job and switches to a live
 * progress card once one is running. The modal is dismissible while a drain
 * runs — users reattach via the drain icon next to the node's status.
 */

import { buildObjectActionTarget, runStartDrain } from '@shared/actions/objectActionClient';
import {
  type NodeDrainOperationPermissions,
  resolveDrainStartPermissionStatus,
} from '@shared/hooks/nodeActionPermissions';
import { useNodeDrains } from '@shared/hooks/useNodeDrains';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { CancelDrainNodeJob } from '@/core/backend-api';
import { requestRefreshDomain, useScopedRefreshDomainLifecycle } from '@/core/data-access';
import { useRefreshScopedDomain } from '@/core/refresh';
import { useAutoRefreshLoadingState } from '@/core/refresh/hooks/useAutoRefreshLoadingState';
import { applyPassiveLoadingPolicy } from '@/core/refresh/loadingPolicy';
import { buildRefreshScope } from '@/core/refresh/scopeSelector';
import type { NodeMaintenanceSnapshotPayload } from '@/core/refresh/types';
import { errorHandler } from '@/utils/errorHandler';
import { DrainNodeModalView } from './DrainNodeModalView';
import {
  buildDrainJobPresentation,
  buildDrainOptionsPayload,
  newestDrains,
  resolveDrainStartPermissionReason,
} from './drainNodeModalModel';
import { useDrainOptionsForm } from './useDrainOptionsForm';
import { useModalFocusTrap } from './useModalFocusTrap';
import './DrainNodeModal.css';

const DRAIN_PROGRESS_INTERVAL_MS = 5000;

interface DrainNodeModalProps {
  isOpen: boolean;
  clusterId: string;
  clusterName?: string;
  nodeName: string;
  /** The node the user chose; a drain is refused if another now has its name. */
  nodeUid?: string;
  permissions?: NodeDrainOperationPermissions;
  onClose: () => void;
  beginMutation?: () => (() => void) | undefined;
}

type NodeMaintenanceSnapshotPayloadState = ReturnType<typeof useRefreshScopedDomain> & {
  data: NodeMaintenanceSnapshotPayload | null;
};

const toDrainOperationError = (value: unknown, fallback: string): Error => {
  if (value instanceof Error) {
    return value;
  }
  return new Error(typeof value === 'string' ? value : fallback);
};

const DrainNodeModal = ({
  isOpen,
  clusterId,
  clusterName,
  nodeName,
  nodeUid,
  permissions,
  onClose,
  beginMutation,
}: DrainNodeModalProps) => {
  const modalRef = useRef<HTMLDivElement>(null);
  const { isPaused, isManualRefreshActive } = useAutoRefreshLoadingState();

  const [drainPending, setDrainPending] = useState(false);
  const [drainError, setDrainError] = useState<string | null>(null);
  const [cancelDrainPending, setCancelDrainPending] = useState(false);
  const clearDrainError = useCallback(() => setDrainError(null), []);
  const {
    options: drainOptions,
    customGraceSeconds,
    customTimeoutSeconds,
    setCustomGraceSeconds,
    setCustomTimeoutSeconds,
    updateDrainOption,
    hasCustomGrace,
    hasCustomTimeout,
  } = useDrainOptionsForm(clearDrainError);

  const scope = useMemo(() => {
    const trimmedNode = nodeName.trim();
    const trimmedCluster = clusterId.trim();
    if (!trimmedNode || !trimmedCluster) {
      return null;
    }
    return buildRefreshScope('object-maintenance', {
      clusterId: trimmedCluster,
      selector: { kind: 'node', node: trimmedNode },
    });
  }, [clusterId, nodeName]);

  const snapshot = useRefreshScopedDomain(
    'object-maintenance',
    scope ?? ''
  ) as NodeMaintenanceSnapshotPayloadState;

  useScopedRefreshDomainLifecycle({
    domain: 'object-maintenance',
    scope,
    enabled: Boolean(scope && isOpen),
    fetchOnEnable: 'startup',
  });

  const refreshMaintenance = useCallback(async () => {
    if (!scope) {
      return;
    }
    try {
      await requestRefreshDomain({
        domain: 'object-maintenance',
        scope,
        reason: 'user',
      });
    } catch (error) {
      errorHandler.handle(error instanceof Error ? error : new Error(String(error)), {
        source: 'drain-modal-refresh',
      });
    }
  }, [scope]);

  const { nodeDrains, refreshNodeDrains } = useNodeDrains(clusterId, nodeName);
  const drains = useMemo(
    () =>
      scope
        ? newestDrains(nodeDrains, {
            version: snapshot.version,
            drains: snapshot.data?.drains ?? [],
          })
        : [],
    [nodeDrains, scope, snapshot.data, snapshot.version]
  );

  const drainJobs = useMemo(() => buildDrainJobPresentation(drains), [drains]);
  const { activeDrainJob, primaryDrainJob, earlierDrains, isRetry, closeLabel } = drainJobs;

  // A cluster that is reconnecting serves no snapshot with the progress of its drain.
  const showsProgress = Boolean(activeDrainJob) && !isPaused;
  useEffect(() => {
    if (!showsProgress) {
      return;
    }
    let reading = false;
    const readProgress = async () => {
      if (reading || document.hidden) {
        return;
      }
      reading = true;
      await refreshNodeDrains();
      reading = false;
    };
    const id = window.setInterval(() => void readProgress(), DRAIN_PROGRESS_INTERVAL_MS);
    return () => window.clearInterval(id);
  }, [refreshNodeDrains, showsProgress]);

  const drainsLoadingState = applyPassiveLoadingPolicy({
    loading: scope
      ? snapshot.status === 'loading' || (snapshot.status === 'updating' && !snapshot.data)
      : false,
    hasLoaded: Boolean(snapshot.data),
    hasData: drains.length > 0,
    isPaused,
    isManualRefreshActive,
  });

  useModalFocusTrap({
    ref: modalRef,
    disabled: !isOpen,
    onEscape: () => {
      onClose();
      return true;
    },
  });

  const disableEviction = Boolean(drainOptions.disableEviction);
  const selectedStartPermission = permissions
    ? resolveDrainStartPermissionStatus({
        ...permissions,
        disableEviction,
      })
    : null;
  const startPermissionReason = useMemo(
    () => resolveDrainStartPermissionReason(permissions, disableEviction),
    [disableEviction, permissions]
  );
  const startDisabled =
    drainPending ||
    !nodeDrains ||
    Boolean(startPermissionReason) ||
    selectedStartPermission?.allowed === false;

  const executeDrain = useCallback(async () => {
    if (!nodeName || !clusterId || startDisabled) {
      return;
    }
    setDrainError(null);
    setDrainPending(true);
    const finishMutation = beginMutation?.();
    try {
      await runStartDrain(
        buildObjectActionTarget({ clusterId, kind: 'Node', name: nodeName, uid: nodeUid }, 'drain'),
        buildDrainOptionsPayload(drainOptions)
      );
      await Promise.all([refreshNodeDrains(), refreshMaintenance()]);
    } catch (error) {
      // Another window can have started one in the meantime.
      void refreshNodeDrains();
      const details = errorHandler.handle(toDrainOperationError(error, 'Drain failed'), {
        source: 'drain-modal',
        context: { nodeName },
      });
      setDrainError(details.message);
    } finally {
      setDrainPending(false);
      finishMutation?.();
    }
  }, [
    clusterId,
    drainOptions,
    nodeName,
    nodeUid,
    beginMutation,
    refreshMaintenance,
    refreshNodeDrains,
    startDisabled,
  ]);

  const cancelActiveDrain = useCallback(async () => {
    if (!clusterId || !activeDrainJob || cancelDrainPending) {
      return;
    }
    setDrainError(null);
    setCancelDrainPending(true);
    const finishMutation = beginMutation?.();
    try {
      await CancelDrainNodeJob(clusterId, activeDrainJob.id);
      await Promise.all([refreshNodeDrains(), refreshMaintenance()]);
    } catch (error) {
      const details = errorHandler.handle(toDrainOperationError(error, 'Cancel drain failed'), {
        source: 'drain-modal',
        context: { action: 'cancel-drain', nodeName, jobId: activeDrainJob.id },
      });
      setDrainError(details.message);
    } finally {
      setCancelDrainPending(false);
      finishMutation?.();
    }
  }, [
    activeDrainJob,
    cancelDrainPending,
    clusterId,
    nodeName,
    beginMutation,
    refreshMaintenance,
    refreshNodeDrains,
  ]);

  if (!isOpen) {
    return null;
  }

  return (
    <DrainNodeModalView
      modalRef={modalRef}
      clusterName={clusterName}
      nodeName={nodeName}
      activeDrainJob={activeDrainJob}
      primaryDrainJob={primaryDrainJob}
      earlierDrains={earlierDrains}
      cancelDrainPending={cancelDrainPending}
      drainsLoading={drainsLoadingState.loading}
      drainError={drainError}
      startPermissionReason={startPermissionReason}
      startDisabled={startDisabled}
      isRetry={isRetry}
      closeLabel={closeLabel}
      drainPending={drainPending}
      options={drainOptions}
      hasCustomGrace={hasCustomGrace}
      hasCustomTimeout={hasCustomTimeout}
      customGraceSeconds={customGraceSeconds}
      customTimeoutSeconds={customTimeoutSeconds}
      setCustomGraceSeconds={setCustomGraceSeconds}
      setCustomTimeoutSeconds={setCustomTimeoutSeconds}
      updateDrainOption={updateDrainOption}
      onClose={onClose}
      onStart={() => void executeDrain()}
      onCancel={() => void cancelActiveDrain()}
    />
  );
};

export default DrainNodeModal;
