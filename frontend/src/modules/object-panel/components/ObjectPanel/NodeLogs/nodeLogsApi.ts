import type { types } from '@core/backend-api/models';
import { clusterReadScope } from '@core/refresh/clusterScope';
import {
  type DataRequestReason,
  readNodeLogDiscovery,
  readNodeLogs,
  requestData,
} from '@/core/data-access';

export interface NodeLogSource {
  id: string;
  label: string;
  kind: 'journal' | 'path' | 'service';
  path: string;
}

export interface NodeLogDiscoveryResponse {
  supported: boolean;
  sources: NodeLogSource[];
  reason?: string;
}

export interface NodeLogFetchRequest {
  sourcePath: string;
  sinceTime?: string;
  tailBytes?: number;
}

export interface NodeLogFetchResponse {
  content?: string;
  source: NodeLogSource;
  sourcePath?: string;
  truncated?: boolean;
}

export interface NodeLogFetchResult {
  status: 'executed' | 'blocked';
  data?: NodeLogFetchResponse;
  blockedReason?: string;
}

const nodeLogDiscoveryCache = new Map<string, NodeLogDiscoveryResponse>();
const nodeLogDiscoveryInflight = new Map<string, Promise<NodeLogDiscoveryResponse>>();

// Node log reads always target a core/v1 Node.
const nodeReadTarget = (clusterId: string, nodeName: string) => ({
  clusterId,
  group: '',
  version: 'v1',
  kind: 'Node',
  name: nodeName,
});

const getNodeLogDiscoveryKey = (clusterId: string, nodeName: string): string =>
  `${clusterId}::${nodeName}`;

const normalizeNodeLogKind = (kind: unknown): NodeLogSource['kind'] =>
  kind === 'journal' || kind === 'path' || kind === 'service' ? kind : 'path';

const cloneNodeLogSource = (source: Partial<NodeLogSource>): NodeLogSource => ({
  id: source.id ?? source.path ?? '',
  label: source.label ?? source.path ?? '',
  kind: normalizeNodeLogKind(source.kind),
  path: source.path ?? '',
});

const cloneNodeLogDiscoveryResponse = (response: {
  supported?: boolean;
  reason?: string;
  sources?: Array<Partial<NodeLogSource>>;
}): NodeLogDiscoveryResponse => ({
  supported: Boolean(response.supported),
  reason: response.reason,
  sources: Array.isArray(response.sources) ? response.sources.map(cloneNodeLogSource) : [],
});

export const getCachedNodeLogDiscovery = (
  clusterId: string,
  nodeName: string
): NodeLogDiscoveryResponse | null => {
  const cached = nodeLogDiscoveryCache.get(getNodeLogDiscoveryKey(clusterId, nodeName));
  return cached ? cloneNodeLogDiscoveryResponse(cached) : null;
};

export const discoverNodeLogs = async (
  clusterId: string,
  nodeName: string,
  reason: DataRequestReason = 'startup'
): Promise<NodeLogDiscoveryResponse> => {
  const cacheKey = getNodeLogDiscoveryKey(clusterId, nodeName);
  const cached = nodeLogDiscoveryCache.get(cacheKey);
  if (cached) {
    return cloneNodeLogDiscoveryResponse(cached);
  }

  const inflight = nodeLogDiscoveryInflight.get(cacheKey);
  if (inflight) {
    return inflight.then(cloneNodeLogDiscoveryResponse);
  }

  const request = requestData({
    resource: 'node-log-discovery',
    reason,
    adapter: 'rpc-read',
    label: 'Node Log Discovery',
    scope: clusterReadScope(clusterId, `node:${nodeName}`),
    read: () => readNodeLogDiscovery(nodeReadTarget(clusterId, nodeName)),
  })
    .then((result) => {
      if (result.status === 'blocked') {
        return {
          supported: false,
          sources: [],
          reason: 'Cluster data refresh is paused',
        } satisfies NodeLogDiscoveryResponse;
      }
      const normalized = cloneNodeLogDiscoveryResponse(
        (result.data as unknown as Partial<NodeLogDiscoveryResponse> | undefined) ?? {
          supported: false,
        }
      );
      nodeLogDiscoveryCache.set(cacheKey, normalized);
      return normalized;
    })
    .finally(() => {
      nodeLogDiscoveryInflight.delete(cacheKey);
    });

  nodeLogDiscoveryInflight.set(cacheKey, request);
  return request.then(cloneNodeLogDiscoveryResponse);
};

export const fetchNodeLogs = async (
  clusterId: string,
  nodeName: string,
  request: NodeLogFetchRequest,
  reason: DataRequestReason = 'user'
): Promise<NodeLogFetchResult> => {
  const result = await requestData({
    resource: 'node-logs',
    reason,
    adapter: 'rpc-read',
    label: 'Node Logs',
    scope: clusterReadScope(clusterId, `node:${nodeName}:${request.sourcePath}`),
    read: () =>
      readNodeLogs(nodeReadTarget(clusterId, nodeName), request as types.NodeLogFetchRequest),
  });

  if (result.status === 'blocked') {
    return {
      status: 'blocked',
      blockedReason: result.blockedReason,
    };
  }

  return {
    status: 'executed',
    data: result.data as NodeLogFetchResponse,
  };
};

/** Test helper to clear discovered node log sources between runs. */
export const resetNodeLogDiscoveryCacheForTesting = (): void => {
  nodeLogDiscoveryCache.clear();
  nodeLogDiscoveryInflight.clear();
};
