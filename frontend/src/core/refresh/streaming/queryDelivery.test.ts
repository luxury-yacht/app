import { afterEach, describe, expect, it, vi } from 'vitest';
import { snapshotResponse } from '@/test-utils/appState/transport';
import { ResourceStreamManager } from './resourceStreamManager';

const sent: Record<string, unknown>[] = [];
const socket = {
  OPEN: 1,
  readyState: 1,
  send: (message: Record<string, unknown>) => sent.push(message),
  close: vi.fn(),
  onopen: () => undefined,
  onmessage: (_e: { data: unknown }) => undefined,
  onclose: () => undefined,
};
const domain = 'nodes';
const scope = 'alpha|?limit=10';
afterEach(() => {
  vi.unstubAllGlobals();
  vi.useRealTimers();
  sent.length = 0;
});
describe('versioned query transport', () => {
  it('receives a full page, rejects stale sequences and cannot publish into a remounted page', async () => {
    vi.useFakeTimers();
    vi.stubGlobal('__wailsJSONStreamFactory', () => socket);
    const client = new ResourceStreamManager();
    const receive = vi.fn();
    client.onResult(receive);
    client.start(domain, scope);
    socket.onopen();
    expect(sent).toHaveLength(1);
    const first = sent[0];
    expect(first).toMatchObject({ type: 'WATCH', domain, scope, clusterId: 'alpha' });
    const payload = { nodes: [] };
    const result = await snapshotResponse({ domain, scope, version: 4, payload }).json();
    const send = (extra: Record<string, unknown>) =>
      socket.onmessage({ data: { ...first, type: 'RESULT', sequence: '2', result, ...extra } });
    send({ clusterId: 'beta' });
    send({ scope: 'alpha|?limit=11' });
    expect(receive).not.toHaveBeenCalled();
    send({});
    send({ sequence: '1' });
    send({});
    expect(receive).toHaveBeenCalledTimes(1);
    expect(receive).toHaveBeenCalledWith(domain, scope, { snapshot: result });
    client.stop(domain, scope);
    client.start(domain, scope);
    socket.onopen();
    send({ sequence: '4' });
    expect(receive).toHaveBeenCalledTimes(1);
    expect(sent[sent.length - 1]?.queryId).not.toBe(first.queryId);
    client.stop(domain, scope);
  });
});
