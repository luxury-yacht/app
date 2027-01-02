import { execFile } from 'node:child_process';
import { mkdtemp, readFile, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { promisify } from 'node:util';
import { beforeAll, expect, it, vi } from 'vitest';
import type { panelwindow } from '@/core/backend-api/models';
import {
  acquireRefreshDomainLease,
  releaseRefreshDomainLease,
} from '@/core/data-access/dataAccess';
import { workspaceViews } from '@/core/navigation/workspaceViews';
import { attachWorkspaceCheckpoint } from '@/core/panel-windows/workspaceCheckpoint';
import {
  flushRefreshWork,
  installAppStateHarness,
  markClusterReady,
  setAutoRefresh,
} from '@/test-utils/appState/harness';
import { testScope } from '@/test-utils/refreshScope';
import { getScopedDomainState } from './store';
import type { ResourceStreamClientMessage } from './streaming/resourceStreamConnection';
import type { ResourceStreamServerMessage } from './types';

const app = installAppStateHarness({ streams: 'manual' });

type Scenario = {
  clusterIds: [string, string];
  initial: ResourceStreamServerMessage[];
  late: ResourceStreamServerMessage[];
  replacement: ResourceStreamServerMessage[];
  revision: number;
  descriptor: panelwindow.WorkspaceDescriptor;
};

// Run the real engine and named stream against two isolated Kubernetes API
// trackers. Regenerate the wire data from this checkout on every execution.
async function scenario(): Promise<Scenario> {
  const directory = await mkdtemp(join(tmpdir(), 'ly-renderer-'));
  const path = join(directory, 'scenario.json');
  try {
    await promisify(execFile)(
      'go',
      ['test', './backend', '-run', '^TestHeadlessWorkspaceScenario$', '-count=1'],
      {
        cwd: resolve(process.cwd(), '..'),
        env: { ...process.env, LY_SCENARIO_OUTPUT: path },
      }
    );
    return JSON.parse(await readFile(path, 'utf8')) as Scenario;
  } finally {
    await rm(directory, { recursive: true, force: true });
  }
}

function installSocket() {
  const sent: ResourceStreamClientMessage[] = [];
  const socket = {
    OPEN: 1,
    readyState: 1,
    send: (message: ResourceStreamClientMessage) => sent.push(message),
    close: vi.fn(),
    onopen: vi.fn<() => void>(),
    onmessage: vi.fn<(event: { data: unknown }) => void>(),
  };
  vi.stubGlobal('__wailsJSONStreamFactory', () => {
    queueMicrotask(() => socket.onopen());
    return socket;
  });
  return {
    watch: () => sent.filter((msg) => msg.type === 'WATCH').pop(),
    deliver: async (messages: ResourceStreamServerMessage[]) => {
      for (const data of messages) {
        socket.onmessage({ data });
      }
      await flushRefreshWork();
    },
  };
}

let trace: Scenario;
beforeAll(async () => {
  trace = await scenario();
}, 300_000);

it('restores a reopened namespace from the engine and keeps its route and rows when the retired query arrives late', async () => {
  const [id, peer] = trace.clusterIds;
  const socket = installSocket();
  const lease = { domain: 'namespaces', scope: testScope(id) } as const;
  const rows = () =>
    getScopedDomainState('namespaces', lease.scope)
      .data?.namespaces?.map(({ ref }) => ref.name)
      .sort();
  const watch = async (messages: ResourceStreamServerMessage[]) => {
    acquireRefreshDomainLease(lease);
    await flushRefreshWork();
    expect(socket.watch()).toMatchObject({
      ...lease,
      clusterId: id,
      queryId: messages[0]?.queryId,
    });
    await socket.deliver(messages);
  };
  let dispose: (() => void) | undefined;
  try {
    setAutoRefresh(true);
    markClusterReady(id);
    await watch(trace.initial);
    expect(rows()).toEqual(['default']);
    releaseRefreshDomainLease(lease);
    await flushRefreshWork();
    dispose = await attachWorkspaceCheckpoint(trace.descriptor, 2);
    expect(trace.descriptor.state?.revision).toBe(trace.revision);
    const restored = workspaceViews.getSnapshot();
    expect(restored.activeClusterId).toBe(id);
    const selection = restored.clusters.get(id)?.namespace;
    expect(selection).toBe('current-only');
    await watch(trace.replacement);
    expect(rows()).toEqual([selection, 'default']);
    await socket.deliver(trace.late);
    expect(rows()).toEqual([selection, 'default']);
    expect(getScopedDomainState('namespaces', testScope(peer)).data).toBeNull();
    expect(app.snapshots.reads('namespaces')).toHaveLength(0);
  } finally {
    releaseRefreshDomainLease(lease);
    dispose?.();
    vi.unstubAllGlobals();
  }
});
