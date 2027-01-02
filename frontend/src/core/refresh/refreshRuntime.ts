import type { RefreshIntent } from './refreshIntent';
import type { DomainSnapshotState } from './store';
import type { DomainPayloadMap, RefreshDomain } from './types';

export type InFlightRequest = {
  controller: AbortController;
  // Kept so a foreground activation that aborts this fetch can replay it with
  // its original intent once the cluster serves again.
  intent: RefreshIntent;
  requestId: number;
  cleanup?: () => void;
  contextVersion: number;
  domain: RefreshDomain;
  scope: string;
};

export type RefreshDemand = 'query' | 'snapshot';

type ScopedDemandCounts = Record<RefreshDemand, number>;

// A scope is enabled only while leases hold it. A reset requested while a
// holder still shows the scope's data waits for the last release
// (`resetOnRelease`) instead of wiping rows another consumer is rendering.
export type ScopedActivationState =
  | { status: 'untracked' }
  | { status: 'disabled' }
  | { status: 'enabled'; demands: ScopedDemandCounts; resetOnRelease: boolean };

export type ScopedActivationEvent =
  | { type: 'disabled' }
  | { type: 'lease-acquired'; demand: RefreshDemand }
  | { type: 'lease-released'; demand: RefreshDemand }
  | { type: 'reset-requested' };

const NO_SCOPED_DEMAND: ScopedDemandCounts = { query: 0, snapshot: 0 };

const totalDemand = (demands: ScopedDemandCounts): number => demands.query + demands.snapshot;

const demandsFor = (state: ScopedActivationState): ScopedDemandCounts =>
  state.status === 'enabled' ? state.demands : NO_SCOPED_DEMAND;

const disableScope = (state: ScopedActivationState): ScopedActivationState => {
  if (state.status === 'disabled') {
    return state;
  }
  if (state.status === 'enabled' && totalDemand(state.demands) > 0) {
    return state;
  }
  return { status: 'disabled' };
};

const acquireScopeLease = (
  state: ScopedActivationState,
  event: Extract<ScopedActivationEvent, { type: 'lease-acquired' }>
): ScopedActivationState => {
  const demands = demandsFor(state);
  const nextDemands = {
    ...demands,
    [event.demand]: demands[event.demand] + 1,
  };
  return {
    status: 'enabled',
    demands: nextDemands,
    resetOnRelease: state.status === 'enabled' && state.resetOnRelease,
  };
};

const releaseScopeLease = (
  state: ScopedActivationState,
  event: Extract<ScopedActivationEvent, { type: 'lease-released' }>
): ScopedActivationState => {
  if (state.status !== 'enabled' || state.demands[event.demand] === 0) {
    return state;
  }
  const nextDemands = {
    ...state.demands,
    [event.demand]: state.demands[event.demand] - 1,
  };
  return { ...state, demands: nextDemands };
};

const requestResetOnRelease = (state: ScopedActivationState): ScopedActivationState =>
  state.status === 'enabled' && totalDemand(state.demands) > 0 && !state.resetOnRelease
    ? { ...state, resetOnRelease: true }
    : state;

export const transitionScopedActivationState = (
  state: ScopedActivationState,
  event: ScopedActivationEvent
): ScopedActivationState => {
  switch (event.type) {
    case 'disabled':
      return disableScope(state);
    case 'lease-acquired':
      return acquireScopeLease(state, event);
    case 'lease-released':
      return releaseScopeLease(state, event);
    case 'reset-requested':
      return requestResetOnRelease(state);
  }
};

// Reads held until the scope's cluster serves. Merged requests keep every
// intent, so the replay can apply the pause rule to each.
export type PendingClusterReadinessRequest = {
  domain: RefreshDomain;
  scope: string;
  intents: readonly RefreshIntent[];
  manualJobSubmitted?: boolean;
};

export type ScopedReadinessState =
  { status: 'ready' } | { status: 'waiting'; request: PendingClusterReadinessRequest };

export type ScopedReadinessEvent =
  { type: 'request-deferred'; request: PendingClusterReadinessRequest } | { type: 'cluster-ready' };

export const transitionScopedReadinessState = (
  state: ScopedReadinessState,
  event: ScopedReadinessEvent
): ScopedReadinessState => {
  switch (event.type) {
    case 'request-deferred':
      if (state.status === 'ready') {
        return { status: 'waiting', request: event.request };
      }
      return {
        status: 'waiting',
        request: {
          ...state.request,
          ...(event.request.intents.includes('user')
            ? { manualJobSubmitted: event.request.manualJobSubmitted }
            : {}),
          intents: Array.from(new Set([...state.request.intents, ...event.request.intents])),
        },
      };
    case 'cluster-ready':
      return state.status === 'ready' ? state : { status: 'ready' };
  }
};

export type ScopedPermissionState =
  { status: 'unknown' } | { status: 'allowed' } | { status: 'denied' };

export type ScopedPermissionEvent =
  | { type: 'permission-allowed' }
  | { type: 'permission-denied' }
  | { type: 'permission-epoch-reset' };

const SCOPED_PERMISSION_STATUS_BY_EVENT: Record<
  ScopedPermissionEvent['type'],
  ScopedPermissionState['status']
> = {
  'permission-allowed': 'allowed',
  'permission-denied': 'denied',
  'permission-epoch-reset': 'unknown',
};

export const transitionScopedPermissionState = (
  state: ScopedPermissionState,
  event: ScopedPermissionEvent
): ScopedPermissionState => {
  const status = SCOPED_PERMISSION_STATUS_BY_EVENT[event.type];
  return state.status === status ? state : { status };
};

export type ClusterAuthState = { status: 'available' } | { status: 'failed' };
export type ClusterAuthEvent = { type: 'auth-failed' } | { type: 'auth-recovered' };

export const transitionClusterAuthState = (
  state: ClusterAuthState,
  event: ClusterAuthEvent
): ClusterAuthState => {
  const status = event.type === 'auth-failed' ? 'failed' : 'available';
  return state.status === status ? state : { status };
};

type StreamStartTask = Promise<void>;
type StreamInitializationState = { status: 'idle' } | { status: 'scheduled'; task: Promise<void> };
type StreamConnectionState =
  | { status: 'inactive' }
  | { status: 'starting'; task: StreamStartTask; cancellationRequested: boolean }
  | { status: 'active'; cancellationRequested: boolean };
// A failed start waits for its backed-off retry here. `failures` counts
// consecutive failed starts, so each retry waits longer; a start that
// succeeds, or a stop, resets it. The orchestrator owns the timer.
type StreamStartRetryState =
  | { status: 'idle'; failures: number }
  | { status: 'scheduled'; failures: number; timer: ReturnType<typeof setTimeout> };

export type ScopedStreamState = {
  initialization: StreamInitializationState;
  connection: StreamConnectionState;
  startRetry: StreamStartRetryState;
};

export type ScopedStreamEvent =
  | { type: 'initialization-scheduled'; task: Promise<void> }
  | { type: 'initialization-cleared'; task?: Promise<void> }
  | { type: 'start-began'; task: StreamStartTask }
  | { type: 'start-cancelled' }
  | { type: 'start-cancellation-cleared' }
  | { type: 'start-finished'; task: StreamStartTask }
  | { type: 'start-failed'; task: StreamStartTask }
  | { type: 'stream-stopped' }
  | { type: 'async-cleared' }
  | { type: 'all-cleared'; reset: boolean }
  | { type: 'start-retry-scheduled'; timer: ReturnType<typeof setTimeout> }
  | { type: 'start-retry-taken' }
  | { type: 'start-retry-reset' };

const inactiveStreamState = (): ScopedStreamState => ({
  initialization: { status: 'idle' },
  connection: { status: 'inactive' },
  startRetry: { status: 'idle', failures: 0 },
});

const scheduleStreamInitialization = (
  state: ScopedStreamState,
  event: Extract<ScopedStreamEvent, { type: 'initialization-scheduled' }>
): ScopedStreamState => ({
  ...state,
  initialization: { status: 'scheduled', task: event.task },
});

const clearStreamInitialization = (
  state: ScopedStreamState,
  event: Extract<ScopedStreamEvent, { type: 'initialization-cleared' }>
): ScopedStreamState => {
  if (
    state.initialization.status === 'idle' ||
    (event.task !== undefined && state.initialization.task !== event.task)
  ) {
    return state;
  }
  return { ...state, initialization: { status: 'idle' } };
};

const beginStreamStart = (
  state: ScopedStreamState,
  event: Extract<ScopedStreamEvent, { type: 'start-began' }>
): ScopedStreamState => {
  return {
    ...state,
    connection: {
      status: 'starting',
      task: event.task,
      cancellationRequested: false,
    },
  };
};

const requestStreamCancellation = (state: ScopedStreamState): ScopedStreamState => {
  if (state.connection.status === 'inactive' || state.connection.cancellationRequested) {
    return state;
  }
  return {
    ...state,
    connection: { ...state.connection, cancellationRequested: true },
  };
};

const clearStreamCancellation = (state: ScopedStreamState): ScopedStreamState => {
  if (state.connection.status === 'inactive' || !state.connection.cancellationRequested) {
    return state;
  }
  return {
    ...state,
    connection: { ...state.connection, cancellationRequested: false },
  };
};

const finishStreamStart = (
  state: ScopedStreamState,
  event: Extract<ScopedStreamEvent, { type: 'start-finished' }>
): ScopedStreamState => {
  if (
    state.connection.status !== 'starting' ||
    state.connection.task !== event.task ||
    state.connection.cancellationRequested
  ) {
    return state;
  }
  return {
    ...state,
    connection: { status: 'active', cancellationRequested: false },
  };
};

const failStreamStart = (
  state: ScopedStreamState,
  event: Extract<ScopedStreamEvent, { type: 'start-failed' }>
): ScopedStreamState => {
  if (state.connection.status !== 'starting' || state.connection.task !== event.task) {
    return state;
  }
  return { ...state, connection: { status: 'inactive' } };
};

const stopActiveStream = (state: ScopedStreamState): ScopedStreamState =>
  state.connection.status === 'active' ? { ...state, connection: { status: 'inactive' } } : state;

const clearAsyncConnection = (connection: StreamConnectionState): StreamConnectionState => {
  if (connection.status === 'starting') {
    return { status: 'inactive' };
  }
  if (connection.status === 'active') {
    return { ...connection, cancellationRequested: false };
  }
  return connection;
};

const clearAsyncStreamState = (state: ScopedStreamState): ScopedStreamState => ({
  ...state,
  initialization: { status: 'idle' },
  connection: clearAsyncConnection(state.connection),
});

const clearAllStreamState = (
  state: ScopedStreamState,
  event: Extract<ScopedStreamEvent, { type: 'all-cleared' }>
): ScopedStreamState => ({
  ...state,
  initialization: event.reset ? { status: 'idle' } : state.initialization,
  connection: { status: 'inactive' },
});

const scheduleStartRetry = (
  state: ScopedStreamState,
  event: Extract<ScopedStreamEvent, { type: 'start-retry-scheduled' }>
): ScopedStreamState => ({
  ...state,
  startRetry: { status: 'scheduled', failures: state.startRetry.failures + 1, timer: event.timer },
});

const takeStartRetry = (state: ScopedStreamState): ScopedStreamState =>
  state.startRetry.status === 'idle'
    ? state
    : { ...state, startRetry: { status: 'idle', failures: state.startRetry.failures } };

const resetStartRetry = (state: ScopedStreamState): ScopedStreamState =>
  state.startRetry.status === 'idle' && state.startRetry.failures === 0
    ? state
    : { ...state, startRetry: { status: 'idle', failures: 0 } };

export const transitionScopedStreamState = (
  state: ScopedStreamState,
  event: ScopedStreamEvent
): ScopedStreamState => {
  switch (event.type) {
    case 'initialization-scheduled':
      return scheduleStreamInitialization(state, event);
    case 'initialization-cleared':
      return clearStreamInitialization(state, event);
    case 'start-began':
      return beginStreamStart(state, event);
    case 'start-cancelled':
      return requestStreamCancellation(state);
    case 'start-cancellation-cleared':
      return clearStreamCancellation(state);
    case 'start-finished':
      return finishStreamStart(state, event);
    case 'start-failed':
      return failStreamStart(state, event);
    case 'stream-stopped':
      return stopActiveStream(state);
    case 'async-cleared':
      return clearAsyncStreamState(state);
    case 'all-cleared':
      return clearAllStreamState(state, event);
    case 'start-retry-scheduled':
      return scheduleStartRetry(state, event);
    case 'start-retry-taken':
      return takeStartRetry(state);
    case 'start-retry-reset':
      return resetStartRetry(state);
  }
};

type ManualWatch = {
  controller: AbortController;
  jobSubmitted: boolean;
};

type ScopedRefreshState = {
  domain: RefreshDomain;
  scope: string;
  activation: ScopedActivationState;
  fetch?: InFlightRequest;
  foregroundWatch?: symbol;
  manualWatch?: ManualWatch;
  catalogWarmup?: ReturnType<typeof setTimeout>;
  readiness: ScopedReadinessState;
  permission: ScopedPermissionState;
  stream: ScopedStreamState;
};

export const makeInFlightKey = (domain: RefreshDomain, scope?: string) =>
  `${domain}::${scope ?? '*'}`;

export type RuntimeScopeStateChange = {
  previous: boolean | undefined;
  changed: boolean;
};

type QueryAttempt = { controller: AbortController; resume?: () => void };

export class ClusterRefreshRuntime {
  readonly clusterId: string;
  private readonly scopedStates = new Map<string, ScopedRefreshState>();
  private readonly queries = new Map<
    string,
    {
      query: QueryAttempt;
      result: Promise<DomainSnapshotState<unknown>>;
    }
  >();
  private authState: ClusterAuthState = { status: 'available' };
  constructor(clusterId: string) {
    this.clusterId = clusterId;
  }

  // Finite reads share only an outstanding GET at this exact address.
  // The mounted view can subscribe, refresh or go away independently.
  readQuery<K extends RefreshDomain>(
    domain: K,
    scope: string,
    held: () => boolean,
    read: (signal: AbortSignal) => Promise<DomainSnapshotState<DomainPayloadMap[K]>>
  ): Promise<DomainSnapshotState<DomainPayloadMap[K]>> {
    const key = makeInFlightKey(domain, scope);
    const pending = this.queries.get(key);
    if (pending) {
      // The domain in the key fixes the payload type.
      return pending.result as Promise<DomainSnapshotState<DomainPayloadMap[K]>>;
    }
    // An activation retires the GET, not the caller's promise. Each attempt
    // can complete only while it still owns this exact page.
    const query: QueryAttempt = {
      controller: new AbortController(),
    };
    const run = async () => {
      for (;;) {
        while (!query.controller.signal.aborted && held()) {
          await new Promise<void>((resume) => {
            query.resume = resume;
          });
          query.resume = undefined;
        }
        const attempt = query.controller;
        const page = await read(attempt.signal);
        if (attempt === query.controller) {
          return page;
        }
      }
    };
    const result = run().finally(() => {
      if (this.queries.get(key)?.result === result) {
        this.queries.delete(key);
      }
    });
    this.queries.set(key, { query, result });
    return result;
  }

  suspendQueries(): void {
    for (const { query } of this.queries.values()) {
      if (!query.resume) {
        const old = query.controller;
        query.controller = new AbortController();
        old.abort();
      }
    }
  }

  resumeQueries(): void {
    for (const { query } of this.queries.values()) {
      query.resume?.();
    }
  }

  cancelQueries(): void {
    for (const { query } of this.queries.values()) {
      query.controller.abort();
      query.resume?.();
    }
    this.queries.clear();
  }

  private getScopeState(domain: RefreshDomain, scope: string): ScopedRefreshState {
    return (
      this.scopedStates.get(makeInFlightKey(domain, scope)) ?? {
        domain,
        scope,
        activation: { status: 'untracked' },
        readiness: { status: 'ready' },
        permission: { status: 'unknown' },
        stream: inactiveStreamState(),
      }
    );
  }

  private storeScopeState(state: ScopedRefreshState): void {
    const key = makeInFlightKey(state.domain, state.scope);
    if (
      state.activation.status !== 'enabled' &&
      !state.fetch &&
      state.readiness.status === 'ready' &&
      state.permission.status !== 'denied' &&
      state.stream.initialization.status === 'idle' &&
      state.stream.connection.status === 'inactive' &&
      state.stream.startRetry.status === 'idle' &&
      state.stream.startRetry.failures === 0
    ) {
      this.scopedStates.delete(key);
      return;
    }
    this.scopedStates.set(key, state);
  }

  private applyActivationEvent(
    domain: RefreshDomain,
    scope: string,
    event: ScopedActivationEvent
  ): { previous: ScopedActivationState; next: ScopedActivationState } {
    const state = this.getScopeState(domain, scope);
    const next = transitionScopedActivationState(state.activation, event);
    if (next !== state.activation) {
      // Deferred work belongs to this lease lifetime, even if the same
      // address is opened again before its cluster becomes ready.
      const watching = demandsFor(next).snapshot > 0;
      const readiness = watching ? state.readiness : { status: 'ready' as const };
      const catalogWarmup = watching ? state.catalogWarmup : undefined;
      if (catalogWarmup !== state.catalogWarmup) {
        clearTimeout(state.catalogWarmup);
      }
      this.storeScopeState({
        ...state,
        activation: next,
        readiness,
        catalogWarmup,
        foregroundWatch: watching ? state.foregroundWatch : undefined,
      });
    }
    return { previous: state.activation, next };
  }

  deleteDomain(domain: RefreshDomain): void {
    Array.from(this.scopedStates.entries()).forEach(([key, state]) => {
      if (state.domain === domain) {
        clearTimeout(state.catalogWarmup);
        this.scopedStates.delete(key);
      }
    });
  }

  setCatalogWarmup(scope: string, timer?: ReturnType<typeof setTimeout>): void {
    const state = this.getScopeState('catalog', scope);
    clearTimeout(state.catalogWarmup);
    this.storeScopeState({ ...state, catalogWarmup: timer });
  }

  getKnownScopes(domain: RefreshDomain): string[] {
    return Array.from(this.scopedStates.values())
      .filter((state) => state.domain === domain && state.activation.status !== 'untracked')
      .map((state) => state.scope);
  }

  getEnabledScopes(domain: RefreshDomain): string[] {
    return Array.from(this.scopedStates.values())
      .filter((state) => state.domain === domain && state.activation.status === 'enabled')
      .map((state) => state.scope);
  }

  hasEnabledScopedSources(domain: RefreshDomain): boolean {
    return Array.from(this.scopedStates.values()).some(
      (state) => state.domain === domain && state.activation.status === 'enabled'
    );
  }

  isScopedDomainEnabled(domain: RefreshDomain, scope: string): boolean {
    return this.getScopeState(domain, scope).activation.status === 'enabled';
  }

  // Disables a scope no lease holds; a held scope stays enabled.
  disableScopedDomain(domain: RefreshDomain, scope: string): RuntimeScopeStateChange {
    const { previous, next } = this.applyActivationEvent(domain, scope, { type: 'disabled' });
    const previousEnabled =
      previous.status === 'untracked' ? undefined : previous.status === 'enabled';
    const nextEnabled = next.status === 'enabled';
    return { previous: previousEnabled, changed: previousEnabled !== nextEnabled };
  }

  getScopedLeaseCount(domain: RefreshDomain, scope: string, demand?: RefreshDemand): number {
    const counts = demandsFor(this.getScopeState(domain, scope).activation);
    return demand ? counts[demand] : counts.query + counts.snapshot;
  }

  hasScopedLease(domain: RefreshDomain, scope: string): boolean {
    return this.getScopedLeaseCount(domain, scope) > 0;
  }

  hasScopedDemand(domain: RefreshDomain, scope: string, demand: RefreshDemand): boolean {
    return this.getScopedLeaseCount(domain, scope, demand) > 0;
  }

  // A foreground request can be interrupted before the watch even starts.
  // Only the latest request can settle the lease's outstanding read.
  beginForegroundWatch(domain: RefreshDomain, scope: string) {
    const foregroundWatch = Symbol();
    this.storeScopeState({ ...this.getScopeState(domain, scope), foregroundWatch });
    return () => {
      const state = this.getScopeState(domain, scope);
      if (state.foregroundWatch === foregroundWatch) {
        this.storeScopeState({ ...state, foregroundWatch: undefined });
      }
    };
  }

  deferWatchReads() {
    for (const { domain, scope, foregroundWatch, manualWatch } of this.scopedStates.values()) {
      if (manualWatch && !manualWatch.controller.signal.aborted) {
        this.deferUntilClusterReady({
          domain,
          scope,
          intents: ['user'],
        });
      } else if (foregroundWatch) {
        this.deferUntilClusterReady({ domain, scope, intents: ['foreground'] });
      }
    }
  }

  discardPendingReads() {
    for (const state of this.scopedStates.values()) {
      if (state.foregroundWatch || state.readiness.status === 'waiting') {
        this.storeScopeState({
          ...state,
          foregroundWatch: undefined,
          readiness: { status: 'ready' },
        });
      }
    }
  }

  // A manual refresh belongs to the snapshot lease, even when a pause
  // replaces its subscription with a finite read.
  beginManualWatch(domain: RefreshDomain, scope: string, jobSubmitted = false): AbortController {
    const state = this.getScopeState(domain, scope);
    state.manualWatch?.controller.abort();
    const manualWatch = { controller: new AbortController(), jobSubmitted };
    this.storeScopeState({ ...state, manualWatch });
    return manualWatch.controller;
  }

  // Both live and finite delivery can be interrupted and resumed. Only
  // the first attempt of this request may submit a rebuild.
  claimManualJob(domain: RefreshDomain, scope: string): boolean {
    const { manualWatch } = this.getScopeState(domain, scope);
    if (!manualWatch || manualWatch.jobSubmitted || manualWatch.controller.signal.aborted) {
      return false;
    }
    manualWatch.jobSubmitted = true;
    return true;
  }

  hasManualWatch(domain: RefreshDomain, scope: string): boolean {
    return Boolean(this.getScopeState(domain, scope).manualWatch);
  }

  retireManualWatch(domain: RefreshDomain, scope: string, expected?: AbortController): void {
    const state = this.getScopeState(domain, scope);
    if (!state.manualWatch || (expected && expected !== state.manualWatch.controller)) {
      return;
    }
    this.storeScopeState({ ...state, manualWatch: undefined });
    if (!expected) {
      state.manualWatch.controller.abort();
    }
  }

  // Add one lease holder for (domain, scope). `firstLease` is true when this is
  // the only holder, signalling the caller to actually enable the scope.
  acquireScopedLease(
    domain: RefreshDomain,
    scope: string,
    demand: RefreshDemand = 'snapshot'
  ): { count: number; firstLease: boolean; activationChanged: boolean } {
    const before = this.getScopeState(domain, scope).activation;
    const previousTotal = totalDemand(demandsFor(before));
    const { next } = this.applyActivationEvent(domain, scope, {
      type: 'lease-acquired',
      demand,
    });
    const nextTotal = totalDemand(demandsFor(next));
    return {
      count: nextTotal,
      firstLease: previousTotal === 0,
      activationChanged: before.status !== 'enabled' && next.status === 'enabled',
    };
  }

  // Remove one lease holder for (domain, scope). `lastLease` is true when the
  // final holder released, signalling the caller to actually disable the scope.
  releaseScopedLease(
    domain: RefreshDomain,
    scope: string,
    demand: RefreshDemand = 'snapshot'
  ): { count: number; lastLease: boolean; hadLease: boolean; resetOnRelease: boolean } {
    const before = this.getScopeState(domain, scope).activation;
    const counts = demandsFor(before);
    if (counts[demand] <= 0) {
      return { count: 0, lastLease: false, hadLease: false, resetOnRelease: false };
    }
    if (demand === 'snapshot' && counts.snapshot === 1) {
      this.retireManualWatch(domain, scope);
    }
    const previousTotal = totalDemand(counts);
    const { next } = this.applyActivationEvent(domain, scope, {
      type: 'lease-released',
      demand,
    });
    const nextTotal = totalDemand(demandsFor(next));
    const resetOnRelease = before.status === 'enabled' && before.resetOnRelease;
    if (nextTotal === 0) {
      return { count: 0, lastLease: previousTotal === 1, hadLease: true, resetOnRelease };
    }
    return { count: nextTotal, lastLease: false, hadLease: true, resetOnRelease: false };
  }

  // Defers a reset of a scope some holder still shows until its last release.
  // Returns false when no lease holds the scope, so the caller resets now.
  deferResetUntilReleased(domain: RefreshDomain, scope: string): boolean {
    if (!this.hasScopedLease(domain, scope)) {
      return false;
    }
    this.applyActivationEvent(domain, scope, { type: 'reset-requested' });
    return true;
  }

  // Scopes some consumer leases right now, across domains.
  getLeasedScopes(): Array<{ domain: RefreshDomain; scope: string }> {
    return Array.from(this.scopedStates.values()).flatMap((state) =>
      totalDemand(demandsFor(state.activation)) > 0
        ? [{ domain: state.domain, scope: state.scope }]
        : []
    );
  }

  forEachEnabledScope(domain: RefreshDomain, callback: (scope: string) => void): void {
    this.getEnabledScopes(domain).forEach(callback);
  }

  forEachScopedDomain(callback: (domain: RefreshDomain, scope: string) => void): void {
    this.scopedStates.forEach((state) => {
      if (state.activation.status !== 'untracked') {
        callback(state.domain, state.scope);
      }
    });
  }

  deferUntilClusterReady(request: PendingClusterReadinessRequest): void {
    const state = this.getScopeState(request.domain, request.scope);
    // A lifecycle interruption and a ClusterNotReady reply can arrive in
    // either order. Both must preserve the job claimed by the active read.
    const manual = request.intents.includes('user') && state.manualWatch;
    const readiness = transitionScopedReadinessState(state.readiness, {
      type: 'request-deferred',
      request: manual ? { ...request, manualJobSubmitted: manual.jobSubmitted } : request,
    });
    this.storeScopeState({ ...state, readiness });
  }

  takeDeferredReadinessRequests(): PendingClusterReadinessRequest[] {
    const requests: PendingClusterReadinessRequest[] = [];
    Array.from(this.scopedStates.values()).forEach((state) => {
      if (state.readiness.status !== 'waiting') {
        return;
      }
      requests.push(state.readiness.request);
      this.storeScopeState({
        ...state,
        readiness: transitionScopedReadinessState(state.readiness, { type: 'cluster-ready' }),
      });
    });
    return requests;
  }

  isPermissionDenied(domain: RefreshDomain, scope: string): boolean {
    return this.getScopeState(domain, scope).permission.status === 'denied';
  }

  markPermissionDenied(domain: RefreshDomain, scope: string): void {
    this.applyPermissionEvent(domain, scope, { type: 'permission-denied' });
  }

  markPermissionAllowed(domain: RefreshDomain, scope: string): void {
    this.applyPermissionEvent(domain, scope, { type: 'permission-allowed' });
  }

  resetScopedPermission(domain: RefreshDomain, scope: string): void {
    this.applyPermissionEvent(domain, scope, { type: 'permission-epoch-reset' });
  }

  resetPermissionEpoch(): Array<{ domain: RefreshDomain; scope: string }> {
    const reset: Array<{ domain: RefreshDomain; scope: string }> = [];
    Array.from(this.scopedStates.values()).forEach((state) => {
      if (state.permission.status === 'unknown') {
        return;
      }
      reset.push({ domain: state.domain, scope: state.scope });
      this.resetScopedPermission(state.domain, state.scope);
    });
    return reset;
  }

  private applyPermissionEvent(
    domain: RefreshDomain,
    scope: string,
    event: ScopedPermissionEvent
  ): void {
    const state = this.getScopeState(domain, scope);
    const permission = transitionScopedPermissionState(state.permission, event);
    if (permission !== state.permission) {
      this.storeScopeState({ ...state, permission });
    }
  }

  isAuthAvailable(): boolean {
    return this.authState.status === 'available';
  }

  markAuthFailed(): boolean {
    return this.applyAuthEvent({ type: 'auth-failed' });
  }

  markAuthRecovered(): boolean {
    return this.applyAuthEvent({ type: 'auth-recovered' });
  }

  private applyAuthEvent(event: ClusterAuthEvent): boolean {
    const next = transitionClusterAuthState(this.authState, event);
    if (next === this.authState) {
      return false;
    }
    this.authState = next;
    return true;
  }

  getInFlight(domain: RefreshDomain, scope?: string): InFlightRequest | undefined {
    return this.scopedStates.get(makeInFlightKey(domain, scope))?.fetch;
  }

  setInFlight(request: InFlightRequest): string {
    const state = this.getScopeState(request.domain, request.scope);
    this.storeScopeState({ ...state, fetch: request });
    return makeInFlightKey(request.domain, request.scope);
  }

  // A late completion or cancellation can only retire its own request.
  private takeInFlight(key: string, requestId: number): InFlightRequest | undefined {
    const state = this.scopedStates.get(key);
    if (state?.fetch?.requestId !== requestId) {
      return undefined;
    }
    this.storeScopeState({ ...state, fetch: undefined });
    return state.fetch;
  }

  settleInFlight(
    domain: RefreshDomain,
    scope: string,
    requestId: number
  ): InFlightRequest | undefined {
    return this.takeInFlight(makeInFlightKey(domain, scope), requestId);
  }

  teardownInFlight(
    key: string,
    request: Pick<InFlightRequest, 'requestId'>
  ): InFlightRequest | undefined {
    const current = this.takeInFlight(key, request.requestId);
    if (current) {
      current.controller.abort();
      current.cleanup?.();
    }
    return current;
  }

  forEachInFlight(callback: (request: InFlightRequest, key: string) => void): void {
    Array.from(this.scopedStates.entries()).forEach(([key, state]) => {
      if (state.fetch) {
        callback(state.fetch, key);
      }
    });
  }

  isStreamingStartingOrActive(domain: RefreshDomain, scope: string): boolean {
    return this.getScopeState(domain, scope).stream.connection.status !== 'inactive';
  }

  getStreamingScopes(): Array<{ domain: RefreshDomain; scope: string }> {
    return Array.from(this.scopedStates.values()).flatMap((state) =>
      state.stream.connection.status === 'inactive'
        ? []
        : [{ domain: state.domain, scope: state.scope }]
    );
  }

  hasStreamingBookkeeping(domain: RefreshDomain, scope: string): boolean {
    const stream = this.getScopeState(domain, scope).stream;
    return stream.connection.status !== 'inactive' || stream.initialization.status === 'scheduled';
  }

  hasStreamingReady(domain: RefreshDomain, scope: string): boolean {
    return this.getScopeState(domain, scope).stream.initialization.status === 'scheduled';
  }

  setStreamingReady(domain: RefreshDomain, scope: string, task: Promise<void>): void {
    this.applyStreamEvent(domain, scope, { type: 'initialization-scheduled', task });
  }

  clearStreamingReady(domain: RefreshDomain, scope: string, task?: Promise<void>): void {
    this.applyStreamEvent(domain, scope, { type: 'initialization-cleared', task });
  }

  beginStreamingStart(domain: RefreshDomain, scope: string, startPromise: StreamStartTask): void {
    this.applyStreamEvent(domain, scope, { type: 'start-began', task: startPromise });
  }

  finishStreamingStart(
    domain: RefreshDomain,
    scope: string,
    startPromise: StreamStartTask
  ): boolean {
    const previous = this.getScopeState(domain, scope).stream;
    const next = this.applyStreamEvent(domain, scope, {
      type: 'start-finished',
      task: startPromise,
    });
    return next !== previous;
  }

  failStreamingStart(domain: RefreshDomain, scope: string, startPromise: StreamStartTask): void {
    this.applyStreamEvent(domain, scope, { type: 'start-failed', task: startPromise });
  }

  cancelStreamingStart(domain: RefreshDomain, scope: string): StreamStartTask | null {
    const state = this.getScopeState(domain, scope);
    const pending =
      state.stream.connection.status === 'starting' ? state.stream.connection.task : null;
    this.applyStreamEvent(domain, scope, { type: 'start-cancelled' });
    this.clearStreamingReady(domain, scope);
    return pending;
  }

  isStreamingCancelled(domain: RefreshDomain, scope: string): boolean {
    const connection = this.getScopeState(domain, scope).stream.connection;
    return connection.status !== 'inactive' && connection.cancellationRequested;
  }

  clearStreamingCancelled(domain: RefreshDomain, scope: string): void {
    this.applyStreamEvent(domain, scope, { type: 'start-cancellation-cleared' });
  }

  // The orchestrator stopped the scope's stream; a start still in flight is
  // cancelled separately (cancelStreamingStart).
  markStreamingStopped(domain: RefreshDomain, scope: string): void {
    this.applyStreamEvent(domain, scope, { type: 'stream-stopped' });
  }

  clearAsyncStreamingBookkeeping(): void {
    Array.from(this.scopedStates.values()).forEach((state) => {
      this.applyStreamEvent(state.domain, state.scope, { type: 'async-cleared' });
    });
  }

  clearAllStreaming(reset: boolean): void {
    Array.from(this.scopedStates.values()).forEach((state) => {
      this.applyStreamEvent(state.domain, state.scope, { type: 'all-cleared', reset });
    });
  }

  // Consecutive failed starts, which set the next retry's backoff.
  getStreamStartFailures(domain: RefreshDomain, scope: string): number {
    return this.getScopeState(domain, scope).stream.startRetry.failures;
  }

  setStreamStartRetry(
    domain: RefreshDomain,
    scope: string,
    timer: ReturnType<typeof setTimeout>
  ): void {
    this.applyStreamEvent(domain, scope, { type: 'start-retry-scheduled', timer });
  }

  // Forgets the scope's pending retry, keeping its failure count, and hands
  // back the timer to cancel.
  takeStreamStartRetry(
    domain: RefreshDomain,
    scope: string
  ): ReturnType<typeof setTimeout> | undefined {
    const retry = this.getScopeState(domain, scope).stream.startRetry;
    this.applyStreamEvent(domain, scope, { type: 'start-retry-taken' });
    return retry.status === 'scheduled' ? retry.timer : undefined;
  }

  // Clears the failure count and any pending retry, handing back its timer.
  resetStreamStartRetry(
    domain: RefreshDomain,
    scope: string
  ): ReturnType<typeof setTimeout> | undefined {
    const retry = this.getScopeState(domain, scope).stream.startRetry;
    this.applyStreamEvent(domain, scope, { type: 'start-retry-reset' });
    return retry.status === 'scheduled' ? retry.timer : undefined;
  }

  // Clears every scope's failure count and pending retry, handing back the timers.
  resetAllStreamStartRetries(): Array<ReturnType<typeof setTimeout>> {
    const timers: Array<ReturnType<typeof setTimeout>> = [];
    Array.from(this.scopedStates.values()).forEach((state) => {
      const timer = this.resetStreamStartRetry(state.domain, state.scope);
      if (timer !== undefined) {
        timers.push(timer);
      }
    });
    return timers;
  }

  private applyStreamEvent(
    domain: RefreshDomain,
    scope: string,
    event: ScopedStreamEvent
  ): ScopedStreamState {
    const state = this.getScopeState(domain, scope);
    const stream = transitionScopedStreamState(state.stream, event);
    if (stream !== state.stream) {
      this.storeScopeState({ ...state, stream });
    }
    return stream;
  }

  resetAllState(): void {
    this.cancelQueries();
    for (const state of this.scopedStates.values()) {
      clearTimeout(state.catalogWarmup);
    }
    this.scopedStates.clear();
    this.authState = { status: 'available' };
  }
}
