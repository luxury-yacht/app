import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { ResourceStreamConnection } from './resourceStreamConnection';

const createdSockets: FakeJSONSocket[] = [];

class FakeJSONSocket {
  readonly url: string;
  static OPEN = 1;
  readonly OPEN = 1;
  readyState = FakeJSONSocket.OPEN;
  onopen: ((event?: Event) => void) | null = null;
  onmessage: ((event: MessageEvent) => void) | null = null;
  onerror: (() => void) | null = null;
  onclose: (() => void) | null = null;
  send = vi.fn();
  close = vi.fn();

  constructor(name: string) {
    this.url = name;
    createdSockets.push(this);
  }
}

describe('ResourceStreamConnection', () => {
  beforeEach(() => {
    createdSockets.length = 0;
    if (!globalThis.window) {
      Object.defineProperty(globalThis, 'window', {
        value: {},
        writable: true,
      });
    }
    window.setTimeout = globalThis.setTimeout;
    window.clearTimeout = globalThis.clearTimeout;
    (
      globalThis as typeof globalThis & {
        __wailsJSONStreamFactory?: (name: string) => unknown;
      }
    ).__wailsJSONStreamFactory = (name) => new FakeJSONSocket(name);
    vi.useRealTimers();
  });

  afterEach(() => {
    Reflect.deleteProperty(globalThis, '__wailsJSONStreamFactory');
    vi.useRealTimers();
  });

  it('connects to the resource stream endpoint and forwards messages', () => {
    const delegate = {
      handleConnectionOpen: vi.fn(),
      handleMessage: vi.fn(),
      handleConnectionError: vi.fn(),
    };
    const connection = new ResourceStreamConnection(delegate);

    connection.connect();

    const socket = createdSockets[0];
    expect(socket.url).toBe('refresh-resources');
    socket.onopen?.(new Event('open'));
    socket.onmessage?.({ data: { type: 'HEARTBEAT' } } as MessageEvent);

    expect(delegate.handleConnectionOpen).toHaveBeenCalledWith();
    expect(delegate.handleMessage).toHaveBeenCalledWith({ type: 'HEARTBEAT' });
  });

  it('leaves retries to the owner of the current leases after a failed write', () => {
    const delegate = {
      handleConnectionOpen: vi.fn(),
      handleMessage: vi.fn(),
      handleConnectionError: vi.fn(),
    };
    const connection = new ResourceStreamConnection(delegate);
    const frame = {
      type: 'WATCH',
      queryId: '1',
      clusterId: 'cluster-a',
      domain: 'pods',
      scope: 'cluster-a|namespace:default',
    } as const;
    connection.connect();
    const socket = createdSockets[0];
    socket.onopen?.();
    socket.readyState = 3;
    connection.send(frame);
    expect(delegate.handleConnectionError).toHaveBeenCalledOnce();
    connection.connect();
    const replacement = createdSockets[1];
    replacement.onopen?.();
    expect(replacement.send).not.toHaveBeenCalled();
    connection.close();
  });

  it('reconnects the stable named stream after socket close', async () => {
    vi.useFakeTimers();
    window.setTimeout = globalThis.setTimeout;
    window.clearTimeout = globalThis.clearTimeout;
    const delegate = {
      handleConnectionOpen: vi.fn(),
      handleMessage: vi.fn(),
      handleConnectionError: vi.fn(),
    };
    const connection = new ResourceStreamConnection(delegate);

    connection.connect();
    createdSockets[0].onclose?.();
    await Promise.resolve();

    expect(delegate.handleConnectionError).toHaveBeenCalledWith(
      'Resource stream connection closed'
    );

    vi.advanceTimersByTime(1500);
    await Promise.resolve();

    expect(createdSockets[1]).toBeDefined();
  });
});
