/**
 * frontend/src/core/refresh/domainContract.test.ts
 *
 * The authored refresh-domain contract against the frontend's descriptors,
 * generated registrations, stream domains, and diagnostics. The routing test
 * leases scopes through the real orchestrator and stream managers over the
 * app-state harness's fake sockets (test-utils/appState) and checks which
 * stream each orchestrator kind lands on.
 */

import { describe, expect, it, vi } from 'vitest';
import { compareUtf16Strings } from '@/shared/utils/sort';
import { installAppStateHarness, markClusterReady } from '@/test-utils/appState/harness';
import { snapshotResponse, streamKey } from '@/test-utils/appState/transport';
import { testScope } from '@/test-utils/refreshScope';
import { requireValue } from '@/test-utils/requireValue';

import { registerDefaultRefreshDomains } from './domainRegistrations';
import {
  DOMAIN_STREAM_MAP,
  frontendRefreshDomainPolicies,
  getRefreshDomainDescriptor,
  REFRESH_DOMAIN_DESCRIPTORS,
  refreshDomainContract,
  refreshDomainDescriptors,
} from './domainRegistry';
import { refreshOrchestrator } from './orchestrator';
import type { DomainRegistration } from './refreshRegistration';
import { getScopedDomainState } from './store';
import { containerLogsStreamManager } from './streaming/containerLogsStreamManager';
import { RESOURCE_STREAM_DOMAINS } from './streaming/resourceStreamDomains';
import type { RefreshDomain } from './types';

const app = installAppStateHarness();

type DomainCategory = 'system' | 'cluster' | 'namespace';
type DiagnosticsStream = 'resources' | 'container-logs';
type OrchestratorKind =
  | 'snapshot'
  | 'doorbell-snapshot'
  | 'resource-stream'
  | 'catalog-stream'
  | 'container-logs-stream';

type ContractDomain = {
  domain: RefreshDomain;
  category: DomainCategory;
  sourceClocks?: Array<'object' | 'metric' | 'event' | 'catalog' | 'attention'>;
  backend: {
    resourceStream: boolean;
  };
  frontend: {
    orchestrator: OrchestratorKind;
    diagnosticsStream: DiagnosticsStream | null;
    timing: {
      interval: number;
      timeout: number;
    };
    priority?: number;
    registrationOrder: number;
  };
};

// What the generated registrations give the orchestrator, in registration
// order (orchestrator.ts registers them at construction).
const registeredDomains = (): Map<RefreshDomain, DomainRegistration<RefreshDomain>> => {
  const registered = new Map<RefreshDomain, DomainRegistration<RefreshDomain>>();
  registerDefaultRefreshDomains({
    registerDomain: (config) => {
      registered.set(config.domain, config as DomainRegistration<RefreshDomain>);
    },
  });
  return registered;
};

const EVENT_DOORBELL_DOMAINS = new Set<RefreshDomain>([
  'object-events',
  'cluster-events',
  'namespace-events',
]);
const BEHAVIOR_CLASSES = new Set([
  'snapshot-table',
  'aggregate-snapshot',
  'resource-stream-table',
  'complete-resync-stream',
  'catalog-stream',
  'catalog-snapshot',
  'event-snapshot',
  'log-stream',
  'detail-payload',
  'helm-content-payload',
  'graph-payload',
  'operation-state',
]);
const CACHE_POLICIES = new Set([
  'snapshot-cache',
  'snapshot-cache-with-merge',
  'snapshot-cache-bypass',
  'snapshot-cache-plus-provider-cache',
  'provider-cache',
  'external-catalog-cache',
  'external-catalog-cache-with-merge',
  'stream-only',
]);
const STREAM_SEMANTICS = new Set([
  'change-signal',
  'complete-resync',
  'snapshot-replace',
  'line-stream',
  'none',
]);
const COVERAGE_CONTRACTS = new Set([
  'snapshot-table-payload',
  'query-refetch-on-signal',
  'complete-resync-only',
  'catalog-consistency',
  'catalog-snapshot-query',
  'event-snapshot-payload',
  'log-stream-lifecycle',
  'detail-payload-shape',
  'helm-content-shape',
  'graph-payload-identity',
  'operation-state-transitions',
  'aggregate-snapshot-permission-fallback',
]);
const COVERAGE_PROOF_FAMILIES: Array<{
  coverageContract: string;
  behaviorClasses: Set<string>;
}> = [
  { coverageContract: 'snapshot-table-payload', behaviorClasses: new Set(['snapshot-table']) },
  {
    coverageContract: 'aggregate-snapshot-permission-fallback',
    behaviorClasses: new Set(['aggregate-snapshot']),
  },
  {
    coverageContract: 'query-refetch-on-signal',
    behaviorClasses: new Set(['resource-stream-table']),
  },
  {
    coverageContract: 'complete-resync-only',
    behaviorClasses: new Set(['complete-resync-stream']),
  },
  { coverageContract: 'catalog-consistency', behaviorClasses: new Set(['catalog-stream']) },
  { coverageContract: 'catalog-snapshot-query', behaviorClasses: new Set(['catalog-snapshot']) },
  { coverageContract: 'event-snapshot-payload', behaviorClasses: new Set(['event-snapshot']) },
  { coverageContract: 'log-stream-lifecycle', behaviorClasses: new Set(['log-stream']) },
  { coverageContract: 'detail-payload-shape', behaviorClasses: new Set(['detail-payload']) },
  {
    coverageContract: 'helm-content-shape',
    behaviorClasses: new Set(['helm-content-payload']),
  },
  { coverageContract: 'graph-payload-identity', behaviorClasses: new Set(['graph-payload']) },
  {
    coverageContract: 'operation-state-transitions',
    behaviorClasses: new Set(['operation-state']),
  },
];

const enforcedCoverageProofs = (): Record<string, Set<RefreshDomain>> => {
  const proofs: Record<string, Set<RefreshDomain>> = {};
  COVERAGE_PROOF_FAMILIES.forEach((family) => {
    proofs[family.coverageContract] = new Set<RefreshDomain>();
  });

  for (const [domain, inventory] of Object.entries(refreshDomainContract.domainInventory)) {
    if (inventory.coverageStatus !== 'enforced') {
      continue;
    }
    const family = COVERAGE_PROOF_FAMILIES.find((candidate) =>
      candidate.behaviorClasses.has(inventory.behaviorClass)
    );
    const coverageFamily = requireValue(
      family,
      `${domain} must have a behavior-class coverage proof`
    );
    if (inventory.coverageContract !== coverageFamily.coverageContract) {
      throw new Error(
        `${domain} coverage contract must be ${coverageFamily.coverageContract}; received ${inventory.coverageContract}`
      );
    }
    proofs[coverageFamily.coverageContract].add(domain as RefreshDomain);
  }

  return proofs;
};

// Doorbell-snapshot domains whose payload is not a snapshot table.
const DOORBELL_BEHAVIOR_CLASSES: Partial<Record<string, string>> = {
  'object-events': 'event-snapshot',
  'object-details': 'detail-payload',
  'cluster-overview': 'aggregate-snapshot',
};

describe('refresh domain contract', () => {
  it('keeps the authored contract within supported frontend values', () => {
    const categories = new Set<DomainCategory>(['system', 'cluster', 'namespace']);
    const orchestrators = new Set<OrchestratorKind>([
      'snapshot',
      'doorbell-snapshot',
      'resource-stream',
      'catalog-stream',
      'container-logs-stream',
    ]);
    const diagnosticsStreams = new Set<DiagnosticsStream>(['resources', 'container-logs']);

    expect(refreshDomainContract.version).toBe(2);
    expect(refreshDomainContract.resourceStream.updateIdentity).toEqual({
      changeSignals: 'ref',
      deleteSignals: 'ref',
      legacyFieldsDuringMigration: [],
      completeSemantics: 'scope-level-resync',
      completeIdentity: 'diagnostic-only',
    });
    expect(refreshDomainContract.domains.length).toBeGreaterThan(0);

    for (const entry of refreshDomainContract.domains as ContractDomain[]) {
      expect(categories.has(entry.category)).toBe(true);
      expect(orchestrators.has(entry.frontend.orchestrator)).toBe(true);
      if (entry.frontend.diagnosticsStream !== null) {
        expect(diagnosticsStreams.has(entry.frontend.diagnosticsStream)).toBe(true);
      }
      expect(entry.frontend.timing.interval).toBeGreaterThan(0);
      expect(entry.frontend.timing.timeout).toBeGreaterThan(0);
    }
  });

  it('does not poll object-map faster than its five-second snapshot cache', () => {
    expect(getRefreshDomainDescriptor('object-map').timing.interval).toBe(5_000);
  });

  it('records object-details as provider-cache only', () => {
    expect(refreshDomainContract.domainInventory['object-details'].cachePolicy).toBe(
      'provider-cache'
    );
  });

  it('records serve-time metric joins as snapshot-cache bypasses', () => {
    for (const domain of ['pods', 'nodes', 'namespace-workloads', 'namespace-metrics'] as const) {
      expect(refreshDomainContract.domainInventory[domain].cachePolicy).toBe(
        'snapshot-cache-bypass'
      );
    }
  });

  it('covers frontend descriptors, orchestrator registrations, streams, and diagnostics', () => {
    const contract = refreshDomainContract;
    expect(contract.version).toBe(2);

    const contractDomains = contract.domains.map((entry) => entry.domain);
    expect(new Set(contractDomains).size).toBe(contractDomains.length);
    expect(new Set(refreshDomainDescriptors.map((descriptor) => descriptor.domain))).toEqual(
      new Set(contractDomains)
    );
    expect(new Set(Object.keys(REFRESH_DOMAIN_DESCRIPTORS))).toEqual(new Set(contractDomains));
    const registered = registeredDomains();
    expect(new Set(registered.keys())).toEqual(new Set(contractDomains));
    expect([...registered.keys()]).toEqual(
      frontendRefreshDomainPolicies.map((policy) => policy.domain)
    );

    const resourceStreamDomains = new Set<RefreshDomain>(RESOURCE_STREAM_DOMAINS);

    for (const entry of contract.domains) {
      const descriptor = getRefreshDomainDescriptor(entry.domain);
      const registration = registered.get(entry.domain);
      expect(registration).toBeDefined();
      // The orchestrator singleton carries the same streaming wiring.
      expect(refreshOrchestrator.isStreamingDomain(entry.domain)).toBe(
        entry.frontend.orchestrator !== 'snapshot'
      );
      expect(descriptor.category).toBe(entry.category);
      expect(registration?.category).toBe(entry.category);
      expect(DOMAIN_STREAM_MAP[entry.domain]).toBe(entry.frontend.diagnosticsStream ?? undefined);
      expect(descriptor.diagnosticsStream).toBe(entry.frontend.diagnosticsStream ?? undefined);
      expect(descriptor.timing).toEqual(entry.frontend.timing);
      expect(descriptor.priority).toBe(entry.frontend.priority);

      switch (entry.frontend.orchestrator) {
        case 'snapshot':
          expect(registration?.streaming).toBeUndefined();
          expect(resourceStreamDomains.has(entry.domain)).toBe(false);
          break;
        case 'doorbell-snapshot':
          // Doorbell-refetched snapshot domains (namespaces,
          // namespace-metrics, the three event domains, cluster-overview,
          // cluster-attention): streaming wiring exists for the signal-only
          // doorbell, but they are not resource table domains. Each declares
          // exactly the one clock its doorbell rides (namespaces: object;
          // namespace-metrics/cluster-overview: metric; object, cluster, and
          // namespace events: event; cluster-attention: attention — and overview polls
          // STAY ON, since metric doorbells only ring on successful
          // collections). The doorbell rides the resource named stream, so
          // diagnostics reflect that stream instead of mislabeling the
          // domain as polling.
          expect(registration?.streaming).toBeDefined();
          expect(resourceStreamDomains.has(entry.domain)).toBe(false);
          expect(entry.sourceClocks).toEqual(
            EVENT_DOORBELL_DOMAINS.has(entry.domain)
              ? ['event']
              : entry.domain === 'namespace-metrics' || entry.domain === 'cluster-overview'
                ? ['metric']
                : entry.domain === 'cluster-attention'
                  ? ['attention']
                  : entry.domain === 'cluster-api-resources'
                    ? ['catalog']
                    : ['object']
          );
          expect(entry.frontend.diagnosticsStream).toBe('resources');
          break;
        case 'resource-stream':
          expect(registration?.streaming).toBeDefined();
          expect(resourceStreamDomains.has(entry.domain)).toBe(true);
          expect(entry.frontend.diagnosticsStream).toBe('resources');
          expect(entry.sourceClocks).toContain('object');
          break;
        case 'catalog-stream':
          expect(registration?.streaming).toBeDefined();
          expect(resourceStreamDomains.has(entry.domain)).toBe(false);
          expect(entry.domain).toBe('catalog');
          expect(entry.frontend.diagnosticsStream).toBe('resources');
          expect(entry.sourceClocks).toEqual(['catalog']);
          break;
        case 'container-logs-stream':
          expect(registration?.streaming).toBeDefined();
          expect(resourceStreamDomains.has(entry.domain)).toBe(false);
          expect(entry.domain).toBe('container-logs');
          expect(entry.frontend.diagnosticsStream).toBe('container-logs');
          break;
        default:
          expect.fail(`Unknown orchestrator kind ${entry.frontend.orchestrator}`);
      }
    }
  });

  // Every streamed kind except container logs multiplexes onto the one
  // resource stream; container logs run on their own named stream with no
  // one-shot mode. A lease's lifecycle reaches the manager it is routed to.
  it('routes each streaming orchestrator kind to its stream manager', async () => {
    markClusterReady('route-a');
    let version = 0;
    app.snapshots.respond(({ domain, scope }) => {
      version += 1;
      return snapshotResponse({ domain, scope, version, payload: {} });
    });
    const streamed = [
      { domain: 'catalog', scope: testScope('route-a', '') },
      { domain: 'cluster-events', scope: testScope('route-a', '') },
      { domain: 'namespace-events', scope: testScope('route-a', 'namespace:prod') },
      { domain: 'pods', scope: testScope('route-a', 'namespace:prod') },
    ] as const;
    const logs = testScope('route-a', 'prod:/v1:Pod:web');

    streamed.forEach(({ domain, scope }) => {
      refreshOrchestrator.acquireScopedDomainLease(domain, scope);
    });
    refreshOrchestrator.acquireScopedDomainLease('container-logs', logs);
    await app.settle();

    expect(app.streams.active()).toEqual(
      streamed.map(({ domain, scope }) => streamKey(domain, scope)).sort(compareUtf16Strings)
    );
    expect(getScopedDomainState('container-logs', logs).data?.phase.status).not.toBe('stopping');
    expect(
      requireValue(registeredDomains().get('container-logs'), 'container-logs registration')
        .streaming?.refreshOnce
    ).toBeUndefined();

    // A one-shot refresh of a resource-stream scope resynchronizes its subscription.
    const requestsBefore = app.streams.requests().length;
    await refreshOrchestrator.refreshStreamingDomainOnce('catalog', streamed[0].scope);
    await app.settle();
    expect(app.streams.requests().slice(requestsBefore)).toEqual([
      expect.objectContaining({ type: 'REQUEST', domain: 'catalog', clusterId: 'route-a' }),
    ]);
    // Container logs have no one-shot mode: the stream is their only source,
    // so a one-shot refresh restarts it.
    const startStream = vi.spyOn(containerLogsStreamManager, 'startStream');
    try {
      await refreshOrchestrator.refreshStreamingDomainOnce('container-logs', logs);
      await app.settle();
      expect(startStream.mock.calls).toEqual([[logs]]);
      expect(getScopedDomainState('container-logs', logs).data?.phase.status).not.toBe('stopping');
    } finally {
      startStream.mockRestore();
    }

    // Releasing the last lease stops each stream and drops what it kept.
    streamed.forEach(({ domain, scope }) => {
      refreshOrchestrator.releaseScopedDomainLease(domain, scope);
    });
    refreshOrchestrator.releaseScopedDomainLease('container-logs', logs);
    await app.settle();
    expect(app.streams.active()).toEqual([]);
    expect(getScopedDomainState('container-logs', logs).data).toBeNull();
  });

  it('covers every domain with inventory metadata and known enum values', () => {
    const contractDomains = refreshDomainContract.domains.map((entry) => entry.domain);
    const inventoryDomains = Object.keys(refreshDomainContract.domainInventory).sort();
    expect(inventoryDomains).toEqual([...contractDomains].sort());
    const coverageProofs = enforcedCoverageProofs();

    for (const [domain, inventory] of Object.entries(refreshDomainContract.domainInventory)) {
      expect(BEHAVIOR_CLASSES.has(inventory.behaviorClass), `${domain} behaviorClass`).toBe(true);
      expect(inventory.singleCluster).toBe(true);
      expect(inventory.payloadOwner, `${domain} payloadOwner`).toEqual(expect.any(String));
      expect(inventory.payloadOwner).not.toHaveLength(0);
      expect(CACHE_POLICIES.has(inventory.cachePolicy), `${domain} cachePolicy`).toBe(true);
      expect(inventory.streamSemantics.length).toBeGreaterThan(0);
      for (const semantic of inventory.streamSemantics) {
        expect(STREAM_SEMANTICS.has(semantic), `${domain} stream semantic`).toBe(true);
      }
      expect(COVERAGE_CONTRACTS.has(inventory.coverageContract), `${domain} coverage`).toBe(true);
      expect(inventory.coverageStatus).toBe('enforced');
      const proof = coverageProofs[inventory.coverageContract];
      expect(proof, `${domain} enforced proof`).toBeDefined();
      expect(proof.has(domain as RefreshDomain), `${domain} enforced proof membership`).toBe(true);
    }
  });

  it('keeps inventory behavior compatible with existing contract homes', () => {
    const resourceStreamDomains = new Set<RefreshDomain>(RESOURCE_STREAM_DOMAINS);
    const resourceStreamContractDomains = new Set<RefreshDomain>(
      Object.keys(refreshDomainContract.resourceStream.domains) as RefreshDomain[]
    );

    for (const entry of refreshDomainContract.domains) {
      const inventory = refreshDomainContract.domainInventory[entry.domain];
      expect(resourceStreamContractDomains.has(entry.domain)).toBe(entry.backend.resourceStream);

      if (entry.backend.resourceStream) {
        expect(resourceStreamDomains.has(entry.domain)).toBe(true);
        expect(['resource-stream-table', 'complete-resync-stream']).toContain(
          inventory.behaviorClass
        );
        const streamContract = refreshDomainContract.resourceStream.domains[entry.domain];
        if (inventory.behaviorClass === 'complete-resync-stream') {
          expect(streamContract.rowProjection).toBe('scope-level-complete-only');
          expect(inventory.streamSemantics).not.toContain('change-signal');
          expect(inventory.coverageContract).toBe('complete-resync-only');
        } else {
          expect(streamContract.rowProjection).toBeUndefined();
          expect(inventory.streamSemantics).toContain('change-signal');
          expect(inventory.coverageContract).toBe('query-refetch-on-signal');
        }
      } else {
        expect(resourceStreamDomains.has(entry.domain)).toBe(false);
        expect(['resource-stream-table', 'complete-resync-stream']).not.toContain(
          inventory.behaviorClass
        );
      }

      switch (entry.frontend.orchestrator) {
        case 'resource-stream':
          expect(['resource-stream-table', 'complete-resync-stream']).toContain(
            inventory.behaviorClass
          );
          break;
        case 'catalog-stream':
          expect(inventory.behaviorClass).toBe('catalog-stream');
          expect(entry.domain).toBe('catalog');
          expect(entry.frontend.diagnosticsStream).toBe('resources');
          expect(inventory.payloadOwner).toBe('backend/objectcatalog.Service');
          expect(inventory.cachePolicy).toBe('external-catalog-cache');
          expect(inventory.streamSemantics).toEqual(
            expect.arrayContaining(['snapshot-replace', 'change-signal'])
          );
          expect(inventory.coverageContract).toBe('catalog-consistency');
          break;
        case 'container-logs-stream':
          expect(inventory.behaviorClass).toBe('log-stream');
          expect(entry.domain).toBe('container-logs');
          expect(entry.frontend.diagnosticsStream).toBe('container-logs');
          expect(inventory.payloadOwner).toBe('backend/refresh/containerlogsstream');
          expect(inventory.cachePolicy).toBe('stream-only');
          expect(inventory.streamSemantics).toEqual(['line-stream']);
          expect(inventory.coverageContract).toBe('log-stream-lifecycle');
          break;
        case 'doorbell-snapshot':
          // A snapshot payload whose refetch trigger includes a signal-only
          // doorbell: namespaces (snapshot-table, object doorbell),
          // namespace-metrics (snapshot-table, metric doorbell),
          // object-events (event-snapshot, per-object event doorbell),
          // cluster/namespace events (snapshot-table, event doorbell rung by
          // the table's maintained store), cluster-overview
          // (aggregate-snapshot, metric doorbell with polls kept on), and
          // object-details (detail-payload, per-object doorbell rung after
          // eviction, polls kept on).
          expect([
            'namespaces',
            'namespace-metrics',
            'object-events',
            'object-details',
            'cluster-events',
            'namespace-events',
            'cluster-overview',
            'cluster-attention',
            'cluster-identities',
            'cluster-best-practices',
            'cluster-api-resources',
          ]).toContain(entry.domain);
          expect(inventory.behaviorClass).toBe(
            DOORBELL_BEHAVIOR_CLASSES[entry.domain] ?? 'snapshot-table'
          );
          expect(inventory.streamSemantics).toEqual(
            expect.arrayContaining(['snapshot-replace', 'change-signal'])
          );
          break;
        case 'snapshot':
          expect(['resource-stream-table', 'complete-resync-stream', 'log-stream']).not.toContain(
            inventory.behaviorClass
          );
          if (inventory.behaviorClass === 'catalog-snapshot') {
            expect(entry.domain).toBe('catalog-diff');
            expect(entry.frontend.orchestrator).toBe('snapshot');
            expect(entry.frontend.diagnosticsStream).toBeNull();
            expect(inventory.payloadOwner).toBe('backend/objectcatalog.Service');
            expect(inventory.cachePolicy).toBe('external-catalog-cache-with-merge');
            expect(inventory.streamSemantics).toEqual(['snapshot-replace']);
            expect(inventory.coverageContract).toBe('catalog-snapshot-query');
          }
          if (inventory.behaviorClass === 'event-snapshot') {
            expect(entry.domain).toBe('object-events');
            expect(entry.frontend.orchestrator).toBe('snapshot');
            expect(entry.frontend.diagnosticsStream).toBeNull();
            expect(inventory.payloadOwner).toBe('backend/refresh/snapshot.ObjectEventsBuilder');
            expect(inventory.cachePolicy).toBe('snapshot-cache');
            expect(inventory.streamSemantics).toEqual(['snapshot-replace']);
            expect(inventory.coverageContract).toBe('event-snapshot-payload');
          }
          if (inventory.behaviorClass === 'detail-payload') {
            expect(entry.domain).toBe('object-yaml');
            expect(inventory.cachePolicy).toBe('snapshot-cache-plus-provider-cache');
            expect(inventory.streamSemantics).toEqual(['snapshot-replace']);
            expect(inventory.coverageContract).toBe('detail-payload-shape');
          }
          if (inventory.behaviorClass === 'helm-content-payload') {
            expect(['object-helm-manifest', 'object-helm-values']).toContain(entry.domain);
            expect(inventory.cachePolicy).toBe('snapshot-cache-plus-provider-cache');
            expect(inventory.streamSemantics).toEqual(['snapshot-replace']);
            expect(inventory.coverageContract).toBe('helm-content-shape');
          }
          if (inventory.behaviorClass === 'graph-payload') {
            expect(entry.domain).toBe('object-map');
            expect(inventory.payloadOwner).toBe('backend/refresh/snapshot.objectMapBuilder');
            expect(inventory.cachePolicy).toBe('snapshot-cache');
            expect(inventory.streamSemantics).toEqual(['snapshot-replace']);
            expect(inventory.coverageContract).toBe('graph-payload-identity');
          }
          if (inventory.behaviorClass === 'operation-state') {
            expect(entry.domain).toBe('object-maintenance');
            expect(inventory.payloadOwner).toBe('backend/refresh/snapshot.NodeMaintenanceBuilder');
            expect(inventory.cachePolicy).toBe('snapshot-cache-bypass');
            expect(inventory.streamSemantics).toEqual(['snapshot-replace']);
            expect(inventory.coverageContract).toBe('operation-state-transitions');
          }
          break;
        default:
          expect.fail(`Unknown orchestrator kind ${entry.frontend.orchestrator}`);
      }
    }
  });
});
