/**
 * frontend/src/shared/actions/objectActionPolicy.test.ts
 *
 * Verifies object-action policy decisions independently from menu rendering so
 * availability rules remain centralized and testable.
 */

import { describe, expect, expectTypeOf, it } from 'vitest';
import { OBJECT_ACTION_IDS } from './objectActionContract';
import {
  type ObjectActionData,
  objectActionPolicyIds,
  resolveObjectActionPolicy,
} from './objectActionPolicy';

const allowed = { allowed: true, pending: false };
const denied = { allowed: false, pending: false };

const deployment = (overrides: Partial<ObjectActionData> = {}): ObjectActionData => ({
  kind: 'Deployment',
  group: 'apps',
  version: 'v1',
  name: 'api',
  namespace: 'apps',
  clusterId: 'cluster-a',
  hpaManaged: false,
  ...overrides,
});

describe('resolveObjectActionPolicy', () => {
  it('requires cluster and GVK identity in action data', () => {
    expectTypeOf<Pick<ObjectActionData, 'clusterId' | 'group' | 'version'>>().toEqualTypeOf<{
      clusterId: string;
      group: string;
      version: string;
    }>();
  });

  it('selects normal scale only when HPA ownership is known false', () => {
    const policy = resolveObjectActionPolicy({
      object: deployment(),
      context: 'gridtable',
      handlers: { scale: true },
      permissions: { scale: allowed },
    });

    expect(policy.scaleActionId).toBe(OBJECT_ACTION_IDS.scale);
    expect(objectActionPolicyIds(policy)).toContain(OBJECT_ACTION_IDS.scale);
  });

  it('selects scale-to-zero or resume-from-zero for HPA-managed workloads', () => {
    expect(
      resolveObjectActionPolicy({
        object: deployment({ hpaManaged: true, desiredReplicas: 3 }),
        context: 'object-panel',
        handlers: { scaleToZero: true, resumeFromZero: true },
        permissions: { scale: allowed },
      }).scaleActionId
    ).toBe(OBJECT_ACTION_IDS.scaleToZero);

    expect(
      resolveObjectActionPolicy({
        object: deployment({ hpaManaged: true, desiredReplicas: 0 }),
        context: 'object-panel',
        handlers: { scaleToZero: true, resumeFromZero: true },
        permissions: { scale: allowed },
      }).scaleActionId
    ).toBe(OBJECT_ACTION_IDS.resumeFromZero);
  });

  it('shows port-forward only when target facts and permission both allow it', () => {
    expect(
      resolveObjectActionPolicy({
        object: deployment({ group: 'apps', version: 'v1' }),
        context: 'gridtable',
        handlers: { portForward: true },
        permissions: { portForward: allowed },
      }).portForwardEnabled
    ).toBe(true);

    expect(
      resolveObjectActionPolicy({
        object: deployment({ group: 'apps', version: 'v1' }),
        context: 'gridtable',
        handlers: { portForward: true },
        permissions: { portForward: denied },
      }).portForwardEnabled
    ).toBe(false);
  });

  it('uses exact supported target GVKs for port-forward availability', () => {
    const supportedTargets: ObjectActionData[] = [
      {
        kind: 'Pod',
        group: '',
        version: 'v1',
        name: 'api',
        namespace: 'apps',
        clusterId: 'cluster-a',
      },
      {
        kind: 'Service',
        group: '',
        version: 'v1',
        name: 'api',
        namespace: 'apps',
        clusterId: 'cluster-a',
      },
      deployment({ group: 'apps', version: 'v1' }),
      deployment({ kind: 'StatefulSet', group: 'apps', version: 'v1' }),
      deployment({ kind: 'DaemonSet', group: 'apps', version: 'v1' }),
    ];

    for (const object of supportedTargets) {
      const policy = resolveObjectActionPolicy({
        object,
        context: 'gridtable',
        handlers: { portForward: true },
        permissions: { portForward: allowed },
      });

      expect(policy.portForward.show, object.kind).toBe(true);
      expect(policy.portForwardEnabled, object.kind).toBe(true);
    }

    const staleDeployment = resolveObjectActionPolicy({
      object: deployment({ group: 'extensions', version: 'v1beta1' }),
      context: 'gridtable',
      handlers: { portForward: true },
      permissions: { portForward: allowed },
    });
    expect(staleDeployment.portForward.show).toBe(false);
    expect(staleDeployment.portForwardEnabled).toBe(false);

    const replicaSet = resolveObjectActionPolicy({
      object: deployment({ kind: 'ReplicaSet', group: 'apps', version: 'v1' }),
      context: 'gridtable',
      handlers: { portForward: true },
      permissions: { portForward: allowed },
    });
    expect(replicaSet.portForward.show).toBe(false);
    expect(replicaSet.portForwardEnabled).toBe(false);
  });

  it('offers Copy Files only for a core/v1 Pod, directly after Port Forward', () => {
    const copyFilesFor = (object: ObjectActionData) =>
      resolveObjectActionPolicy({
        object,
        context: 'gridtable',
        handlers: { portForward: true, copyFiles: true },
        permissions: { portForward: allowed, copyFiles: allowed },
      });
    const pod = deployment({ kind: 'Pod', group: '', version: 'v1' });

    const podPolicy = copyFilesFor(pod);
    expect(podPolicy.copyFilesEnabled).toBe(true);
    expect(objectActionPolicyIds(podPolicy)).toEqual([
      OBJECT_ACTION_IDS.portForward,
      OBJECT_ACTION_IDS.copyFiles,
    ]);

    // A Deployment forwards ports but has no container of its own to copy from.
    expect(objectActionPolicyIds(copyFilesFor(deployment()))).toEqual([
      OBJECT_ACTION_IDS.portForward,
    ]);
    // A custom resource that shares the kind name is not a Pod.
    expect(
      copyFilesFor(deployment({ kind: 'Pod', group: 'example.com', version: 'v1' }))
        .copyFilesEnabled
    ).toBe(false);
    // The dialog cannot address a pod without its cluster and namespace.
    expect(copyFilesFor({ ...pod, namespace: undefined }).copyFilesEnabled).toBe(false);
    expect(copyFilesFor({ ...pod, clusterId: ' ' }).copyFilesEnabled).toBe(false);
  });

  it('withholds Copy Files until the exec permission is settled and allowed', () => {
    const copyFilesWith = (copyFiles: { allowed: boolean; pending: boolean } | null) =>
      resolveObjectActionPolicy({
        object: deployment({ kind: 'Pod', group: '', version: 'v1' }),
        context: 'object-panel',
        handlers: { copyFiles: true },
        permissions: { copyFiles },
      });

    expect(copyFilesWith(denied).copyFilesEnabled).toBe(false);
    expect(copyFilesWith(null).copyFilesEnabled).toBe(false);
    const pending = copyFilesWith({ allowed: false, pending: true });
    expect(pending.copyFilesEnabled).toBe(false);
    // The menu shows its awaiting-permissions header for a pod whose only open check is exec.
    expect(pending.anyPending).toBe(true);
    expect(pending.hasActionSection).toBe(true);
  });

  it('does not grant built-in workload actions to a different GVK with the same kind', () => {
    const policy = resolveObjectActionPolicy({
      object: deployment({ group: 'example.com', version: 'v1' }),
      context: 'gridtable',
      handlers: { restart: true, rollback: true, scale: true },
      permissions: { restart: allowed, rollback: allowed, scale: allowed },
    });

    expect(objectActionPolicyIds(policy)).not.toContain(OBJECT_ACTION_IDS.restart);
    expect(objectActionPolicyIds(policy)).not.toContain(OBJECT_ACTION_IDS.rollback);
    expect(objectActionPolicyIds(policy)).not.toContain(OBJECT_ACTION_IDS.scale);
  });

  it('uses node facts and permissions to choose cordon versus uncordon', () => {
    expect(
      resolveObjectActionPolicy({
        object: {
          kind: 'Node',
          group: '',
          version: 'v1',
          name: 'worker-1',
          clusterId: 'cluster-a',
        },
        context: 'gridtable',
        handlers: { cordon: true },
        permissions: { cordon: allowed },
      }).cordonActionId
    ).toBe(OBJECT_ACTION_IDS.cordon);

    expect(
      resolveObjectActionPolicy({
        object: {
          kind: 'Node',
          group: '',
          version: 'v1',
          name: 'worker-1',
          clusterId: 'cluster-a',
          unschedulable: true,
        },
        context: 'gridtable',
        handlers: { cordon: true },
        permissions: { cordon: allowed },
      }).cordonActionId
    ).toBe(OBJECT_ACTION_IDS.uncordon);
  });

  // A Pod's Overview links its node as kind "node" (descriptors/pod.tsx), and
  // object refs keep the kind as given, so the Node panel opened from that link
  // must offer the same actions as one opened from the Nodes table.
  it('offers node actions whatever the case of the node kind', () => {
    const policy = resolveObjectActionPolicy({
      object: { kind: 'node', group: '', version: 'v1', name: 'worker-1', clusterId: 'cluster-a' },
      context: 'object-panel',
      handlers: { cordon: true, drain: true },
      permissions: { cordon: allowed, drain: allowed },
    });

    expect(policy.normalizedKind).toBe('Node');
    expect(policy.cordonActionId).toBe(OBJECT_ACTION_IDS.cordon);
    expect(policy.drainEnabled).toBe(true);
  });

  it('keeps suspended CronJob trigger visible but disabled', () => {
    const policy = resolveObjectActionPolicy({
      object: {
        kind: 'CronJob',
        group: 'batch',
        version: 'v1',
        name: 'backup',
        namespace: 'default',
        clusterId: 'cluster-a',
        status: 'Suspended',
      },
      context: 'gridtable',
      handlers: { trigger: true },
      permissions: { trigger: allowed },
    });

    expect(policy.triggerEnabled).toBe(true);
    expect(policy.triggerDisabled).toBe(true);
  });
});
