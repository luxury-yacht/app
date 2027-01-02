import { describe, expect, it } from 'vitest';

import {
  initialRuntimeOperationStatusState,
  type PortForwardSession,
  type RuntimeOperationStatusState,
  runtimeOperationStatusReducer,
  selectRuntimeOperationRows,
} from './runtimeOperationStatusAdapter';

const shellSession = {
  sessionId: 'shell-1',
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
  container: 'app',
  startedAt: '2026-05-18T00:00:00Z',
};

const portForwardSession: PortForwardSession = {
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

describe('runtimeOperationStatusReducer', () => {
  it('keeps workflow detail lists before the runtime operation registry loads', () => {
    const state = runtimeOperationStatusReducer(initialRuntimeOperationStatusState, {
      type: 'object-shell:list',
      sessions: [shellSession],
    });

    expect(state.shellSessions).toEqual([shellSession]);
  });

  it('uses runtime operations as the active presence envelope', () => {
    const state: RuntimeOperationStatusState = {
      operationsLoaded: false,
      operations: [],
      shellSessions: [shellSession, { ...shellSession, sessionId: 'ghost-shell' }],
      portForwardSessions: [portForwardSession, { ...portForwardSession, id: 'ghost-pf' }],
    };

    const next = runtimeOperationStatusReducer(state, {
      type: 'runtime-operations:list',
      operations: [
        {
          id: 'shell-1',
          type: 'shell',
          clusterId: 'cluster-a',
          status: 'open',
          startedAt: '2026-05-18T00:00:00Z',
        },
        {
          id: 'pf-1',
          type: 'port-forward',
          clusterId: 'cluster-a',
          status: 'active',
          startedAt: '2026-05-18T00:00:00Z',
        },
        {
          id: 'drain-1',
          type: 'drain',
          clusterId: 'cluster-a',
          status: 'running',
          startedAt: '2026-05-18T00:00:00Z',
        },
      ],
    });

    expect(next.shellSessions.map((session) => session.sessionId)).toEqual(['shell-1']);
    expect(next.portForwardSessions.map((session) => session.id)).toEqual(['pf-1']);
  });

  it('applies port-forward status details without changing registry presence', () => {
    const state: RuntimeOperationStatusState = {
      operationsLoaded: true,
      operations: [
        {
          id: 'pf-1',
          type: 'port-forward',
          clusterId: 'cluster-a',
          status: 'active',
          startedAt: '2026-05-18T00:00:00Z',
        },
      ],
      shellSessions: [],
      portForwardSessions: [portForwardSession],
    };

    const next = runtimeOperationStatusReducer(state, {
      type: 'portforward:status',
      event: {
        sessionId: 'pf-1',
        clusterId: 'cluster-a',
        status: 'reconnecting',
        statusReason: 'pod replaced',
        localPort: 18081,
        podName: 'web-replacement',
      },
    });

    expect(next.portForwardSessions[0]).toEqual({
      ...portForwardSession,
      status: 'reconnecting',
      statusReason: 'pod replaced',
      localPort: 18081,
      podName: 'web-replacement',
    });
  });

  it('matches runtime presence by cluster and session identity', () => {
    const state = {
      ...initialRuntimeOperationStatusState,
      operationsLoaded: true,
      operations: [
        {
          id: portForwardSession.id,
          type: 'port-forward',
          clusterId: 'cluster-b',
          status: 'active',
          startedAt: portForwardSession.startedAt,
        },
      ],
      portForwardSessions: [portForwardSession],
    };
    expect(selectRuntimeOperationRows(state, 'cluster-a').portForwardSessions).toEqual([]);
    const next = runtimeOperationStatusReducer(state, {
      type: 'runtime-operations:list',
      operations: state.operations,
    });
    expect(next.portForwardSessions).toEqual([]);
  });

  it('ignores a port-forward status event from another cluster', () => {
    const state = {
      ...initialRuntimeOperationStatusState,
      portForwardSessions: [portForwardSession],
    };
    const next = runtimeOperationStatusReducer(state, {
      type: 'portforward:status',
      event: {
        sessionId: portForwardSession.id,
        clusterId: 'cluster-b',
        status: 'error',
        podName: 'other-cluster-pod',
      },
    });
    expect(next.portForwardSessions).toEqual([portForwardSession]);
  });

  it('does not resurrect missing port-forward details from status-only events', () => {
    const state: RuntimeOperationStatusState = {
      operationsLoaded: true,
      operations: [
        {
          id: 'pf-1',
          type: 'port-forward',
          clusterId: 'cluster-a',
          status: 'active',
          startedAt: '2026-05-18T00:00:00Z',
        },
      ],
      shellSessions: [],
      portForwardSessions: [],
    };

    const next = runtimeOperationStatusReducer(state, {
      type: 'portforward:status',
      event: {
        sessionId: 'pf-1',
        clusterId: 'cluster-a',
        status: 'active',
        localPort: 18080,
        podName: 'web',
      },
    });

    expect(next.portForwardSessions).toEqual([]);
  });
});

describe('selectRuntimeOperationRows', () => {
  it('hides other windows’ live sessions after the last tab closes without losing them on reopen', () => {
    const state: RuntimeOperationStatusState = {
      operationsLoaded: true,
      operations: [
        {
          id: 'shell-1',
          type: 'shell',
          clusterId: 'cluster-a',
          status: 'open',
          startedAt: shellSession.startedAt,
        },
        {
          id: 'pf-1',
          type: 'port-forward',
          clusterId: 'cluster-a',
          status: 'active',
          startedAt: portForwardSession.startedAt,
        },
      ],
      shellSessions: [shellSession],
      portForwardSessions: [portForwardSession],
    };
    expect(selectRuntimeOperationRows(state, '')).toEqual({
      shellSessions: [],
      portForwardSessions: [],
    });
    expect(selectRuntimeOperationRows(state, 'cluster-a')).toEqual({
      shellSessions: [shellSession],
      portForwardSessions: [portForwardSession],
    });
  });

  it('shows workflow detail rows before the runtime operation registry loads', () => {
    const state: RuntimeOperationStatusState = {
      operationsLoaded: false,
      operations: [],
      shellSessions: [
        { ...shellSession, sessionId: 'older', startedAt: '2026-05-18T00:00:00Z' },
        { ...shellSession, sessionId: 'newer', startedAt: '2026-05-19T00:00:00Z' },
      ],
      portForwardSessions: [
        { ...portForwardSession, id: 'pf-error', status: 'error' },
        { ...portForwardSession, id: 'pf-reconnecting', status: 'reconnecting' },
        { ...portForwardSession, id: 'pf-active', status: 'active' },
      ],
    };

    const rows = selectRuntimeOperationRows(state, 'cluster-a');

    expect(rows.shellSessions.map((session) => session.sessionId)).toEqual(['newer', 'older']);
    expect(rows.portForwardSessions.map((session) => session.id)).toEqual([
      'pf-active',
      'pf-reconnecting',
      'pf-error',
    ]);
  });

  it('filters pre-load workflow detail rows by selected cluster', () => {
    const state: RuntimeOperationStatusState = {
      operationsLoaded: false,
      operations: [],
      shellSessions: [
        shellSession,
        { ...shellSession, sessionId: 'shell-b', clusterId: 'cluster-b' },
      ],
      portForwardSessions: [
        portForwardSession,
        { ...portForwardSession, id: 'pf-b', clusterId: 'cluster-b' },
      ],
    };

    const rows = selectRuntimeOperationRows(state, 'cluster-a');

    expect(rows.shellSessions.map((session) => session.sessionId)).toEqual(['shell-1']);
    expect(rows.portForwardSessions.map((session) => session.id)).toEqual(['pf-1']);
  });

  it('uses selected-cluster runtime operations as the presence envelope after load', () => {
    const state: RuntimeOperationStatusState = {
      operationsLoaded: true,
      operations: [
        {
          id: 'shell-1',
          type: 'shell',
          clusterId: 'cluster-a',
          status: 'open',
          startedAt: '2026-05-18T00:00:00Z',
        },
        {
          id: 'shell-b',
          type: 'shell',
          clusterId: 'cluster-b',
          status: 'open',
          startedAt: '2026-05-18T00:00:00Z',
        },
        {
          id: 'drain-1',
          type: 'drain',
          clusterId: 'cluster-a',
          status: 'running',
          startedAt: '2026-05-18T00:00:00Z',
        },
      ],
      shellSessions: [
        shellSession,
        { ...shellSession, sessionId: 'shell-b', clusterId: 'cluster-b' },
        { ...shellSession, sessionId: 'ghost-shell', clusterId: 'cluster-a' },
      ],
      portForwardSessions: [],
    };

    const rows = selectRuntimeOperationRows(state, 'cluster-a');

    expect(rows.shellSessions.map((session) => session.sessionId)).toEqual(['shell-1']);
  });
});
