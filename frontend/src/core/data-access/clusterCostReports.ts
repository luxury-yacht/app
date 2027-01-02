import { backend } from '@core/backend-api/models';
import { clusterWorkspaceStore } from '@core/cluster-workspace/clusterWorkspaceStore';
import { type AppEvents, eventBus } from '@core/events';
import { clusterReadiness } from '@core/refresh/clusterReadiness';
import { clusterReadScope } from '@core/refresh/clusterScope';
import { buildClusterRefreshScope } from '@core/refresh/scopeSelector';
import { resourceStreamManager } from '@core/refresh/streaming/resourceStreamManager';
import { getPreference, subscribePreference } from '@core/settings/appPreferences';
import { onCostProvidersChanged } from '@core/settings/costProviders';
import { errorStatusOf } from '@/utils/errorStatus';
import { requestData } from './dataAccess';
import { readClusterCostReport } from './readers';
import type { DataRequestReason } from './types';

// Keep the last priced or empty report so its inputs remain observed during a read.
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
  // The timer retries a user read, which runs while the window is hidden or
  // auto-refresh is paused, as the read itself would.
  userRetry?: boolean;
  // Why the read in flight runs. A user refresh during an automatic read
  // latches one trailing user read for when it settles.
  readIntent?: DataRequestReason;
  trailingUserRead?: boolean;
}

const COST_REPORT_MAX_AGE_MS = 15 * 60_000;
// Pod churn on a busy cluster must not rebuild the report on every change.
const COST_REPORT_MIN_INTERVAL_MS = 60_000;
const ReportStatus = backend.ClusterCostReportStatus;
const emptyState: ClusterCostReportState = { status: 'idle' };
const reports = new Map<string, CostReportEntry>();
const listeners = new Map<string, Set<() => void>>();
let inputWatch:
  | ({ clusterId: string } & ReturnType<typeof resourceStreamManager.observeInputs>)
  | undefined;
// A read waits for its cluster to serve. Automatic reads also wait for visibility.
const heldReads = new Map<string, { scopeRevision: number; reason: DataRequestReason }>();
const CLUSTER_NOT_READY = 'cluster-not-ready';
const PRICES_PENDING = 'prices-pending';
// How many retries in a row a cluster's read has made: ClusterNotReady replies
// from a cluster that already serves, or prices the backend is still loading.
const readRetries = new Map<string, number>();
const READ_RETRY_MAX_MS = 60_000;

const canReadReport = (clusterId: string) =>
  clusterReadiness.isServiceable(clusterId) && !clusterWorkspaceStore.getAuth(clusterId).hasError;

const canStartRead = (clusterId: string, reason: DataRequestReason) =>
  canReadReport(clusterId) && (reason === 'user' || !document.hidden);

function watchCostInputs(clusterId?: string) {
  if (clusterId === inputWatch?.clusterId) {
    return;
  }
  if (inputWatch) {
    const entry = reports.get(inputWatch.clusterId);
    inputWatch.release();
    inputWatch = undefined;
    // The next subscription cannot replay changes missed while suspended.
    if (entry && needsCostInputs(entry)) {
      entry.inputsChanged = true;
    }
  }
  if (clusterId) {
    const scope = buildClusterRefreshScope('nodes', clusterId);
    const observer = resourceStreamManager.observeInputs('nodes', scope, (source) => {
      if (!source || source === 'object') {
        handleCostInputSignal(clusterId);
      }
    });
    inputWatch = { clusterId, ...observer };
    if (reports.get(clusterId)?.inputsChanged) {
      handleCostInputSignal(clusterId);
    }
  }
}

// The Nodes object clock also advances when the pod store changes a scheduled pod.
// Only a priced or empty cluster changes its report when nodes or pods change.
const tracksCostInputs = (report?: backend.ClusterCostReport) =>
  report?.status === ReportStatus.ClusterCostReportStatusReady ||
  report?.status === ReportStatus.ClusterCostReportStatusEmpty;

// The backend lists nodes before it prices them. Start observing before even
// the first read, then drop the observer if that report cannot use changes.
const needsCostInputs = (entry: CostReportEntry) =>
  entry.state.status === 'loading' || tracksCostInputs(entry.state.report);

function reconcileCostInputWatch() {
  const { visibleClusterId } = clusterWorkspaceStore.getSnapshot();
  const entry = reports.get(visibleClusterId);
  if (!entry || !needsCostInputs(entry)) {
    watchCostInputs();
    return;
  }
  if (canRefreshAutomatically() && canReadReport(visibleClusterId)) {
    watchCostInputs(visibleClusterId);
    return;
  }
  // A manual read can replace the report while the observer is still paused.
  entry.inputsChanged = true;
  watchCostInputs();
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
  entry.userRetry = false;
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

function handleCostInputSignal(clusterId: string) {
  const watch = inputWatch;
  if (watch?.clusterId !== clusterId) {
    return;
  }
  const entry = reports.get(watch.clusterId);
  if (!entry) {
    return;
  }
  entry.inputsChanged = true;
  // A read in flight schedules the recalculation when it settles.
  if (entry.state.status !== 'loading' && !entry.userRetry) {
    scheduleFallback(watch.clusterId, entry, changeDelay(entry));
  }
}

// The namespace scope the workspace shows for a cluster, as useClusterCostReport reads it.
const currentScopeRevision = (clusterId: string) =>
  clusterWorkspaceStore.getSnapshot().clusters.get(clusterId)?.scopeRevision ?? 0;

// A held user read keeps its intent, so it still bypasses the reuse window and
// runs while auto-refresh is paused.
function holdRead(clusterId: string, scopeRevision: number, reason: DataRequestReason) {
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
  if (!held || !canStartRead(clusterId, held.reason)) {
    return;
  }
  heldReads.delete(clusterId);
  // A read for a scope the workspace has since replaced would overwrite its report.
  if (listeners.has(clusterId) && held.scopeRevision === currentScopeRevision(clusterId)) {
    void loadClusterCostReport(clusterId, held.scopeRevision, held.reason);
  }
}

// Retries a read on a backoff, 1 s doubling to a minute, as a failed refresh
// read does, while a view shows the report; a view that returns reads it. An
// automatic read retries only while it could run on its own, with the window
// shown and auto-refresh on; showing the window or resuming auto-refresh reads
// again. A user read's retry runs regardless.
function scheduleRetry(
  clusterId: string,
  entry: CostReportEntry,
  reason: DataRequestReason,
  retry: () => void
) {
  cancelFallback(entry);
  if (!listeners.has(clusterId) || (reason !== 'user' && !canRefreshAutomatically())) {
    return;
  }
  const attempt = readRetries.get(clusterId) ?? 0;
  readRetries.set(clusterId, attempt + 1);
  entry.userRetry = reason === 'user';
  entry.fallbackTimer = setTimeout(
    () => {
      if (listeners.has(clusterId)) {
        retry();
      }
    },
    Math.min(1_000 * 2 ** attempt, READ_RETRY_MAX_MS)
  );
}

// Warm-up, not failure: keep the last report and read again once the cluster
// serves. A cluster that became serviceable while the reply was in flight has
// no transition left to wait for, so the read retries on a backoff instead.
function holdNotReadyRead(
  clusterId: string,
  entry: CostReportEntry,
  reason: DataRequestReason,
  retained?: backend.ClusterCostReport
) {
  entry.state = { status: 'idle', report: retained };
  publish(clusterId);
  holdRead(clusterId, entry.scopeRevision, reason);
  if (canReadReport(clusterId)) {
    const held = heldReads.get(clusterId)?.reason ?? reason;
    scheduleRetry(clusterId, entry, held, () => replayHeldRead(clusterId));
  }
}

// The backend's price list read outlived the report's deadline and runs on.
// Keep the last report and read again on the backoff: each read waits on that
// price list read, so the report lands when it does.
function retryPendingRead(
  clusterId: string,
  entry: CostReportEntry,
  reason: DataRequestReason,
  retained?: backend.ClusterCostReport
) {
  entry.state = { status: 'idle', report: retained };
  publish(clusterId);
  scheduleRetry(clusterId, entry, reason, () => {
    void loadClusterCostReport(clusterId, entry.scopeRevision, reason);
  });
}

// Manual refresh (Cmd+R, the command palette) recalculates the report on screen,
// or upgrades the read held for it.
function handleManualRefresh({ clusterId, isManual }: AppEvents['refresh:start']) {
  if (isManual && listeners.has(clusterId)) {
    void loadClusterCostReport(clusterId, currentScopeRevision(clusterId), 'user');
  }
}

// Only automatic reads waited for visibility. User reads already have
// their own retry timer or are waiting for the cluster to serve.
function handleWindowShown() {
  for (const [clusterId, held] of heldReads) {
    if (held.reason !== 'user') {
      replayHeldRead(clusterId);
    }
  }
  handleAutoRefresh(getPreference('autoRefreshEnabled'));
}

function handleAutoRefresh(enabled: boolean) {
  reconcileCostInputWatch();
  for (const [clusterId, entry] of reports) {
    if (entry.userRetry) {
      continue;
    }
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
): Promise<ClusterCostReportState | typeof CLUSTER_NOT_READY | typeof PRICES_PENDING> {
  try {
    const { data } = await requestData({
      resource: 'cluster-cost-report',
      scope: clusterReadScope(clusterId),
      reason,
      read: () => readClusterCostReport(clusterId),
    });
    if (!data) {
      return { status: 'paused', report: retained };
    }
    if (data.clusterId !== clusterId) {
      throw new Error('The cost report belongs to a different cluster.');
    }
    if (data.status === ReportStatus.ClusterCostReportStatusPending) {
      return PRICES_PENDING;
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
  if (!canStartRead(clusterId, reason)) {
    holdRead(clusterId, scopeRevision, reason);
    return;
  }
  const intent = takeHeldRead(clusterId, reason);
  const currentEntry = reports.get(clusterId);
  const previous = currentEntry?.scopeRevision === scopeRevision ? currentEntry : undefined;
  if (previous?.state.status === 'loading') {
    if (intent === 'user' && previous.readIntent !== 'user') {
      previous.trailingUserRead = true;
    }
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
  const retained = tracksCostInputs(report) ? report : undefined;
  const entry: CostReportEntry = {
    scopeRevision,
    inputsChanged: false,
    readIntent: intent,
    state: { status: 'loading', report: retained },
  };
  reports.set(clusterId, entry);
  publish(clusterId);
  return readObservedReport(clusterId, entry, intent, retained);
}

async function readObservedReport(
  clusterId: string,
  entry: CostReportEntry,
  intent: DataRequestReason,
  retained?: backend.ClusterCostReport
) {
  if (inputWatch?.clusterId === clusterId) {
    await inputWatch.admission;
    if (reports.get(clusterId) !== entry) {
      return;
    }
    if (!canStartRead(clusterId, intent)) {
      holdNotReadyRead(clusterId, entry, entry.trailingUserRead ? 'user' : intent, retained);
      return;
    }
  }
  const state = await readReport(clusterId, intent, retained);
  // A scope, credential, or permission change can retire this request before it resolves.
  if (reports.get(clusterId) === entry) {
    settleRead(clusterId, entry, state, intent, retained);
  }
}

function settleRead(
  clusterId: string,
  entry: CostReportEntry,
  state: Awaited<ReturnType<typeof readReport>>,
  intent: DataRequestReason,
  retained?: backend.ClusterCostReport
) {
  // A user refresh pressed while an automatic read was in flight reads again.
  const settledIntent = entry.trailingUserRead ? 'user' : intent;
  if (state === CLUSTER_NOT_READY) {
    holdNotReadyRead(clusterId, entry, settledIntent, retained);
    return;
  }
  if (state === PRICES_PENDING) {
    retryPendingRead(clusterId, entry, settledIntent, retained);
    return;
  }
  readRetries.delete(clusterId);
  entry.state = state;
  entry.inputsChanged &&= tracksCostInputs(state.report);
  entry.checkedAt = Date.now();
  publish(clusterId);
  if (entry.trailingUserRead) {
    void loadClusterCostReport(clusterId, entry.scopeRevision, 'user');
    return;
  }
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
    readRetries.delete(clusterId);
  } else {
    heldReads.clear();
    readRetries.clear();
  }
}

export function attachClusterCostReportLifecycle(): () => void {
  const detach = [
    clusterWorkspaceStore.subscribe(reconcileCostInputWatch),
    subscribePreference('autoRefreshEnabled', handleAutoRefresh),
    eventBus.on('app:visibility-hidden', () => handleAutoRefresh(false)),
    eventBus.on('app:visibility-visible', handleWindowShown),
    eventBus.on('refresh:start', handleManualRefresh),
    eventBus.on('cluster:auth:recovered', ({ clusterId }) => replayHeldRead(clusterId)),
    clusterReadiness.onForegroundActivationStarted(reconcileCostInputWatch),
    clusterReadiness.onBecameServiceable((clusterId) => {
      reconcileCostInputWatch();
      replayHeldRead(clusterId);
    }),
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
