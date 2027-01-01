/**
 * frontend/src/shared/hooks/useNodeMaintenanceActions.tsx
 *
 * Centralised hook for the Node-only maintenance actions (cordon, uncordon,
 * drain). Both the cluster nodes grid and the object panel's actions menu use
 * this so the cordon confirmations and the drain modal live in one place.
 *
 * Returns:
 *   - handlers: callbacks suitable for the action menu (open the relevant modal)
 *   - modals: JSX to render once at the consumer site
 *   - openDrainFor / activeDrainFor: helpers for the drain status icon
 */

import {
  buildObjectActionTarget,
  runNodeCordon,
  runNodeUncordon,
} from '@shared/actions/objectActionClient';
import ConfirmationModal from '@shared/components/modals/ConfirmationModal';
import DrainNodeModal from '@shared/components/modals/DrainNodeModal';
import {
  nodeActionPermissionInputs,
  resolveNodeDrainOperationPermissions,
} from '@shared/hooks/nodeActionPermissions';
import { useCallback, useEffect, useMemo, useState } from 'react';
import { useUserPermissions } from '@/core/capabilities';
import { useClusterNameResolver } from '@/core/cluster-workspace/useClusterWorkspace';
import {
  acquireRefreshDomainLease,
  releaseRefreshDomainLease,
  requestRefreshDomain,
} from '@/core/data-access';
import {
  usePanelMutationGuard,
  usePendingConfirmation,
} from '@/core/panel-windows/usePanelMutationGuard';
import { buildRefreshScope, CLUSTER_SELECTOR } from '@/core/refresh/scopeSelector';
import { type DomainSnapshotState, useRefreshScopedDomainEntries } from '@/core/refresh/store';
import type { NodeMaintenanceDrainJob, NodeMaintenanceSnapshotPayload } from '@/core/refresh/types';
import { buildCanonicalObjectRowKey } from '@/shared/utils/objectIdentity';
import { compareUtf16Strings } from '@/shared/utils/sort';
import { errorHandler } from '@/utils/errorHandler';

export interface NodeActionTarget {
  clusterId: string;
  clusterName?: string;
  name: string;
  uid?: string;
  unschedulable?: boolean;
}

const NODE_IDENTITY = { group: '', version: 'v1', kind: 'Node' };

const nodeKey = (target: NodeActionTarget): string =>
  `cordon:${buildCanonicalObjectRowKey({ ...target, ...NODE_IDENTITY, namespace: '' })}`;

type NodeMaintenanceSnapshotState = DomainSnapshotState<NodeMaintenanceSnapshotPayload>;

const normalizeWatchClusterIds = (clusterIds: string[] | undefined): string[] => {
  const seen = new Set<string>();
  const result: string[] = [];
  for (const clusterId of clusterIds ?? []) {
    const trimmed = clusterId.trim();
    if (!trimmed || seen.has(trimmed)) {
      continue;
    }
    seen.add(trimmed);
    result.push(trimmed);
  }
  return result.sort(compareUtf16Strings);
};

// The cluster-wide maintenance snapshot: every drain job in the cluster.
export const buildNodeMaintenanceAggregateScope = (clusterId: string): string =>
  buildRefreshScope('object-maintenance', { clusterId, selector: CLUSTER_SELECTOR });

export const collectNodeMaintenanceDrains = (
  entries: Array<[string, NodeMaintenanceSnapshotState]>,
  scopes: string[]
): NodeMaintenanceDrainJob[] => {
  if (scopes.length === 0) {
    return [];
  }
  const watched = new Set(scopes);
  return entries.flatMap(([scope, state]) =>
    watched.has(scope) ? (state.data?.drains ?? []) : []
  );
};

export interface UseNodeMaintenanceActionsOptions {
  /**
   * When provided, all cluster IDs in this set get a maintenance refresh
   * subscription so the drain icon next to each Node row stays live without
   * the consumer having to manage subscriptions itself. The hook only
   * subscribes; jobs come back through the shared refresh-domain cache.
   */
  watchClusterIds?: string[];
  panelId?: string | null;
  onAfterAction?: (action: 'cordon' | 'uncordon' | 'drain', target: NodeActionTarget) => void;
}

export const useNodeMaintenanceActions = ({
  watchClusterIds,
  panelId,
  onAfterAction,
}: UseNodeMaintenanceActionsOptions = {}) => {
  const [cordonTarget, setCordonTarget] = useState<NodeActionTarget | null>(null);
  const [drainTarget, setDrainTarget] = useState<NodeActionTarget | null>(null);
  const permissionMap = useUserPermissions();
  const resolveClusterName = useClusterNameResolver();
  const mutations = usePanelMutationGuard(panelId ?? null);
  const { executeMutation, isPending, onMutationChange } = mutations;
  const cordonPending = usePendingConfirmation(
    mutations,
    cordonTarget ? nodeKey(cordonTarget) : null,
    () => setCordonTarget(null)
  );

  const watchedClusterIds = useMemo(
    () => normalizeWatchClusterIds(watchClusterIds),
    [watchClusterIds]
  );

  const watchedAggregateScopes = useMemo(
    () => watchedClusterIds.map(buildNodeMaintenanceAggregateScope),
    [watchedClusterIds]
  );

  const objectMaintenanceEntries = useRefreshScopedDomainEntries('object-maintenance') as Array<
    [string, NodeMaintenanceSnapshotState]
  >;

  // Leased, so the nodes view and a node panel watching the same cluster each
  // keep the aggregate scope alive until both are gone.
  useEffect(() => {
    if (watchedAggregateScopes.length === 0) {
      return;
    }
    watchedAggregateScopes.forEach((scope) => {
      acquireRefreshDomainLease({ domain: 'object-maintenance', scope });
      void requestRefreshDomain({
        domain: 'object-maintenance',
        scope,
        reason: 'startup',
      });
    });
    return () => {
      watchedAggregateScopes.forEach((scope) => {
        releaseRefreshDomainLease({ domain: 'object-maintenance', scope });
      });
    };
  }, [watchedAggregateScopes]);

  const aggregateDrains = useMemo<NodeMaintenanceDrainJob[]>(
    () => collectNodeMaintenanceDrains(objectMaintenanceEntries, watchedAggregateScopes),
    [objectMaintenanceEntries, watchedAggregateScopes]
  );

  const activeDrainFor = useCallback(
    (clusterId: string, nodeName: string): NodeMaintenanceDrainJob | null => {
      if (!clusterId || !nodeName) {
        return null;
      }
      const cid = clusterId.trim();
      const name = nodeName.trim().toLowerCase();
      return (
        aggregateDrains.find(
          (job) =>
            (job.status === 'running' || job.status === 'canceling') &&
            job.clusterId === cid &&
            job.nodeName === name
        ) ?? null
      );
    },
    [aggregateDrains]
  );

  // Shows drains started outside the drain modal without waiting for the next poll.
  const refreshDrains = useCallback(() => {
    for (const scope of watchedAggregateScopes) {
      requestRefreshDomain({ domain: 'object-maintenance', scope, reason: 'user' }).catch(
        (error: unknown) => {
          errorHandler.handle(error instanceof Error ? error : new Error(String(error)), {
            source: 'node-maintenance-refresh',
          });
        }
      );
    }
  }, [watchedAggregateScopes]);

  const openCordonFor = useCallback((target: NodeActionTarget) => {
    setCordonTarget(target);
  }, []);

  const openDrainFor = useCallback((target: NodeActionTarget) => {
    setDrainTarget(target);
  }, []);

  // The drain checks are the generated node-action permission templates.
  const getDrainPermissions = useCallback(
    (clusterId: string) =>
      resolveNodeDrainOperationPermissions(
        nodeActionPermissionInputs(permissionMap, { clusterId })
      ),
    [permissionMap]
  );

  const confirmCordon = useCallback(async () => {
    const target = cordonTarget;
    if (!target || isPending(nodeKey(target))) {
      return;
    }
    const action: 'cordon' | 'uncordon' = target.unschedulable ? 'uncordon' : 'cordon';
    try {
      await executeMutation(() => {
        const ref = buildObjectActionTarget({ ...target, ...NODE_IDENTITY }, action);
        return action === 'cordon' ? runNodeCordon(ref) : runNodeUncordon(ref);
      }, nodeKey(target));
      onAfterAction?.(action, target);
    } catch (error) {
      errorHandler.handle(error, {
        source: 'node-maintenance',
        action,
        ...NODE_IDENTITY,
        clusterId: target.clusterId,
        namespace: '',
        name: target.name,
      });
    } finally {
      // The dialog may have moved on to another node.
      setCordonTarget((current) =>
        current && nodeKey(current) === nodeKey(target) ? null : current
      );
    }
  }, [cordonTarget, executeMutation, isPending, onAfterAction]);

  const cordonConfirmation = useMemo(() => {
    if (!cordonTarget) {
      return null;
    }
    const target = { ...cordonTarget, ...NODE_IDENTITY };
    if (cordonTarget.unschedulable) {
      return {
        title: 'Uncordon Node',
        target,
        message: 'New workloads will be allowed to schedule.',
        confirmText: 'Uncordon',
      };
    }
    return {
      title: 'Cordon Node',
      target,
      message: 'This prevents new workloads from being scheduled until it is uncordoned.',
      confirmText: 'Cordon',
    };
  }, [cordonTarget]);

  const handlers = useMemo(
    () => ({
      onCordon: openCordonFor,
      onDrain: openDrainFor,
    }),
    [openCordonFor, openDrainFor]
  );

  const modals = (
    <>
      <ConfirmationModal
        isOpen={Boolean(cordonTarget)}
        title={cordonConfirmation?.title ?? ''}
        target={cordonConfirmation?.target}
        message={cordonConfirmation?.message}
        confirmText={cordonConfirmation?.confirmText}
        confirmButtonClass="warning"
        busy={cordonPending}
        onConfirm={confirmCordon}
        onCancel={() => setCordonTarget(null)}
      />
      {!!drainTarget && (
        <DrainNodeModal
          key={`${drainTarget.clusterId}/${drainTarget.name}`}
          isOpen
          clusterId={drainTarget.clusterId}
          clusterName={resolveClusterName(drainTarget.clusterId) ?? drainTarget.clusterName}
          nodeName={drainTarget.name}
          nodeUid={drainTarget.uid}
          permissions={getDrainPermissions(drainTarget.clusterId)}
          onClose={() => setDrainTarget(null)}
          onMutationChange={onMutationChange}
        />
      )}
    </>
  );

  return {
    handlers,
    modals,
    openCordonFor,
    openDrainFor,
    activeDrainFor,
    refreshDrains,
  };
};
