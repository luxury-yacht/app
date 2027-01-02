/**
 * frontend/src/core/capabilities/permissionStore.ts
 *
 * Core permission store backed by the QueryPermissions Wails endpoint.
 * Stores permission results from QueryPermissions.
 * Manages periodic refresh, diagnostics, and event bus integration.
 */

import { isClusterOperationalState } from '@/core/contexts/clusterLifecycleState';
import { eventBus, type UnsubscribeFn } from '@/core/events';
import { getPreference, subscribePreference } from '@/core/settings/appPreferences';
import { resolveBuiltinGroupVersion } from '@/shared/constants/builtinGroupVersions';
import { PERMISSION_FEATURES, type PermissionFeatureKey } from './permissionFeatures';
import {
  type QueryPayloadItem,
  type QueryResponseResult,
  queryPermissions,
} from './permissionRead';
import {
  ALL_NAMESPACE_PERMISSIONS,
  CLUSTER_PERMISSIONS,
  type PermissionSpecList,
} from './permissionSpecs';
import type {
  PermissionEntry,
  PermissionMap,
  PermissionQueryDiagnostics,
  PermissionSpec,
  PermissionStatus,
} from './permissionTypes';
import {
  getPermissionResultErrorMessage,
  isTransientPermissionResultError,
} from './transientPermissionErrors';

/**
 * Resolve GVK for a permission lookup. When the caller supplied explicit
 * group/version they win (CRD callers must pass explicit values so two
 * CRDs sharing a Kind don't collide). Otherwise fall back to the
 * builtin lookup table so the spec-emit path and the lookup path agree
 * on the same key for built-in kinds without every caller having to
 * spell out group/version. See  and
 * frontend/src/shared/constants/builtinGroupVersions.ts.
 */
const resolvePermissionGVK = (
  resourceKind: string,
  group?: string | null,
  version?: string | null
): { group: string; version: string } => {
  const g = (group ?? '').trim();
  const ver = (version ?? '').trim();
  if (ver) {
    // Caller supplied a version — honour it verbatim (including empty
    // group for core/v1 resources). Required for CRDs and any caller
    // that wants to disambiguate a colliding Kind.
    return { group: g, version: ver };
  }
  const builtin = resolveBuiltinGroupVersion(resourceKind);
  if (builtin.version) {
    return { group: builtin.group ?? '', version: builtin.version };
  }
  return { group: g, version: ver };
};

// ---------------------------------------------------------------------------
// Permission key (must match the existing format from bootstrap.ts)
// ---------------------------------------------------------------------------

/**
 * Builds the canonical permission key. Format:
 *   `${clusterId}|${group}/${version}|${resourceKind}|${verb}|${namespace_or_'cluster'}|${subresource_or_''}`
 * Cluster IDs and group/version retain their exact case.
 * Group/version segment is included so two CRDs sharing a Kind get
 * distinct keys and don't silently clobber each other in the permission
 * cache. Null namespace becomes literal string 'cluster'. Empty
 * subresource becomes ''.
 */
export const getPermissionKey = (
  resourceKind: string,
  verb: string,
  namespace?: string | null,
  subresource?: string | null,
  clusterId?: string | null,
  group?: string | null,
  version?: string | null
): string => {
  const cid = clusterId || currentClusterId || '';
  // Auto-resolve built-in GVK when the caller didn't specify one, so
  // the key shape matches on both the spec-emit path (buildBatch) and
  // the lookup path (useUserPermission, getUserPermission) without
  // every caller having to pass `resolveBuiltinGroupVersion(kind)`
  // explicitly. CRD callers still win when they supply group/version.
  const { group: g, version: ver } = resolvePermissionGVK(resourceKind, group, version);
  const rk = resourceKind.toLowerCase();
  const v = verb.toLowerCase();
  const ns = namespace ? namespace.toLowerCase() : 'cluster';
  const sub = subresource ? subresource.toLowerCase() : '';
  return `${cid}|${g}/${ver}|${rk}|${v}|${ns}|${sub}`;
};

// ---------------------------------------------------------------------------
// Module state
// ---------------------------------------------------------------------------

type Listener = () => void;

// The pending object owns its response. Closing and reopening a cluster can
// issue the same key again before an earlier response arrives.
interface PendingQuery {
  clusterId: string;
  statuses: PermissionStatus[];
  outdated?: boolean;
}

export interface NamespacePermissionTarget {
  namespace: string;
  clusterId: string | null;
}

let currentClusterId = '';
const namespaceRefreshTimers = new Map<ReturnType<typeof setTimeout>, string>();

const permissionResults: PermissionMap = new Map();
let permissionMap: PermissionMap = new Map();
const permissionListeners = new Set<Listener>();
let permissionNotifyScheduled = false;
let permissionNotifyHandle: number | null = null;

const diagnosticsMap = new Map<string, PermissionQueryDiagnostics>();
let diagnosticsSnapshot: PermissionQueryDiagnostics[] = [];
let diagnosticsDirty = true;
const diagnosticsListeners = new Set<Listener>();
let diagnosticsNotifyScheduled = false;
let diagnosticsNotifyHandle: number | null = null;

const inFlightQueries = new Map<string, PendingQuery>();

// A failed review remains eligible for periodic refresh but has no fresh answer.
const lastQueryTimestamps = new Map<string, number | null>();
const namespaceQueryMetadata = new Map<
  string,
  {
    clusterId: string;
    namespace: string;
    specLists: PermissionSpecList[];
  }
>();
let refreshTimerId: ReturnType<typeof setInterval> | null = null;

let unsubChanging: UnsubscribeFn | null = null;
let unsubChanged: UnsubscribeFn | null = null;
let unsubSelectionChanged: UnsubscribeFn | null = null;
let unsubClusterLifecycle: UnsubscribeFn | null = null;
let unsubPermissionsChanged: UnsubscribeFn | null = null;
let unsubAutoRefresh: UnsubscribeFn | null = null;
let unsubClusterPruned: UnsubscribeFn | null = null;
const deferredClusters = new Set<string>();

// ---------------------------------------------------------------------------
// PermissionStatus builder
// ---------------------------------------------------------------------------

/**
 * Builds a PermissionStatus from a materialized PermissionEntry.
 * source "error" maps to entry.status 'error' with error populated;
 * all other sources map to 'ready'.
 */
const makePermissionStatus = (key: string, entry: PermissionEntry): PermissionStatus => {
  const isError = entry.source === 'error';
  return {
    id: key,
    allowed: entry.allowed,
    pending: false,
    reason: entry.reason,
    error: isError ? entry.reason : null,
    source: entry.source as PermissionStatus['source'],
    descriptor: { ...entry.descriptor },
    feature: entry.feature ?? undefined,
    entry: {
      status: isError ? 'error' : 'ready',
    },
  };
};

/**
 * Builds a loading PermissionStatus for an in-flight query.
 */
const makePendingStatus = (
  key: string,
  descriptor: PermissionEntry['descriptor'],
  feature: PermissionFeatureKey | null
): PermissionStatus => ({
  id: key,
  allowed: false,
  pending: true,
  reason: null,
  error: null,
  source: null,
  descriptor: { ...descriptor },
  feature: feature ?? undefined,
  entry: { status: 'loading' },
});

// ---------------------------------------------------------------------------
// Permission map rebuild
// ---------------------------------------------------------------------------

/**
 * Rebuilds the public PermissionMap from materialized results and pending specs.
 */
const rebuildPermissionMap = (): void => {
  const newMap = new Map(permissionResults);
  for (const { statuses } of inFlightQueries.values()) {
    for (const status of statuses) {
      if (!newMap.has(status.id)) {
        newMap.set(status.id, status);
      }
    }
  }
  permissionMap = newMap;
};

/**
 * Rebuilds the permission map and fires listeners.
 */
const flushPermissionListeners = (): void => {
  permissionNotifyScheduled = false;
  permissionNotifyHandle = null;
  for (const listener of permissionListeners) {
    listener();
  }
};

const schedulePermissionNotify = (): void => {
  if (permissionNotifyScheduled) {
    return;
  }
  permissionNotifyScheduled = true;
  // Deliver external-store notifications in a later task, not the current
  // render/commit turn. rAF was still too eager here and could trip React's
  // nested-update guard in large sessions with several permission subscribers.
  permissionNotifyHandle = setTimeout(() => {
    flushPermissionListeners();
  }, 0) as unknown as number;
};

const notify = (): void => {
  rebuildPermissionMap();
  schedulePermissionNotify();
};

// ---------------------------------------------------------------------------
// QueryPermissions integration
// ---------------------------------------------------------------------------

interface QueryBatchItem extends QueryPayloadItem {
  group: string;
  version: string;
  feature: PermissionFeatureKey;
}

interface NamespaceQueryTarget {
  requestKey: string;
  diagnosticsKey: string;
  clusterId: string;
  namespace: string;
  specLists: PermissionSpecList[];
  batch: QueryBatchItem[];
  pending: PendingQuery;
  startedAt: number;
}

const MAX_PERMISSION_QUERY_ITEMS = 5000;

const getSpecListsRequestKeySegment = (specLists: PermissionSpecList[]): string =>
  specLists
    .map(
      (list) =>
        `${list.feature}:${list.specs
          .map(
            (spec) =>
              `${spec.group ?? ''}/${spec.version ?? ''}/${spec.kind}:${spec.verb}:${
                spec.subresource ?? ''
              }`
          )
          .join(',')}`
    )
    .join('|') || 'empty';

const buildNamespaceRequestKey = (
  clusterId: string,
  namespace: string,
  specLists: PermissionSpecList[]
): string =>
  `${clusterId}|${namespace.toLowerCase()}|specs:${getSpecListsRequestKeySegment(specLists)}`;

const splitNamespaceTargets = (targets: NamespaceQueryTarget[]): NamespaceQueryTarget[][] => {
  const chunks: NamespaceQueryTarget[][] = [];
  let current: NamespaceQueryTarget[] = [];
  let currentSize = 0;

  for (const target of targets) {
    if (current.length > 0 && currentSize + target.batch.length > MAX_PERMISSION_QUERY_ITEMS) {
      chunks.push(current);
      current = [];
      currentSize = 0;
    }

    current.push(target);
    currentSize += target.batch.length;
  }

  if (current.length > 0) {
    chunks.push(current);
  }

  return chunks;
};

/**
 * Expands permission spec lists into individual query batch items.
 * The stable feature key is carried from the list onto each item. Specs
 * for built-in kinds typically leave group/version undefined; CRD specs
 * (or lazy queryKindPermissions calls) populate them so the backend can
 * disambiguate colliding kinds.
 */
const buildBatch = (
  specLists: PermissionSpecList[],
  namespace: string | null,
  clusterId: string
): QueryBatchItem[] => {
  const items: QueryBatchItem[] = [];
  for (const list of specLists) {
    for (const spec of list.specs) {
      // Resolve GVK at batch-build time so the backend receives a
      // non-empty apiVersion (resource_gateway_permissions.go now rejects queries
      // with missing Version). Built-in kinds fall through to
      // resolveBuiltinGroupVersion; CRD specs supply explicit
      // group/version.
      const { group, version } = resolvePermissionGVK(spec.kind, spec.group, spec.version);
      const key = getPermissionKey(
        spec.kind,
        spec.verb,
        namespace,
        spec.subresource ?? null,
        clusterId,
        group,
        version
      );
      items.push({
        id: key,
        clusterId,
        group,
        version,
        resourceKind: spec.kind,
        verb: spec.verb,
        namespace: namespace ?? '',
        subresource: spec.subresource ?? '',
        name: '',
        feature: list.feature,
      });
    }
  }
  return items;
};

const permissionDescriptor = (
  item: QueryPayloadItem | QueryResponseResult
): PermissionEntry['descriptor'] => ({
  clusterId: item.clusterId,
  group: item.group ?? null,
  version: item.version || null,
  resourceKind: item.resourceKind,
  verb: item.verb,
  namespace: item.namespace || null,
  subresource: item.subresource || null,
});

const recordPermissionResult = (
  result: QueryResponseResult,
  feature: PermissionFeatureKey | undefined
): void => {
  permissionResults.set(
    result.id,
    makePermissionStatus(result.id, {
      allowed: result.allowed,
      source: result.source || 'error',
      reason: result.reason || result.error || null,
      descriptor: permissionDescriptor(result),
      feature,
    })
  );
};

const applyResults = (results: QueryResponseResult[], batchItems: QueryBatchItem[]): void => {
  const featureByKey = new Map(batchItems.map((item) => [item.id, item.feature]));
  for (const result of results) {
    recordPermissionResult(result, featureByKey.get(result.id));
  }
};

const toPermissionSpec = (item: QueryBatchItem): PermissionSpec => ({
  kind: item.resourceKind,
  verb: item.verb,
  subresource: item.subresource || undefined,
  group: item.group,
  version: item.version || undefined,
});

const pendingBatch = (clusterId: string, batch: QueryBatchItem[]): PendingQuery => ({
  clusterId,
  statuses: batch.map((item) =>
    makePendingStatus(item.id, permissionDescriptor(item), item.feature)
  ),
});

const isRecentQuery = (requestKey: string): boolean => {
  const lastQuery = lastQueryTimestamps.get(requestKey);
  return typeof lastQuery === 'number' && Date.now() - lastQuery < PERMISSION_REFRESH_INTERVAL_MS;
};

const buildNamespaceQueryTarget = (
  target: NamespacePermissionTarget,
  specLists: PermissionSpecList[],
  force: boolean,
  seen: Set<string>
): NamespaceQueryTarget | null => {
  const namespace = target.namespace.trim();
  const clusterId = (target.clusterId || currentClusterId).trim();
  if (!clusterId || !namespace) {
    return null;
  }

  const requestKey = buildNamespaceRequestKey(clusterId, namespace, specLists);
  if (seen.has(requestKey) || inFlightQueries.has(requestKey)) {
    return null;
  }
  seen.add(requestKey);
  if (!force && isRecentQuery(requestKey)) {
    return null;
  }

  const batch = buildBatch(specLists, namespace, clusterId);
  if (batch.length === 0) {
    return null;
  }

  return {
    requestKey,
    diagnosticsKey: `${clusterId}|${namespace.toLowerCase()}`,
    clusterId,
    namespace,
    specLists,
    batch,
    pending: pendingBatch(clusterId, batch),
    startedAt: Date.now(),
  };
};

const prepareNamespaceQueryTargets = (
  targets: NamespacePermissionTarget[],
  specLists: PermissionSpecList[],
  force: boolean
): NamespaceQueryTarget[] => {
  const seen = new Set<string>();
  const prepared: NamespaceQueryTarget[] = [];
  for (const target of targets) {
    const queryTarget = buildNamespaceQueryTarget(target, specLists, force, seen);
    if (queryTarget) {
      prepared.push(queryTarget);
    }
  }
  return prepared;
};

const beginNamespaceQuery = (target: NamespaceQueryTarget): void => {
  inFlightQueries.set(target.requestKey, target.pending);
  beginQueryDiagnostics(
    target.diagnosticsKey,
    target.clusterId,
    target.namespace,
    'ssrr',
    target.batch.map(toPermissionSpec),
    target.batch.length
  );
};

const toQueryPayloadItem = (item: QueryBatchItem): QueryPayloadItem => ({
  id: item.id,
  clusterId: item.clusterId,
  group: item.group,
  version: item.version || undefined,
  resourceKind: item.resourceKind,
  verb: item.verb,
  namespace: item.namespace,
  subresource: item.subresource,
  name: item.name,
});

const completeTransientNamespaceQuery = (
  target: NamespaceQueryTarget,
  error: QueryResponseResult
): void => {
  completeQueryDiagnostics({
    queryKey: target.diagnosticsKey,
    success: false,
    errorMessage: getPermissionResultErrorMessage(error),
    startTime: target.startedAt,
    completedCheckCount: target.batch.length,
  });
};

const completeSuccessfulQuery = (
  queryKey: string,
  startTime: number,
  response: Awaited<ReturnType<typeof queryPermissions>>,
  completedCheckCount?: number
): void => {
  const diagnostics = response.diagnostics?.find((item) => item.key === queryKey);
  completeQueryDiagnostics({
    queryKey,
    success: true,
    errorMessage: null,
    startTime,
    ssarFallbackCount: diagnostics?.ssarFallbackCount,
    ssrrRuleCount: diagnostics?.ssrrRuleCount,
    ssrrIncomplete: diagnostics?.ssrrIncomplete,
    method: diagnostics?.method as 'ssrr' | 'ssar' | undefined,
    completedCheckCount,
  });
};

const applyNamespaceQueryResponse = (
  chunk: NamespaceQueryTarget[],
  response: Awaited<ReturnType<typeof queryPermissions>>,
  transientTargets: Set<NamespaceQueryTarget>
): void => {
  const resultsById = new Map(response.results.map((result) => [result.id, result]));
  for (const target of chunk) {
    const targetResults = target.batch
      .map((item) => resultsById.get(item.id))
      .filter((result): result is QueryResponseResult => Boolean(result));
    const transientError = targetResults.find(isTransientPermissionResultError);
    if (transientError) {
      transientTargets.add(target);
      completeTransientNamespaceQuery(target, transientError);
      continue;
    }
    if (!target.pending.outdated) {
      applyResults(targetResults, target.batch);
    }
    completeSuccessfulQuery(target.diagnosticsKey, target.startedAt, response, target.batch.length);
  }
};

const recordQueryError = (item: QueryBatchItem, reason: string): void => {
  permissionResults.set(
    item.id,
    makePermissionStatus(item.id, {
      allowed: false,
      source: 'error',
      reason,
      descriptor: permissionDescriptor(item),
      feature: item.feature,
    })
  );
};

const applyNamespaceQueryFailure = (chunk: NamespaceQueryTarget[], error: unknown): void => {
  const reason = String(error);
  for (const target of chunk) {
    if (!target.pending.outdated) {
      target.batch.forEach((item) => {
        recordQueryError(item, reason);
      });
    }
    completeQueryDiagnostics({
      queryKey: target.diagnosticsKey,
      success: false,
      errorMessage: reason,
      startTime: target.startedAt,
      completedCheckCount: target.batch.length,
    });
  }
};

const finalizeNamespaceQuery = (
  target: NamespaceQueryTarget,
  transientTargets: Set<NamespaceQueryTarget>
): void => {
  inFlightQueries.delete(target.requestKey);
  // The metadata records the interest so cluster-ready can replay it. The
  // timestamp represents freshness and is valid only for definitive answers.
  recordNamespaceQueryMetadata(target);
  if (target.pending.outdated) {
    void queryNamespacesPermissions([target], { force: true, specLists: target.specLists });
  } else if (!transientTargets.has(target)) {
    recordQueryTimestamp(target.requestKey);
  }
};

const queryNamespaceChunk = async (chunk: NamespaceQueryTarget[]): Promise<void> => {
  const payload = chunk.flatMap((target) => target.batch).map(toQueryPayloadItem);
  const transientTargets = new Set<NamespaceQueryTarget>();
  const currentTargets = () =>
    chunk.filter((target) => inFlightQueries.get(target.requestKey) === target.pending);
  try {
    const response = await queryPermissions(payload);
    applyNamespaceQueryResponse(currentTargets(), response, transientTargets);
  } catch (error) {
    applyNamespaceQueryFailure(currentTargets(), error);
  } finally {
    for (const target of currentTargets()) {
      finalizeNamespaceQuery(target, transientTargets);
    }
  }
};

/**
 * Query permissions for many namespaces. The request key includes the
 * requested spec list set, so a Pods-only discovery pass does not suppress
 * a later Workloads discovery pass for the same namespace.
 */
export const queryNamespacesPermissions = async (
  targets: NamespacePermissionTarget[],
  options?: { force?: boolean; specLists?: PermissionSpecList[] }
): Promise<void> => {
  const specLists = options?.specLists ?? ALL_NAMESPACE_PERMISSIONS;
  if (targets.length === 0 || specLists.length === 0) {
    return;
  }

  const queryTargets = prepareNamespaceQueryTargets(targets, specLists, options?.force === true);

  if (queryTargets.length === 0) {
    return;
  }

  // A paused bootstrap is not an answer. Remember the scope for resume
  // without displacing grants or suppressing a menu's on-demand checks.
  if (!getPreference('autoRefreshEnabled')) {
    for (const target of queryTargets) {
      recordNamespaceQueryMetadata(target);
      deferredClusters.add(target.clusterId);
    }
    return;
  }

  queryTargets.forEach(beginNamespaceQuery);
  notify();

  await Promise.all(splitNamespaceTargets(queryTargets).map(queryNamespaceChunk));

  notify();
};

/**
 * Query permissions for a namespace's full spec set.
 * Called from NamespaceContext, NsResourcesContext, and ObjectPanel.
 */
export const queryNamespacePermissions = (
  namespace: string,
  clusterId: string | null,
  options?: { force?: boolean }
): void => {
  void queryNamespacesPermissions([{ namespace, clusterId }], options);
};

/**
 * Query cluster-scoped permissions (routed to SSAR by backend).
 * Called on cluster connect. CLUSTER_PERMISSIONS is already a
 * PermissionSpecList[] so it's passed directly to buildBatch.
 */
export const queryClusterPermissions = (clusterId: string): void => {
  if (!clusterId) {
    return;
  }
  if (!getPreference('autoRefreshEnabled')) {
    deferredClusters.add(clusterId);
    return;
  }

  const queryKey = clusterQueryKey(clusterId);
  if (askedRecently(queryKey)) {
    return;
  }

  const batch = buildBatch(CLUSTER_PERMISSIONS, null, clusterId);
  if (batch.length === 0) {
    return;
  }

  const pending = pendingBatch(clusterId, batch);
  inFlightQueries.set(queryKey, pending);
  notify();

  const startTime = Date.now();
  // Cluster-scoped always routes to SSAR.
  beginQueryDiagnostics(
    queryKey,
    clusterId,
    null,
    'ssar',
    batch.map(toPermissionSpec),
    batch.length
  );

  const payload = batch.map(toQueryPayloadItem);

  let complete = false;
  const current = () => inFlightQueries.get(queryKey) === pending;
  queryPermissions(payload)
    .then((response) => {
      if (!current()) {
        return;
      }
      const transientError = response.results.find(isTransientPermissionResultError);
      if (transientError) {
        completeQueryDiagnostics({
          queryKey,
          success: false,
          errorMessage: getPermissionResultErrorMessage(transientError),
          startTime,
        });
        return;
      }

      if (!pending.outdated) {
        complete = hasCompleteAnswers(batch, response.results);
        applyResults(response.results, batch);
      }
      completeSuccessfulQuery(queryKey, startTime, response);
    })
    .catch((err) => {
      if (!current()) {
        return;
      }
      const queryError = String(err);
      for (const item of pending.outdated ? [] : batch) {
        recordQueryError(item, queryError);
      }
      completeQueryDiagnostics({ queryKey, success: false, errorMessage: queryError, startTime });
    })
    .finally(() => {
      if (!current()) {
        return;
      }
      inFlightQueries.delete(queryKey);
      lastQueryTimestamps.set(queryKey, complete && !pending.outdated ? Date.now() : null);
      notify();
      if (pending.outdated) {
        queryClusterPermissions(clusterId);
      }
    });
};

/** One permission check an object's action needs. */
export interface PermissionCheck {
  clusterId: string;
  resourceKind: string;
  verb: string;
  namespace?: string | null;
  subresource?: string | null;
  // Required for custom kinds: two kinds can share a name across API groups.
  group?: string | null;
  version?: string | null;
}

interface PendingCheck {
  queryKey: string;
  payload: QueryPayloadItem;
  pending: PendingQuery;
}

// A check with its cluster, API group/version, and key resolved; null when it
// names no cluster or kind.
const normalizeCheck = (check: PermissionCheck) => {
  const clusterId = check.clusterId || currentClusterId;
  if (!clusterId || !check.resourceKind) {
    return null;
  }
  const { group, version } = resolvePermissionGVK(check.resourceKind, check.group, check.version);
  const namespace = check.namespace || null;
  const subresource = check.subresource || null;
  return {
    id: getPermissionKey(
      check.resourceKind,
      check.verb,
      namespace,
      subresource,
      clusterId,
      group,
      version
    ),
    clusterId,
    resourceKind: check.resourceKind,
    verb: check.verb,
    group,
    version,
    namespace,
    subresource,
  };
};

const CHECK_QUERY_PREFIX = 'check:';

// Forgets one check, so that the next menu or toolbar that needs it asks again.
const forgetPermissionCheck = (queryKey: string): void => {
  lastQueryTimestamps.delete(queryKey);
  permissionResults.delete(queryKey.slice(CHECK_QUERY_PREFIX.length));
};

const clusterQueryKey = (clusterId: string) => `${clusterId}|__cluster__`;

const hasCompleteAnswers = (batch: QueryBatchItem[], results: QueryResponseResult[]): boolean => {
  const answered = new Set(
    results
      .filter((result) => result.source && result.source !== 'error' && !result.error)
      .map((result) => result.id)
  );
  return batch.every((item) => answered.has(item.id));
};

const askedRecently = (queryKey: string): boolean =>
  inFlightQueries.has(queryKey) || isRecentQuery(queryKey);

// A check the map should learn, unless it is already in flight or was asked
// within the refresh interval.
const pendingCheckFor = (check: PermissionCheck): PendingCheck | null => {
  const normalized = normalizeCheck(check);
  const queryKey = normalized ? `${CHECK_QUERY_PREFIX}${normalized.id}` : '';
  if (!normalized || askedRecently(queryKey)) {
    return null;
  }
  const { id, clusterId, resourceKind, verb, group, namespace, subresource } = normalized;
  const version = normalized.version || undefined;
  const payload = {
    id,
    clusterId,
    group,
    version,
    resourceKind,
    verb,
    namespace: namespace ?? '',
    subresource: subresource ?? '',
    name: '',
  };
  return {
    queryKey,
    payload,
    pending: {
      clusterId,
      statuses: [
        makePendingStatus(id, permissionDescriptor(payload), PERMISSION_FEATURES.objectActions),
      ],
    },
  };
};

/**
 * Asks the cluster for the given checks the permission map does not hold yet,
 * in one batch. Each check shows as pending at once, and is not asked again
 * while in flight or within the refresh interval. Object actions use it so
 * every action a menu offers is checked, whatever kind or namespace the object
 * has.
 */
export const queryPermissionChecks = (checks: readonly PermissionCheck[]): void => {
  const byKey = new Map<string, PendingCheck>();
  for (const check of checks) {
    const pendingCheck = pendingCheckFor(check);
    if (pendingCheck) {
      byKey.set(pendingCheck.queryKey, pendingCheck);
    }
  }
  const batch = [...byKey.values()];
  if (batch.length === 0) {
    return;
  }
  for (const { queryKey, pending } of batch) {
    inFlightQueries.set(queryKey, pending);
  }
  notify();

  queryPermissions(
    batch.map(({ payload }) => payload),
    'foreground'
  )
    .then((response) => {
      for (const result of response.results) {
        const queryKey = `${CHECK_QUERY_PREFIX}${result.id}`;
        const pending = byKey.get(queryKey)?.pending;
        if (
          pending &&
          inFlightQueries.get(queryKey) === pending &&
          !pending.outdated &&
          !isTransientPermissionResultError(result)
        ) {
          recordPermissionResult(result, PERMISSION_FEATURES.objectActions);
        }
      }
    })
    .catch(() => {
      // A failed batch leaves the checks unanswered; the menu offers none of
      // their actions until the next attempt after the refresh interval.
    })
    .finally(() => {
      for (const { queryKey, pending } of batch) {
        if (inFlightQueries.get(queryKey) !== pending) {
          continue;
        }
        inFlightQueries.delete(queryKey);
        if (!pending.outdated) {
          recordQueryTimestamp(queryKey);
        }
      }
      notify();
    });
};

// ---------------------------------------------------------------------------
// Public API for React hooks (useSyncExternalStore)
// ---------------------------------------------------------------------------

export const subscribeUserPermissions = (listener: Listener): (() => void) => {
  permissionListeners.add(listener);
  return () => {
    permissionListeners.delete(listener);
  };
};

export const getUserPermissionMap = (): PermissionMap => permissionMap;

// ---------------------------------------------------------------------------
// Diagnostics — populates PermissionQueryDiagnostics per (clusterId|namespace)
// ---------------------------------------------------------------------------

const flushDiagnosticsListeners = (): void => {
  diagnosticsNotifyScheduled = false;
  diagnosticsNotifyHandle = null;
  for (const listener of diagnosticsListeners) {
    listener();
  }
};

const notifyDiagnostics = (): void => {
  diagnosticsDirty = true;
  if (diagnosticsNotifyScheduled) {
    return;
  }
  diagnosticsNotifyScheduled = true;
  // Match permission notifications: diagnostics subscribers also use
  // useSyncExternalStore, so keep them out of the current React turn.
  diagnosticsNotifyHandle = setTimeout(() => {
    flushDiagnosticsListeners();
  }, 0) as unknown as number;
};

/**
 * Called before a QueryPermissions RPC to record in-flight state.
 */
const beginQueryDiagnostics = (
  queryKey: string,
  clusterId: string,
  namespace: string | null,
  method: 'ssrr' | 'ssar',
  specs: PermissionSpec[],
  checkCount: number
): void => {
  let diag = diagnosticsMap.get(queryKey);
  if (!diag) {
    diag = {
      key: queryKey,
      clusterId,
      namespace: namespace ?? undefined,
      method,
      pendingCount: 0,
      inFlightCount: 0,
      totalChecks: 0,
      consecutiveFailureCount: 0,
      lastDescriptors: [],
    };
    diagnosticsMap.set(queryKey, diag);
  }
  diag.pendingCount += checkCount;
  diag.inFlightCount += checkCount;
  diag.inFlightStartedAt = diag.inFlightStartedAt ?? Date.now();
  diag.totalChecks = checkCount;
  diag.lastDescriptors = specs.map((s) => ({
    resourceKind: s.kind,
    verb: s.verb,
    namespace: namespace ?? undefined,
    subresource: s.subresource,
  }));
  diag.method = method;
  notifyDiagnostics();
};

/**
 * Called after a QueryPermissions RPC completes (success or error).
 * The method parameter overwrites the provisional value from begin —
 * for SSRR-fetch-failure batches the backend reports "ssar" even
 * though begin optimistically set "ssrr".
 */
interface CompletedQueryDiagnostics {
  queryKey: string;
  success: boolean;
  errorMessage: string | null;
  startTime: number;
  ssarFallbackCount?: number;
  ssrrRuleCount?: number;
  ssrrIncomplete?: boolean;
  method?: 'ssrr' | 'ssar';
  completedCheckCount?: number;
}

const completeQueryDiagnostics = ({
  queryKey,
  success,
  errorMessage,
  startTime,
  ssarFallbackCount,
  ssrrRuleCount,
  ssrrIncomplete,
  method,
  completedCheckCount,
}: CompletedQueryDiagnostics): void => {
  const diag = diagnosticsMap.get(queryKey);
  if (!diag) {
    return;
  }

  const now = Date.now();
  const completedCount = completedCheckCount ?? diag.inFlightCount;
  diag.pendingCount = Math.max(diag.pendingCount - completedCount, 0);
  diag.inFlightCount = Math.max(diag.inFlightCount - completedCount, 0);
  if (diag.inFlightCount === 0) {
    diag.inFlightStartedAt = undefined;
  }
  diag.lastRunDurationMs = now - startTime;
  diag.lastRunCompletedAt = now;
  diag.lastResult = success ? 'success' : 'error';
  diag.lastError = errorMessage;
  diag.consecutiveFailureCount = success ? 0 : diag.consecutiveFailureCount + 1;
  if (ssarFallbackCount !== undefined) {
    diag.ssarFallbackCount = ssarFallbackCount;
  }
  if (ssrrRuleCount !== undefined) {
    diag.ssrrRuleCount = ssrrRuleCount;
  }
  if (ssrrIncomplete !== undefined) {
    diag.ssrrIncomplete = ssrrIncomplete;
  }
  if (method) {
    diag.method = method;
  }
  notifyDiagnostics();
};

export const subscribeDiagnostics = (listener: Listener): (() => void) => {
  diagnosticsListeners.add(listener);
  return () => {
    diagnosticsListeners.delete(listener);
  };
};

export const getPermissionQueryDiagnosticsSnapshot = (): PermissionQueryDiagnostics[] => {
  if (diagnosticsDirty) {
    diagnosticsSnapshot = Array.from(diagnosticsMap.values());
    diagnosticsDirty = false;
  }
  return diagnosticsSnapshot;
};

// ---------------------------------------------------------------------------
// Periodic Refresh (TTL-driven re-query)
// ---------------------------------------------------------------------------

/** Match the backend permission cache TTL. */
const PERMISSION_REFRESH_INTERVAL_MS = 2 * 60 * 1000; // 2 minutes

/**
 * Called in .finally() of each query to record the timestamp.
 * Uses the module-level lastQueryTimestamps map declared above.
 */
const recordQueryTimestamp = (queryKey: string): void => {
  lastQueryTimestamps.set(queryKey, Date.now());
};

const recordNamespaceQueryMetadata = (target: NamespaceQueryTarget): void => {
  namespaceQueryMetadata.set(target.requestKey, {
    clusterId: target.clusterId,
    namespace: target.namespace,
    specLists: target.specLists,
  });
};

/** Stagger interval between namespace refreshes in All Namespaces sessions. */
const STAGGER_INTERVAL_MS = 500;

const scheduleNamespaceRefreshes = (
  targets: Array<{ clusterId: string; namespace: string; specLists: PermissionSpecList[] }>
): void => {
  targets.forEach(({ clusterId, namespace, specLists }, index) => {
    const refresh = () =>
      void queryNamespacesPermissions([{ namespace, clusterId }], { force: true, specLists });
    if (index === 0) {
      refresh();
      return;
    }
    const timer = setTimeout(() => {
      namespaceRefreshTimers.delete(timer);
      refresh();
    }, index * STAGGER_INTERVAL_MS);
    namespaceRefreshTimers.set(timer, clusterId);
  });
};

/**
 * Periodic refresh loop. Re-queries any (clusterId|namespace) pair
 * whose last query is older than the refresh interval. Namespace
 * refreshes are staggered by 500ms to avoid thundering herd when
 * many namespaces expire at once (common in All Namespaces sessions
 * where all namespaces were queried near-simultaneously).
 */
const refreshExpiredQueries = (): void => {
  const now = Date.now();
  const expiredNamespaces: Array<{
    clusterId: string;
    namespace: string;
    specLists: PermissionSpecList[];
  }> = [];
  const expiredClusters: string[] = [];

  for (const [queryKey, timestamp] of lastQueryTimestamps) {
    if (timestamp !== null && now - timestamp < PERMISSION_REFRESH_INTERVAL_MS) {
      continue;
    }

    const namespaceMetadata = namespaceQueryMetadata.get(queryKey);
    if (namespaceMetadata) {
      expiredNamespaces.push(namespaceMetadata);
      continue;
    }

    const pipeIdx = queryKey.indexOf('|');
    if (pipeIdx < 0) {
      continue;
    }
    const clusterId = queryKey.slice(0, pipeIdx);
    const namespace = queryKey.slice(pipeIdx + 1);
    if (namespace === '__cluster__') {
      expiredClusters.push(clusterId);
    }
  }

  // Cluster-scoped refreshes fire immediately (small batch, no stagger).
  // Namespace-scoped refreshes are staggered.
  for (const clusterId of expiredClusters) {
    queryClusterPermissions(clusterId);
  }

  scheduleNamespaceRefreshes(expiredNamespaces);
};

const startRefreshTimer = (): void => {
  if (refreshTimerId) {
    return;
  }
  refreshTimerId = setInterval(refreshExpiredQueries, PERMISSION_REFRESH_INTERVAL_MS);
};

const stopRefreshTimer = (): void => {
  if (refreshTimerId) {
    clearInterval(refreshTimerId);
    refreshTimerId = null;
  }
};

// ---------------------------------------------------------------------------
// Lifecycle
// ---------------------------------------------------------------------------

/**
 * Asks again for everything that was asked about the cluster, however recently. Checks of
 * single actions are only forgotten: the menu or toolbar that needs one asks again.
 */
const recheckClusterPermissions = (clusterId: string): void => {
  for (const pending of inFlightQueries.values()) {
    if (pending.clusterId === clusterId) {
      pending.outdated = true;
    }
  }
  const key = clusterQueryKey(clusterId);
  if (lastQueryTimestamps.has(key)) {
    lastQueryTimestamps.set(key, null);
  }
  for (const queryKey of lastQueryTimestamps.keys()) {
    if (queryKey.startsWith(`${CHECK_QUERY_PREFIX}${clusterId}|`)) {
      forgetPermissionCheck(queryKey);
    }
  }
  notify();
  if (clusterId === currentClusterId) {
    queryClusterPermissions(clusterId);
  }
  for (const metadata of namespaceQueryMetadata.values()) {
    if (metadata.clusterId === clusterId) {
      void queryNamespacesPermissions([{ namespace: metadata.namespace, clusterId }], {
        force: true,
        specLists: metadata.specLists,
      });
    }
  }
};

/**
 * Initializes the permission store for a cluster. Sets the current
 * cluster ID, queries cluster-scoped permissions, starts the refresh
 * timer, and subscribes to event bus lifecycle events.
 */
export const initializePermissionStore = (clusterId: string): void => {
  currentClusterId = clusterId;
  queryClusterPermissions(clusterId);
  startRefreshTimer();
  subscribeToClusterEvents();
};

const forgetAnswers = (clusterId: string): void => {
  for (const [key, result] of permissionResults) {
    if (result.descriptor.clusterId === clusterId) {
      permissionResults.delete(key);
    }
  }
  for (const key of lastQueryTimestamps.keys()) {
    if (
      key === clusterQueryKey(clusterId) ||
      namespaceQueryMetadata.get(key)?.clusterId === clusterId ||
      key.startsWith(`${CHECK_QUERY_PREFIX}${clusterId}|`)
    ) {
      lastQueryTimestamps.delete(key);
    }
  }
};

const pruneCluster = (clusterId: string): void => {
  deferredClusters.delete(clusterId);
  forgetAnswers(clusterId);
  for (const [key, query] of inFlightQueries) {
    if (query.clusterId === clusterId) {
      inFlightQueries.delete(key);
    }
  }
  for (const [key, metadata] of namespaceQueryMetadata) {
    if (metadata.clusterId === clusterId) {
      namespaceQueryMetadata.delete(key);
    }
  }
  for (const [timer, owner] of namespaceRefreshTimers) {
    if (owner === clusterId) {
      clearTimeout(timer);
      namespaceRefreshTimers.delete(timer);
    }
  }
  for (const [key, diagnostic] of diagnosticsMap) {
    if (diagnostic.clusterId === clusterId) {
      diagnosticsMap.delete(key);
    }
  }
  notifyDiagnostics();
  notify();
};

const subscribeToClusterEvents = (): void => {
  unsubClusterPruned ??= eventBus.on('refresh:cluster-pruned', ({ clusterId }) => {
    pruneCluster(clusterId);
  });
  unsubAutoRefresh ??= subscribePreference('autoRefreshEnabled', (enabled) => {
    if (enabled) {
      deferredClusters.forEach(recheckClusterPermissions);
      deferredClusters.clear();
    }
  });
  unsubChanging ??= eventBus.on('kubeconfig:changing', () => {
    resetPermissionStore();
  });
  unsubChanged ??= eventBus.on('kubeconfig:changed', () => {
    if (currentClusterId) {
      queryClusterPermissions(currentClusterId);
    }
  });
  unsubSelectionChanged ??= eventBus.on('kubeconfig:selection-changed', () => {
    if (currentClusterId) {
      queryClusterPermissions(currentClusterId);
    }
  });
  // Surfaces that queried while the cluster was connecting (e.g. restored object
  // panels) got transient errors and have no other re-query trigger of their own.
  unsubClusterLifecycle ??= eventBus.on('cluster:lifecycle', (payload) => {
    if (isClusterOperationalState(payload.state)) {
      recheckClusterPermissions(payload.clusterId);
    }
  });
  // The cluster may be used with another account now, and what is recorded is about
  // the one before.
  unsubPermissionsChanged ??= eventBus.on('cluster:permissions-changed', (payload) => {
    forgetAnswers(payload.clusterId);
    recheckClusterPermissions(payload.clusterId);
  });
};

/**
 * Makes a cluster the active one for permission tracking. This is the single
 * lifecycle entry point for selection changes:
 *
 * - no cluster selected → clear all permission state;
 * - selected but not operational → record the id (key-building fallback), listen for
 *   when it can answer, and keep existing state: a non-operational ACTIVE cluster must not invalidate other
 *   clusters' (or other namespaces') entries, and one-shot consumers such as
 *   open object panels have no re-query path after a wipe. Stale-allowed is
 *   safe — the backend re-validates every action — and the store re-queries
 *   on an operational cluster:lifecycle event and the periodic TTL refresh;
 * - selected and operational → initialize and query cluster-scoped permissions.
 */
export const setActivePermissionCluster = (
  clusterId?: string | null,
  options: { operational?: boolean } = {}
): void => {
  const cid = clusterId?.trim() || '';
  const operational = options.operational ?? true;
  currentClusterId = cid;

  if (!cid) {
    resetPermissionStore();
    return;
  }

  if (!operational) {
    subscribeToClusterEvents();
    return;
  }

  initializePermissionStore(cid);
};

/**
 * Clears all permission state, stops the refresh timer, and notifies listeners.
 */
export const resetPermissionStore = (): void => {
  for (const timer of namespaceRefreshTimers.keys()) {
    clearTimeout(timer);
  }
  namespaceRefreshTimers.clear();
  if (permissionNotifyHandle !== null && permissionNotifyHandle !== undefined) {
    clearTimeout(permissionNotifyHandle);
    permissionNotifyHandle = null;
    permissionNotifyScheduled = false;
  }
  if (diagnosticsNotifyHandle !== null && diagnosticsNotifyHandle !== undefined) {
    clearTimeout(diagnosticsNotifyHandle);
    diagnosticsNotifyHandle = null;
    diagnosticsNotifyScheduled = false;
  }
  permissionResults.clear();
  inFlightQueries.clear();
  lastQueryTimestamps.clear();
  namespaceQueryMetadata.clear();
  deferredClusters.clear();
  diagnosticsMap.clear();
  diagnosticsDirty = true;
  permissionMap = new Map();
  stopRefreshTimer();
  notify();
};

/**
 * Full reset including listeners and event bus unsubs. For tests only.
 */
export const __resetForTests = (): void => {
  resetPermissionStore();
  currentClusterId = '';
  permissionListeners.clear();
  diagnosticsListeners.clear();
  if (unsubChanging) {
    unsubChanging();
    unsubChanging = null;
  }
  if (unsubChanged) {
    unsubChanged();
    unsubChanged = null;
  }
  if (unsubSelectionChanged) {
    unsubSelectionChanged();
    unsubSelectionChanged = null;
  }
  if (unsubClusterLifecycle) {
    unsubClusterLifecycle();
    unsubClusterLifecycle = null;
  }
  if (unsubPermissionsChanged) {
    unsubPermissionsChanged();
    unsubPermissionsChanged = null;
  }
  unsubAutoRefresh?.();
  unsubAutoRefresh = null;
  unsubClusterPruned?.();
  unsubClusterPruned = null;
};
