import { statusError } from '@utils/errorStatus';
import { eventBus } from '@/core/events';
import { parseRefreshSnapshotValue, type Snapshot } from '../client';
import { getRefreshDomainDescriptor } from '../domainRegistry';
import { parseRefreshScope } from '../scopeSelector';
import type { ResourceStreamServerMessage } from '../types';
import { ResourceStreamConnection } from './resourceStreamConnection';
import { DOORBELL_STREAM_DOMAINS, type DoorbellDomain } from './resourceStreamDomains';
import { streamReconnectDelay } from './streamTiming';

export type ResourceStreamTelemetrySummary = {
  resyncCount: number;
  lastResyncAt?: number;
  lastResyncReason?: string;
};

export type QueryDelivery =
  | { snapshot: Snapshot<unknown>; manual?: true }
  | { error: unknown; correlationId?: string }
  | { pending: true };

type Receiver = (domain: DoorbellDomain, scope: string, answer: QueryDelivery) => void;
type FiniteReader = (
  domain: DoorbellDomain,
  scope: string,
  options: { signal: AbortSignal; fresh: boolean; correlationId?: string }
) => Promise<'denied' | 'settled' | 'warming' | 'failed'>;
type InputListener = (source?: string, version?: string) => void;
type LiveQuery = {
  phase: 'live';
  queryId: string;
  sequence: bigint;
  missedChanges: boolean;
  answered: boolean;
  reading?: AbortController;
};
type DisconnectedQuery = {
  phase: 'disconnected';
  reason: string;
  controller: AbortController;
  answered: boolean;
};
type QueryState =
  | LiveQuery
  | DisconnectedQuery
  | { phase: 'queued'; reason?: string }
  | { phase: 'fenced' }
  | { phase: 'rejected' };

type StreamHealth = {
  domain: DoorbellDomain;
  scope: string;
  status: 'healthy' | 'degraded' | 'unhealthy';
  reason: string;
  connectionStatus: 'connected' | 'disconnected';
  lastMessageAt: number;
  lastDeliveryAt?: number;
};

// One logical lease may own several successive backend subscriptions. Only
// the current subscription can publish or settle this lease's pending readers.
type Watch = {
  health?: StreamHealth;
  readonly address: string;
  readonly clusterId: string;
  readonly domain: DoorbellDomain;
  readonly scope: string;
  readonly inputs?: Set<InputListener>;
  readonly waiters: Set<(answered: boolean) => void>;
  state: QueryState;
  attempts: number;
  rejection?: string;
  fresh: boolean;
  correlationId?: string;
  timer?: number;
  lastDeliveryAt?: number;
};

const ACK_TIMEOUT_MS = 10_000;
const RETRY_MS = 1000;
const key = (domain: string, scope: string, inputs = false) =>
  `${inputs ? 'inputs' : 'page'} ${domain} ${scope}`;
const freshStats = (): ResourceStreamTelemetrySummary => ({ resyncCount: 0 });

const parseMessage = (data: unknown): ResourceStreamServerMessage | undefined => {
  let raw: unknown;
  try {
    raw = typeof data === 'string' ? JSON.parse(data) : data;
  } catch {
    return;
  }
  if (!raw || typeof raw !== 'object') {
    return;
  }
  const message = raw as ResourceStreamServerMessage;
  if (typeof message.domain !== 'string' || typeof message.scope !== 'string' || !message.queryId) {
    return;
  }
  return message;
};

export class ResourceStreamManager {
  private readonly watches = new Map<string, Watch>();
  private connection: ResourceStreamConnection | null = null;
  private connected = false;
  private connectionFailure?: string;
  private nextID = 0;
  private readonly telemetry = new Map<string, ResourceStreamTelemetrySummary>();
  private receiver?: Receiver;
  private readFinite?: FiniteReader;

  constructor() {
    eventBus.on('refresh:cluster-pruned', ({ clusterId }) => this.clear(clusterId));
    eventBus.on('kubeconfig:changing', () => this.clear());
    eventBus.on('view:reset', () => this.clear());
  }

  onResult(receive: Receiver, readFinite?: FiniteReader) {
    this.receiver = receive;
    this.readFinite = readFinite;
  }

  getTelemetrySummaryByClusterDomain() {
    return Object.fromEntries(this.telemetry);
  }

  pendingResults(clusterId: string): number {
    let pending = 0;
    for (const watch of this.watches.values()) {
      if (
        watch.clusterId === clusterId &&
        !watch.inputs &&
        watch.state.phase === 'live' &&
        !watch.state.answered
      ) {
        pending++;
      }
    }
    return pending;
  }

  getHealthSnapshot(domain: string, scope: string) {
    return this.watches.get(key(domain, scope))?.health ?? null;
  }

  isHealthy(domain: DoorbellDomain, scope: string) {
    return this.getHealthSnapshot(domain, scope)?.status === 'healthy';
  }

  private report(watch: Watch, status: StreamHealth['status'], reason: string) {
    if (watch.inputs) {
      return;
    }
    const { domain, scope, lastDeliveryAt } = watch;
    watch.health = {
      domain,
      scope,
      status,
      reason,
      lastDeliveryAt,
      lastMessageAt: Date.now(),
      connectionStatus: this.connected ? 'connected' : 'disconnected',
    };
  }

  observeInputs(domain: DoorbellDomain, scope: string, invalidated: InputListener) {
    const watch = this.open(domain, scope, { inputs: true });
    watch.inputs?.add(invalidated);
    // An input observer has no initial result. Its ACK is the point after
    // which a separate read cannot miss a change. A known outage must not
    // block that read, since the reconnect will invalidate its inputs.
    const { state } = watch;
    const controller = new AbortController();
    const admission =
      state.phase === 'live' || (state.phase === 'queued' && !state.reason)
        ? this.waitForAnswer(watch, controller.signal)
        : Promise.resolve(false);
    const release = () => {
      controller.abort();
      if (watch.inputs?.delete(invalidated) && !watch.inputs.size) {
        this.release(watch);
      }
    };
    return { release, admission };
  }

  start(domain: DoorbellDomain, scope: string, correlationId?: string) {
    this.open(domain, scope, { correlationId });
  }

  private open(
    domain: DoorbellDomain,
    scope: string,
    {
      inputs = false,
      correlationId,
      initial,
    }: {
      inputs?: boolean;
      correlationId?: string;
      initial?: QueryState;
    }
  ) {
    const { clusterId } = parseRefreshScope(domain, scope);
    const address = key(domain, scope, inputs);
    const existing = this.watches.get(address);
    if (existing) {
      return existing;
    }
    const watch: Watch = {
      address,
      clusterId,
      domain,
      scope,
      inputs: inputs ? new Set() : undefined,
      waiters: new Set(),
      // A changes-only observer created during backoff also missed changes
      // before its first ACK, even if the next connection succeeds.
      state: initial ?? { phase: 'queued', reason: this.connectionFailure },
      attempts: 0,
      fresh: false,
      correlationId,
    };
    this.watches.set(address, watch);
    if (!this.connection) {
      this.connection = new ResourceStreamConnection(this);
      this.connection.connect();
    }
    this.subscribe(watch);
    return watch;
  }

  private subscribe(watch: Watch) {
    if (watch.state.phase !== 'queued' || this.watches.get(watch.address) !== watch) {
      return;
    }
    if (!this.connected) {
      this.reportDisconnection(watch);
      return;
    }
    clearTimeout(watch.timer);
    const { reason } = watch.state;
    const queryId = String(++this.nextID);
    watch.state = {
      phase: 'live',
      queryId,
      sequence: 0n,
      answered: false,
      missedChanges: Boolean(reason && watch.inputs),
    };
    watch.timer = window.setTimeout(
      () => this.retry(watch, 'subscription timeout', true),
      ACK_TIMEOUT_MS
    );
    const { domain, scope, clusterId, correlationId } = watch;
    this.connection?.send({
      type: 'WATCH',
      domain,
      scope,
      clusterId,
      queryId,
      ...(watch.fresh ? { fresh: true } : {}),
      ...(watch.inputs ? { changesOnly: true } : {}),
      ...(correlationId ? { correlationId } : {}),
    });
    if (this.connected) {
      if (reason && !watch.inputs) {
        this.recordResync(watch, reason);
      }
      this.report(watch, 'degraded', 'awaiting acknowledgement');
    }
  }

  private retire(watch: Watch, next: QueryState) {
    clearTimeout(watch.timer);
    const { state, domain, scope, clusterId } = watch;
    watch.state = next;
    if (watch.inputs) {
      this.settle(watch, false);
    }
    if (state.phase === 'disconnected') {
      state.controller.abort();
    } else if (state.phase === 'live') {
      state.reading?.abort();
    }
    if (this.connected && state.phase === 'live') {
      this.connection?.send({ type: 'CANCEL', domain, scope, clusterId, queryId: state.queryId });
    }
  }

  private retry(watch: Watch, reason: string, missedAck = false) {
    if (watch.state.phase !== 'live') {
      return;
    }
    this.retire(watch, { phase: 'queued', reason });
    if (this.connected) {
      // Wails retries some failed polls silently. A missing ACK can be the
      // only sign that this query needs a finite read before resubscribing.
      if (missedAck && !watch.inputs && this.readFinite) {
        this.reportDisconnection(watch, reason);
        return;
      }
      watch.timer = window.setTimeout(
        () => this.subscribe(watch),
        streamReconnectDelay(watch.attempts++)
      );
      this.report(watch, 'unhealthy', reason);
    }
  }

  private recordResync(watch: Watch, reason: string) {
    const id = `${watch.clusterId}::${watch.domain}`;
    const stats = this.telemetry.get(id) ?? freshStats();
    this.telemetry.set(id, {
      ...stats,
      resyncCount: stats.resyncCount + 1,
      lastResyncAt: Date.now(),
      lastResyncReason: reason,
    });
  }

  handleConnectionOpen() {
    this.connected = true;
    this.connectionFailure = undefined;
    for (const watch of this.watches.values()) {
      this.resume(watch);
    }
  }

  private resume(watch: Watch) {
    if (watch.state.phase === 'disconnected') {
      this.retire(watch, { phase: 'queued', reason: watch.state.reason });
    }
    this.subscribe(watch);
  }

  handleConnectionError(message: string) {
    this.connected = false;
    this.connectionFailure = message;
    for (const watch of this.watches.values()) {
      if (watch.state.phase === 'live' || watch.state.phase === 'queued') {
        this.retire(watch, { phase: 'queued', reason: message });
        this.reportDisconnection(watch);
      }
    }
  }

  private reportDisconnection(watch: Watch, message = this.connectionFailure) {
    if (!message || watch.inputs) {
      return;
    }
    this.report(watch, 'unhealthy', message);
    const read = this.readFinite;
    if (!read) {
      return;
    }
    // An interrupted first or manual read still owes its caller an answer.
    // A painted page can wait one interval for a normal quick reconnect.
    const query: DisconnectedQuery = {
      phase: 'disconnected',
      reason: message,
      controller: new AbortController(),
      answered:
        !this.connected &&
        watch.lastDeliveryAt !== undefined &&
        !watch.fresh &&
        !watch.waiters.size,
    };
    watch.state = query;
    const interval = getRefreshDomainDescriptor(watch.domain).timing.interval;
    const refresh = async () => {
      if (this.connected && query.answered) {
        this.resume(watch);
        return;
      }
      const result = await this.readPage(watch, query, query.controller.signal, read);
      if (watch.state === query) {
        watch.timer = window.setTimeout(
          refresh,
          this.connected || result === 'warming' ? RETRY_MS : interval
        );
      }
    };
    if (query.answered) {
      watch.timer = window.setTimeout(refresh, interval);
    } else {
      void refresh();
    }
  }

  private async readPage(
    watch: Watch,
    query: LiveQuery | DisconnectedQuery,
    signal: AbortSignal,
    read: FiniteReader
  ) {
    const result = await read(watch.domain, watch.scope, {
      signal,
      fresh: watch.fresh,
      correlationId: watch.correlationId,
    });
    if (watch.state === query && !signal.aborted) {
      query.answered = true;
      if (result !== 'failed') {
        this.acceptPage(watch);
      }
      if (result === 'denied') {
        this.rejectWatch(watch);
      }
      this.settle(watch);
    }
    return result;
  }

  // A notification replaces a page too large for the socket. Keep one GET
  // in flight and use the newest sequence to latch one trailing read.
  private async readOversized(watch: Watch, query: LiveQuery, read: FiniteReader) {
    if (query.reading) {
      return;
    }
    const sequence = query.sequence;
    const controller = new AbortController();
    query.reading = controller;
    const result = await this.readPage(watch, query, controller.signal, read);
    if (watch.state !== query || controller.signal.aborted) {
      return;
    }
    query.reading = undefined;
    this.report(watch, result === 'failed' ? 'degraded' : 'healthy', 'finite delivery');
    const refresh = () => void this.readOversized(watch, query, read);
    if (query.sequence !== sequence) {
      refresh();
    } else if (result === 'warming' || result === 'failed') {
      const interval = getRefreshDomainDescriptor(watch.domain).timing.interval;
      watch.timer = window.setTimeout(refresh, result === 'warming' ? RETRY_MS : interval);
    }
  }

  handleMessage(raw: unknown) {
    const message = parseMessage(raw);
    if (!message?.domain || !message.scope) {
      return;
    }
    for (const inputs of [false, true]) {
      const watch = this.watches.get(key(message.domain, message.scope, inputs));
      if (watch?.state.phase !== 'live' || watch.state.queryId !== message.queryId) {
        continue;
      }
      if (watch.clusterId === message.clusterId) {
        this.accept(watch, watch.state, message);
      }
      return;
    }
  }

  private acknowledge(watch: Watch, query: LiveQuery) {
    clearTimeout(watch.timer);
    this.report(watch, 'healthy', 'confirmed');
    // Full watches replay a page. Changes-only consumers must recheck
    // their inputs once after any gap, even if the source is now quiet.
    if (!watch.inputs) {
      return;
    }
    query.answered = true;
    watch.attempts = 0;
    this.settle(watch);
    if (query.missedChanges) {
      query.missedChanges = false;
      for (const notify of watch.inputs) {
        notify();
      }
    }
  }

  private accept(watch: Watch, query: LiveQuery, message: ResourceStreamServerMessage) {
    switch (message.type) {
      case 'ACK':
        this.acknowledge(watch, query);
        return;
      case 'COMPLETE':
        this.retry(watch, 'generation retired');
        return;
      case 'ERROR':
        this.reject(watch, message);
        return;
    }
    if (watch.inputs) {
      if (message.signal === 'changed' || message.type === 'RESET') {
        for (const notify of watch.inputs) {
          notify(message.source, message.version);
        }
      }
      return;
    }
    switch (message.type) {
      case 'PENDING':
        watch.rejection = undefined;
        this.receiver?.(watch.domain, watch.scope, { pending: true });
        return;
      case 'RESULT':
        this.result(watch, query, message);
        return;
      default:
        this.retry(watch, 'unexpected response');
    }
  }

  private rejectWatch(watch: Watch) {
    this.retire(watch, { phase: 'rejected' });
    this.report(watch, 'unhealthy', 'subscription rejected');
  }

  private reject(watch: Watch, message: ResourceStreamServerMessage) {
    const reason = message.errorDetails?.reason;
    if (reason === 'Forbidden' || reason === 'BadRequest') {
      this.rejectWatch(watch);
    } else {
      this.retry(watch, 'subscription rejected');
    }
    const error = statusError(message.errorDetails, message.error);
    const rejection = JSON.stringify([reason, message.errorDetails?.code, error.message]);
    // Settle new readers even if this lease already reported the failure.
    if (watch.rejection === rejection) {
      this.settle(watch);
      return;
    }
    watch.rejection = rejection;
    this.deliver(watch, { error, correlationId: message.correlationId ?? watch.correlationId });
  }

  private result(watch: Watch, query: LiveQuery, message: ResourceStreamServerMessage) {
    const { sequence, correlationId, errorDetails } = message;
    if (typeof sequence !== 'string' || !/^[1-9]\d{0,19}$/.test(sequence)) {
      return;
    }
    const next = BigInt(sequence);
    if (next <= query.sequence || next > 0xffffffffffffffffn) {
      return;
    }
    clearTimeout(watch.timer);
    query.sequence = next;
    if (message.readSnapshot && !errorDetails && this.readFinite) {
      void this.readOversized(watch, query, this.readFinite);
      return;
    }
    query.reading?.abort();
    query.reading = undefined;
    query.answered = true;
    // A refused build still has a live subscription. Cancel it before
    // publishing the denial so a socket reconnect cannot reissue the read.
    if (errorDetails?.reason === 'Forbidden') {
      this.reject(watch, message);
      return;
    }
    if (errorDetails) {
      watch.rejection = undefined;
      this.deliver(watch, { error: statusError(errorDetails, message.error), correlationId });
      return;
    }
    let snapshot: Snapshot<unknown>;
    try {
      snapshot = parseRefreshSnapshotValue(message.result, watch.domain, watch.scope);
    } catch (error) {
      this.retry(watch, 'invalid query result');
      this.deliver(watch, { error, correlationId });
      return;
    }
    const manual = watch.fresh;
    this.acceptPage(watch);
    this.report(watch, 'healthy', 'delivering');
    this.deliver(watch, manual ? { snapshot, manual: true } : { snapshot });
  }

  private acceptPage(watch: Watch) {
    watch.lastDeliveryAt = Date.now();
    watch.attempts = 0;
    watch.rejection = undefined;
    watch.correlationId = undefined;
    watch.fresh = false;
  }

  private deliver(watch: Watch, answer: QueryDelivery) {
    if (!watch.inputs && this.watches.get(watch.address) === watch) {
      this.receiver?.(watch.domain, watch.scope, answer);
      this.settle(watch);
    }
  }

  private settle(watch: Watch, answered = true) {
    for (const done of watch.waiters) {
      done(answered);
    }
  }

  // Readers can leave independently. Only releasing the lease cancels the query.
  wait(domain: DoorbellDomain, scope: string, signal?: AbortSignal) {
    const watch = this.watches.get(key(domain, scope));
    if (!watch || signal?.aborted) {
      return Promise.resolve(false);
    }
    return this.waitForAnswer(watch, signal);
  }

  private waitForAnswer(watch: Watch, signal?: AbortSignal) {
    if (watch.state.phase === 'rejected' || ('answered' in watch.state && watch.state.answered)) {
      return Promise.resolve(true);
    }
    return new Promise<boolean>((resolve) => {
      const abort = () => done(false);
      const done = (answered: boolean) => {
        watch.waiters.delete(done);
        signal?.removeEventListener('abort', abort);
        resolve(answered);
      };
      watch.waiters.add(done);
      signal?.addEventListener('abort', abort, { once: true });
    });
  }

  // Invalidate pending answers synchronously, before the manual job can run.
  // Each job may renew only its own fence, including while disconnected.
  fence(domain: DoorbellDomain, scope: string, correlationId?: string) {
    const fence = { phase: 'fenced' } as const;
    // Reserve the identity even when a job beats the initial subscription.
    const watch = this.open(domain, scope, { initial: fence });
    this.retire(watch, fence);
    watch.attempts = 0;
    watch.rejection = undefined;
    return (outcome: 'renew' | 'denied' = 'renew') => {
      if (this.watches.get(watch.address) !== watch || watch.state !== fence) {
        return false;
      }
      if (outcome === 'denied') {
        this.rejectWatch(watch);
        this.settle(watch);
        return true;
      }
      watch.state = { phase: 'queued' };
      watch.fresh = true;
      watch.correlationId = correlationId;
      this.subscribe(watch);
      return true;
    };
  }

  stop(domain: DoorbellDomain, scope: string) {
    const watch = this.watches.get(key(domain, scope));
    if (watch) {
      this.release(watch);
    }
  }

  private release(watch: Watch) {
    if (this.watches.get(watch.address) !== watch) {
      return;
    }
    this.watches.delete(watch.address);
    this.retire(watch, { phase: 'queued' });
    this.settle(watch, false);
    if (!this.watches.size) {
      this.connected = false;
      this.connectionFailure = undefined;
      this.connection?.close();
      this.connection = null;
    }
  }

  private clear(clusterId?: string) {
    for (const watch of this.watches.values()) {
      if (clusterId === undefined || watch.clusterId === clusterId) {
        this.release(watch);
      }
    }
    if (clusterId === undefined) {
      this.telemetry.clear();
      return;
    }
    for (const domain of DOORBELL_STREAM_DOMAINS) {
      this.telemetry.delete(`${clusterId}::${domain}`);
    }
  }
}

export const resourceStreamManager = new ResourceStreamManager();
