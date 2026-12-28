/**
 * Frontend helpers for the backend-generated object-action catalog.
 */

import type { KindPanelLogs } from '@shared/kinds/kindFacets';
import {
  type CapabilityDescriptor,
  getPermissionKey,
  type PermissionMap,
} from '@/core/capabilities';
import {
  type GeneratedObjectActionDefinition,
  type GeneratedObjectActionPermission,
  type MutatingObjectActionId,
  NODE_ACTION_PERMISSIONS,
  OBJECT_ACTION_DEFINITIONS,
  OBJECT_ACTION_IDS,
  type ObjectActionId,
  type ObjectActionName,
  type ObjectActionPayloadField,
  type ObjectActionPermissionSlot,
  POD_EXEC_PERMISSIONS,
} from './objectActions.generated';

export {
  FAMILY_ACTION_DEFINITIONS,
  FAMILY_WEB_LINK_DEFINITIONS,
  MUTATING_OBJECT_ACTION_IDS,
  OBJECT_ACTIONS,
  UID_BOUND_OBJECT_ACTIONS,
} from './objectActions.generated';
export type {
  MutatingObjectActionId,
  ObjectActionId,
  ObjectActionName,
  ObjectActionPayloadField,
  ObjectActionPermissionSlot,
};
export { OBJECT_ACTION_IDS };

export interface ObjectActionIdentitySource {
  clusterId?: string | null;
  group?: string | null;
  version?: string | null;
  kind?: string | null;
  namespace?: string | null;
  name?: string | null;
}

export interface ObjectActionPermissionDescriptor {
  id: string;
  // Copy Files, Edit YAML, Open Logs, and Open Shell are gated here without being
  // RunObjectAction actions.
  actionId: ObjectActionId;
  slot: ObjectActionPermissionSlot;
  clusterId?: string;
  group?: string;
  version?: string;
  resourceKind: string;
  verb: string;
  namespace?: string;
  name?: string;
  subresource?: string;
}

export interface ObjectActionRunContract extends GeneratedObjectActionDefinition {
  actionId: MutatingObjectActionId;
  backendAction: ObjectActionName;
  payloadFields: readonly ObjectActionPayloadField[];
  permission: GeneratedObjectActionPermission;
  frontendPermission: string;
  backendPermission: string;
  deniedReason: string;
}

const trimOptional = (value: string | null | undefined): string | undefined => {
  const trimmed = value?.trim() ?? '';
  return trimmed || undefined;
};

const sourceGroup = (source: ObjectActionIdentitySource): string | undefined =>
  source.group === null || source.group === undefined ? undefined : source.group.trim();

const requiredRunContract = (actionId: MutatingObjectActionId): ObjectActionRunContract => {
  const definition: GeneratedObjectActionDefinition = OBJECT_ACTION_DEFINITIONS[actionId];
  if (
    !definition.backendAction ||
    !definition.payloadFields ||
    !definition.permission ||
    !definition.frontendPermission ||
    !definition.backendPermission ||
    !definition.deniedReason
  ) {
    throw new Error(`Generated object-action contract is incomplete for ${actionId}`);
  }
  return { actionId, ...definition } as ObjectActionRunContract;
};

const buildPermissionDescriptor = (
  actionId: ObjectActionId,
  permission: GeneratedObjectActionPermission,
  source: ObjectActionIdentitySource
): ObjectActionPermissionDescriptor | null => {
  const resourceKind = permission.resourceKind ?? trimOptional(source.kind);
  if (!resourceKind) {
    return null;
  }
  return {
    id: permission.id,
    actionId,
    slot: permission.slot,
    clusterId: trimOptional(source.clusterId),
    group: permission.group ?? sourceGroup(source),
    version: permission.version ?? trimOptional(source.version),
    resourceKind,
    verb: permission.verb,
    namespace: permission.namespace ? trimOptional(source.namespace) : undefined,
    name: permission.name ? trimOptional(source.name) : undefined,
    subresource: permission.subresource,
  };
};

export const objectActionLabel = (id: ObjectActionId): string =>
  OBJECT_ACTION_DEFINITIONS[id].label;

export const objectActionInvolvedObjectLabel = (kind: string): string => `View ${kind}`;

export const objectActionContract = (actionId: MutatingObjectActionId): ObjectActionRunContract =>
  requiredRunContract(actionId);

export const objectActionBackendAction = (actionId: MutatingObjectActionId): ObjectActionName =>
  requiredRunContract(actionId).backendAction;

export const objectActionPayloadFields = (
  actionId: MutatingObjectActionId
): readonly ObjectActionPayloadField[] => requiredRunContract(actionId).payloadFields;

export const buildObjectActionPermissionDescriptor = (
  actionId: MutatingObjectActionId,
  source: ObjectActionIdentitySource
): ObjectActionPermissionDescriptor | null =>
  buildPermissionDescriptor(actionId, requiredRunContract(actionId).permission, source);

const toCapabilityDescriptor = (
  descriptor: ObjectActionPermissionDescriptor | null
): CapabilityDescriptor | null => {
  if (!descriptor) {
    return null;
  }
  return {
    id: descriptor.id,
    clusterId: descriptor.clusterId,
    verb: descriptor.verb,
    group: descriptor.group,
    version: descriptor.version,
    resourceKind: descriptor.resourceKind,
    namespace: descriptor.namespace,
    name: descriptor.name,
    subresource: descriptor.subresource,
  };
};

export const buildObjectActionCapabilityDescriptor = (
  actionId: MutatingObjectActionId,
  source: ObjectActionIdentitySource
): CapabilityDescriptor | null =>
  toCapabilityDescriptor(buildObjectActionPermissionDescriptor(actionId, source));

/**
 * Patch on the object itself, which the YAML tab's save needs: it gates the
 * tab's Edit button and Edit YAML in object menus.
 */
export const buildEditYamlPermissionDescriptor = (
  source: ObjectActionIdentitySource
): ObjectActionPermissionDescriptor | null =>
  buildPermissionDescriptor(
    OBJECT_ACTION_IDS.editYaml,
    OBJECT_ACTION_DEFINITIONS[OBJECT_ACTION_IDS.editYaml].permission,
    source
  );

export const buildEditYamlCapabilityDescriptor = (
  source: ObjectActionIdentitySource
): CapabilityDescriptor | null => toCapabilityDescriptor(buildEditYamlPermissionDescriptor(source));

/**
 * Get on pods/log, which container logs read: the pod's own for a pod, any pod's
 * in the namespace for an object whose owned pods' logs it shows. It gates the
 * panel's Logs tab and Open Logs in object menus; node logs need no such grant.
 */
export const buildViewLogsPermissionDescriptor = (
  source: ObjectActionIdentitySource,
  logs: KindPanelLogs
): ObjectActionPermissionDescriptor | null => {
  if (logs !== 'pod' && logs !== 'owned-pods') {
    return null;
  }
  const descriptor = buildPermissionDescriptor(
    OBJECT_ACTION_IDS.viewLogs,
    OBJECT_ACTION_DEFINITIONS[OBJECT_ACTION_IDS.viewLogs].permission,
    source
  );
  return descriptor && logs === 'owned-pods' ? { ...descriptor, name: undefined } : descriptor;
};

export const buildViewLogsCapabilityDescriptor = (
  source: ObjectActionIdentitySource,
  logs: KindPanelLogs
): CapabilityDescriptor | null =>
  toCapabilityDescriptor(buildViewLogsPermissionDescriptor(source, logs));

export const buildNodeActionPermissionDescriptorMap = (
  source: ObjectActionIdentitySource
): {
  nodeGet: ObjectActionPermissionDescriptor;
  nodePatch: ObjectActionPermissionDescriptor;
  podEvictionCreate: ObjectActionPermissionDescriptor;
  podDelete: ObjectActionPermissionDescriptor;
} => {
  const descriptors = NODE_ACTION_PERMISSIONS.map(({ permission }) => {
    const actionId =
      permission.slot === 'cordon' ? OBJECT_ACTION_IDS.cordon : OBJECT_ACTION_IDS.drain;
    return buildPermissionDescriptor(actionId, permission, source);
  });
  const [nodeGet, nodePatch, podEvictionCreate, podDelete] = descriptors;
  if (!nodeGet || !nodePatch || !podEvictionCreate || !podDelete) {
    throw new Error('Generated node action permission contract is incomplete');
  }
  return { nodeGet, nodePatch, podEvictionCreate, podDelete };
};

/**
 * The alternative pods/exec grants behind Copy Files and Open Shell, in the pod's namespace.
 * Any one of them is enough, as the backend's own exec check accepts either.
 */
export const buildPodExecPermissionDescriptors = (
  source: ObjectActionIdentitySource
): ObjectActionPermissionDescriptor[] =>
  POD_EXEC_PERMISSIONS.map(({ permission }) =>
    buildPermissionDescriptor(OBJECT_ACTION_IDS.copyFiles, permission, source)
  ).filter((descriptor) => descriptor !== null);

/** The permission map's answer for an action permission descriptor; null when not yet answered. */
export const objectActionPermissionStatus = (
  permissionMap: PermissionMap,
  descriptor: ObjectActionPermissionDescriptor | null
): { allowed: boolean; pending: boolean } | null => {
  if (!descriptor) {
    return null;
  }
  return (
    permissionMap.get(
      getPermissionKey(
        descriptor.resourceKind,
        descriptor.verb,
        descriptor.namespace ?? null,
        descriptor.subresource ?? null,
        descriptor.clusterId ?? null,
        descriptor.group ?? null,
        descriptor.version ?? null
      )
    ) ?? null
  );
};
