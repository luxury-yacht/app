/**
 * frontend/src/core/data-access/dataAccess.ts
 *
 * Centralizes brokered frontend reads and refresh-domain commands so callers
 * get consistent diagnostics, loading accounting, and orchestrator access.
 */

import { recordBlockedBrokerRead, runBrokerRead } from '@/core/read-diagnostics';
import { refreshOrchestrator } from '@/core/refresh';
import { runsWhilePaused } from '@/core/refresh/refreshIntent';
import type { RefreshDemand } from '@/core/refresh/refreshRuntime';
import type { RefreshDomain } from '@/core/refresh/types';
import { getPreference } from '@/core/settings/appPreferences';
import type {
  ContextRefreshRequest,
  DataReadRequest,
  DataReadResult,
  DataRequestReason,
  DataRequestResult,
  RefreshDomainRequest,
  RefreshDomainStateRequest,
  RefreshDomainStateResult,
} from './types';

export const isDataAccessBlocked = (
  reason: DataRequestReason,
  autoRefreshEnabled: boolean = getPreference('autoRefreshEnabled')
): boolean => {
  return !autoRefreshEnabled && !runsWhilePaused(reason);
};

export const requestData = async <T>({
  resource,
  reason,
  adapter = 'rpc-read',
  label,
  scope,
  read,
}: DataReadRequest<T>): Promise<DataReadResult<T>> => {
  if (isDataAccessBlocked(reason)) {
    recordBlockedBrokerRead(
      {
        broker: 'data-access',
        resource,
        adapter,
        reason,
        label,
        scope,
      },
      'auto-refresh-disabled'
    );
    return {
      status: 'blocked',
      blockedReason: 'auto-refresh-disabled',
    };
  }

  const data = await runBrokerRead(
    { broker: 'data-access', resource, adapter, reason, label, scope },
    read
  );
  return { status: 'executed', data };
};

export const requestRefreshDomain = async ({
  domain,
  scope,
  reason,
  label,
}: RefreshDomainRequest): Promise<DataRequestResult> => {
  const result = await requestData<void>({
    resource: domain,
    reason,
    adapter: 'refresh-domain',
    label: label ?? domain,
    scope,
    read: async (requestId) => {
      await refreshOrchestrator.fetchScopedDomain(domain, scope, {
        intent: reason,
        ...(requestId ? { correlationId: requestId } : {}),
      });
    },
  });

  return {
    status: result.status,
    blockedReason: result.blockedReason,
  };
};

export const requestRefreshDomainState = async <K extends RefreshDomain>({
  domain,
  scope,
  reason,
  label,
  preserveState = false,
}: RefreshDomainStateRequest<K>): Promise<RefreshDomainStateResult<K>> => {
  return requestData({
    resource: domain,
    reason,
    adapter: 'refresh-domain',
    label: label ?? domain,
    scope,
    read: async (correlationId) => {
      const lease = { domain, scope, preserveState, demand: 'query' } as const;
      acquireRefreshDomainLease(lease);
      try {
        return await refreshOrchestrator.readQuery(domain, scope, correlationId);
      } finally {
        releaseRefreshDomainLease(lease);
      }
    },
  });
};

interface RefreshDomainLease {
  domain: RefreshDomain;
  scope: string;
  preserveState?: boolean;
  demand?: RefreshDemand;
}

const refreshDomainLeaseOptions = ({
  preserveState = false,
  demand = 'snapshot',
}: RefreshDomainLease): { preserveState: boolean; demand?: RefreshDemand } | undefined => {
  if (demand !== 'snapshot') {
    return { preserveState, demand };
  }
  return preserveState ? { preserveState } : undefined;
};

// Reference-counted lease that keeps a scoped refresh domain enabled while any
// mounted consumer holds it, so a remounting or concurrent owner is never torn
// down by an old owner's cleanup. Leases are the only way to enable a scope.
export const acquireRefreshDomainLease = (lease: RefreshDomainLease): void => {
  refreshOrchestrator.acquireScopedDomainLease(
    lease.domain,
    lease.scope,
    refreshDomainLeaseOptions(lease)
  );
};

export const releaseRefreshDomainLease = (lease: RefreshDomainLease): void => {
  refreshOrchestrator.releaseScopedDomainLease(
    lease.domain,
    lease.scope,
    refreshDomainLeaseOptions(lease)
  );
};

// Clears a scope's retained state; while another holder still leases the
// scope, the reset waits for its last release.
export const resetRefreshDomain = (domain: RefreshDomain, scope: string): void => {
  refreshOrchestrator.resetScopedDomain(domain, scope);
};

// Manual refresh of what the named cluster shows: every scope it leases.
export const requestContextRefresh = async ({
  reason,
  clusterId,
  resource = 'refresh-context',
  label,
  scope,
}: ContextRefreshRequest): Promise<DataRequestResult> => {
  const result = await requestData<void>({
    resource,
    reason,
    adapter: 'context-refresh',
    label: label ?? 'refresh-context',
    scope,
    read: async () => {
      // Only an explicit user request refreshes; nothing else is manual.
      if (reason === 'user') {
        await refreshOrchestrator.refreshCluster(clusterId);
      }
    },
  });

  return {
    status: result.status,
    blockedReason: result.blockedReason,
  };
};
