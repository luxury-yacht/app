import { type JSONSocket, JSONStream } from '@wailsio/runtime';
import type { ResourceStreamClientMessage as WireMessage } from '../types';
import type { DoorbellDomain } from './resourceStreamDomains';
import { streamReconnectDelay } from './streamTiming';

const RESOURCE_STREAM_NAME = 'refresh-resources';
const RECONNECT_JITTER_FACTOR = 0.2;
const OPEN_TIMEOUT_MS = 10_000;
// Wails can retry a failed poll without firing onerror or onclose. A healthy
// mux sends a heartbeat every 15s, including while the first feed is syncing.
const SILENCE_TIMEOUT_MS = 45_000;

export type ResourceStreamClientMessage = Pick<
  WireMessage,
  'correlationId' | 'changesOnly' | 'fresh'
> & {
  type: Extract<WireMessage['type'], 'WATCH' | 'CANCEL'>;
  queryId: string;
  clusterId: string;
  domain: DoorbellDomain;
  scope: string;
};

export type ResourceStreamConnectionDelegate = {
  handleConnectionOpen(): void;
  handleMessage(message: unknown): void;
  handleConnectionError(message: string): void;
};

// A replacement socket always starts empty. The owner rebuilds its current
// subscriptions when the socket opens, including releases during backoff.
export class ResourceStreamConnection {
  private socket: JSONSocket | null = null;
  private attempt = 0;
  private closed = false;
  private reconnectTimer?: number;
  private deadline?: number;

  private readonly delegate: ResourceStreamConnectionDelegate;

  constructor(delegate: ResourceStreamConnectionDelegate) {
    this.delegate = delegate;
  }

  connect(): void {
    if (this.closed || this.socket || typeof window === 'undefined') {
      return;
    }
    clearTimeout(this.reconnectTimer);
    try {
      const socket = JSONStream(RESOURCE_STREAM_NAME);
      this.socket = socket;
      this.deadline = window.setTimeout(
        () => this.failed('Resource stream open timeout'),
        OPEN_TIMEOUT_MS
      );
      socket.onopen = () => {
        if (socket === this.socket) {
          this.noteActivity();
          this.attempt = 0;
          this.delegate.handleConnectionOpen();
        }
      };
      socket.onmessage = (event) => {
        if (socket === this.socket) {
          this.noteActivity();
          this.delegate.handleMessage(event.data);
        }
      };
      socket.onerror = () => {
        if (socket === this.socket) {
          this.failed('Resource stream connection error');
        }
      };
      socket.onclose = () => {
        if (socket === this.socket) {
          this.socket = null;
          this.failed('Resource stream connection closed');
        }
      };
    } catch (error) {
      this.failed(error instanceof Error ? error.message : 'Failed to open resource stream');
    }
  }

  close(): void {
    this.closed = true;
    clearTimeout(this.reconnectTimer);
    this.detach();
  }

  send(message: ResourceStreamClientMessage): void {
    if (!this.socket || this.socket.readyState !== this.socket.OPEN) {
      this.failed('Resource stream is not open');
      return;
    }
    try {
      this.socket.send(message);
    } catch {
      this.failed('Resource stream write failed');
    }
  }

  private noteActivity(): void {
    clearTimeout(this.deadline);
    this.deadline = window.setTimeout(
      () => this.failed('Resource stream heartbeat timeout'),
      SILENCE_TIMEOUT_MS
    );
  }

  private detach(): void {
    clearTimeout(this.deadline);
    const socket = this.socket;
    // close can synchronously invoke callbacks. Revoke ownership first.
    this.socket = null;
    socket?.close();
  }

  private failed(message: string): void {
    if (this.closed) {
      return;
    }
    this.detach();
    this.delegate.handleConnectionError(message);
    if (this.closed || this.socket) {
      return;
    }
    const delay = streamReconnectDelay(this.attempt, {
      jitterFactor: RECONNECT_JITTER_FACTOR,
      round: true,
    });
    this.attempt += 1;
    this.reconnectTimer = window.setTimeout(() => this.connect(), delay);
  }
}
