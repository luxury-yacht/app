/**
 * frontend/src/core/refresh/streaming/resourceStreamDomains.ts
 *
 * Domain descriptors for resource named streams.
 */

import { type ResourceStreamDomain, refreshDomainContract } from '../domainRegistry';
import type { RefreshDomain } from '../types';

export type DoorbellDomain = Exclude<RefreshDomain, 'container-logs'>;

export const RESOURCE_STREAM_DOMAINS = Object.keys(
  refreshDomainContract.resourceStream.domains
) as ResourceStreamDomain[];

const resourceStreamDomainSet = new Set<RefreshDomain>(RESOURCE_STREAM_DOMAINS);

// Resource tables rebuild directly on manual refresh. Other domains run a refresh job first.
export const isResourceStreamDomain = (domain: RefreshDomain): domain is ResourceStreamDomain =>
  resourceStreamDomainSet.has(domain);

// Every snapshot lease uses the resource channel, including periodic queries.
export const DOORBELL_STREAM_DOMAINS = refreshDomainContract.domains
  .filter((entry) => entry.frontend.orchestrator !== 'container-logs-stream')
  .map((entry) => entry.domain as DoorbellDomain);

const supportedDomains = new Set<string>(DOORBELL_STREAM_DOMAINS);

export const isSupportedDomain = (value: string | undefined): value is DoorbellDomain =>
  value !== undefined && supportedDomains.has(value);
