/**
 * frontend/src/core/refresh/orchestrator.ts
 *
 * Module source for orchestrator.
 * Implements orchestrator logic for the core layer.
 */

import { errorStatusOf } from '@utils/errorStatus';
import { eventBus } from '@/core/events';
import {
  APP_LOG_SOURCES,
  type AppLogsClusterMeta,
  logAppLogsInfo,
  logAppLogsWarn,
} from '@/core/logging/appLogsClient';
import { getPreference, subscribePreference } from '@/core/settings/appPreferences';
import { compareUtf16Strings } from '@/shared/utils/sort';
import { fetchSnapshot, type Snapshot, setMetricsActive, waitForManualRefresh } from './client';
import { onClusterAccessChange } from './clusterAccess';
import { clusterReadiness } from './clusterReadiness';
import { describeScopeForLog, parseClusterScope } from './clusterScope';
import { registerDefaultRefreshDomains } from './domainRegistrations';
import { getRefreshDomainDescriptor, METRIC_DEMAND_DOMAINS } from './domainRegistry';
import {
  initialMetricsDemandState,
  type MetricsDemandState,
  transitionMetricsDemandState,
} from './metricsDemandState';
import { isSnapshotPermissionDenied } from './permissionErrors';
import { RefreshErrorNotifier } from './refreshErrorNotifier';
import { refreshFailureOf } from './refreshFailure';
import { type RefreshIntent, runsWhilePaused, strongestIntent } from './refreshIntent';
import type { DomainRegistration, StreamingRegistration } from './refreshRegistration';
import {
  ClusterRefreshRuntime,
  type InFlightRequest,
  makeInFlightKey,
  type PendingClusterReadinessRequest,
  type RefreshDemand,
} from './refreshRuntime';
import { normalizeRefreshDomainScope } from './scopeNormalization';
import { tryParseRefreshScope } from './scopeSelector';
import { mergePollingListPayload } from './snapshotMerge';
import {
  type DomainSnapshotState,
  getScopedDomainState,
  markPendingRequest,
  resetAllScopedDomainStates,
  resetClusterSnapshots,
  resetScopedDomainState,
  setScopedDomainState,
} from './store';
import {
  isSupportedDomain as isDoorbellStreamDomain,
  isResourceStreamDomain,
} from './streaming/resourceStreamDomains';
import { resourceStreamManager } from './streaming/resourceStreamManager';
import { streamReconnectDelay } from './streaming/streamTiming';
import type { DomainPayloadMap, RefreshDomain } from './types';

type DomainFetchOptions = {
  intent: RefreshIntent;
  manualJobSubmitted?: boolean;
  // A manual watch has already run its job before the finite read takes over.
  finiteDelivery?: boolean;
  correlationId?: string;
  signal?: AbortSignal;
};

type ReplayOptions = Pick<DomainFetchOptions, 'intent' | 'manualJobSubmitted'>;

export const CATALOG_WARMUP_RETRY_MS = 1000;

const isUserIntent = (options: { intent: RefreshIntent }): boolean => options.intent === 'user';

const finiteDeliveryOutcome = (domain: RefreshDomain, scope: string) => {
  const page = getScopedDomainState(domain, scope);
  if (page.permissionDenied) {
    return 'denied';
  }
  if (page.status === 'error') {
    return 'failed';
  }
  return domain === 'catalog' && getScopedDomainState(domain, scope).data?.loading
    ? 'warming'
    : 'settled';
};

type ScopedFetchExecution<K extends RefreshDomain> = {
  runtime: ClusterRefreshRuntime;
  scope: string;
  previousState: DomainSnapshotState<DomainPayloadMap[K]>;
  controller: AbortController;
  requestId: number;
  contextVersion: number;
};

type ScopedDomainStateChange = {
  config: DomainRegistration<RefreshDomain>;
  domain: RefreshDomain;
  scope: string;
  enabled: boolean;
  preserveState: boolean;
  runtime: ClusterRefreshRuntime;
  changed: boolean;
};

const METRICS_DEMAND_RETRY_INITIAL_MS = 1_000;
const METRICS_DEMAND_RETRY_MAX_MS = 30_000;

const logInfo = (message: string, cluster?: AppLogsClusterMeta): void => {
  logAppLogsInfo(message, APP_LOG_SOURCES.RefreshOrchestrator, cluster);
};

const logWarning = (message: string, cluster?: AppLogsClusterMeta): void => {
  logAppLogsWarn(message, APP_LOG_SOURCES.RefreshOrchestrator, cluster);
};

class RefreshOrchestrator {
  private readonly configs = new Map<RefreshDomain, DomainRegistration<RefreshDomain>>();
  private readonly coordinatorRuntime = new ClusterRefreshRuntime('__coordinator__');
  private readonly clusterRuntimes = new Map<string, ClusterRefreshRuntime>();
  private requestCounter = 0;
  private metricsDemandState: MetricsDemandState = initialMetricsDemandState(
    METRICS_DEMAND_RETRY_INITIAL_MS
  );

  private documentHidden = false;
  private contextVersion = 0;
  private readonly errorNotifier = new RefreshErrorNotifier();

  constructor() {
    eventBus.on('view:reset', this.handleResetViews);
    eventBus.on('kubeconfig:changing', this.handleKubeconfigChanging);
    eventBus.on('kubeconfig:changed', this.handleKubeconfigChanged);
    eventBus.on('kubeconfig:selection-changed', this.handleKubeconfigSelectionChanged);
    subscribePreference('autoRefreshEnabled', this.handleAutoRefreshChanged);
    eventBus.on('app:visibility-hidden', this.handleDocumentHidden);
    eventBus.on('app:visibility-visible', this.handleDocumentVisible);
    resourceStreamManager.onResult(
      (domain, scope, delivery) => {
        const runtime = this.getExistingRuntimeForScope(scope);
        if (
          !runtime?.hasScopedDemand(domain, scope, 'snapshot') ||
          !this.shouldStreamScope(domain, scope)
        ) {
          return;
        }
        if ('pending' in delivery) {
          setScopedDomainState(domain, scope, (prev) => ({
            ...prev,
            status: prev.data ? 'updating' : 'initialising',
            error: null,
          }));
          return;
        }
        if ('error' in delivery) {
          this.commitError(
            domain,
            { scope, runtime },
            { intent: 'stream-signal', correlationId: delivery.correlationId },
            delivery.error
          );
          return;
        }
        this.applySnapshot(
          domain,
          delivery.snapshot as Snapshot<DomainPayloadMap[typeof domain]>,
          undefined,
          Boolean(delivery.manual),
          scope
        );
      },
      async (domain, scope, { signal, fresh, correlationId }) => {
        if (!this.shouldStreamScope(domain, scope)) {
          return 'settled';
        }
        await this.performFetch(domain, scope, {
          intent: fresh ? 'user' : 'background',
          finiteDelivery: true,
          signal,
          correlationId,
        });
        return signal.aborted ? 'settled' : finiteDeliveryOutcome(domain, scope);
      }
    );
    eventBus.on('cluster:auth:recovering', this.handleClusterAuthUnavailable);
    eventBus.on('cluster:auth:failed', this.handleClusterAuthUnavailable);
    eventBus.on('cluster:auth:recovered', this.handleClusterAuthRecovered);
    onClusterAccessChange(this.handleClusterScopeChanged);
    clusterReadiness.onBecameServiceable((clusterId) =>
      this.handleClusterBecameServiceable(clusterId)
    );
    clusterReadiness.onForegroundActivationStarted((clusterId) =>
      this.suspendClusterReads(clusterId)
    );
    // Emit a single log so operators can confirm streaming config at runtime.
    logInfo('[refresh] resource streaming enabled (mode=active, domains=all)');
  }

  /** The scope's cluster has advertised a serving backend subsystem. */
  private isScopeClusterServiceable(scope: string): boolean {
    const { clusterId } = parseClusterScope(scope);
    if (!clusterId) {
      return true;
    }
    return Boolean(
      (this.clusterRuntimes.get(clusterId)?.isAuthAvailable() ?? true) &&
        clusterReadiness.isServiceable(clusterId)
    );
  }

  /** Hold a fetch for re-dispatch when the scope's cluster becomes serviceable. */
  private recordPendingClusterReadiness(
    domain: RefreshDomain,
    scope: string,
    options: ReplayOptions
  ): void {
    const { clusterId } = parseClusterScope(scope);
    // A background poll is not replayed: the scheduler and the restarted
    // stream reconcile the scope once its cluster serves.
    if (!clusterId || options.intent === 'background') {
      return;
    }
    this.getClusterRuntime(clusterId).deferUntilClusterReady({
      domain,
      scope,
      intents: [options.intent],
      manualJobSubmitted: options.manualJobSubmitted,
    });
  }

  private suspendClusterReads(clusterId: string): void {
    const runtime = this.clusterRuntimes.get(clusterId);
    if (!runtime) {
      return;
    }
    runtime.deferWatchReads();
    this.stopRuntimeStreaming(runtime, false);
    if (runtime.isAuthAvailable()) {
      runtime.suspendQueries();
    } else {
      runtime.cancelQueries();
    }
    runtime.forEachInFlight((details, key) => {
      if (
        details.intent !== 'user' &&
        runtime.hasScopedDemand(details.domain, details.scope, 'snapshot')
      ) {
        // Visible work replays with its original intent; background polls drop.
        this.recordPendingClusterReadiness(details.domain, details.scope, {
          intent: details.intent,
        });
      }
      this.teardownInFlight(runtime, key, details);
    });
  }

  private handleClusterBecameServiceable(clusterId: string): void {
    // Authentication and lifecycle notifications can arrive in either order.
    const runtime = this.clusterRuntimes.get(clusterId);
    if (!runtime?.isAuthAvailable() || !clusterReadiness.isServiceable(clusterId)) {
      return;
    }
    runtime.resumeQueries();
    for (const request of runtime.takeDeferredReadinessRequests()) {
      this.replayDeferredRequest(clusterId, request);
    }
    // Snapshotless streams have no queued fetch to wake them. Re-evaluate all
    // retained streaming leases whenever the activation hold is released.
    this.handleStreamingScopeChanges([runtime]);
  }

  private replayDeferredRequest(clusterId: string, request: PendingClusterReadinessRequest): void {
    const { domain, scope } = request;
    // The lease may have been released (view left, cluster pruned) while the
    // cluster was warming up — held work dies with its demand.
    if (!this.configs.has(domain) || !this.isScopedDomainEnabledInternal(domain, scope)) {
      return;
    }
    if (!this.isScopeClusterServiceable(scope)) {
      // A multi-cluster scope with another cluster still warming.
      request.intents.forEach((deferredIntent) => {
        this.recordPendingClusterReadiness(domain, scope, { ...request, intent: deferredIntent });
      });
      return;
    }
    // Only foreground and user reads replay during a pause. Streams
    // reconcile the remaining leases when passive work resumes.
    const intent = strongestIntent(
      request.intents.filter((candidate) => this.intentRuns(candidate))
    );
    if (!intent) {
      return;
    }
    void this.fetchScopedDomain(domain, scope, {
      intent,
      manualJobSubmitted: request.manualJobSubmitted,
    }).catch((error) => {
      logWarning(
        `[refresh] deferred ${domain} fetch after its cluster became serviceable failed: ${
          error instanceof Error ? error.message : String(error)
        }`,
        { clusterId }
      );
    });
  }

  private notifyRefreshError(
    domain: RefreshDomain,
    scope: string | undefined,
    message: string,
    error?: unknown,
    operationId?: string,
    replay?: ReplayOptions
  ): void {
    if (errorStatusOf(error)?.reason === 'ClusterNotReady') {
      // The cluster's backend subsystem is still initializing (its lifecycle
      // state was unknown when the fetch dispatched). Warm-up, not failure:
      // hold a read for re-dispatch on readiness and skip the toast. A stream
      // start restarts on its own once the cluster serves.
      if (scope && replay) {
        this.recordPendingClusterReadiness(domain, scope, replay);
      }
      const { text, cluster } = describeScopeForLog(scope);
      logInfo(`[refresh] ${domain} fetch deferred until its cluster is ready (${text})`, cluster);
      return;
    }
    this.errorNotifier.notify({
      domain,
      scope,
      message,
      category: this.configs.get(domain)?.category,
      ...(error !== undefined ? { error } : {}),
      ...(operationId ? { operationId } : {}),
    });
  }

  private clearRefreshError(domain: RefreshDomain, scope?: string): void {
    this.errorNotifier.clear(domain, scope);
  }

  registerDomain<K extends RefreshDomain>(config: DomainRegistration<K>): void {
    this.configs.set(config.domain, config);
  }

  // The open clusters. A cluster that leaves the set loses its runtime: its
  // leases, streams, polls, in-flight reads, and retained data.
  setConnectedClusters(clusterIds: readonly string[]): void {
    this.pruneRemovedClusterRuntimes(clusterIds);
  }

  // Manual refresh (⌘R, Refresh Now) reads every scope the named cluster
  // leases: what that cluster shows. Stream-only domains have no snapshot.
  async refreshCluster(clusterId: string): Promise<void> {
    const runtime = this.clusterRuntimes.get(clusterId.trim());
    const name = `cluster:${clusterId}`;
    eventBus.emit('refresh:start', { name, isManual: true, clusterId: clusterId.trim() });
    try {
      await Promise.all(
        (runtime?.getLeasedScopes() ?? [])
          .filter(({ domain }) => !this.configs.get(domain)?.streaming?.snapshotless)
          .map(({ domain, scope }) => this.fetchScopedDomain(domain, scope, { intent: 'user' }))
      );
      eventBus.emit('refresh:complete', { name, isManual: true, success: true });
    } catch (error) {
      eventBus.emit('refresh:complete', { name, isManual: true, success: false, error });
      throw error;
    }
  }

  // Disables every scope of a domain that no lease holds.
  private disableDomain(domain: RefreshDomain): void {
    this.getKnownScopes(domain).forEach((scope) => {
      this.disableScopedDomain(domain, scope);
    });
    this.updateMetricsDemand();
  }

  private scheduleStreamingStart(
    domain: RefreshDomain,
    scope: string,
    streaming: StreamingRegistration
  ): void {
    const normalizedScope = scope.trim();
    if (!normalizedScope) {
      return;
    }

    const runtime = this.getRuntimeForScope(normalizedScope);
    if (runtime.hasStreamingReady(domain, normalizedScope)) {
      return;
    }

    // All domains are scoped — set loading state in the scoped store.
    setScopedDomainState(domain, normalizedScope, (previous) => ({
      ...previous,
      status: previous.data ? 'updating' : 'initialising',
      error: null,
      scope: normalizedScope,
    }));

    let readyTask: Promise<void>;
    readyTask = Promise.resolve()
      .then(() => {
        if (
          !this.isRuntimeCurrent(runtime) ||
          !runtime.hasStreamingReady(domain, normalizedScope) ||
          !this.isScopedDomainEnabledInternal(domain, normalizedScope)
        ) {
          return;
        }
        void this.startStreamingScope(domain, normalizedScope, streaming);
      })
      .catch((error) => {
        if (!this.isRuntimeCurrent(runtime)) {
          return;
        }
        const message =
          error instanceof Error ? error.message : 'Failed to initialise refresh subsystem';
        setScopedDomainState(domain, normalizedScope, (previous) => ({
          ...previous,
          status: 'error',
          error: refreshFailureOf(error instanceof Error ? error : new Error(message)),
          scope: normalizedScope,
        }));
        const notificationScope = normalizedScope?.trim() || undefined;
        this.notifyRefreshError(domain, notificationScope, message, error);
      })
      .finally(() => {
        runtime.clearStreamingReady(domain, normalizedScope, readyTask);
      });

    runtime.setStreamingReady(domain, normalizedScope, readyTask);
  }

  private getKnownScopes(domain: RefreshDomain): string[] {
    const scopes = new Set<string>();
    this.getAllRuntimes().forEach((runtime) => {
      runtime.getKnownScopes(domain).forEach((scope) => {
        scopes.add(scope);
      });
    });
    return Array.from(scopes);
  }

  private resetDomain(domain: RefreshDomain): void {
    resetAllScopedDomainStates(domain);
  }

  private reconcileStreamingScopeEnabled(
    domain: RefreshDomain,
    scope: string,
    enabled: boolean,
    preserveState: boolean,
    runtime: ClusterRefreshRuntime,
    streaming: StreamingRegistration
  ): void {
    const plan = this.scopeStreamPlan(domain, scope);
    if (enabled && plan === 'now') {
      runtime.clearStreamingReady(domain, scope);
      if (!preserveState) {
        resetScopedDomainState(domain, scope);
      }
      this.scheduleStreamingStart(domain, scope, streaming);
      return;
    }
    if (!enabled) {
      runtime.clearStreamingReady(domain, scope);
      this.stopStreamingScope(domain, scope, streaming, !preserveState);
      this.cancelInFlightForScopedDomain(domain, scope);
      return;
    }
    if (plan === 'once-serviceable') {
      // Warm-up is loading: the stream starts once the cluster serves
      // (handleClusterBecameServiceable), and query readers wait for it.
      setScopedDomainState(domain, scope, (previous) => ({
        ...previous,
        status: previous.data ? previous.status : 'initialising',
        scope,
      }));
    }
    if (runtime.hasStreamingBookkeeping(domain, scope)) {
      runtime.clearStreamingReady(domain, scope);
      this.stopStreamingScope(domain, scope, streaming, false);
    }
  }

  private reconcileScopedDomainStateChange(change: ScopedDomainStateChange): void {
    const { config, domain, scope, enabled, preserveState, runtime, changed } = change;
    if (!changed) {
      this.updateMetricsDemand();
      return;
    }

    if (config.streaming) {
      this.reconcileStreamingScopeEnabled(
        domain,
        scope,
        enabled,
        preserveState,
        runtime,
        config.streaming
      );
      this.updateMetricsDemand();
      return;
    }

    if (!enabled) {
      this.cancelInFlightForScopedDomain(domain, scope);
      if (!preserveState) {
        resetScopedDomainState(domain, scope);
      }
    }
    this.updateMetricsDemand();
  }

  // Disables a scope once no lease holds it: the final release, or teardown.
  // A held scope stays enabled, so one consumer can never stop work another
  // consumer still shows.
  private disableScopedDomain(
    domain: RefreshDomain,
    scope: string,
    options?: { preserveState?: boolean }
  ): void {
    const config = this.getConfig(domain);
    const runtime = this.getRuntimeForScope(scope);
    const { changed } = runtime.disableScopedDomain(domain, scope);
    // preserveState keeps the last scoped snapshot in the store, so a remount
    // repaints it instead of blanking the view.
    this.reconcileScopedDomainStateChange({
      config,
      domain,
      scope,
      enabled: false,
      preserveState: Boolean(options?.preserveState),
      runtime,
      changed,
    });
  }

  // Acquire a reference-counted lease that keeps (domain, scope) enabled while
  // any mounted consumer holds it. The scope is enabled only on the first lease
  // so concurrent and remounting consumers share one enable.
  acquireScopedDomainLease(
    domain: RefreshDomain,
    scope: string,
    options?: { preserveState?: boolean; demand?: RefreshDemand }
  ): void {
    const normalizedScope = this.normalizeDomainScope(domain, scope);
    if (!normalizedScope) {
      throw new Error(`Scoped domain "${domain}" requires a non-empty scope value`);
    }
    const runtime = this.getRuntimeForScope(normalizedScope);
    const demand = options?.demand ?? 'snapshot';
    const hadSnapshotDemand = runtime.hasScopedDemand(domain, normalizedScope, 'snapshot');
    const { firstLease, activationChanged } = runtime.acquireScopedLease(
      domain,
      normalizedScope,
      demand
    );
    if (firstLease) {
      const config = this.getConfig(domain);
      this.reconcileScopedDomainStateChange({
        config,
        domain,
        scope: normalizedScope,
        enabled: true,
        preserveState: Boolean(options?.preserveState),
        runtime,
        changed: activationChanged,
      });

      return;
    }
    if (demand === 'snapshot' && !hadSnapshotDemand) {
      const streaming = this.getConfig(domain).streaming;
      if (streaming) {
        this.reconcileScopeStream(domain, normalizedScope, streaming);
      }
    }
  }

  // Release a lease previously acquired via acquireScopedDomainLease. The scope
  // is disabled only when the final lease is released, so an old consumer's
  // unmount cannot disable a scope a newer consumer still leases.
  releaseScopedDomainLease(
    domain: RefreshDomain,
    scope: string,
    options?: { preserveState?: boolean; demand?: RefreshDemand }
  ): void {
    const normalizedScope = this.normalizeDomainScope(domain, scope);
    if (!normalizedScope) {
      return;
    }
    const runtime = this.getRuntimeForScope(normalizedScope);
    const { lastLease, resetOnRelease } = runtime.releaseScopedLease(
      domain,
      normalizedScope,
      options?.demand ?? 'snapshot'
    );
    if (!lastLease) {
      const stream = this.getConfig(domain).streaming;
      if (stream) {
        this.reconcileScopeStream(domain, normalizedScope, stream);
      }
      return;
    }
    this.disableScopedDomain(domain, normalizedScope, {
      // The runtime still blocks automatic reads after release. Keep the
      // corresponding denial visible until that decision can be revisited.
      preserveState:
        runtime.isPermissionDenied(domain, normalizedScope) ||
        (Boolean(options?.preserveState) && !resetOnRelease),
    });
    if (resetOnRelease) {
      this.resetScopedDomain(domain, normalizedScope);
    }
  }

  // Clears a scope's retained state. While a lease still holds the scope, the
  // reset waits for the last release: another consumer may be showing it.
  resetScopedDomain(domain: RefreshDomain, scope: string): void {
    const normalizedScope = this.normalizeDomainScope(domain, scope);
    if (!normalizedScope) {
      return;
    }
    const runtime = this.getRuntimeForScope(normalizedScope);
    if (
      runtime.isPermissionDenied(domain, normalizedScope) ||
      runtime.deferResetUntilReleased(domain, normalizedScope)
    ) {
      return;
    }
    // A stream owner can keep a stopped scope's data for a remount and would
    // publish it again; resetting a scope nobody streams resets the owner too.
    // A scope still in use keeps its stream.
    const streaming = this.configs.get(domain)?.streaming;
    if (streaming && !this.isScopedDomainEnabledInternal(domain, normalizedScope)) {
      this.stopStreamingScope(domain, normalizedScope, streaming, true);
      return;
    }
    resetScopedDomainState(domain, normalizedScope);
  }

  private getStreamingTarget(domain: RefreshDomain, scope: string) {
    const { streaming } = this.getConfig(domain);
    if (!streaming) {
      throw new Error(`Domain "${domain}" is not registered as streaming`);
    }
    const normalizedScope = this.normalizeDomainScope(domain, scope);
    if (!normalizedScope) {
      throw new Error(`Streaming domain "${domain}" requires a non-empty scope value`);
    }
    return { streaming, scope: normalizedScope };
  }

  async restartStreamingDomain(domain: RefreshDomain, scope: string): Promise<void> {
    const target = this.getStreamingTarget(domain, scope);
    this.stopStreamingScope(domain, target.scope, target.streaming, false);
    await this.startStreamingScope(domain, target.scope, target.streaming);
  }

  isStreamingDomain(domain: RefreshDomain): boolean {
    const config = this.configs.get(domain);
    return Boolean(config?.streaming);
  }

  private shouldStreamScope(domain: RefreshDomain, scope?: string): boolean {
    return this.scopeStreamPlan(domain, scope) === 'now';
  }

  // Whether a scope streams now, once its cluster can serve, or not at all.
  private scopeStreamPlan(
    domain: RefreshDomain,
    scope?: string
  ): 'now' | 'once-serviceable' | 'never' {
    const trimmed = scope?.trim() ?? '';
    if (!trimmed || this.isPassiveWorkPaused() || !tryParseRefreshScope(domain, trimmed)) {
      return 'never';
    }
    const runtime = this.getRuntimeForScope(trimmed);
    if (runtime.isPermissionDenied(domain, trimmed)) {
      return 'never';
    }
    if (domain !== 'container-logs' && !runtime.hasScopedDemand(domain, trimmed, 'snapshot')) {
      return 'never';
    }
    // No stream can be established while the scope's cluster backend is still
    // initializing — the named-stream handler rejects the request and the
    // client would otherwise hot-loop on reconnect attempts.
    return this.isScopeClusterServiceable(trimmed) ? 'now' : 'once-serviceable';
  }

  private getConfig(domain: RefreshDomain): DomainRegistration<RefreshDomain> {
    const config = this.configs.get(domain);
    if (!config) {
      throw new Error(`Refresh domain "${domain}" is not registered`);
    }
    return config;
  }

  private stopAllStreaming(reset: boolean): void {
    this.getAllRuntimes().forEach((runtime) => {
      this.stopRuntimeStreaming(runtime, reset);
    });
  }

  private stopRuntimeStreaming(runtime: ClusterRefreshRuntime, reset: boolean): void {
    // A paused watch can still own a manual job even without a subscription.
    runtime.forEachScopedDomain((domain, scope) => runtime.retireManualWatch(domain, scope));
    runtime.resetAllStreamStartRetries().forEach((timer) => {
      globalThis.clearTimeout(timer);
    });
    runtime.getStreamingScopes().forEach(({ domain, scope }) => {
      if (!scope || scope === '*') {
        return;
      }
      const config = this.configs.get(domain);
      if (!config?.streaming) {
        return;
      }
      this.stopStreamingScope(domain, scope, config.streaming, reset);
    });

    if (reset) {
      runtime.clearAllStreaming(reset);
    }
  }

  private startStreamingScope(
    domain: RefreshDomain,
    scope: string,
    streaming: StreamingRegistration,
    correlationId?: string
  ): Promise<void> {
    if (!this.shouldStreamScope(domain, scope)) {
      return Promise.resolve();
    }
    if (!this.isScopedDomainEnabledInternal(domain, scope)) {
      return Promise.resolve();
    }
    const runtime = this.getRuntimeForScope(scope);
    if (runtime.isStreamingStartingOrActive(domain, scope)) {
      return Promise.resolve();
    }
    this.clearTimer(runtime.takeStreamStartRetry(domain, scope));

    // A read started while paused must not overwrite a resumed subscription.
    this.cancelInFlightForScopedDomain(domain, scope);
    const startPromise = streaming.start(scope, correlationId);
    runtime.beginStreamingStart(domain, scope, startPromise);

    startPromise
      .then(() => this.completeStreamingStart(domain, scope, streaming, runtime, startPromise))
      .catch((error) => this.failStreamingStart(domain, scope, runtime, startPromise, error));

    return startPromise.then(() => undefined).catch(() => undefined);
  }

  private completeStreamingStart(
    domain: RefreshDomain,
    scope: string,
    streaming: StreamingRegistration,
    runtime: ClusterRefreshRuntime,
    startPromise: Promise<void>
  ): void {
    if (!this.isRuntimeCurrent(runtime)) {
      return;
    }
    const enabledNow = this.isScopedDomainEnabledInternal(domain, scope);
    if (!enabledNow || runtime.isStreamingCancelled(domain, scope)) {
      runtime.failStreamingStart(domain, scope, startPromise);
      runtime.clearStreamingCancelled(domain, scope);
      if (enabledNow) {
        // A re-enable can race the cancelled start. Restart here because the
        // re-enable observed this pending promise and could not start its own.
        void this.startStreamingScope(domain, scope, streaming);
      }
      return;
    }

    if (!runtime.finishStreamingStart(domain, scope, startPromise)) {
      return;
    }
    this.clearTimer(runtime.resetStreamStartRetry(domain, scope));
  }

  private failStreamingStart(
    domain: RefreshDomain,
    scope: string,
    runtime: ClusterRefreshRuntime,
    startPromise: Promise<void>,
    error: unknown
  ): void {
    runtime.failStreamingStart(domain, scope, startPromise);
    if (!this.isRuntimeCurrent(runtime)) {
      return;
    }
    const message = error instanceof Error ? error.message : String(error);
    setScopedDomainState(domain, scope, (previous) => ({
      ...previous,
      status: 'error',
      error: refreshFailureOf(error),
      scope,
    }));
    const notificationScope = scope.trim() || undefined;
    this.notifyRefreshError(domain, notificationScope, message, error);
    this.scheduleStreamStartRetry(domain, scope, runtime);
  }

  // A failed start retries with the stream managers' reconnect backoff while
  // the scope stays leased. Polls cover the scope until the stream is up.
  private scheduleStreamStartRetry(
    domain: RefreshDomain,
    scope: string,
    runtime: ClusterRefreshRuntime
  ): void {
    if (!runtime.hasScopedLease(domain, scope)) {
      return;
    }
    const delay = streamReconnectDelay(runtime.getStreamStartFailures(domain, scope));
    const timer = globalThis.setTimeout(() => {
      runtime.takeStreamStartRetry(domain, scope);
      const streaming = this.configs.get(domain)?.streaming;
      if (
        streaming &&
        this.isRuntimeCurrent(runtime) &&
        runtime.hasScopedLease(domain, scope) &&
        this.shouldStreamScope(domain, scope)
      ) {
        void this.startStreamingScope(domain, scope, streaming);
      }
    }, delay);
    runtime.setStreamStartRetry(domain, scope, timer);
  }

  private clearTimer(timer: ReturnType<typeof setTimeout> | undefined): void {
    if (timer !== undefined) {
      globalThis.clearTimeout(timer);
    }
  }

  private stopStreamingScope(
    domain: RefreshDomain,
    scope: string,
    streaming: StreamingRegistration,
    reset: boolean
  ): void {
    const runtime = this.getRuntimeForScope(scope);
    this.clearTimer(runtime.resetStreamStartRetry(domain, scope));
    const pending = runtime.cancelStreamingStart(domain, scope);

    if (pending) {
      pending
        .then(() => {
          // LOAD-BEARING — docs/architecture/refresh-system.md, "Streaming
          // Start Lifecycle": teardown has exactly one owner. The start's
          // own continuation (attached first) already handled a cancelled
          // arrival — teardown, or an adopted restart when the scope was
          // re-enabled — and cleared the cancel flag. Acting here too would
          // tear down twice, or clear a restarted start's cancellation. The
          // flag still being set means this stop still owns the teardown.
          if (!runtime.isStreamingCancelled(domain, scope)) {
            return;
          }
          runtime.failStreamingStart(domain, scope, pending);
          runtime.clearStreamingCancelled(domain, scope);
        })
        .catch(() => {
          runtime.failStreamingStart(domain, scope, pending);
          runtime.clearStreamingCancelled(domain, scope);
        });
    }

    runtime.markStreamingStopped(domain, scope);
    streaming.stop?.(scope, { reset });
    if (reset) {
      resetScopedDomainState(domain, scope);
    }
  }

  private normalizeDomainScope(domain: RefreshDomain, value?: string | null): string | undefined {
    return normalizeRefreshDomainScope(domain, value);
  }

  private getClusterRuntime(clusterId: string): ClusterRefreshRuntime {
    const normalized = clusterId.trim();
    let runtime = this.clusterRuntimes.get(normalized);
    if (!runtime) {
      runtime = new ClusterRefreshRuntime(normalized);
      this.clusterRuntimes.set(normalized, runtime);
    }
    return runtime;
  }

  private getRuntimeForScope(scope?: string): ClusterRefreshRuntime {
    if (!scope) {
      return this.coordinatorRuntime;
    }
    const { clusterId } = parseClusterScope(scope);
    return clusterId ? this.getClusterRuntime(clusterId) : this.coordinatorRuntime;
  }

  // Async work belongs to the runtime that started it, including across a
  // close/reopen of the same cluster. Checking ownership must not create one.
  private isRuntimeCurrent(runtime: ClusterRefreshRuntime): boolean {
    return (
      runtime === this.coordinatorRuntime || this.clusterRuntimes.get(runtime.clusterId) === runtime
    );
  }

  private getAllRuntimes(): ClusterRefreshRuntime[] {
    return [this.coordinatorRuntime, ...this.clusterRuntimes.values()];
  }

  private forEachRuntime(callback: (runtime: ClusterRefreshRuntime) => void): void {
    this.getAllRuntimes().forEach(callback);
  }

  private deleteDomainFromAllRuntimes(domain: RefreshDomain): void {
    this.forEachRuntime((runtime) => runtime.deleteDomain(domain));
  }

  private abortAllInFlight(): void {
    this.forEachRuntime((runtime) => {
      runtime.cancelQueries();
      runtime.forEachInFlight((details, key) => {
        this.teardownInFlight(runtime, key, details);
      });
    });
  }

  private resetRuntimePermissionEpoch(runtime: ClusterRefreshRuntime): void {
    runtime.resetPermissionEpoch().forEach(({ domain, scope }) => {
      // A paused page has no stream to recheck its denial after a login.
      // Merge its read with any outstanding Refresh Now for the same address.
      if (
        getScopedDomainState(domain, scope).permissionDenied &&
        runtime.hasScopedDemand(domain, scope, 'snapshot')
      ) {
        runtime.deferUntilClusterReady({ domain, scope, intents: ['foreground'] });
      }
      setScopedDomainState(domain, scope, (previous) => ({
        ...previous,
        permissionDenied: false,
      }));
    });
  }

  private pruneRemovedClusterRuntimes(connectedClusterIds: readonly string[]): void {
    const connected = new Set(
      connectedClusterIds.map((clusterId) => clusterId.trim()).filter(Boolean)
    );

    // Reset the global scoped-domain state of every removed cluster up front. This sweeps the
    // store directly (the diagnostics source of truth) rather than each runtime's enabled-scope
    // set, so snapshot/stream scopes that carry retained data but no polling lease — e.g.
    // cluster-events, polling disabled — are cleaned up too. forEachScopedDomain only sees
    // enabled leases, so it would leave those orphaned for a closed cluster.
    resetClusterSnapshots((id) => !connected.has(id));
    this.errorNotifier.clearRemovedClusters(connected);
    Array.from(this.clusterRuntimes.entries()).forEach(([clusterId, runtime]) => {
      if (connected.has(clusterId)) {
        return;
      }

      this.stopRuntimeStreaming(runtime, true);

      runtime.forEachInFlight((details, key) => {
        this.teardownInFlight(runtime, key, details);
      });
      runtime.resetAllState();
      this.clusterRuntimes.delete(clusterId);
      // Let cluster-keyed caches outside the refresh store die with the runtime.
      eventBus.emit('refresh:cluster-pruned', { clusterId });
    });
    this.updateMetricsDemand();
  }

  // Only an exact result subscription can have a server refresh interval.
  // A query lease on a selector does not subscribe to its base snapshot.
  getPollingStatus(
    domain: RefreshDomain,
    scope: string | undefined
  ): { state: 'scheduled' | 'paused' | 'off'; intervalMs: number | null } {
    const runtime = scope ? this.getExistingRuntimeForScope(scope) : undefined;
    if (
      !scope ||
      !getRefreshDomainDescriptor(domain).timing.periodic ||
      !runtime?.hasScopedDemand(domain, scope, 'snapshot')
    ) {
      return { state: 'off', intervalMs: null };
    }
    const intervalMs = getRefreshDomainDescriptor(domain).timing.interval;
    return { state: this.isPassiveWorkPaused() ? 'paused' : 'scheduled', intervalMs };
  }

  private getExistingRuntimeForScope(scope: string): ClusterRefreshRuntime | undefined {
    const { clusterId } = parseClusterScope(scope);
    return clusterId ? this.clusterRuntimes.get(clusterId) : this.coordinatorRuntime;
  }

  private isPassiveWorkPaused(): boolean {
    return !getPreference('autoRefreshEnabled') || this.documentHidden;
  }

  private intentRuns(intent: RefreshIntent): boolean {
    return !this.isPassiveWorkPaused() || runsWhilePaused(intent);
  }

  // An export asks for the current page even when a view already shows it.
  // Neither a failed read nor an older retained page can answer this request.
  readQuery<K extends RefreshDomain>(
    domain: K,
    scope: string,
    correlationId?: string
  ): Promise<DomainSnapshotState<DomainPayloadMap[K]>> {
    const address = this.normalizeDomainScope(domain, scope);
    if (!address || this.getConfig(domain).streaming?.snapshotless) {
      throw new Error(`Invalid snapshot query for ${domain}`);
    }
    const runtime = this.getRuntimeForScope(address);
    return runtime.readQuery(
      domain,
      address,
      () => runtime.isAuthAvailable() && clusterReadiness.requestsHeld(runtime.clusterId),
      (signal) => this.fetchQueryPage(domain, address, signal, correlationId)
    );
  }

  private async fetchQueryPage<K extends RefreshDomain>(
    domain: K,
    address: string,
    signal: AbortSignal,
    correlationId?: string
  ): Promise<DomainSnapshotState<DomainPayloadMap[K]>> {
    const base = { scope: address, droppedAutoRefreshes: 0 };
    markPendingRequest(1);
    try {
      signal.throwIfAborted();
      if (!this.isScopeClusterServiceable(address)) {
        throw new Error('Cluster is not ready');
      }
      const { snapshot } = await fetchSnapshot<DomainPayloadMap[K]>(domain, {
        scope: address,
        signal,
        fresh: true,
        correlationId,
        retryStartupError: (error) => this.errorNotifier.shouldSuppressStartupError(error),
      });
      signal.throwIfAborted();
      if (!snapshot) {
        throw new Error('Missing query result');
      }
      return {
        ...base,
        status: 'ready',
        data: snapshot.payload,
        stats: snapshot.stats ?? null,
        sourceVersions: snapshot.sourceVersions,
      };
    } catch (error) {
      if (!signal.aborted) {
        const message = error instanceof Error ? error.message : String(error);
        this.notifyRefreshError(domain, address, message, error, correlationId);
      }
      return { ...base, status: 'error', data: null, stats: null, error: refreshFailureOf(error) };
    } finally {
      markPendingRequest(-1);
    }
  }

  async fetchScopedDomain<K extends RefreshDomain>(
    domain: K,
    scope: string,
    options: Omit<DomainFetchOptions, 'finiteDelivery'>
  ): Promise<void> {
    const config = this.getConfig(domain);
    const normalizedScope = this.normalizeDomainScope(domain, scope);
    if (!normalizedScope) {
      throw new Error(`Scoped domain "${domain}" requires a non-empty scope`);
    }

    // A cluster whose backend subsystem is still initializing cannot serve any
    // request yet (the backend answers ClusterNotReady). Hold the work and
    // re-dispatch on the lifecycle's became-serviceable edge — warm-up is
    // loading, not failure.
    if (!this.isScopeClusterServiceable(normalizedScope)) {
      this.recordPendingClusterReadiness(domain, normalizedScope, options);
      return;
    }

    const runtime = this.getRuntimeForScope(normalizedScope);

    if (config.streaming?.snapshotless || options.signal?.aborted) {
      return;
    }
    if (!runtime.hasScopedDemand(domain, normalizedScope, 'snapshot')) {
      return;
    }
    // Only an explicit retry reopens a refused page. Leave the denial
    // visible until the new answer arrives.
    if (isUserIntent(options)) {
      runtime.retireManualWatch(domain, normalizedScope);
      runtime.resetScopedPermission(domain, normalizedScope);
    }
    if (config.streaming && isDoorbellStreamDomain(domain)) {
      await this.requestPage(domain, normalizedScope, config.streaming, runtime, options);
      return;
    }
    await this.performFetch(domain, normalizedScope, options);
  }

  private async requestPage(
    domain: Exclude<RefreshDomain, 'container-logs'>,
    scope: string,
    streaming: StreamingRegistration,
    runtime: ClusterRefreshRuntime,
    options: DomainFetchOptions
  ) {
    // A foreground operation owns startup now, including its correlation ID.
    // Otherwise the scheduled start could overtake a manual rebuild.
    runtime.clearStreamingReady(domain, scope);
    if (isUserIntent(options)) {
      await this.requestManualWatch(domain, scope, streaming, runtime, options);
      return;
    }
    if (!this.shouldStreamScope(domain, scope)) {
      await this.performFetch(domain, scope, options);
      return;
    }
    const finish =
      options.intent === 'foreground' ? runtime.beginForegroundWatch(domain, scope) : undefined;
    try {
      await this.awaitLivePage(domain, scope, streaming, runtime, options);
    } finally {
      finish?.();
    }
  }

  private async awaitLivePage(
    domain: Exclude<RefreshDomain, 'container-logs'>,
    scope: string,
    streaming: StreamingRegistration,
    runtime: ClusterRefreshRuntime,
    options: DomainFetchOptions
  ) {
    // Let a synchronous effect cleanup release speculative leases before
    // opening their queries. The first surviving observer owns the read.
    await Promise.resolve();
    if (!this.isRuntimeCurrent(runtime) || !this.shouldStreamScope(domain, scope)) {
      return;
    }
    if (!runtime.hasManualWatch(domain, scope)) {
      await this.startStreamingScope(domain, scope, streaming, options.correlationId);
    }
    if (!this.isRuntimeCurrent(runtime)) {
      return;
    }
    await resourceStreamManager.wait(domain, scope, options.signal);
  }

  private async requestManualWatch(
    domain: Exclude<RefreshDomain, 'container-logs'>,
    scope: string,
    streaming: StreamingRegistration,
    runtime: ClusterRefreshRuntime,
    options: DomainFetchOptions
  ) {
    const owner = runtime.beginManualWatch(domain, scope, options.manualJobSubmitted);
    const cleanup = this.forwardAbortSignal(options.signal, owner);
    const request = { ...options, signal: owner.signal };
    try {
      // A manual read started while paused also owns the page until delivery.
      // Resuming must wait for its job and fresh GET before opening the watch.
      if (!this.shouldStreamScope(domain, scope)) {
        await this.performFetch(domain, scope, request);
        return;
      }
      if (!(await this.rebuildPage(domain, scope, streaming, runtime, request))) {
        return;
      }
      const answered = await resourceStreamManager.wait(domain, scope, owner.signal);
      if (owner.signal.aborted) {
        return;
      }
      if (!answered) {
        // A pause can retire the watch during the job or its delivery.
        // The job already ran. Only its fresh page is still owed.
        await this.performFetch(domain, scope, { ...request, finiteDelivery: true });
      }
    } finally {
      cleanup?.();
      runtime.retireManualWatch(domain, scope, owner);
      if (!owner.signal.aborted && !runtime.isStreamingStartingOrActive(domain, scope)) {
        this.reconcileScopeStream(domain, scope, streaming);
      }
    }
  }

  private async rebuildPage(
    domain: Exclude<RefreshDomain, 'container-logs'>,
    scope: string,
    streaming: StreamingRegistration,
    runtime: ClusterRefreshRuntime,
    options: DomainFetchOptions
  ): Promise<boolean> {
    const finishJob = resourceStreamManager.fence(domain, scope, options.correlationId);
    // Attach the reserved watch to the runtime so pause and last release
    // retire the job even before its first result.
    await this.startStreamingScope(domain, scope, streaming, options.correlationId);
    if (options.signal?.aborted) {
      return false;
    }
    try {
      if (!isResourceStreamDomain(domain) && runtime.claimManualJob(domain, scope)) {
        await waitForManualRefresh(domain, scope, options.signal, options.correlationId);
      }
    } catch (error) {
      finishJob(isSnapshotPermissionDenied(error) ? 'denied' : 'renew');
      if (!options.signal?.aborted) {
        this.commitError(domain, { scope, runtime }, options, error);
      }
      return false;
    }
    finishJob();
    return !options.signal?.aborted;
  }

  private canFetchScope(
    domain: RefreshDomain,
    scope: string,
    options: DomainFetchOptions
  ): boolean {
    if (options.signal?.aborted) {
      return false;
    }
    if (!this.isScopeClusterServiceable(scope)) {
      this.recordPendingClusterReadiness(domain, scope, options);
      return false;
    }
    if (!this.isScopedDomainEnabledInternal(domain, scope)) {
      resetScopedDomainState(domain, scope);
      return false;
    }
    return true;
  }

  private claimFetchSlot(
    domain: RefreshDomain,
    scope: string,
    options: DomainFetchOptions,
    runtime: ClusterRefreshRuntime
  ): boolean {
    const currentInFlight = runtime.getInFlight(domain, scope);
    if (!currentInFlight) {
      return true;
    }
    if (currentInFlight.controller.signal.aborted || isUserIntent(options)) {
      this.teardownInFlight(runtime, makeInFlightKey(domain, scope), currentInFlight);
      return true;
    }
    return false;
  }

  private beginFetch<K extends RefreshDomain>(
    domain: K,
    scope: string,
    options: DomainFetchOptions,
    runtime: ClusterRefreshRuntime,
    previousState: DomainSnapshotState<DomainPayloadMap[K]>,
    contextVersion: number
  ): ScopedFetchExecution<K> | null {
    const initialStatus = options.finiteDelivery ? 'initialising' : 'loading';
    setScopedDomainState(domain, scope, (previous) => ({
      ...previous,
      status: previousState.data ? 'updating' : initialStatus,
      error: null,
      isManual: isUserIntent(options),
      scope,
    }));

    const controller = new AbortController();
    if (options.signal?.aborted) {
      return null;
    }
    const cleanup = this.forwardAbortSignal(options.signal, controller);
    const requestId = ++this.requestCounter;
    const request: InFlightRequest = {
      controller,
      intent: options.intent,
      requestId,
      cleanup,
      contextVersion,
      domain,
      scope,
    };
    runtime.setInFlight(request);
    markPendingRequest(1);
    return { runtime, scope, previousState, controller, requestId, contextVersion };
  }

  private forwardAbortSignal(
    signal: AbortSignal | undefined,
    controller: AbortController
  ): (() => void) | undefined {
    if (!signal) {
      return undefined;
    }
    const abortListener = () => controller.abort(signal.reason);
    signal.addEventListener('abort', abortListener);
    return () => signal.removeEventListener('abort', abortListener);
  }

  private fetchCanCommit<K extends RefreshDomain>(execution: ScopedFetchExecution<K>): boolean {
    return !execution.controller.signal.aborted && execution.contextVersion === this.contextVersion;
  }

  private applyFetchResult<K extends RefreshDomain>(
    domain: K,
    execution: ScopedFetchExecution<K>,
    options: DomainFetchOptions,
    result: {
      snapshot?: Snapshot<DomainPayloadMap[K]>;
      etag?: string;
      notModified?: boolean;
    }
  ): void {
    const { scope } = execution;
    if (result.notModified || !result.snapshot) {
      if (!this.isScopedDomainEnabledInternal(domain, scope)) {
        return;
      }
      execution.runtime.markPermissionAllowed(domain, scope);
      setScopedDomainState(domain, scope, (previous) => ({
        ...previous,
        status: previous.data ? 'ready' : 'idle',
        isManual: isUserIntent(options),
        lastManualRefresh: isUserIntent(options) ? Date.now() : previous.lastManualRefresh,
        lastAutoRefresh: isUserIntent(options) ? previous.lastAutoRefresh : Date.now(),
      }));
      this.clearRefreshError(domain, scope);
      return;
    }

    this.applySnapshot(domain, result.snapshot, result.etag, isUserIntent(options), scope);
  }

  private commitError(
    domain: RefreshDomain,
    execution: { scope: string; runtime: ClusterRefreshRuntime },
    options: DomainFetchOptions,
    error: unknown
  ) {
    const message = error instanceof Error ? error.message : String(error);
    if (isSnapshotPermissionDenied(error)) {
      // A typed 403 is a settled answer and bypasses startup network-error
      // suppression so automatic retries stop for this scope.
      execution.runtime.markPermissionDenied(domain, execution.scope);
      setScopedDomainState(domain, execution.scope, (previous) => ({
        ...previous,
        // Drop the payload and its validators together. A conditional retry
        // could otherwise return 304 with no authorized page to display.
        data: null,
        stats: null,
        etag: undefined,
        sourceVersion: undefined,
        sourceVersions: undefined,
        checksum: undefined,
        version: undefined,
        lastUpdated: undefined,
        status: 'error',
        error: refreshFailureOf(error),
        permissionDenied: true,
        isManual: isUserIntent(options),
      }));
      this.notifyRefreshError(domain, execution.scope, message, error, options.correlationId);
      return;
    }

    // A watch can replace a transient startup error. A finite read has
    // exhausted its retries and must settle the view even when toasts are muted.
    if (
      !options.finiteDelivery &&
      this.shouldStreamScope(domain, execution.scope) &&
      this.errorNotifier.shouldSuppressStartupError(error)
    ) {
      setScopedDomainState(domain, execution.scope, (previous) => ({
        ...previous,
        status: previous.data ? 'ready' : previous.status,
        error: null,
        isManual: isUserIntent(options),
      }));
      return;
    }

    setScopedDomainState(domain, execution.scope, (previous) => ({
      ...previous,
      status: 'error',
      error: refreshFailureOf(error),
      // A retry can replace a denial with a transient failure. Keeping the
      // old stamp would hide this error and stop finite delivery retries.
      permissionDenied: false,
      isManual: isUserIntent(options),
    }));
    this.notifyRefreshError(domain, execution.scope, message, error, options.correlationId, {
      intent: options.intent,
    });
  }

  // Returns the repeat of a read whose answer was dropped, for its caller to await.
  private finishFetch<K extends RefreshDomain>(
    domain: K,
    execution: ScopedFetchExecution<K>,
    options: DomainFetchOptions
  ): Promise<void> | undefined {
    const { runtime, scope, requestId, contextVersion } = execution;
    const tracked = runtime.settleInFlight(domain, scope, requestId);
    let repeat: Promise<void> | undefined;
    if (tracked) {
      tracked.cleanup?.();
      if (contextVersion !== this.contextVersion) {
        // A selection change overtook this read, so its answer was dropped. The
        // scope is still leased, and nothing else may ever ask for it again.
        repeat = this.performFetch(domain, scope, options);
      }
    }
    markPendingRequest(-1);
    return repeat;
  }

  private async performFetch<K extends RefreshDomain>(
    domain: K,
    scope: string | undefined,
    options: DomainFetchOptions
  ): Promise<void> {
    const normalizedScope = this.normalizeDomainScope(domain, scope);
    if (!normalizedScope) {
      throw new Error(`Scoped domain "${domain}" requires a valid scope`);
    }
    // A stream-only domain has no snapshot endpoint, and a paused session
    // serves only foreground and user reads (the broker's rule, applied to the
    // orchestrator's own reads and replays too). A held-back signal leaves the
    // scope pending, so the first allowed read after resume reconciles it.
    if (this.getConfig(domain).streaming?.snapshotless) {
      return;
    }
    if (!this.intentRuns(options.intent)) {
      return;
    }
    if (!this.canFetchScope(domain, normalizedScope, options)) {
      return;
    }

    const runtime = this.getRuntimeForScope(normalizedScope);
    if (!this.claimFetchSlot(domain, normalizedScope, options, runtime)) {
      return;
    }

    const previousState = getScopedDomainState(domain, normalizedScope);
    // A permission-denied scope is SETTLED: the backend refused it with a
    // typed 403. A permission or namespace-scope rebuild, or manual refresh
    // below, clears the latch explicitly; see handleClusterScopeChanged. Background
    // retries here caused a request every ~2s
    // (the no-data fetch clause) and flicked the state through 'loading' —
    // observed live as a spinner flashing over the permission message. Manual
    // refresh remains a deliberate re-ask.
    if (!isUserIntent(options) && runtime.isPermissionDenied(domain, normalizedScope)) {
      return;
    }
    const execution = this.beginFetch(
      domain,
      normalizedScope,
      options,
      runtime,
      previousState,
      this.contextVersion
    );
    if (!execution) {
      return;
    }

    await this.executeFetch(domain, execution, options);
  }

  private async executeFetch<K extends RefreshDomain>(
    domain: K,
    execution: ScopedFetchExecution<K>,
    options: DomainFetchOptions
  ): Promise<void> {
    const { scope, previousState } = execution;
    try {
      const result = await fetchSnapshot<DomainPayloadMap[K]>(domain, {
        scope,
        signal: execution.controller.signal,
        ifNoneMatch: previousState.sourceVersion ?? previousState.etag,
        manual:
          isUserIntent(options) &&
          !options.finiteDelivery &&
          !isResourceStreamDomain(domain) &&
          execution.runtime.claimManualJob(domain, scope),
        fresh: isUserIntent(options),
        retryStartupError: (error) => this.errorNotifier.shouldSuppressStartupError(error),
        correlationId: options.correlationId,
      });
      if (this.fetchCanCommit(execution)) {
        this.applyFetchResult(domain, execution, options, result);
        if (domain === 'catalog') {
          this.finishPausedCatalogRead(execution.runtime, scope);
        }
      }
    } catch (error) {
      if (this.fetchCanCommit(execution)) {
        this.commitError(domain, execution, options, error);
      }
    } finally {
      const repeat = this.finishFetch(domain, execution, options);
      await repeat;
    }
  }

  // A paused catalog has no watch to finish its first read. Pages, facets
  // and discovery share one retry per leased address until caches are ready.
  private finishPausedCatalogRead(runtime: ClusterRefreshRuntime, scope: string): void {
    const page = getScopedDomainState('catalog', scope);
    if (
      getPreference('autoRefreshEnabled') ||
      !runtime.hasScopedDemand('catalog', scope, 'snapshot') ||
      !page.data?.loading
    ) {
      return;
    }
    const timer = globalThis.setTimeout(() => {
      runtime.setCatalogWarmup(scope);
      if (getPreference('autoRefreshEnabled') || getScopedDomainState('catalog', scope) !== page) {
        return;
      }
      this.replayDeferredRequest(runtime.clusterId, {
        domain: 'catalog',
        scope,
        intents: [page.isManual ? 'user' : 'foreground'],
        manualJobSubmitted: page.isManual,
      });
    }, CATALOG_WARMUP_RETRY_MS);
    runtime.setCatalogWarmup(scope, timer);
  }

  private applySnapshot<K extends RefreshDomain>(
    domain: K,
    snapshot: Snapshot<DomainPayloadMap[K]>,
    etag: string | undefined,
    isManual: boolean,
    scope?: string
  ): void {
    const tracked = this.getRuntimeForScope(scope).getInFlight(domain, scope);
    if (tracked && tracked.contextVersion !== this.contextVersion) {
      return;
    }
    const payload = mergePollingListPayload(domain, snapshot.payload, scope);
    const resolvedScope = scope ?? snapshot.scope ?? '';

    if (resolvedScope) {
      if (!this.isScopedDomainEnabledInternal(domain, resolvedScope)) {
        return;
      }
      this.getRuntimeForScope(resolvedScope).markPermissionAllowed(domain, resolvedScope);
      setScopedDomainState(domain, resolvedScope, (prev) => ({
        ...prev,
        status: 'ready',
        data: payload,
        stats: snapshot.stats ?? null,
        version: snapshot.version,
        sourceVersion: snapshot.sourceVersion ?? etag ?? prev.sourceVersion,
        sourceVersions: snapshot.sourceVersions ?? prev.sourceVersions,
        checksum: snapshot.checksum,
        etag: etag ?? snapshot.sourceVersion ?? snapshot.checksum ?? prev.etag,
        lastUpdated: Date.now(),
        lastManualRefresh: isManual ? Date.now() : prev.lastManualRefresh,
        lastAutoRefresh: !isManual ? Date.now() : prev.lastAutoRefresh,
        error: null,
        permissionDenied: false,
        isManual,
        scope: resolvedScope,
      }));
      this.clearRefreshError(domain, resolvedScope);
    }
  }

  private metricsDemandClusterIds(): string[] {
    const demanded: string[] = [];
    this.clusterRuntimes.forEach((runtime, clusterId) => {
      if (METRIC_DEMAND_DOMAINS.some((domain) => runtime.hasEnabledScopedSources(domain))) {
        demanded.push(clusterId);
      }
    });
    return demanded.sort(compareUtf16Strings);
  }

  private updateMetricsDemand(): void {
    const clusterIds = this.metricsDemandClusterIds();
    const clusterKey = clusterIds.join('\0');
    if (clusterKey === this.metricsDemandState.appliedKey) {
      this.clearMetricsDemandRetry();
      return;
    }
    if (this.metricsDemandState.status === 'requesting') {
      return;
    }
    if (this.metricsDemandState.status === 'waiting-retry') {
      if (this.metricsDemandState.retryKey === clusterKey) {
        return;
      }
      this.clearMetricsDemandRetry();
    }

    this.metricsDemandState = transitionMetricsDemandState(this.metricsDemandState, {
      type: 'request-started',
      key: clusterKey,
    });
    void setMetricsActive(clusterIds).then(
      () => {
        this.metricsDemandState = transitionMetricsDemandState(this.metricsDemandState, {
          type: 'request-succeeded',
          key: clusterKey,
          initialDelayMs: METRICS_DEMAND_RETRY_INITIAL_MS,
        });
        this.updateMetricsDemand();
      },
      (error) => {
        const message = error instanceof Error ? error.message : String(error);
        logWarning(`[refresh] metrics demand update failed: ${message}`);

        const currentKey = this.metricsDemandClusterIds().join('\0');
        if (currentKey !== clusterKey) {
          this.metricsDemandState = transitionMetricsDemandState(this.metricsDemandState, {
            type: 'request-abandoned',
            key: clusterKey,
            initialDelayMs: METRICS_DEMAND_RETRY_INITIAL_MS,
          });
          this.updateMetricsDemand();
          return;
        }

        const delay = this.metricsDemandState.retryDelayMs;
        const retryTimer = setTimeout(() => {
          this.metricsDemandState = transitionMetricsDemandState(this.metricsDemandState, {
            type: 'retry-fired',
            key: clusterKey,
          });
          this.updateMetricsDemand();
        }, delay);
        this.metricsDemandState = transitionMetricsDemandState(this.metricsDemandState, {
          type: 'retry-scheduled',
          key: clusterKey,
          timer: retryTimer,
          maxDelayMs: METRICS_DEMAND_RETRY_MAX_MS,
        });
      }
    );
  }

  private clearMetricsDemandRetry(): void {
    if (this.metricsDemandState.status === 'waiting-retry') {
      clearTimeout(this.metricsDemandState.retryTimer);
      this.metricsDemandState = transitionMetricsDemandState(this.metricsDemandState, {
        type: 'retry-cancelled',
      });
    }
  }

  private isScopedDomainEnabledInternal(domain: RefreshDomain, scope: string): boolean {
    return this.getRuntimeForScope(scope).isScopedDomainEnabled(domain, scope);
  }

  private teardownInFlight(
    runtime: ClusterRefreshRuntime,
    key: string,
    details: { requestId: number }
  ): void {
    runtime.teardownInFlight(key, details);
  }

  private incrementContextVersion(): void {
    this.contextVersion += 1;
  }

  private cancelInFlightForScopedDomain(domain: RefreshDomain, scope: string): void {
    const runtime = this.getRuntimeForScope(scope);
    const key = makeInFlightKey(domain, scope);
    const details = runtime.getInFlight(domain, scope);
    if (details) {
      this.teardownInFlight(runtime, key, details);
    }
  }

  private readonly handleClusterAuthUnavailable = (payload: { clusterId: string }) => {
    const clusterId = payload.clusterId.trim();
    if (!clusterId) {
      return;
    }
    const runtime = this.getClusterRuntime(clusterId);
    if (!runtime.markAuthFailed()) {
      return;
    }
    logInfo('[refresh] pausing cluster — auth unavailable', { clusterId });

    this.suspendClusterReads(clusterId);
    // Clear async streaming bookkeeping so stale entries from in-progress
    // connections don't block restart when auth recovers.
    runtime.clearAsyncStreamingBookkeeping();
  };

  private readonly handleClusterAuthRecovered = (payload: { clusterId: string }) => {
    const clusterId = payload.clusterId.trim();
    if (!clusterId) {
      return;
    }
    const runtime = this.clusterRuntimes.get(clusterId);
    if (!runtime?.markAuthRecovered()) {
      return;
    }

    logInfo('[refresh] resuming cluster — auth recovered', { clusterId });
    this.resetRuntimePermissionEpoch(runtime);
    runtime.forEachScopedDomain((domain, scope) => {
      this.errorNotifier.clear(domain, scope);
    });
    this.handleClusterBecameServiceable(clusterId);
  };

  private readonly handleClusterScopeChanged = (payload: { clusterId: string }) => {
    const clusterId = payload.clusterId.trim();
    if (!clusterId) {
      return;
    }
    resetClusterSnapshots((id) => id === clusterId);
    const runtime = this.clusterRuntimes.get(clusterId);
    if (!runtime) {
      return;
    }
    logInfo('[refresh] access changed — restarting cluster streams', { clusterId });
    this.stopRuntimeStreaming(runtime, false);
    runtime.discardPendingReads();
    runtime.cancelQueries();
    runtime.forEachInFlight((details, key) => this.teardownInFlight(runtime, key, details));
    runtime.clearAsyncStreamingBookkeeping();
    runtime.resetPermissionEpoch();
    runtime.forEachScopedDomain((domain, scope) => {
      this.errorNotifier.clear(domain, scope);
    });
    this.handleStreamingScopeChanges([runtime]);
    // Let page owners release invalid cursors and start their own rechecks.
    // A surviving lease at the same address still needs a new answer.
    queueMicrotask(() => this.reconcilePausedReads(runtime, 'access'));
  };

  private readonly handleResetViews = () => {
    this.incrementContextVersion();
    this.stopAllStreaming(true);
    this.abortAllInFlight();
    this.forEachRuntime((runtime) => runtime.resetPermissionEpoch());
    this.configs.forEach((_, domain) => {
      this.resetDomain(domain);
    });
  };

  private readonly handleKubeconfigChanging = () => {
    // A kubeconfig change supersedes tracked auth-failure state and the
    // errors already reported.
    this.forEachRuntime((runtime) => runtime.markAuthRecovered());
    this.errorNotifier.clearAll();
    this.incrementContextVersion();
    this.stopAllStreaming(true);

    this.abortAllInFlight();
    this.configs.forEach((_config, domain) => {
      this.disableDomain(domain);
      this.resetDomain(domain);

      this.deleteDomainFromAllRuntimes(domain);
    });
  };

  // Re-evaluates every leased stream scope after an edge that can change
  // whether it may stream: readiness, auth, permissions, pause, or a block.
  private handleStreamingScopeChanges(runtimes = this.getAllRuntimes()): void {
    this.configs.forEach((config, domain) => {
      const streaming = config.streaming;
      if (!streaming) {
        return;
      }

      runtimes.forEach((runtime) => {
        runtime.forEachEnabledScope(domain, (scope) => {
          this.reconcileScopeStream(domain, scope, streaming);
        });
      });
    });
  }

  private reconcileScopeStream(
    domain: RefreshDomain,
    scope: string,
    streaming: StreamingRegistration
  ): void {
    const runtime = this.getRuntimeForScope(scope);
    const alreadyStreaming = runtime.isStreamingStartingOrActive(domain, scope);
    if (this.shouldStreamScope(domain, scope)) {
      if (!alreadyStreaming && !runtime.hasManualWatch(domain, scope)) {
        this.scheduleStreamingStart(domain, scope, streaming);
      }
      return;
    }
    if (alreadyStreaming) {
      runtime.clearStreamingReady(domain, scope);
      this.stopStreamingScope(domain, scope, streaming, false);
      return;
    }
    this.clearTimer(runtime.resetStreamStartRetry(domain, scope));
  }

  private readonly handleKubeconfigChanged = () => {
    this.incrementContextVersion();
    this.errorNotifier.suppressNetworkErrors(6000);
    this.handleStreamingScopeChanges();
  };

  private readonly handleKubeconfigSelectionChanged = () => {
    // The service route is stable while the backend atomically replaces its handler.
    this.incrementContextVersion();
    this.errorNotifier.suppressNetworkErrors(6000);
    this.handleStreamingScopeChanges();
  };

  private readonly handleAutoRefreshChanged = () => {
    this.handleStreamingScopeChanges();
    this.forEachRuntime((runtime) => this.reconcilePausedReads(runtime, 'pause'));
  };

  private reconcilePausedReads(runtime: ClusterRefreshRuntime, reason: 'pause' | 'access') {
    if (getPreference('autoRefreshEnabled') || !this.isRuntimeCurrent(runtime)) {
      return;
    }
    for (const { domain, scope } of runtime.getLeasedScopes()) {
      if (
        domain === 'container-logs' ||
        !runtime.hasScopedDemand(domain, scope, 'snapshot') ||
        runtime.hasManualWatch(domain, scope)
      ) {
        continue;
      }
      const needsRead =
        reason === 'access'
          ? getScopedDomainState(domain, scope).status === 'idle'
          : this.pausedBeforeFirstAnswer(domain, scope);
      if (needsRead) {
        this.replayDeferredRequest(runtime.clusterId, { domain, scope, intents: ['foreground'] });
      }
    }
  }

  private pausedBeforeFirstAnswer(domain: RefreshDomain, scope: string) {
    // Requests held for readiness keep their original intent. Only a read
    // already admitted before the pause needs a finite replacement.
    return (
      this.isScopeClusterServiceable(scope) &&
      (getScopedDomainState(domain, scope).status === 'initialising' ||
        (domain === 'catalog' && getScopedDomainState('catalog', scope).data?.loading))
    );
  }

  private readonly handleDocumentHidden = () => {
    this.setDocumentHidden(true);
  };

  private readonly handleDocumentVisible = () => {
    this.setDocumentHidden(false);
  };

  // Visibility changes withdraw passive demand from this window.
  // Window roots republish the current state when they mount, so an unchanged
  // state must not re-arm, and so delay, every pending poll.
  private setDocumentHidden(hidden: boolean): void {
    if (this.documentHidden === hidden) {
      return;
    }
    this.documentHidden = hidden;
    this.handleStreamingScopeChanges();
  }
}

export const refreshOrchestrator = new RefreshOrchestrator();
registerDefaultRefreshDomains(refreshOrchestrator);
