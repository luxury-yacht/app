import type { backend } from '@core/backend-api/models';
import { eventBus } from '@core/events';
import { onAWSProvidersChanged } from '@core/settings/awsProfiles';
import { errorStatusOf } from '@/utils/errorStatus';
import { requestData } from './dataAccess';
import { readClusterCostReport } from './readers';
import type { DataRequestReason } from './types';

type CostReportState =
  | { status: 'idle' | 'loading' | 'paused' | 'unavailable'; report?: backend.ClusterCostReport }
  | { status: 'loaded'; report: backend.ClusterCostReport }
  | { status: 'error'; error: unknown; report?: backend.ClusterCostReport };

interface CostReportEntry {
  scopeRevision: number;
  state: CostReportState;
}

const emptyState: CostReportState = { status: 'idle' };
const reports = new Map<string, CostReportEntry>();
const listeners = new Map<string, Set<() => void>>();

export function getClusterCostReportState(
  clusterId: string,
  scopeRevision: number
): CostReportState {
  const entry = reports.get(clusterId);
  return entry?.scopeRevision === scopeRevision ? entry.state : emptyState;
}

export function subscribeClusterCostReport(clusterId: string, notify: () => void): () => void {
  const scopedListeners = listeners.get(clusterId) ?? new Set();
  scopedListeners.add(notify);
  listeners.set(clusterId, scopedListeners);
  return () => {
    scopedListeners.delete(notify);
    if (!scopedListeners.size) {
      listeners.delete(clusterId);
    }
  };
}

function publish(clusterId: string) {
  listeners.get(clusterId)?.forEach((notify) => {
    notify();
  });
}

async function readReport(
  clusterId: string,
  reason: DataRequestReason,
  retained?: backend.ClusterCostReport
): Promise<CostReportState> {
  try {
    const { data } = await requestData({
      resource: 'cluster-cost-report',
      scope: clusterId,
      reason,
      read: () => readClusterCostReport(clusterId),
    });
    if (!data) {
      return { status: 'paused', report: retained };
    }
    if (data.clusterId !== clusterId) {
      throw new Error('The cost report belongs to a different cluster.');
    }
    return data.status === 'unavailable'
      ? { status: 'unavailable', report: retained }
      : { status: 'loaded', report: data };
  } catch (error) {
    const code = errorStatusOf(error)?.code;
    return { status: 'error', error, report: code === 401 || code === 403 ? undefined : retained };
  }
}

export async function loadClusterCostReport(
  clusterId: string,
  scopeRevision: number,
  reason: DataRequestReason
): Promise<void> {
  const previous = getClusterCostReportState(clusterId, scopeRevision);
  if (previous.status === 'loading') {
    return;
  }
  const retained = previous.report?.status === 'ready' ? previous.report : undefined;
  const entry: CostReportEntry = { scopeRevision, state: { status: 'loading', report: retained } };
  reports.set(clusterId, entry);
  publish(clusterId);
  const state = await readReport(clusterId, reason, retained);
  // A scope, credential, or permission change can retire this request before it resolves.
  if (reports.get(clusterId) === entry) {
    entry.state = state;
    publish(clusterId);
  }
}

function invalidateCostReports(clusterId = '', reconcile = false) {
  for (const id of clusterId ? [clusterId] : [...reports.keys()]) {
    const entry = reports.get(id);
    reports.delete(id);
    publish(id);
    if (reconcile && entry && listeners.has(id)) {
      void loadClusterCostReport(id, entry.scopeRevision, 'startup');
    }
  }
}

export function attachClusterCostReportLifecycle(): () => void {
  const detach = [
    onAWSProvidersChanged('', (clusterId) => invalidateCostReports(clusterId, true)),
    eventBus.on('cluster:scope-changed', ({ clusterId }) => invalidateCostReports(clusterId)),
    eventBus.on('cluster:permissions-changed', ({ clusterId }) =>
      invalidateCostReports(clusterId, true)
    ),
    eventBus.on('refresh:cluster-pruned', ({ clusterId }) => invalidateCostReports(clusterId)),
    eventBus.on('kubeconfig:changing', () => invalidateCostReports()),
  ];
  return () => {
    detach.forEach((dispose) => {
      dispose();
    });
    reports.clear();
  };
}
