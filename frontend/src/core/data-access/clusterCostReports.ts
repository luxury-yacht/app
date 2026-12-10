import { backend } from '@core/backend-api/models';
import { clusterWorkspaceStore } from '@core/cluster-workspace/clusterWorkspaceStore';
import { type AppEvents, eventBus } from '@core/events';
import { clusterReadiness } from '@core/refresh/clusterReadiness';
import { buildClusterRefreshScope } from '@core/refresh/scopeSelector';
import { getScopedDomainState } from '@core/refresh/store';
import { getPreference, subscribePreference } from '@core/settings/appPreferences';
import { onCostProvidersChanged } from '@core/settings/costProviders';
import { errorStatusOf } from '@/utils/errorStatus';
import { acquireRefreshDomainLease, releaseRefreshDomainLease, requestData } from './dataAccess';
import { readClusterCostReport } from './readers';
import type { DataRequestReason } from './types';

// `report` on a state other than loaded is the last ready report, kept on screen.
export type ClusterCostReportState =
  | { status: 'idle' | 'loading' | 'paused'; report?: backend.ClusterCostReport }
  | {
      status: 'unavailable';
      issue?: backend.CostPricingIssue;
      report?: backend.ClusterCostReport;
    }
  | { status: 'loaded'; report: backend.ClusterCostReport }
  | { status: 'error'; error: unknown; report?: backend.ClusterCostReport };

interface CostReportEntry {
  scopeRevision: number;
  state: ClusterCostReportState;
  inputsChanged: boolean;
  checkedAt?: number;
  fallbackTimer?: ReturnType<typeof setTimeout>;
}

const COST_REPORT_MAX_AGE_MS = 15 * 60_000;
// Pod churn on a busy cluster must not rebuild the report on every change.
const COST_REPORT_MIN_INTERVAL_MS = 60_000;
const ReportStatus = backend.ClusterCostReportStatus;
const emptyState: ClusterCostReportState = { status: 'idle' };
const reports = new Map<string, CostReportEntry>();
const listeners = new Map<string, Set<() => void>>();
let inputWatch: { clusterId: string; scope: string; objectClock?: string } | undefined;
// Reads held until their cluster serves, as the refresh orchestrator holds
// domain reads: a cluster still activating answers ClusterNotReady.
const heldReads = new Map<string, { scopeRevision: number; reason: DataRequestReason }>();
const CLUSTER_NOT_READY = 'cluster-not-ready';
// How many ClusterNotReady replies in a row reached a cluster that already serves.
const notReadyRetries = new Map<string, number>();
const NOT_READY_RETRY_MAX_MS = 60_000;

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
  // Only a priced or empty cluster changes its report when nodes or pods change.
  const canWatch =
    status === ReportStatus.ClusterCostReportStatusReady ||
    status === ReportStatus.ClusterCostReportStatusEmpty;
  watchCostInputs(canWatch ? visibleClusterId : undefined);
}

export function getClusterCostReportState(
  clusterId: string,
  scopeRevision: number
): ClusterCostReportState {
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

function scheduleFallback(clusterId: string, entry: CostReportEntry, delay: number) {
  cancelFallback(entry);
  if (listeners.has(clusterId) && canRefreshAutomatically()) {
    entry.fallbackTimer = setTimeout(() => {
      const reason = entry.inputsChanged ? 'stream-signal' : 'background';
      void loadClusterCostReport(clusterId, entry.scopeRevision, reason);
    }, delay);
  }
}

// freshFor is how long a loaded report holds off automatic reads: the maximum
// age, or the minimum interval once its cluster's nodes or pods changed.
function freshFor(entry: CostReportEntry | undefined): number {
  if (entry?.state.status !== 'loaded' || entry.checkedAt === undefined) {
    return 0;
  }
  const age = Math.max(0, Date.now() - entry.checkedAt);
  const interval = entry.inputsChanged ? COST_REPORT_MIN_INTERVAL_MS : COST_REPORT_MAX_AGE_MS;
  return Math.max(0, interval - age);
}

// changeDelay holds a recalculation for changed nodes or pods until a minute
// after the last check, whatever that check returned.
function changeDelay(entry: CostReportEntry): number {
  const age = entry.checkedAt === undefined ? Infinity : Math.max(0, Date.now() - entry.checkedAt);
  return Math.max(0, COST_REPORT_MIN_INTERVAL_MS - age);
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
  if (!entry) {
    return;
  }
  entry.inputsChanged = true;
  // A read in flight schedules the recalculation when it settles.
  if (entry.state.status !== 'loading') {
    scheduleFallback(watch.clusterId, entry, changeDelay(entry));
  }
}

// The namespace scope the workspace shows for a cluster, as useClusterCostReport reads it.
const currentScopeRevision = (clusterId: string) =>
  clusterWorkspaceStore.getSnapshot().clusters.get(clusterId)?.scopeRevision ?? 0;

// A held user read keeps its intent, so it still bypasses the reuse window and
// runs while auto-refresh is paused.
function holdUntilServiceable(clusterId: string, scopeRevision: number, reason: DataRequestReason) {
  const held = heldReads.get(clusterId);
  const keepsUser = held?.scopeRevision === scopeRevision && held.reason === 'user';
  heldReads.set(clusterId, { scopeRevision, reason: keepsUser ? 'user' : reason });
}

// A read that runs replaces the one held for its cluster, and keeps its user intent.
function takeHeldRead(clusterId: string, reason: DataRequestReason): DataRequestReason {
  const held = heldReads.get(clusterId);
  heldReads.delete(clusterId);
  return held?.reason === 'user' ? 'user' : reason;
}

function replayHeldRead(clusterId: string) {
  const held = heldReads.get(clusterId);
  heldReads.delete(clusterId);
  // A read for a scope the workspace has since replaced would overwrite its report.
  if (held && listeners.has(clusterId) && held.scopeRevision === currentScopeRevision(clusterId)) {
    void loadClusterCostReport(clusterId, held.scopeRevision, held.reason);
  }
}

// Warm-up, not failure: keep the last report and read again once the cluster
// serves. A cluster that became serviceable while the reply was in flight has
// no transition left to wait for, so the read retries on a backoff instead,
// 1 s doubling to a minute, as a failed refresh read does.
function holdNotReadyRead(
  clusterId: string,
  entry: CostReportEntry,
  reason: DataRequestReason,
  retained?: backend.ClusterCostReport
) {
  entry.state = { status: 'idle', report: retained };
  publish(clusterId);
  holdUntilServiceable(clusterId, entry.scopeRevision, reason);
  if (clusterReadiness.isServiceable(clusterId)) {
    const attempt = notReadyRetries.get(clusterId) ?? 0;
    notReadyRetries.set(clusterId, attempt + 1);
    const delay = Math.min(1_000 * 2 ** attempt, NOT_READY_RETRY_MAX_MS);
    entry.fallbackTimer = setTimeout(() => replayHeldRead(clusterId), delay);
  }
}

// Manual refresh (Cmd+R, the command palette) recalculates the report on screen,
// or upgrades the read held for it.
function handleManualRefresh({ clusterId, isManual }: AppEvents['refresh:start']) {
  if (isManual && listeners.has(clusterId)) {
    void loadClusterCostReport(clusterId, currentScopeRevision(clusterId), 'user');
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
): Promise<ClusterCostReportState | typeof CLUSTER_NOT_READY> {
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
    return data.status === ReportStatus.ClusterCostReportStatusUnavailable
      ? { status: 'unavailable', issue: data.pricingIssue, report: retained }
      : { status: 'loaded', report: data };
  } catch (error) {
    const status = errorStatusOf(error);
    if (status?.reason === 'ClusterNotReady') {
      return CLUSTER_NOT_READY;
    }
    const code = status?.code;
    return { status: 'error', error, report: code === 401 || code === 403 ? undefined : retained };
  }
}

export async function loadClusterCostReport(
  clusterId: string,
  scopeRevision: number,
  reason: DataRequestReason
): Promise<void> {
  if (!clusterReadiness.isServiceable(clusterId)) {
    holdUntilServiceable(clusterId, scopeRevision, reason);
    return;
  }
  const intent = takeHeldRead(clusterId, reason);
  const currentEntry = reports.get(clusterId);
  const previous = currentEntry?.scopeRevision === scopeRevision ? currentEntry : undefined;
  if (previous?.state.status === 'loading') {
    return;
  }
  const remaining = freshFor(previous);
  if (previous && intent !== 'user' && remaining > 0) {
    scheduleFallback(clusterId, previous, remaining);
    return;
  }
  if (currentEntry) {
    cancelFallback(currentEntry);
  }
  const report = previous?.state.report;
  const retained =
    report?.status === ReportStatus.ClusterCostReportStatusReady ? report : undefined;
  const entry: CostReportEntry = {
    scopeRevision,
    inputsChanged: false,
    state: { status: 'loading', report: retained },
  };
  reports.set(clusterId, entry);
  publish(clusterId);
  const state = await readReport(clusterId, intent, retained);
  // A scope, credential, or permission change can retire this request before it resolves.
  if (reports.get(clusterId) !== entry) {
    return;
  }
  if (state === CLUSTER_NOT_READY) {
    holdNotReadyRead(clusterId, entry, intent, retained);
    return;
  }
  notReadyRetries.delete(clusterId);
  entry.state = state;
  entry.checkedAt = Date.now();
  publish(clusterId);
  scheduleFallback(
    clusterId,
    entry,
    entry.inputsChanged ? changeDelay(entry) : COST_REPORT_MAX_AGE_MS
  );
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
  // Reconciling keeps held reads: each is still the read its cluster's current
  // scope needs. A scope change, a closed cluster, or a kubeconfig change ends them.
  if (!reconcile) {
    forgetHeldReads(clusterId);
  }
}

function forgetHeldReads(clusterId = '') {
  if (clusterId) {
    heldReads.delete(clusterId);
    notReadyRetries.delete(clusterId);
  } else {
    heldReads.clear();
    notReadyRetries.clear();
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
    eventBus.on('refresh:start', handleManualRefresh),
    clusterReadiness.onBecameServiceable(replayHeldRead),
    onCostProvidersChanged(() => invalidateCostReports('', true)),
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
    watchCostInputs();
    reports.forEach(cancelFallback);
    reports.clear();
    forgetHeldReads();
  };
}
