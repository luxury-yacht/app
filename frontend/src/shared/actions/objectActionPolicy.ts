/**
 * frontend/src/shared/actions/objectActionPolicy.ts
 *
 * Centralizes object-action availability rules so menus, controllers, and
 * tests share one policy for supported kinds, permission state, and row facts.
 */

import type { FamilyActionAvailability, FamilyWebLink, ResourceLink } from '@core/refresh/types';
import {
  type KindPanelLogs,
  lookupKindFacets,
  offersEventsTab,
  offersYamlTab,
} from '@shared/kinds/kindFacets';
import { lookupObjectActionKindCapability } from './objectActionCapabilities';
import {
  FAMILY_ACTION_DEFINITIONS,
  FAMILY_WEB_LINK_DEFINITIONS,
  OBJECT_ACTION_IDS,
  type ObjectActionId,
} from './objectActionContract';

/** The add-on (family) actions an object's details or table row offer. */
export interface ObjectFamilyActions {
  /** UID of the object they were judged on; the actions are held to it. */
  uid?: string;
  offered: readonly FamilyActionAvailability[];
}

/** The family actions offered for the object with this UID, if any. */
export const objectFamilyActions = (
  uid: string | undefined,
  offered: readonly FamilyActionAvailability[] | undefined
): ObjectFamilyActions | undefined =>
  offered?.length ? { uid: uid || undefined, offered } : undefined;

/** A family action the menu shows, labeled from the generated vocabulary. */
export interface FamilyActionItem {
  id: string;
  label: string;
  disabledReason?: string;
}

/**
 * A page of an add-on's own web UI the menu opens, labeled from the generated
 * vocabulary: its address, or the reason it cannot be opened.
 */
export interface FamilyWebLinkItem {
  id: string;
  label: string;
  url?: string;
  disabledReason?: string;
}

export interface ObjectActionData {
  kind: string;
  name: string;
  namespace?: string;
  clusterId: string;
  clusterName?: string;
  // API group/version for the object's kind. Required to look up CRD
  // permissions correctly: getPermissionKey only auto-resolves built-in
  // GVK from a static table, so CRD callers must thread these through
  // or the lookup key won't match the spec-emit key from
  // queryPermissionChecks and the Delete action silently disappears.
  group: string;
  version: string;
  resource?: string;
  uid?: string;
  requiresExplicitVersion?: boolean;
  explicitVersionProvided?: boolean;
  // For workload-specific actions
  status?: string;
  ready?: string;
  desiredReplicas?: number;
  // Whether the target exposes any forwardable TCP ports.
  portForwardAvailable?: boolean;
  // Whether a HorizontalPodAutoscaler targets this workload. `null`/`undefined`
  // means the action surface has not established HPA ownership yet.
  hpaManaged?: boolean | null;
  // Node-only: when true the cordon action toggles to "Uncordon".
  unschedulable?: boolean;
  // Node-only: a drain job is running, so another one would be refused.
  drainRunning?: boolean;
  // For Event-specific actions - the involved object reference (e.g., "Pod/my-pod")
  involvedObject?: string;
  involvedObjectRef?: ResourceLink;
  // The add-on actions the object's details or hydrated row offer.
  familyActions?: ObjectFamilyActions;
  // The pages of the add-on's own web UI the object's details or hydrated row offer.
  familyWebLinks?: readonly FamilyWebLink[];
}

export interface PermissionStatus {
  allowed: boolean;
  pending: boolean;
}

/** Where an object menu is shown: a table row, an object-map card, or the object's own panel. */
export type ObjectActionContext = 'gridtable' | 'object-map' | 'object-panel';

export interface ObjectActionPermissionStatuses {
  restart?: PermissionStatus | null;
  rollback?: PermissionStatus | null;
  scale?: PermissionStatus | null;
  trigger?: PermissionStatus | null;
  suspend?: PermissionStatus | null;
  delete?: PermissionStatus | null;
  portForward?: PermissionStatus | null;
  copyFiles?: PermissionStatus | null;
  editYaml?: PermissionStatus | null;
  viewLogs?: PermissionStatus | null;
  viewShell?: PermissionStatus | null;
  cordon?: PermissionStatus | null;
  drain?: PermissionStatus | null;
  familyAction?: PermissionStatus | null;
}

export interface ObjectActionHandlerAvailability {
  restart?: boolean;
  rollback?: boolean;
  scale?: boolean;
  scaleToZero?: boolean;
  resumeFromZero?: boolean;
  delete?: boolean;
  portForward?: boolean;
  copyFiles?: boolean;
  editYaml?: boolean;
  viewLogs?: boolean;
  viewEvents?: boolean;
  viewShell?: boolean;
  cordon?: boolean;
  drain?: boolean;
  trigger?: boolean;
  suspendToggle?: boolean;
  familyAction?: boolean;
}

export interface PortForwardAvailability {
  show: boolean;
  enabled: boolean;
  actionId: typeof OBJECT_ACTION_IDS.portForward;
}

export interface ObjectActionPolicy {
  normalizedKind: string;
  portForward: PortForwardAvailability;
  anyPending: boolean;
  hasActionSection: boolean;
  triggerEnabled: boolean;
  triggerDisabled: boolean;
  suspendActionId: typeof OBJECT_ACTION_IDS.suspend | typeof OBJECT_ACTION_IDS.resume | null;
  restartEnabled: boolean;
  rollbackEnabled: boolean;
  scaleActionId:
    | typeof OBJECT_ACTION_IDS.scale
    | typeof OBJECT_ACTION_IDS.scaleToZero
    | typeof OBJECT_ACTION_IDS.resumeFromZero
    | null;
  scaleActionDisabled: boolean;
  cordonActionId: typeof OBJECT_ACTION_IDS.cordon | typeof OBJECT_ACTION_IDS.uncordon | null;
  drainEnabled: boolean;
  portForwardEnabled: boolean;
  copyFilesEnabled: boolean;
  editYamlEnabled: boolean;
  viewLogsEnabled: boolean;
  viewEventsEnabled: boolean;
  viewShellEnabled: boolean;
  familyActions: FamilyActionItem[];
  familyWebLinks: FamilyWebLinkItem[];
  deleteEnabled: boolean;
}

const permissionAllows = (status: PermissionStatus | null | undefined): boolean =>
  Boolean(status?.allowed && !status.pending);

const lookupObjectCapability = (object: Pick<ObjectActionData, 'group' | 'version' | 'kind'>) => {
  return lookupObjectActionKindCapability({
    group: object.group,
    version: object.version,
    kind: object.kind,
  });
};

const resolvePortForwardAvailability = (
  object: ObjectActionData,
  handlers: ObjectActionHandlerAvailability,
  capability: ReturnType<typeof lookupObjectCapability>
): PortForwardAvailability => {
  const actionId = OBJECT_ACTION_IDS.portForward;

  if (!capability?.portForward || !handlers.portForward) {
    return { show: false, enabled: false, actionId };
  }

  if (!object.clusterId.trim() || !object.namespace) {
    return { show: true, enabled: false, actionId };
  }

  if (object.portForwardAvailable === false) {
    return { show: true, enabled: false, actionId };
  }

  return { show: true, enabled: true, actionId };
};

// Copy Files addresses one pod's containers, so it needs the kind's facet and
// the pod's cluster and namespace.
const copyFilesOffered = (
  object: ObjectActionData,
  handlers: ObjectActionHandlerAvailability,
  capability: ReturnType<typeof lookupObjectCapability>
): boolean =>
  Boolean(
    capability?.copyFiles && handlers.copyFiles && object.clusterId.trim() && object.namespace
  );

interface PanelTabActions {
  editYaml: boolean;
  /** Where Open Logs reads logs from; 'none' when it is not offered. */
  logs: KindPanelLogs;
  events: boolean;
  /** Open Shell, for kinds whose shell execs into the object (pods). */
  shell: boolean;
}

const NO_PANEL_TAB_ACTIONS: PanelTabActions = {
  editYaml: false,
  logs: 'none',
  events: false,
  shell: false,
};

// Open Logs, Open Events, Edit YAML, and Open Shell open the object's panel on
// that tab (never in the panel's own Actions menu), for kinds whose panel has
// the tab. Open Shell only shows the tab; it never starts a session.
const panelTabActionsOffered = (
  object: ObjectActionData,
  context: ObjectActionContext,
  handlers: ObjectActionHandlerAvailability
): PanelTabActions => {
  if (context === 'object-panel') {
    return NO_PANEL_TAB_ACTIONS;
  }
  const facets = lookupKindFacets(object);
  return {
    editYaml: Boolean(handlers.editYaml) && offersYamlTab(facets),
    logs: handlers.viewLogs ? (facets?.panel.logs ?? 'none') : 'none',
    events: Boolean(handlers.viewEvents) && offersEventsTab(facets),
    shell: Boolean(handlers.viewShell) && facets?.panel.shell === 'exec',
  };
};

// Which offered panel-tab items the user's permissions allow. A node's logs
// need no grant; container logs need get on pods/log; a pod shell needs exec.
const panelTabItemsEnabled = (
  panelTabs: PanelTabActions,
  permissions: ObjectActionPermissionStatuses
): Pick<
  ObjectActionPolicy,
  'editYamlEnabled' | 'viewLogsEnabled' | 'viewEventsEnabled' | 'viewShellEnabled'
> => ({
  editYamlEnabled: panelTabs.editYaml && permissionAllows(permissions.editYaml),
  viewLogsEnabled:
    panelTabs.logs === 'node' ||
    (panelTabs.logs !== 'none' && permissionAllows(permissions.viewLogs)),
  viewEventsEnabled: panelTabs.events,
  viewShellEnabled: panelTabs.shell && permissionAllows(permissions.viewShell),
});

const extractDesiredReplicas = (object: ObjectActionData): number | null => {
  if (typeof object.desiredReplicas === 'number' && Number.isFinite(object.desiredReplicas)) {
    return Math.max(0, object.desiredReplicas);
  }
  const ready = object.ready?.trim();
  if (!ready) {
    return null;
  }
  const segments = ready.split('/');
  const candidate = Number.parseInt(segments[segments.length - 1]?.trim() ?? '', 10);
  return Number.isFinite(candidate) ? Math.max(0, candidate) : null;
};

// The panel-tab items' checks count only where the item could be offered, so
// the panel's own Actions menu does not wait for them.
const hasPendingPermission = (
  permissions: ObjectActionPermissionStatuses,
  panelTabs: PanelTabActions
): boolean =>
  Boolean(
    (panelTabs.editYaml && permissions.editYaml?.pending) ||
      (panelTabs.logs !== 'none' && permissions.viewLogs?.pending) ||
      (panelTabs.shell && permissions.viewShell?.pending) ||
      permissions.restart?.pending ||
      permissions.rollback?.pending ||
      permissions.scale?.pending ||
      permissions.trigger?.pending ||
      permissions.suspend?.pending ||
      permissions.delete?.pending ||
      permissions.portForward?.pending ||
      permissions.copyFiles?.pending ||
      permissions.cordon?.pending ||
      permissions.drain?.pending ||
      permissions.familyAction?.pending
  );

const resolveSuspendActionId = (
  isCronJob: boolean,
  object: ObjectActionData,
  handlers: ObjectActionHandlerAvailability,
  permissions: ObjectActionPermissionStatuses
): ObjectActionPolicy['suspendActionId'] => {
  if (!isCronJob || !handlers.suspendToggle || !permissionAllows(permissions.suspend)) {
    return null;
  }
  return object.status === 'Suspended' ? OBJECT_ACTION_IDS.resume : OBJECT_ACTION_IDS.suspend;
};

const resolveScaleActionId = (
  capability: ReturnType<typeof lookupObjectCapability>,
  object: ObjectActionData,
  handlers: ObjectActionHandlerAvailability,
  permissions: ObjectActionPermissionStatuses
): ObjectActionPolicy['scaleActionId'] => {
  const scaleAllowed = Boolean(capability?.scale) && permissionAllows(permissions.scale);
  if (!scaleAllowed) {
    return null;
  }
  if (object.hpaManaged === true) {
    return extractDesiredReplicas(object) === 0
      ? OBJECT_ACTION_IDS.resumeFromZero
      : OBJECT_ACTION_IDS.scaleToZero;
  }
  return object.hpaManaged === false && handlers.scale ? OBJECT_ACTION_IDS.scale : null;
};

const isScaleActionDisabled = (
  actionId: ObjectActionPolicy['scaleActionId'],
  handlers: ObjectActionHandlerAvailability,
  actionLoading: boolean
): boolean =>
  Boolean(
    actionLoading ||
      (actionId === OBJECT_ACTION_IDS.scaleToZero && !handlers.scaleToZero) ||
      (actionId === OBJECT_ACTION_IDS.resumeFromZero && !handlers.resumeFromZero)
  );

const resolveCordonActionId = (
  capability: ReturnType<typeof lookupObjectCapability>,
  object: ObjectActionData,
  handlers: ObjectActionHandlerAvailability,
  permissions: ObjectActionPermissionStatuses
): ObjectActionPolicy['cordonActionId'] => {
  if (!capability?.cordon || !handlers.cordon || !permissionAllows(permissions.cordon)) {
    return null;
  }
  return object.unschedulable ? OBJECT_ACTION_IDS.uncordon : OBJECT_ACTION_IDS.cordon;
};

// The offered family actions the user may run, each labeled from the generated
// vocabulary; one the vocabulary does not know is left out.
const resolveFamilyActions = (
  object: ObjectActionData,
  handlers: ObjectActionHandlerAvailability,
  permissions: ObjectActionPermissionStatuses
): FamilyActionItem[] => {
  if (!handlers.familyAction || !permissionAllows(permissions.familyAction)) {
    return [];
  }
  return (object.familyActions?.offered ?? []).flatMap(({ id, disabledReason }) => {
    const definition = FAMILY_ACTION_DEFINITIONS[id];
    return definition ? [{ id, label: definition.label, disabledReason }] : [];
  });
};

// The offered web-UI pages, labeled from the generated vocabulary. Opening one
// writes nothing, so no permission gates it; one the vocabulary does not know is
// left out.
const resolveFamilyWebLinks = (object: ObjectActionData): FamilyWebLinkItem[] =>
  (object.familyWebLinks ?? []).flatMap(({ id, url, disabledReason }) => {
    const definition = FAMILY_WEB_LINK_DEFINITIONS[id];
    return definition ? [{ id, label: definition.label, url, disabledReason }] : [];
  });

const hasActionSection = ({
  capability,
  context,
  object,
  handlers,
  portForward,
  podExecItems,
  anyPending,
  isCronJob,
}: {
  capability: ReturnType<typeof lookupObjectCapability>;
  context: ObjectActionContext;
  object: ObjectActionData;
  handlers: ObjectActionHandlerAvailability;
  portForward: PortForwardAvailability;
  /** Open Shell or Copy Files is offered. */
  podExecItems: boolean;
  anyPending: boolean;
  isCronJob: boolean;
}): boolean =>
  Boolean(
    anyPending ||
      isCronJob ||
      (handlers.familyAction && object.familyActions?.offered.length) ||
      (capability?.restart && handlers.restart) ||
      (capability?.rollback && handlers.rollback) ||
      (capability?.scale &&
        (object.hpaManaged === true || (object.hpaManaged === false && handlers.scale))) ||
      (capability?.cordon && handlers.cordon) ||
      (capability?.drain && handlers.drain) ||
      portForward.show ||
      podExecItems ||
      (context !== 'gridtable' && handlers.delete)
  );

export const resolveObjectActionPolicy = ({
  object,
  context,
  handlers,
  permissions,
  actionLoading = false,
}: {
  object: ObjectActionData;
  context: ObjectActionContext;
  handlers: ObjectActionHandlerAvailability;
  permissions: ObjectActionPermissionStatuses;
  actionLoading?: boolean;
}): ObjectActionPolicy => {
  const capability = lookupObjectCapability(object);
  const normalizedKind = capability?.kind ?? object.kind;
  const isCronJob = Boolean(capability?.trigger || capability?.suspend);
  const portForward = resolvePortForwardAvailability(object, handlers, capability);
  const panelTabs = panelTabActionsOffered(object, context, handlers);
  const anyPending = hasPendingPermission(permissions, panelTabs);
  const triggerEnabled =
    isCronJob && Boolean(handlers.trigger) && permissionAllows(permissions.trigger);
  const triggerDisabled = object.status === 'Suspended' || actionLoading;
  const suspendActionId = resolveSuspendActionId(isCronJob, object, handlers, permissions);
  const restartEnabled =
    Boolean(capability?.restart) &&
    Boolean(handlers.restart) &&
    permissionAllows(permissions.restart);

  const rollbackEnabled =
    Boolean(capability?.rollback) &&
    Boolean(handlers.rollback) &&
    permissionAllows(permissions.rollback);
  const scaleActionId = resolveScaleActionId(capability, object, handlers, permissions);
  const scaleActionDisabled = isScaleActionDisabled(scaleActionId, handlers, actionLoading);
  const cordonActionId = resolveCordonActionId(capability, object, handlers, permissions);
  const drainEnabled =
    Boolean(capability?.drain) && Boolean(handlers.drain) && permissionAllows(permissions.drain);
  const portForwardEnabled =
    portForward.show && portForward.enabled && permissionAllows(permissions.portForward);
  const copyFiles = copyFilesOffered(object, handlers, capability);
  const copyFilesEnabled = copyFiles && permissionAllows(permissions.copyFiles);
  const deleteEnabled = Boolean(handlers.delete) && permissionAllows(permissions.delete);

  return {
    normalizedKind,
    portForward,
    anyPending,
    hasActionSection: hasActionSection({
      capability,
      context,
      object,
      handlers,
      portForward,
      podExecItems: copyFiles || panelTabs.shell,
      anyPending,
      isCronJob,
    }),
    triggerEnabled,
    triggerDisabled,
    suspendActionId,
    restartEnabled,
    rollbackEnabled,
    scaleActionId,
    scaleActionDisabled,
    cordonActionId,
    drainEnabled,
    portForwardEnabled,
    copyFilesEnabled,
    ...panelTabItemsEnabled(panelTabs, permissions),
    familyActions: resolveFamilyActions(object, handlers, permissions),
    familyWebLinks: resolveFamilyWebLinks(object),
    deleteEnabled,
  };
};

export const objectActionPolicyIds = (policy: ObjectActionPolicy): ObjectActionId[] => {
  const ids: Array<ObjectActionId | null> = [
    policy.triggerEnabled ? OBJECT_ACTION_IDS.triggerNow : null,
    policy.suspendActionId,
    policy.restartEnabled ? OBJECT_ACTION_IDS.restart : null,
    policy.rollbackEnabled ? OBJECT_ACTION_IDS.rollback : null,
    policy.scaleActionId,
    policy.cordonActionId,
    policy.drainEnabled ? OBJECT_ACTION_IDS.drain : null,
    policy.viewShellEnabled ? OBJECT_ACTION_IDS.viewShell : null,
    policy.portForward.show ? policy.portForward.actionId : null,
    policy.copyFilesEnabled ? OBJECT_ACTION_IDS.copyFiles : null,
    policy.editYamlEnabled ? OBJECT_ACTION_IDS.editYaml : null,
    policy.viewLogsEnabled ? OBJECT_ACTION_IDS.viewLogs : null,
    policy.viewEventsEnabled ? OBJECT_ACTION_IDS.viewEvents : null,
    policy.familyActions.length > 0 ? OBJECT_ACTION_IDS.familyAction : null,
    policy.deleteEnabled ? OBJECT_ACTION_IDS.delete : null,
  ];
  return ids.filter((id): id is ObjectActionId => Boolean(id));
};
