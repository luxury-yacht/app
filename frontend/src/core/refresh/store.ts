/**
 * frontend/src/core/refresh/store.ts
 *
 * Retains scoped refresh snapshots and publishes consistent views to subscribers.
 */

import { useSyncExternalStore } from 'react';
import type { SnapshotStats } from './client';
import { parseClusterScope } from './clusterScope';
import type { RefreshSourceClock } from './domainRegistry';
import type { RefreshFailure } from './refreshFailure';
import type { DomainPayloadMap, RefreshDomain } from './types';

export type DomainStatus = 'idle' | 'loading' | 'initialising' | 'updating' | 'ready' | 'error';

export interface DomainSnapshotState<TPayload> {
  status: DomainStatus;
  data: TPayload | null;
  stats: SnapshotStats | null;
  version?: number;
  sourceVersion?: string;
  sourceVersions?: Partial<Record<RefreshSourceClock, string>>;
  // The backend refused this scope for lack of RBAC permission (typed 403).
  // Background refetches skip denied scopes until manual refresh or the owning
  // cluster's auth/scope/permission recovery starts a new permission epoch.
  // Kept apart from `error`, which stream resets clear.
  permissionDenied?: boolean;
  checksum?: string;
  etag?: string;
  lastUpdated?: number;
  lastManualRefresh?: number;
  lastAutoRefresh?: number;
  // Why the last fetch failed.
  error?: RefreshFailure | null;
  isManual?: boolean;
  droppedAutoRefreshes: number;
  scope?: string;
}

type ScopedDomainStateMap = {
  [K in RefreshDomain]?: Record<string, DomainSnapshotState<DomainPayloadMap[K]>>;
};

type ScopedDomainEntriesMap = {
  [K in RefreshDomain]?: Array<[string, DomainSnapshotState<DomainPayloadMap[K]>]>;
};

interface RefreshStoreState {
  scopedDomains: ScopedDomainStateMap;
  scopedDomainEntries: ScopedDomainEntriesMap;
  pendingRequests: number;
}

const EMPTY_SCOPED_STATE: DomainSnapshotState<unknown> = Object.freeze({
  status: 'idle',
  data: null,
  stats: null,
  error: null,
  droppedAutoRefreshes: 0,
  scope: undefined,
}) as DomainSnapshotState<unknown>;

const EMPTY_SCOPED_MAP: Record<string, DomainSnapshotState<unknown>> = Object.freeze({});
const EMPTY_SCOPED_ENTRIES: ReadonlyArray<[string, DomainSnapshotState<unknown>]> = Object.freeze(
  []
);

const EMPTY_REFRESH_STATE: RefreshStoreState = {
  scopedDomains: {},
  scopedDomainEntries: {},
  pendingRequests: 0,
};
let state = EMPTY_REFRESH_STATE;
const subscribeInactive = () => () => undefined;
const getInactiveSnapshot = () => EMPTY_REFRESH_STATE;

const listeners = new Set<() => void>();

const publishState = (nextState: RefreshStoreState) => {
  state = nextState;
  for (const listener of listeners) {
    listener();
  }
};

export const subscribe = (listener: () => void): (() => void) => {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
};

export const getRefreshState = (): RefreshStoreState => state;

export const getScopedDomainState = <K extends RefreshDomain>(
  domain: K,
  scope: string
): DomainSnapshotState<DomainPayloadMap[K]> => {
  const domainMap = state.scopedDomains[domain] as
    | Record<string, DomainSnapshotState<DomainPayloadMap[K]>>
    | undefined;
  if (!domainMap) {
    return EMPTY_SCOPED_STATE as DomainSnapshotState<DomainPayloadMap[K]>;
  }
  return domainMap[scope] ?? (EMPTY_SCOPED_STATE as DomainSnapshotState<DomainPayloadMap[K]>);
};

export const getScopedDomainStates = <K extends RefreshDomain>(
  domain: K
): Record<string, DomainSnapshotState<DomainPayloadMap[K]>> => {
  const domainMap = state.scopedDomains[domain] as
    | Record<string, DomainSnapshotState<DomainPayloadMap[K]>>
    | undefined;
  return (
    domainMap ??
    (EMPTY_SCOPED_MAP as unknown as Record<string, DomainSnapshotState<DomainPayloadMap[K]>>)
  );
};

export const getScopedDomainEntries = <K extends RefreshDomain>(
  domain: K
): Array<[string, DomainSnapshotState<DomainPayloadMap[K]>]> => {
  const entries = state.scopedDomainEntries[domain] as
    | Array<[string, DomainSnapshotState<DomainPayloadMap[K]>]>
    | undefined;
  return (
    entries ??
    (EMPTY_SCOPED_ENTRIES as unknown as Array<[string, DomainSnapshotState<DomainPayloadMap[K]>]>)
  );
};

// Publish both cached views before subscribers can read either one.
const publishScopedDomainStates = <K extends RefreshDomain>(
  domain: K,
  nextMap: Record<string, DomainSnapshotState<DomainPayloadMap[K]>>
): void => {
  const entries = Object.entries(nextMap);
  if (entries.length === 0) {
    const { [domain]: _, ...rest } = state.scopedDomains;
    const { [domain]: __, ...restEntries } = state.scopedDomainEntries;
    publishState({
      ...state,
      scopedDomains: rest as ScopedDomainStateMap,
      scopedDomainEntries: restEntries as ScopedDomainEntriesMap,
    });
  } else {
    publishState({
      ...state,
      scopedDomains: { ...state.scopedDomains, [domain]: nextMap } as ScopedDomainStateMap,
      scopedDomainEntries: {
        ...state.scopedDomainEntries,
        [domain]: entries,
      } as ScopedDomainEntriesMap,
    });
  }
};

export const setScopedDomainState = <K extends RefreshDomain>(
  domain: K,
  scope: string,
  updater: (
    previous: DomainSnapshotState<DomainPayloadMap[K]>
  ) => DomainSnapshotState<DomainPayloadMap[K]>
): void => {
  const currentMap = state.scopedDomains[domain] as
    | Record<string, DomainSnapshotState<DomainPayloadMap[K]>>
    | undefined;
  const previousState = (currentMap?.[scope] ?? EMPTY_SCOPED_STATE) as DomainSnapshotState<
    DomainPayloadMap[K]
  >;
  const nextState = updater(previousState);

  if (nextState === previousState) {
    return;
  }

  const nextMap: Record<string, DomainSnapshotState<DomainPayloadMap[K]>> = {
    ...currentMap,
    [scope]: nextState,
  };

  publishScopedDomainStates(domain, nextMap);
};

export const resetScopedDomainState = <K extends RefreshDomain>(domain: K, scope: string): void => {
  const currentMap = state.scopedDomains[domain] as
    | Record<string, DomainSnapshotState<DomainPayloadMap[K]>>
    | undefined;

  if (!currentMap || !(scope in currentMap)) {
    return;
  }

  const nextMap = { ...currentMap };
  delete nextMap[scope];

  publishScopedDomainStates(domain, nextMap);
};

export const resetAllScopedDomainStates = <K extends RefreshDomain>(domain: K): void => {
  if (!state.scopedDomains[domain]) {
    return;
  }
  publishScopedDomainStates(domain, {});
};

// Evict retained and active pages in a single publication. A subscriber
// must never be able to reattach to another page from the revoked scope.
export const resetClusterSnapshots = (remove: (clusterId: string) => boolean): void => {
  const scopedDomains = { ...state.scopedDomains };
  const scopedDomainEntries = { ...state.scopedDomainEntries };
  let changed = false;
  for (const domain of Object.keys(scopedDomainEntries) as RefreshDomain[]) {
    const entries = scopedDomainEntries[domain];
    if (!entries) {
      continue;
    }
    const retained = entries.filter(([scope]) => {
      const { clusterId } = parseClusterScope(scope);
      return !clusterId || !remove(clusterId);
    });
    if (retained.length === entries.length) {
      continue;
    }
    changed = true;
    if (retained.length) {
      Object.assign(scopedDomains, { [domain]: Object.fromEntries(retained) });
      Object.assign(scopedDomainEntries, { [domain]: retained });
    } else {
      delete scopedDomains[domain];
      delete scopedDomainEntries[domain];
    }
  }
  if (changed) {
    publishState({ ...state, scopedDomains, scopedDomainEntries });
  }
};

export const markPendingRequest = (delta: number): void => {
  publishState({ ...state, pendingRequests: Math.max(0, state.pendingRequests + delta) });
};

export const useRefreshScopedDomain = <K extends RefreshDomain>(
  domain: K,
  scope: string
): DomainSnapshotState<DomainPayloadMap[K]> =>
  useSyncExternalStore(subscribe, () => getScopedDomainState(domain, scope));

export const useRefreshScopedDomainStates = <K extends RefreshDomain>(domain: K) =>
  useSyncExternalStore(subscribe, () => getScopedDomainStates(domain));

export const useRefreshScopedDomainEntries = <K extends RefreshDomain>(domain: K) =>
  useSyncExternalStore(subscribe, () => getScopedDomainEntries(domain));

export const useRefreshState = (enabled = true) =>
  useSyncExternalStore(
    enabled ? subscribe : subscribeInactive,
    enabled ? getRefreshState : getInactiveSnapshot
  );
