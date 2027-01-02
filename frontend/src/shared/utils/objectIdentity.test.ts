import type * as readers from '@core/data-access';
import type { ResourceRef } from '@core/refresh/types';
import type { ObjectPanelRef } from '@modules/object-panel/objectPanelRef';
import type { ObjectActionRequest } from '@shared/actions/objectActionClient';
import { describe, expect, expectTypeOf, it } from 'vitest';

import type { KubernetesObjectReference } from '@/types/view-state';
import {
  assertObjectRefHasRequiredIdentity,
  buildCanonicalObjectRowKey,
  buildObjectReference,
  buildRelatedObjectReference,
  buildRequiredCanonicalObjectRowKey,
  buildRequiredObjectReference,
  buildRequiredRelatedObjectReference,
  type ClusterObjectReference,
  type ResolvedObjectReference,
} from './objectIdentity';

describe('objectIdentity', () => {
  it.each([
    buildObjectReference,
    buildRequiredObjectReference,
    buildRelatedObjectReference,
    buildRequiredRelatedObjectReference,
  ])('does not invent a built-in version for a custom group in %s', (build) => {
    const input = {
      kind: 'ConfigMap',
      name: 'settings',
      namespace: 'team-a',
      clusterId: 'Alpha:ctx',
      group: 'custom.example.com',
    };
    expect(() => build(input)).toThrow(/missing version/);
    expect(build({ ...input, version: 'v1alpha2' })).toMatchObject({
      ...input,
      version: 'v1alpha2',
    });
  });

  it.each([
    buildObjectReference,
    buildRequiredObjectReference,
    buildRelatedObjectReference,
    buildRequiredRelatedObjectReference,
  ])('rejects a non-core kind explicitly assigned to the core group in %s', (build) => {
    expect(() =>
      build({
        kind: 'Deployment',
        name: 'api',
        clusterId: 'Alpha:ctx',
        group: '',
        version: 'v1',
      })
    ).toThrow(/missing group/);
  });

  it.each([buildRelatedObjectReference, buildRequiredRelatedObjectReference])(
    'preserves an explicit core group over apiVersion defaults in %s',
    (build) => {
      expect(
        build({
          kind: 'Pod',
          name: 'api',
          clusterId: 'Alpha:ctx',
          group: '',
          version: 'v1',
          apiVersion: 'custom.example.com/v2',
        })
      ).toMatchObject({ group: '', version: 'v1', clusterId: 'Alpha:ctx' });
    }
  );

  it('builds a canonical object reference for built-in kinds', () => {
    expect(
      buildObjectReference({
        kind: 'Pod',
        name: 'api',
        namespace: 'team-a',
        clusterId: 'alpha:ctx',
      })
    ).toEqual({
      kind: 'Pod',
      kindAlias: undefined,
      name: 'api',
      namespace: 'team-a',
      clusterId: 'alpha:ctx',
      clusterName: undefined,
      group: '',
      version: 'v1',
      resource: undefined,
      uid: undefined,
    });
  });

  it('preserves explicit group/version for custom resources', () => {
    expect(
      buildObjectReference({
        kind: 'DBInstance',
        name: 'db-a',
        namespace: 'ops',
        clusterId: 'alpha:ctx',
        group: 'rds.services.k8s.aws',
        version: 'v1alpha1',
      })
    ).toEqual(
      expect.objectContaining({
        group: 'rds.services.k8s.aws',
        version: 'v1alpha1',
      })
    );
  });

  it('builds canonical row keys from GVKNN identity', () => {
    expect(
      buildCanonicalObjectRowKey({
        kind: 'DBInstance',
        name: 'db-a',
        namespace: 'ops',
        clusterId: 'alpha:ctx',
        group: 'rds.services.k8s.aws',
        version: 'v1alpha1',
      })
    ).toBe('alpha:ctx|rds.services.k8s.aws/v1alpha1/DBInstance/ops/db-a');
  });

  it('requires clusterId for strict object references', () => {
    expect(() =>
      buildRequiredObjectReference({
        kind: 'Pod',
        name: 'api',
        namespace: 'team-a',
      })
    ).toThrow(/clusterId/);
  });

  it('uses a fallback clusterId for strict object references', () => {
    expect(
      buildRequiredObjectReference(
        {
          kind: 'Pod',
          name: 'api',
          namespace: 'team-a',
        },
        { fallbackClusterId: 'alpha:ctx' }
      )
    ).toEqual(
      expect.objectContaining({
        kind: 'Pod',
        clusterId: 'alpha:ctx',
        group: '',
        version: 'v1',
      })
    );
  });

  it('builds strict canonical row keys with a required clusterId', () => {
    expect(
      buildRequiredCanonicalObjectRowKey({
        kind: 'Pod',
        name: 'api',
        namespace: 'team-a',
        clusterId: 'alpha:ctx',
      })
    ).toBe('alpha:ctx|/v1/Pod/team-a/api');
  });

  it('throws when a custom resource omits version', () => {
    expect(() =>
      buildObjectReference({
        kind: 'DBInstance',
        name: 'db-a',
        namespace: 'ops',
        clusterId: 'alpha:ctx',
      })
    ).toThrow(/missing version/);
  });

  it('throws when a custom resource has version but omits group', () => {
    expect(() =>
      buildObjectReference({
        kind: 'DBInstance',
        name: 'db-a',
        namespace: 'ops',
        clusterId: 'alpha:ctx',
        version: 'v1alpha1',
      })
    ).toThrow(/missing group/);
  });

  it('carries non-identity extras through real object references', () => {
    expect(
      buildObjectReference(
        {
          kind: 'Pod',
          name: 'api',
          namespace: 'team-a',
          clusterId: 'alpha:ctx',
        },
        { portForwardAvailable: true }
      )
    ).toEqual(
      expect.objectContaining({
        kind: 'Pod',
        group: '',
        version: 'v1',
        portForwardAvailable: true,
      })
    );
  });

  it('builds related-object references from explicit apiVersion', () => {
    expect(
      buildRelatedObjectReference({
        kind: 'HorizontalPodAutoscaler',
        name: 'web',
        namespace: 'apps',
        clusterId: 'alpha:ctx',
        apiVersion: 'autoscaling/v2',
      })
    ).toEqual(
      expect.objectContaining({
        group: 'autoscaling',
        version: 'v2',
      })
    );
  });

  it('falls back to built-in GVK when related-object apiVersion is omitted', () => {
    expect(
      buildRelatedObjectReference({
        kind: 'Pod',
        name: 'api',
        namespace: 'team-a',
        clusterId: 'alpha:ctx',
      })
    ).toEqual(
      expect.objectContaining({
        group: '',
        version: 'v1',
      })
    );
  });

  it('requires clusterId for strict related-object references', () => {
    expect(() =>
      buildRequiredRelatedObjectReference({
        kind: 'Deployment',
        name: 'api',
        namespace: 'team-a',
      })
    ).toThrow(/clusterId/);
  });

  it('uses fallback clusterId and explicit apiVersion for strict related-object references', () => {
    expect(
      buildRequiredRelatedObjectReference(
        {
          kind: 'DBInstance',
          name: 'db-a',
          namespace: 'ops',
          apiVersion: 'rds.services.k8s.aws/v1alpha1',
        },
        { fallbackClusterId: 'alpha:ctx' }
      )
    ).toEqual(
      expect.objectContaining({
        kind: 'DBInstance',
        clusterId: 'alpha:ctx',
        group: 'rds.services.k8s.aws',
        version: 'v1alpha1',
      })
    );
  });
});

describe('ClusterObjectReference', () => {
  // Checked by tsc. Assert the actual boundary types independently of the
  // shared wire type, so making a field optional there fails this contract.
  it('requires cluster and GVK at read, action and panel boundaries', () => {
    type KindIdentity = { clusterId: string; group: string; version: string; kind: string };
    type ObjectReader =
      | typeof readers.readPodContainers
      | typeof readers.readTargetPortsForRef
      | typeof readers.readContainerDirectory
      | typeof readers.readCatalogObjectMatchForRef
      | typeof readers.readNodeCostEstimate
      | typeof readers.readNodeLogDiscovery
      | typeof readers.readNodeLogs
      | typeof readers.readRevisionHistoryForRef
      | typeof readers.readWorkloadHPAManagedForRef;
    type Target =
      | Parameters<ObjectReader>[0]
      | readers.CustomCatalogHydrationRow
      | ObjectActionRequest['target']
      | ObjectPanelRef;
    type SchemaTarget = Parameters<typeof readers.readKindSchema | typeof readers.readKindField>[0];
    type KindTarget = ResourceRef | SchemaTarget | Target;
    expectTypeOf<KindTarget>().toMatchTypeOf<KindIdentity>();
    expectTypeOf<SchemaTarget>().toMatchTypeOf<{ resource: string }>();
    expectTypeOf<Target>().toMatchTypeOf<KindIdentity & { name: string }>();
    // An any-typed field is assignable to string but loses the guarantee.
    expectTypeOf<KindTarget[keyof KindIdentity]>().toEqualTypeOf<string>();
    expectTypeOf<Target['name']>().toEqualTypeOf<string>();
    // Scope is optional for cluster-wide kinds. Every boundary must still
    // carry it for a namespaced object. An optional field alone accepts Omit.
    expectTypeOf<string>().toMatchTypeOf<Target['namespace']>();
    expectTypeOf<NonNullable<Target['namespace']>>().toEqualTypeOf<string>();

    const ref: ClusterObjectReference = buildRequiredObjectReference({
      kind: 'Pod',
      name: 'api',
      namespace: 'team-a',
      clusterId: 'alpha:ctx',
    });
    // Compile-level: clusterId survives the strict builder as a required string.
    const clusterId: string = ref.clusterId;
    expect(clusterId).toBe('alpha:ctx');

    // Bind through the non-generic type first: assigning the generic builder
    // call directly would let TS infer its TExtras from the target and defeat
    // the check.
    const resolved: ResolvedObjectReference = buildObjectReference({
      kind: 'Pod',
      name: 'api',
    });
    expectTypeOf<ResolvedObjectReference>().not.toMatchTypeOf<ClusterObjectReference>();
    expect(() => assertObjectRefHasRequiredIdentity(resolved)).toThrow(/clusterId/);
  });
});

describe('assertObjectRefHasRequiredIdentity', () => {
  it('accepts complete core built-in refs with an explicit empty group', () => {
    expect(() =>
      assertObjectRefHasRequiredIdentity({
        clusterId: 'cluster-a',
        group: '',
        version: 'v1',
        kind: 'Pod',
        namespace: 'default',
        name: 'api',
      })
    ).not.toThrow();
  });

  it('narrows a loose reference to ClusterObjectReference', () => {
    const ref: KubernetesObjectReference = {
      clusterId: 'cluster-a',
      group: '',
      version: 'v1',
      kind: 'Pod',
      namespace: 'default',
      name: 'api',
    };
    assertObjectRefHasRequiredIdentity(ref);
    // Compile-level: past the assert, clusterId is a required string.
    const clusterId: string = ref.clusterId;
    expect(clusterId).toBe('cluster-a');
  });

  it('requires the group field even when the group is empty for core built-ins', () => {
    expect(() =>
      assertObjectRefHasRequiredIdentity({
        clusterId: 'cluster-a',
        version: 'v1',
        kind: 'Pod',
        namespace: 'default',
        name: 'api',
      })
    ).toThrow(/missing group/);
  });

  it('rejects custom-resource refs with version but no group', () => {
    expect(() =>
      assertObjectRefHasRequiredIdentity({
        clusterId: 'cluster-a',
        group: '',
        version: 'v1alpha1',
        kind: 'DBInstance',
        namespace: 'default',
        name: 'primary',
      })
    ).toThrow(/missing group/);
  });

  it('requires concrete object identity fields before opening a panel', () => {
    expect(() =>
      assertObjectRefHasRequiredIdentity({
        group: 'apps',
        version: 'v1',
        kind: 'Deployment',
        name: 'api',
      })
    ).toThrow(/clusterId/);

    expect(() =>
      assertObjectRefHasRequiredIdentity({
        clusterId: 'cluster-a',
        group: 'apps',
        version: 'v1',
        kind: 'Deployment',
      })
    ).toThrow(/name/);
  });

  it('requires synthetic refs to carry canonical group/version identity', () => {
    expect(() =>
      assertObjectRefHasRequiredIdentity({
        clusterId: 'cluster-a',
        kind: 'HelmRelease',
        namespace: 'default',
        name: 'demo',
      })
    ).toThrow(/missing version/);

    expect(() =>
      assertObjectRefHasRequiredIdentity({
        clusterId: 'cluster-a',
        group: 'helm.sh',
        version: 'v3',
        kind: 'HelmRelease',
        namespace: 'default',
        name: 'demo',
      })
    ).not.toThrow();
  });
});
