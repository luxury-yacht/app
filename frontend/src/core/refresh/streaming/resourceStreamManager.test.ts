import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { eventBus } from '@/core/events';
import { snapshotResponse } from '@/test-utils/appState/transport';
import { makeErrorStatus } from '@/test-utils/errorStatusFixtures';
import type { ResourceStreamClientMessage } from './resourceStreamConnection';
import { resourceStreamManager as manager } from './resourceStreamManager';

const domain = 'nodes';
const alpha = 'alpha|?limit=20';
const beta = 'beta|?limit=20';
const receive = vi.fn();

// Exercise the actual connection, health and subscription owners. Only the
// external Wails socket and the clock are controlled by the test.
class TestSocket {
  readonly OPEN = 1;
  readyState = this.OPEN;
  frames: ResourceStreamClientMessage[] = [];
  onopen?: () => void;
  onmessage?: (event: { data: unknown }) => void;
  onclose?: () => void;
  onerror?: () => void;
  close = vi.fn(() => {
    this.readyState = 3;
  });

  send(frame: ResourceStreamClientMessage) {
    this.frames.push(frame);
  }

  watches(scope: string) {
    return this.frames.filter((frame) => frame.type === 'WATCH' && frame.scope === scope);
  }

  answer(watch: ResourceStreamClientMessage, type: string, extra: Record<string, unknown> = {}) {
    this.onmessage?.({ data: { ...watch, type, ...extra } });
  }
}

const sockets: TestSocket[] = [];
function connect(...scopes: string[]) {
  for (const scope of scopes) {
    manager.start(domain, scope);
  }
  const socket = sockets[sockets.length - 1];
  socket.onopen?.();
  return socket;
}

const result = (scope: string, version = 1) =>
  snapshotResponse({ domain, scope, version, payload: { nodes: [] } }).json();

beforeEach(() => {
  vi.useFakeTimers();
  vi.stubGlobal('__wailsJSONStreamFactory', () => {
    const socket = new TestSocket();
    sockets.push(socket);
    return socket;
  });
  manager.onResult(receive);
});

afterEach(() => {
  eventBus.emit('view:reset');
  receive.mockClear();
  sockets.length = 0;
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

describe('query subscription lifetime', () => {
  it('rejects an unscoped read before opening a connection', () => {
    expect(() => manager.start(domain, '?limit=20')).toThrow();
    expect(sockets).toHaveLength(0);
  });

  it('shares a watch while each reader can cancel its own wait for the first answer', async () => {
    const socket = connect(alpha, alpha);
    expect(socket.watches(alpha)).toHaveLength(1);
    const [watch] = socket.watches(alpha);
    expect(manager.isHealthy(domain, alpha)).toBe(false);
    const controller = new AbortController();
    const cancelled = manager.wait(domain, alpha, controller.signal);
    const delivered = vi.fn();
    const retained = manager.wait(domain, alpha).then(delivered);
    socket.answer(watch, 'ACK');
    controller.abort();
    await cancelled;
    expect(manager.isHealthy(domain, alpha)).toBe(true);
    expect(delivered).not.toHaveBeenCalled();
    expect(receive).not.toHaveBeenCalled();
    expect(socket.frames).toHaveLength(1);
    const page = await result(alpha);
    socket.answer(watch, 'RESULT', { sequence: '1', result: page });
    await retained;
    expect(receive).toHaveBeenCalledWith(domain, alpha, { snapshot: page });
    expect(delivered).toHaveBeenCalledOnce();
    await manager.wait(domain, alpha);
    expect(socket.frames).toHaveLength(1);
  });

  it('keeps a failed query leased while the engine retries and awaits the replacement for explicit refresh', async () => {
    const socket = connect(alpha);
    const [watch] = socket.watches(alpha);
    socket.answer(watch, 'ACK');
    const errorDetails = makeErrorStatus('ClusterNotReady');
    const first = manager.wait(domain, alpha);
    socket.answer(watch, 'RESULT', { sequence: '1', errorDetails });
    await first;
    expect(receive).toHaveBeenLastCalledWith(domain, alpha, {
      error: expect.objectContaining({ status: errorDetails }),
    });
    await vi.advanceTimersByTimeAsync(30_000);
    expect(socket.frames).toHaveLength(1);
    const done = vi.fn();
    expect(manager.fence(domain, alpha)()).toBe(true);
    const replacement = socket.watches(alpha)[1];
    expect(replacement).toMatchObject({ fresh: true });
    const refreshed = manager.wait(domain, alpha).then(done);
    socket.answer(watch, 'RESULT', { sequence: '2', result: await result(alpha) });
    socket.answer(replacement, 'PENDING');
    await Promise.resolve();
    expect(receive).toHaveBeenLastCalledWith(domain, alpha, { pending: true });
    expect(done).not.toHaveBeenCalled();
    const recovered = await result(alpha);
    socket.answer(replacement, 'RESULT', { sequence: '1', result: recovered });
    await refreshed;
    expect(receive).toHaveBeenLastCalledWith(domain, alpha, { snapshot: recovered, manual: true });
    expect(done).toHaveBeenCalledOnce();
  });

  it('reconnects only live leases and discards buffered completions from the previous socket', async () => {
    const previous = connect(alpha, beta);
    const [old] = previous.watches(alpha);
    const pending = manager.wait(domain, alpha);
    previous.onclose?.();
    expect(manager.getHealthSnapshot(domain, alpha)).toMatchObject({
      status: 'unhealthy',
      connectionStatus: 'disconnected',
    });
    receive.mockClear();
    manager.stop(domain, beta);
    await vi.advanceTimersByTimeAsync(2000);
    expect(sockets).toHaveLength(2);
    const current = sockets[1];
    current.onopen?.();
    expect(current.watches(beta)).toHaveLength(0);
    const [watch] = current.watches(alpha);
    expect(watch.queryId).not.toBe(old.queryId);
    previous.answer(watch, 'COMPLETE');
    current.answer(old, 'ACK');
    expect(manager.isHealthy(domain, alpha)).toBe(false);
    const page = await result(alpha);
    current.answer(watch, 'RESULT', { sequence: '1', result: page });
    await pending;
    expect(receive).toHaveBeenCalledOnce();
    expect(manager.isHealthy(domain, alpha)).toBe(true);
    expect(current.frames).toHaveLength(1);
  });

  it('prunes exactly one cluster and settles pending waits without cancelling a peer', async () => {
    const socket = connect(alpha, beta);
    const [first] = socket.watches(alpha);
    const [peer] = socket.watches(beta);
    const waiting = manager.wait(domain, alpha);
    eventBus.emit('refresh:cluster-pruned', { clusterId: 'alpha' });
    await waiting;
    expect(socket.frames.slice(-1)[0]).toMatchObject({ ...first, type: 'CANCEL' });
    expect(socket.close).not.toHaveBeenCalled();
    socket.answer(first, 'RESULT', { sequence: '1', result: await result(alpha) });
    socket.answer(peer, 'ACK');
    expect(receive).not.toHaveBeenCalled();
    expect(manager.isHealthy(domain, beta)).toBe(true);
    manager.start(domain, alpha);
    expect(socket.watches(alpha).slice(-1)[0]?.queryId).not.toEqual(first.queryId);
    eventBus.emit('kubeconfig:changing', 'other');
    expect(socket.close).toHaveBeenCalledOnce();
    expect(socket.frames.filter(({ type }) => type === 'CANCEL')).toHaveLength(3);
    expect(manager.getHealthSnapshot(domain, beta)).toBeNull();
  });

  it('forgets retired query scopes while another cluster keeps the socket open', () => {
    const socket = connect(alpha, beta);
    socket.answer(socket.watches(alpha)[0], 'ACK');
    socket.answer(socket.watches(beta)[0], 'ACK');
    expect(manager.isHealthy(domain, alpha)).toBe(true);
    manager.stop(domain, alpha);
    expect(manager.getHealthSnapshot(domain, alpha)).toBeNull();
    expect(manager.isHealthy(domain, beta)).toBe(true);
  });

  it('recovers only the unacknowledged scope and withdraws a scheduled retry on release', async () => {
    const socket = connect(alpha, beta);
    const [peer] = socket.watches(beta);
    socket.answer(peer, 'ACK');
    await vi.advanceTimersByTimeAsync(11_000);
    expect(socket.watches(alpha)).toHaveLength(2);
    expect(socket.watches(beta)).toHaveLength(1);
    expect(manager.getTelemetrySummaryByClusterDomain()['alpha::nodes']).toMatchObject({
      resyncCount: 1,
    });
    const replacement = socket.watches(alpha)[1];
    socket.answer(replacement, 'COMPLETE');
    manager.stop(domain, alpha);
    for (let i = 0; i < 4; i++) {
      await vi.advanceTimersByTimeAsync(15_000);
      socket.onmessage?.({ data: { type: 'HEARTBEAT' } });
    }
    expect(socket.watches(alpha)).toHaveLength(2);
    expect(manager.isHealthy(domain, beta)).toBe(true);
  });

  it('fences the old result immediately and allows only the latest manual operation to resume the query', async () => {
    const socket = connect(alpha, beta);
    const [original] = socket.watches(alpha);
    const superseded = manager.fence(domain, alpha);
    const resume = manager.fence(domain, alpha);
    socket.answer(original, 'RESULT', { sequence: '4', result: await result(alpha) });
    expect(receive).not.toHaveBeenCalled();
    expect(superseded?.()).toBe(false);
    expect(socket.watches(alpha)).toHaveLength(1);
    expect(resume?.()).toBe(true);
    expect(socket.watches(alpha)).toHaveLength(2);
    expect(socket.watches(alpha)[1]).toMatchObject({ fresh: true });
    const released = manager.fence(domain, alpha);
    manager.stop(domain, alpha);
    expect(released?.()).toBe(false);
    expect(socket.watches(alpha)).toHaveLength(2);
  });

  it('rejects a replacement whose nested snapshot belongs to another cluster, then resumes the exact page', async () => {
    const socket = connect(alpha);
    const [watch] = socket.watches(alpha);
    socket.answer(watch, 'ACK');
    socket.answer(watch, 'RESULT', { sequence: '1', result: await result(beta) });
    expect(receive).toHaveBeenCalledExactlyOnceWith(domain, alpha, { error: expect.any(Error) });
    expect(socket.frames.slice(-1)[0]).toMatchObject({ ...watch, type: 'CANCEL' });
    await vi.advanceTimersByTimeAsync(1000);
    const next = socket.watches(alpha)[1];
    expect(next.queryId).not.toEqual(watch.queryId);
    const page = await result(alpha);
    socket.answer(next, 'RESULT', { sequence: '1', result: page });
    expect(receive).toHaveBeenLastCalledWith(domain, alpha, { snapshot: page });
  });

  it('treats a denied subscription as terminal until the caller explicitly replaces it', async () => {
    const socket = connect(alpha, beta);
    const [watch] = socket.watches(alpha);
    socket.answer(socket.watches(beta)[0], 'ACK');
    const errorDetails = makeErrorStatus('Forbidden');
    const waiting = manager.wait(domain, alpha);
    socket.answer(watch, 'ERROR', { errorDetails });
    await waiting;
    socket.answer(watch, 'ACK');
    socket.answer(watch, 'RESULT', { sequence: '1', result: await result(alpha) });
    await vi.advanceTimersByTimeAsync(12_000);
    expect(receive).toHaveBeenCalledExactlyOnceWith(domain, alpha, {
      error: expect.objectContaining({ status: errorDetails }),
    });
    expect(manager.isHealthy(domain, alpha)).toBe(false);
    expect(socket.watches(alpha)).toHaveLength(1);
    manager.stop(domain, alpha);
    manager.start(domain, alpha);
    expect(socket.watches(alpha)).toHaveLength(2);
  });
});

describe('query transport recovery', () => {
  it('counts activity anywhere on the socket, then fences late frames after heartbeat loss', async () => {
    const first = connect(alpha, beta);
    const [watch] = first.watches(alpha);
    const [peer] = first.watches(beta);
    first.answer(watch, 'ACK');
    first.answer(peer, 'ACK');
    await vi.advanceTimersByTimeAsync(40_000);
    first.answer(peer, 'RESULT', { sequence: '1', result: await result(beta) });
    await vi.advanceTimersByTimeAsync(40_000);
    expect(manager.isHealthy(domain, alpha)).toBe(true);
    expect(first.close).not.toHaveBeenCalled();
    await vi.advanceTimersByTimeAsync(5_000);
    expect(first.close).toHaveBeenCalledOnce();
    expect(manager.isHealthy(domain, alpha)).toBe(false);
    manager.stop(domain, beta);
    await vi.advanceTimersByTimeAsync(2_000);
    const replacement = sockets[1];
    replacement.onopen?.();
    expect(replacement.watches(beta)).toHaveLength(0);
    const [renewed] = replacement.watches(alpha);
    first.answer(renewed, 'RESULT', { sequence: '1', result: await result(alpha) });
    expect(receive).toHaveBeenCalledOnce();
    replacement.answer(renewed, 'RESULT', { sequence: '1', result: await result(alpha) });
    expect(receive).toHaveBeenCalledTimes(2);
    manager.stop(domain, alpha);
    await vi.advanceTimersByTimeAsync(60_000);
    expect(sockets).toHaveLength(2);
  });

  it('sends correlation on the initial watch and does not attribute later recoveries to the first read', async () => {
    manager.start(domain, alpha, 'trace-a');
    const socket = connect();
    const [watch] = socket.watches(alpha);
    expect(watch).toMatchObject({ correlationId: 'trace-a' });
    socket.answer(watch, 'ACK');
    socket.answer(watch, 'RESULT', { sequence: '1', result: await result(alpha) });
    socket.answer(watch, 'COMPLETE');
    await vi.advanceTimersByTimeAsync(1000);
    expect(socket.watches(alpha)[1]).not.toHaveProperty('correlationId');
  });

  it('keeps an invalid pre-ack sequence from suppressing the subscription timeout', async () => {
    const socket = connect(alpha);
    const [watch] = socket.watches(alpha);
    socket.answer(watch, 'RESULT', { sequence: 'bogus', result: await result(alpha) });
    await vi.advanceTimersByTimeAsync(11_000);
    expect(receive).not.toHaveBeenCalled();
    expect(socket.watches(alpha)).toHaveLength(2);
  });

  it('detaches a failed socket immediately and does not revive a stopped query during reconnect', async () => {
    const socket = connect(alpha, beta);
    const [watch] = socket.watches(alpha);
    socket.answer(watch, 'COMPLETE');
    socket.onerror?.();
    socket.onopen?.();
    expect(socket.close).toHaveBeenCalledOnce();
    expect(socket.watches(alpha)).toHaveLength(1);
    manager.stop(domain, alpha);
    await vi.advanceTimersByTimeAsync(2_000);
    const replacement = sockets[1];
    replacement.onopen?.();
    expect(replacement.watches(alpha)).toHaveLength(0);
    expect(replacement.watches(beta)).toHaveLength(1);
    replacement.onclose?.();
    manager.stop(domain, beta);
    await vi.advanceTimersByTimeAsync(60_000);
    expect(sockets).toHaveLength(2);
  });

  it('preserves the cache bypass when a manual job finishes during a disconnection', async () => {
    const socket = connect(alpha);
    const complete = manager.fence(domain, alpha);
    socket.onclose?.();
    expect(complete?.()).toBe(true);
    await vi.advanceTimersByTimeAsync(2000);
    const current = sockets[1];
    current.onopen?.();
    expect(current.watches(alpha)[0]).toMatchObject({ fresh: true });
  });

  it('invalidates changes-only inputs once when a replacement watch covers a delivery gap', async () => {
    const report = vi.fn();
    const { release, admission } = manager.observeInputs(domain, alpha, report);
    const admitted = vi.fn();
    void admission.then(admitted);
    const socket = connect();
    const [first] = socket.watches(alpha);
    await Promise.resolve();
    expect(admitted).not.toHaveBeenCalled();
    socket.answer(first, 'ACK');
    await admission;
    expect(admitted).toHaveBeenCalledWith(true);
    expect(report).not.toHaveBeenCalled();
    socket.onclose?.();
    await vi.advanceTimersByTimeAsync(2000);
    const replacement = sockets[1];
    replacement.onopen?.();
    const [second] = replacement.watches(alpha);
    replacement.answer(second, 'ACK');
    replacement.answer(second, 'ACK');
    expect(report).toHaveBeenCalledOnce();
    replacement.answer(second, 'COMPLETE');
    await vi.advanceTimersByTimeAsync(1000);
    replacement.answer(replacement.watches(alpha)[1], 'ACK');
    expect(report).toHaveBeenCalledTimes(2);
    release();
  });

  it.each(['timeout', 'disconnection', 'release'])(
    'lets an input reader proceed if its first acknowledgement is interrupted by %s',
    async (reason) => {
      const report = vi.fn();
      const { release, admission } = manager.observeInputs(domain, alpha, report);
      const socket = connect();
      if (reason === 'timeout') {
        await vi.advanceTimersByTimeAsync(10_000);
      } else if (reason === 'disconnection') {
        socket.onclose?.();
      } else {
        release();
      }
      await expect(admission).resolves.toBe(false);
      expect(report).not.toHaveBeenCalled();
      release();
    }
  );

  it('lets one input reader leave before the shared observation is acknowledged', async () => {
    const first = manager.observeInputs(domain, alpha, vi.fn());
    const second = manager.observeInputs(domain, alpha, vi.fn());
    const socket = connect();
    first.release();
    socket.answer(socket.watches(alpha)[0], 'ACK');
    await expect(first.admission).resolves.toBe(false);
    await expect(second.admission).resolves.toBe(true);
    second.release();
  });

  it('does not let an input-only subscription replace, fail or cancel a full-page watch', async () => {
    const scope = 'alpha|';
    const socket = connect(scope);
    const [data] = socket.watches(scope);
    socket.answer(data, 'ACK');
    const report = vi.fn();
    const { release } = manager.observeInputs(domain, scope, report);
    const [inputs] = socket.watches(scope).filter((w) => w.changesOnly);
    socket.answer(inputs, 'ACK');
    socket.answer(inputs, 'MODIFIED', { signal: 'changed', source: 'object', version: 'object:2' });
    expect(report).toHaveBeenCalledWith('object', 'object:2');
    socket.answer(inputs, 'ERROR', { errorDetails: makeErrorStatus('Forbidden') });
    release();
    expect(receive).not.toHaveBeenCalled();
    expect(manager.isHealthy(domain, scope)).toBe(true);
    socket.answer(data, 'RESULT', { sequence: '1', result: await result(scope) });
    expect(receive).toHaveBeenCalledOnce();
  });

  it('settles rejected waiters without retrying a terminal watch when a different cluster reconnects', async () => {
    const socket = connect(alpha, beta);
    const [rejected] = socket.watches(alpha);
    socket.answer(rejected, 'ERROR', { errorDetails: makeErrorStatus('BadRequest') });
    const done = vi.fn();
    void manager.wait(domain, alpha).then(done);
    await Promise.resolve();
    expect(done).toHaveBeenCalledOnce();
    socket.onclose?.();
    await vi.advanceTimersByTimeAsync(2000);
    sockets[1].onopen?.();
    expect(sockets[1].watches(alpha)).toHaveLength(0);
    expect(sockets[1].watches(beta)).toHaveLength(1);
  });
});

describe('query wire guarantees', () => {
  it('preserves the full backend counter when ordering replacement pages', async () => {
    const socket = connect(alpha);
    const [watch] = socket.watches(alpha);
    const page = await result(alpha);
    socket.answer(watch, 'RESULT', { sequence: '9007199254740992', result: page });
    const newer = await result(alpha, 2);
    socket.answer(watch, 'RESULT', { sequence: '9007199254740993', result: newer });
    socket.answer(watch, 'RESULT', { sequence: '9007199254740992', result: page });
    expect(receive).toHaveBeenCalledTimes(2);
    expect(receive).toHaveBeenLastCalledWith(domain, alpha, { snapshot: newer });
  });

  it('routes diagnostics to the operation that renewed the query', () => {
    const socket = connect(alpha);
    manager.fence(domain, alpha, 'manual-trace')?.();
    const watch = socket.watches(alpha)[1];
    expect(watch.correlationId).toBe('manual-trace');
    socket.answer(watch, 'RESULT', {
      sequence: '1',
      errorDetails: makeErrorStatus('ClusterNotReady'),
    });
    expect(receive).toHaveBeenCalledWith(domain, alpha, {
      error: expect.any(Error),
      correlationId: 'manual-trace',
    });
  });

  it('recovers after a failed write without replaying the abandoned query', async () => {
    const previous = connect(alpha);
    previous.send = () => {
      throw new Error('socket closing');
    };
    manager.start(domain, beta);
    await vi.advanceTimersByTimeAsync(2000);
    const current = sockets[1];
    current.onopen?.();
    expect(current.watches(alpha)).toHaveLength(1);
    expect(current.watches(beta)).toHaveLength(1);
    expect(current.watches(alpha)[0].queryId).not.toBe(previous.watches(alpha)[0].queryId);
  });

  it('retries a socket that never opens and ignores its late open event', async () => {
    manager.start(domain, alpha);
    const previous = sockets[0];
    await vi.advanceTimersByTimeAsync(12_000);
    expect(previous.close).toHaveBeenCalledOnce();
    previous.onopen?.();
    sockets[1].onopen?.();
    expect(previous.frames).toHaveLength(0);
    expect(sockets[1].watches(alpha)).toHaveLength(1);
  });
});

it('counts initial answers outstanding for the exact cluster without including input-only watches', async () => {
  const socket = connect(alpha, beta);
  const [watch] = socket.watches(alpha);
  const { release } = manager.observeInputs(domain, 'alpha|', vi.fn());
  socket.answer(watch, 'ACK');
  expect(manager.pendingResults('alpha')).toBe(1);
  socket.answer(watch, 'RESULT', { sequence: '1', result: await result(alpha) });
  expect(manager.pendingResults('alpha')).toBe(0);
  expect(manager.pendingResults('beta')).toBe(1);
  const resume = manager.fence(domain, alpha);
  expect(manager.pendingResults('alpha')).toBe(0);
  resume?.();
  expect(manager.pendingResults('alpha')).toBe(1);
  release();
});

it('counts only the pages actually resubscribed after disconnect and drops retired cluster telemetry', async () => {
  const first = connect(alpha, beta);
  expect(manager.getTelemetrySummaryByClusterDomain()).toEqual({});
  first.onclose?.();
  manager.stop(domain, beta);
  await vi.advanceTimersByTimeAsync(2000);
  const next = sockets[1];
  next.onopen?.();
  expect(manager.getTelemetrySummaryByClusterDomain()).toEqual({
    'alpha::nodes': expect.objectContaining({ resyncCount: 1 }),
  });
  manager.start(domain, beta);
  eventBus.emit('refresh:cluster-pruned', { clusterId: 'alpha' });
  expect(manager.getTelemetrySummaryByClusterDomain()).toEqual({});
});

it('settles a transient command error and retries once under a new identity', async () => {
  const socket = connect(alpha);
  const [first] = socket.watches(alpha);
  const waiting = manager.wait(domain, alpha);
  const errorDetails = makeErrorStatus('ClusterNotReady');
  socket.answer(first, 'ERROR', { errorDetails, correlationId: 'startup' });
  await waiting;
  socket.answer(first, 'ERROR', { errorDetails });
  await vi.advanceTimersByTimeAsync(1000);
  expect(socket.watches(alpha)).toHaveLength(2);
  expect(receive).toHaveBeenCalledExactlyOnceWith(domain, alpha, {
    error: expect.objectContaining({ status: errorDetails }),
    correlationId: 'startup',
  });
  const next = socket.watches(alpha)[1];
  expect(next.queryId).not.toBe(first.queryId);
  socket.answer(next, 'ACK');
  expect(manager.isHealthy(domain, alpha)).toBe(true);
});

it('backs off a rejected page independently, reports the failure once and resets on delivery', async () => {
  const socket = connect(alpha, beta);
  const reject = (scope: string) =>
    socket.answer(socket.watches(scope).slice(-1)[0], 'ERROR', {
      errorDetails: makeErrorStatus('ClusterNotReady'),
    });
  reject(alpha);
  await vi.advanceTimersByTimeAsync(1000);
  socket.answer(socket.watches(alpha)[1], 'ACK');
  reject(alpha);
  expect(receive).toHaveBeenCalledOnce();
  reject(beta);
  await vi.advanceTimersByTimeAsync(1000);
  expect(socket.watches(alpha)).toHaveLength(2);
  expect(socket.watches(beta)).toHaveLength(2);
  await vi.advanceTimersByTimeAsync(1000);
  expect(socket.watches(alpha)).toHaveLength(3);
  socket.answer(socket.watches(alpha)[2], 'RESULT', { sequence: '1', result: await result(alpha) });
  reject(alpha);
  expect(receive).toHaveBeenCalledTimes(4);
  await vi.advanceTimersByTimeAsync(1000);
  expect(socket.watches(alpha)).toHaveLength(4);
});

it('keeps a rejected manual request fresh until a replacement page arrives', async () => {
  const socket = connect(alpha);
  manager.fence(domain, alpha, 'trace')();
  const failed = socket.watches(alpha)[1];
  socket.answer(failed, 'ERROR', { errorDetails: makeErrorStatus('ClusterNotReady') });
  await vi.advanceTimersByTimeAsync(1000);
  const retry = socket.watches(alpha)[2];
  expect(retry).toMatchObject({ fresh: true, correlationId: 'trace' });
  socket.answer(retry, 'RESULT', { sequence: '1', result: await result(alpha) });
  socket.answer(retry, 'COMPLETE');
  await vi.advanceTimersByTimeAsync(1000);
  expect(socket.watches(alpha)[3].fresh).toBeUndefined();
});

it('retains manual intent across a failed oversized GET and clears it on success', async () => {
  const finite = vi.fn().mockResolvedValueOnce('failed').mockResolvedValue('settled');
  manager.onResult(receive, finite);
  const socket = connect(alpha);
  manager.fence(domain, alpha, 'manual')();
  const watch = socket.watches(alpha)[1];
  for (const sequence of ['1', '2', '3']) {
    socket.answer(watch, 'RESULT', { sequence, readSnapshot: true });
    await vi.advanceTimersByTimeAsync(0);
  }
  expect(finite.mock.calls.map(([, , request]) => request.fresh)).toEqual([true, true, false]);
});
