/**
 * frontend/src/core/refresh/streaming/resourceStreamDomains.test.ts
 *
 * Tests for resource stream domain descriptors.
 */

import { describe, expect, it } from 'vitest';

import { type ResourceStreamDomain, refreshDomainContract } from '../domainRegistry';
import {
  DOORBELL_STREAM_DOMAINS,
  type DoorbellDomain,
  isSupportedDomain,
  RESOURCE_STREAM_DOMAINS,
} from './resourceStreamDomains';

const EXPECTED_DOMAINS: ResourceStreamDomain[] = [
  'pods',
  'namespace-workloads',
  'namespace-config',
  'namespace-network',
  'namespace-rbac',
  'namespace-helm',
  'namespace-autoscaling',
  'namespace-quotas',
  'namespace-storage',
  'cluster-rbac',
  'cluster-storage',
  'cluster-config',
  'nodes',
];

const CLUSTER_SCOPED_DOMAINS = new Set<ResourceStreamDomain>([
  'cluster-rbac',
  'cluster-storage',
  'cluster-config',
  'nodes',
]);

const EXPECTED_DOORBELL_DOMAINS: DoorbellDomain[] = [
  ...EXPECTED_DOMAINS,
  'catalog',
  'cluster-events',
  'namespace-events',
  'namespaces',
  'namespace-metrics',
  'object-events',
  'cluster-overview',
  'object-details',
  'cluster-attention',
  'cluster-identities',
  'cluster-best-practices',
  'cluster-api-resources',
  'catalog-diff',
  'object-map',
  'object-yaml',
  'object-helm-values',
  'object-helm-manifest',
  'object-maintenance',
];

describe('resource stream domain descriptors', () => {
  it('covers every streamed resource domain exactly once', () => {
    expect(RESOURCE_STREAM_DOMAINS).toEqual(EXPECTED_DOMAINS);
    expect(new Set(RESOURCE_STREAM_DOMAINS).size).toBe(EXPECTED_DOMAINS.length);
  });

  it('identifies the cluster-only tables and the table requiring complete resync', () => {
    const inventory = refreshDomainContract.domainInventory;
    expect(
      RESOURCE_STREAM_DOMAINS.filter(
        (domain) => inventory[domain].behaviorClass === 'complete-resync-stream'
      )
    ).toEqual(['namespace-helm']);
    for (const domain of RESOURCE_STREAM_DOMAINS) {
      const { selectors } = inventory[domain].scopeContract;
      expect(selectors.length === 1 && selectors[0] === 'cluster').toBe(
        CLUSTER_SCOPED_DOMAINS.has(domain)
      );
    }
  });

  it('keeps doorbell domains distinct from resource table domains', () => {
    expect(new Set(DOORBELL_STREAM_DOMAINS)).toEqual(new Set(EXPECTED_DOORBELL_DOMAINS));
    expect(RESOURCE_STREAM_DOMAINS).toEqual(EXPECTED_DOMAINS);
    for (const domain of EXPECTED_DOORBELL_DOMAINS) {
      expect(isSupportedDomain(domain)).toBe(true);
    }
    expect(isSupportedDomain('container-logs')).toBe(false);
    expect(isSupportedDomain('not-a-domain')).toBe(false);
  });

  it('declares the clocks and scope-level completion required by the resource projections', () => {
    const clocks = new Map(
      refreshDomainContract.domains.map((entry) => [entry.domain, entry.sourceClocks ?? []])
    );
    expect(clocks.get('catalog')).toContain('catalog');
    expect(clocks.get('catalog')).not.toContain('object');
    expect(clocks.get('cluster-events')).toContain('event');
    expect(clocks.get('namespace-events')).toContain('event');
    expect(clocks.get('namespace-metrics')).toContain('metric');
    expect(clocks.get('cluster-attention')).toContain('attention');

    const metricClockDomains = RESOURCE_STREAM_DOMAINS.filter((domain) =>
      clocks.get(domain)?.includes('metric')
    ).sort();
    expect(metricClockDomains).toEqual(['namespace-workloads', 'nodes', 'pods']);

    for (const domain of RESOURCE_STREAM_DOMAINS) {
      const entry = refreshDomainContract.resourceStream.domains[domain];
      expect(entry.completeIsScopeLevel, `${domain} completeIsScopeLevel`).toBe(true);
    }
  });
});
