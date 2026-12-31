/**
 * frontend/src/core/refresh/streaming/resourceStreamDomains.ts
 *
 * Domain descriptors for resource named streams.
 */

import {
  getRefreshDomainDescriptor,
  type RefreshSourceClock,
  type ResourceStreamDomain,
  refreshDomainContract,
} from '../domainRegistry';
import { domainScopeSelectors } from '../scopeSelector';
import type { RefreshDomain } from '../types';

export type ResourceDomain = ResourceStreamDomain;
export type DoorbellDomain = Exclude<RefreshDomain, 'container-logs'>;

export type ResourceStreamSourceClock = RefreshSourceClock;

export const RESOURCE_STREAM_DOMAINS = Object.keys(
  refreshDomainContract.resourceStream.domains
) as ResourceDomain[];

const resourceStreamDomainSet = new Set<RefreshDomain>(RESOURCE_STREAM_DOMAINS);

// Resource tables rebuild directly on manual refresh. Other domains run a refresh job first.
export const isResourceStreamDomain = (domain: RefreshDomain): domain is ResourceDomain =>
  resourceStreamDomainSet.has(domain);

export const resourceStreamDomainDescriptors = RESOURCE_STREAM_DOMAINS.map((domain) => ({
  domain,
}));

// All snapshot leases share the resource channel. Only domains with
// source clocks may publish change notifications on it.
const observations = refreshDomainContract.domains.filter(
  (entry) => entry.frontend.orchestrator !== 'container-logs-stream'
);
export const DOORBELL_STREAM_DOMAINS = observations.map((entry) => entry.domain as DoorbellDomain);
const sourceClocksByDomain = new Map<DoorbellDomain, readonly ResourceStreamSourceClock[]>(
  observations.map((entry) => [entry.domain as DoorbellDomain, entry.sourceClocks ?? []])
);

const snapshotDomains = new Set(
  observations
    .filter((entry) => entry.timing.periodic && !entry.sourceClocks?.length)
    .map((entry) => entry.domain)
);

export const observesSnapshotParameters = (domain: RefreshDomain): boolean =>
  snapshotDomains.has(domain);

export const doorbellPollingContinues = (domain: RefreshDomain): boolean =>
  getRefreshDomainDescriptor(domain).timing.periodic;

export const isSupportedDomain = (value: string | undefined): value is DoorbellDomain =>
  Boolean(value && sourceClocksByDomain.has(value as DoorbellDomain));

export const domainSupportsSourceClock = (
  domain: DoorbellDomain,
  source: ResourceStreamSourceClock
): boolean => sourceClocksByDomain.get(domain)?.includes(source) ?? false;

// A domain whose only scope is the whole cluster; its stream scope is empty.
export const isClusterScopedDomain = (domain: DoorbellDomain): boolean => {
  const selectors = domainScopeSelectors(domain);
  return selectors.length === 1 && selectors[0] === 'cluster';
};

export const COMPLETE_RESYNC_STREAM_DOMAINS = new Set<ResourceDomain>(
  Object.entries(refreshDomainContract.domainInventory)
    .filter(
      ([domain, inventory]) =>
        inventory.behaviorClass === 'complete-resync-stream' && isSupportedDomain(domain)
    )
    .map(([domain]) => domain as ResourceDomain)
);

export const isCompleteResyncStreamDomain = (domain: DoorbellDomain): boolean =>
  COMPLETE_RESYNC_STREAM_DOMAINS.has(domain as ResourceDomain);
