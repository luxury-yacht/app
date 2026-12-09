import type { backend } from '@core/backend-api/models';
import { clusterWorkspaceStore } from '@core/cluster-workspace/clusterWorkspaceStore';
import { type AppEvents, eventBus } from '@core/events';
import { buildClusterRefreshScope } from '@core/refresh/scopeSelector';
import { getScopedDomainState } from '@core/refresh/store';
import { getPreference, subscribePreference } from '@core/settings/appPreferences';
import { onAWSProvidersChanged } from '@core/settings/awsProfiles';
import { errorStatusOf } from '@/utils/errorStatus';
import { acquireRefreshDomainLease, releaseRefreshDomainLease, requestData } from './dataAccess';
import { readClusterCostReport } from './readers';
import type { DataRequestReason } from './types';

type CostReportState =
  | { status: 'idle' | 'loading' | 'paused' | 'unavailable'; report?: backend.ClusterCostReport }
  | { status: 'loaded'; report: backend.ClusterCostReport }
  | { status: 'error'; error: unknown; report?: backend.ClusterCostReport };

interface CostReportEntry {
  scopeRevision: number;
  state: CostReportState;
  inputsChanged: boolean;
  checkedAt?: number;
  fallbackTimer?: ReturnType<typeof setTimeout>;
}

const COST_REPORT_MAX_AGE_MS = 15 * 60_000;
const emptyState: CostReportState = { status: 'idle' };
const reports = new Map<string, CostReportEntry>();
const listeners = new Map<string, Set<() => void>>();
let inputWatch: { clusterId: string; scope: string; objectClock?: string } | undefined;

const nodesLease = (scope: string) =>
  ({ domain: 'nodes', scope, demand: 'query', preserveState: true }) as const;

function watchCostInputs(clusterId?: string) {
  if (clusterId === inputWatch?.clusterId) {
    return;
  }
  const previous = inputWatch;
  inputWatch = undefined;
  if (previous) {
    releaseRefreshDomainLease(nodesLease(previous.scope));
  }
  if (clusterId) {
    const scope = buildClusterRefreshScope('nodes', clusterId);
    inputWatch = {
      clusterId,
      scope,
      objectClock: getScopedDomainState('nodes', scope).signalVersions?.object,
    };
    acquireRefreshDomainLease(nodesLease(scope));
  }
}

function reconcileCostInputWatch() {
  const { visibleClusterId } = clusterWorkspaceStore.getSnapshot();
  const status = reports.get(visibleClusterId)?.state.report?.status;
  // The Nodes object clock also advances when the pod store changes a scheduled pod.
  const canWatch = status === 'ready' || status === 'empty' || status === 'unsupported';
  watchCostInputs(canWatch ? visibleClusterId : undefined);
}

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
      const entry = reports.get(clusterId);
      if (entry) {
        cancelFallback(entry);
      }
    }
  };
}

function publish(clusterId: string) {
  reconcileCostInputWatch();
  listeners.get(clusterId)?.forEach((notify) => {
    notify();
  });
}

function cancelFallback(entry: CostReportEntry) {
  clearTimeout(entry.fallbackTimer);
  entry.fallbackTimer = undefined;
}

const canRefreshAutomatically = () => !document.hidden && getPreference('autoRefreshEnabled');

function scheduleFallback(
  clusterId: string,
  entry: CostReportEntry,
  delay = COST_REPORT_MAX_AGE_MS
) {
  cancelFallback(entry);
  if (listeners.has(clusterId) && canRefreshAutomatically()) {
    entry.fallbackTimer = setTimeout(() => {
      void loadClusterCostReport(clusterId, entry.scopeRevision, 'background');
    }, delay);
  }
}

function freshFor(entry: CostReportEntry | undefined): number {
  if (entry?.state.status !== 'loaded' || entry.inputsChanged || entry.checkedAt === undefined) {
    return 0;
  }
  const age = Math.max(0, Date.now() - entry.checkedAt);
  return Math.max(0, COST_REPORT_MAX_AGE_MS - age);
}

function handleCostInputSignal({ domain, scope }: AppEvents['refresh:stream-signal']) {
  const watch = inputWatch;
  if (!watch || domain !== 'nodes' || scope !== watch.scope) {
    return;
  }
  const objectClock = getScopedDomainState('nodes', scope).signalVersions?.object;
  if (!objectClock || objectClock === watch.objectClock) {
    return;
  }
  watch.objectClock = objectClock;
  const entry = reports.get(watch.clusterId);
  if (entry) {
    entry.inputsChanged = true;
    if (listeners.has(watch.clusterId) && canRefreshAutomatically()) {
      void loadClusterCostReport(watch.clusterId, entry.scopeRevision, 'stream-signal');
    }
  }
}

function handleAutoRefresh(enabled: boolean) {
  for (const [clusterId, entry] of reports) {
    if (enabled && !document.hidden && listeners.has(clusterId)) {
      void loadClusterCostReport(clusterId, entry.scopeRevision, 'background');
    } else {
      cancelFallback(entry);
    }
  }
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
  const currentEntry = reports.get(clusterId);
  const previous = currentEntry?.scopeRevision === scopeRevision ? currentEntry : undefined;
  if (previous?.state.status === 'loading') {
    return;
  }
  const remaining = freshFor(previous);
  if (previous && reason !== 'user' && remaining > 0) {
    scheduleFallback(clusterId, previous, remaining);
    return;
  }
  if (currentEntry) {
    cancelFallback(currentEntry);
  }
  const report = previous?.state.report;
  const retained = report?.status === 'ready' ? report : undefined;
  const entry: CostReportEntry = {
    scopeRevision,
    inputsChanged: false,
    state: { status: 'loading', report: retained },
  };
  reports.set(clusterId, entry);
  publish(clusterId);
  const state = await readReport(clusterId, reason, retained);
  // A scope, credential, or permission change can retire this request before it resolves.
  if (reports.get(clusterId) !== entry) {
    return;
  }
  entry.state = state;
  entry.checkedAt = Date.now();
  publish(clusterId);
  if (entry.inputsChanged && listeners.has(clusterId) && canRefreshAutomatically()) {
    void loadClusterCostReport(clusterId, scopeRevision, 'stream-signal');
  } else {
    scheduleFallback(clusterId, entry);
  }
}

function invalidateCostReports(clusterId = '', reconcile = false) {
  for (const id of clusterId ? [clusterId] : [...reports.keys()]) {
    const entry = reports.get(id);
    if (entry) {
      cancelFallback(entry);
    }
    reports.delete(id);
    publish(id);
    if (reconcile && entry && listeners.has(id)) {
      void loadClusterCostReport(id, entry.scopeRevision, 'startup');
    }
  }
}

export function attachClusterCostReportLifecycle(): () => void {
  const detach = [
    clusterWorkspaceStore.subscribe(reconcileCostInputWatch),
    subscribePreference('autoRefreshEnabled', handleAutoRefresh),
    eventBus.on('app:visibility-hidden', () => handleAutoRefresh(false)),
    eventBus.on('app:visibility-visible', () =>
      handleAutoRefresh(getPreference('autoRefreshEnabled'))
    ),
    eventBus.on('refresh:stream-signal', handleCostInputSignal),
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
    watchCostInputs(undefined);
    reports.forEach(cancelFallback);
    reports.clear();
  };
}
