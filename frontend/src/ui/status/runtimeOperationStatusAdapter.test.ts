import { backend } from '@core/backend-api/models';
import { afterEach, describe, expect, it, vi } from 'vitest';

import {
  normalizePortForwardSession,
  normalizePortForwardStatusEvent,
  parsePortForwardStatus,
} from './runtimeOperationStatusAdapter';

afterEach(() => {
  vi.restoreAllMocks();
});

describe('parsePortForwardStatus', () => {
  it('passes every backend status through unchanged', () => {
    const { $zero, ...statuses } = backend.PortForwardStatus;
    for (const status of Object.values(statuses)) {
      expect(parsePortForwardStatus(status)).toBe(status);
    }
  });

  // Falling back for a status the backend added would show a wrong one.
  it('accepts a status added in Go without a change here', async () => {
    vi.resetModules();
    vi.doMock('@core/backend-api/models', () => ({
      backend: { PortForwardStatus: { $zero: '', PortForwardStatusPaused: 'paused' } },
    }));
    const { parsePortForwardStatus: parse } = await import('./runtimeOperationStatusAdapter');
    vi.doUnmock('@core/backend-api/models');

    expect(parse('paused')).toBe('paused');
    expect(parse('')).toBe('connecting');
  });

  it('falls back to "connecting" for an unrecognized status', () => {
    vi.spyOn(console, 'warn').mockImplementation(() => undefined);
    expect(parsePortForwardStatus('bogus-status')).toBe('connecting');
  });

  it('logs an unrecognized status at most once per distinct value', () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => undefined);
    parsePortForwardStatus('mystery-state');
    parsePortForwardStatus('mystery-state');
    expect(warn).toHaveBeenCalledTimes(1);
  });
});

describe('normalizePortForwardSession', () => {
  const rawSession = {
    id: 'pf-1',
    clusterId: 'cluster-a',
    clusterName: 'Cluster A',
    target: {
      clusterId: 'cluster-a',
      group: '',
      version: 'v1',
      kind: 'Pod',
      namespace: 'default',
      name: 'web',
    },
    podName: 'web',
    containerPort: 8080,
    localPort: 18080,
    status: 'active',
    startedAt: '2026-05-18T00:00:00Z',
  };

  it('keeps a known status as the typed union value', () => {
    expect(normalizePortForwardSession(rawSession).status).toBe('active');
  });

  it('coerces an unrecognized status to the fallback', () => {
    vi.spyOn(console, 'warn').mockImplementation(() => undefined);
    expect(normalizePortForwardSession({ ...rawSession, status: 'weird-pf' }).status).toBe(
      'connecting'
    );
  });
});

describe('normalizePortForwardStatusEvent', () => {
  const rawEvent = {
    sessionId: 'pf-1',
    clusterId: 'cluster-a',
    status: 'reconnecting',
    statusReason: 'pod replaced',
    localPort: 18081,
    podName: 'web-replacement',
  };

  it('keeps a known status as the typed union value', () => {
    expect(normalizePortForwardStatusEvent(rawEvent).status).toBe('reconnecting');
  });

  it('coerces an unrecognized status to the fallback', () => {
    vi.spyOn(console, 'warn').mockImplementation(() => undefined);
    expect(normalizePortForwardStatusEvent({ ...rawEvent, status: 'huh' }).status).toBe(
      'connecting'
    );
  });
});
