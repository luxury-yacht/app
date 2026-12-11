/**
 * frontend/src/shared/hooks/useObjectActions.tsx
 *
 * Shared utility for building context menu / actions menu items for Kubernetes objects.
 * Production callers should use useObjectActionController instead of calling this directly.
 */

import { openURL } from '@core/desktop-runtime';
import {
  OBJECT_ACTION_IDS,
  objectActionInvolvedObjectLabel,
  objectActionLabel,
} from '@shared/actions/objectActionContract';
import {
  type ObjectActionContext,
  type ObjectActionData,
  type ObjectActionPolicy,
  type PermissionStatus,
  resolveObjectActionPolicy,
} from '@shared/actions/objectActionPolicy';
import type { ContextMenuItem } from '@shared/components/ContextMenu';
import { buildObjectDiffSelection } from '@shared/components/diff/objectDiffSelection';
import { ObjectMapIcon } from '@shared/components/icons/ObjectMapIcons';
import {
  CopyFilesIcon,
  CordonIcon,
  DeleteIcon,
  DiffIcon,
  DrainIcon,
  LogsIcon,
  OpenIcon,
  PortForwardIcon,
  RestartIcon,
  RollbackIcon,
  ScaleIcon,
  ShellIcon,
} from '@shared/components/icons/SharedIcons';
import { YamlEditIcon } from '@shared/components/icons/YamlIcons';
import { resourceLinkDisplayKind } from '@shared/utils/resourceLinkIdentity';
import { eventBus } from '@/core/events';
import { reportOperationalError } from '@/utils/errorHandler';

// Action handlers
export interface ObjectActionHandlers {
  onOpen?: () => void;
  // Open the object's panel on its YAML tab, already editing.
  onEditYaml?: () => void;
  // Open the object's panel on its Logs or Events tab.
  onViewLogs?: () => void;
  onViewEvents?: () => void;
  // Pod-only: open the pod's panel on its Shell tab, without starting a session.
  onViewShell?: () => void;
  onNavigateView?: () => void;
  onRestart?: () => void;
  onRollback?: () => void;
  onScale?: () => void;
  onScaleToZero?: () => void;
  onResumeFromZero?: () => void;
  onDelete?: () => void;
  onPortForward?: () => void;
  // Pod-only: open the Copy Files dialog for the pod's containers.
  onCopyFiles?: () => void;
  // Node-only: cordon/uncordon share a single handler — the menu picks the
  // label based on object.unschedulable.
  onCordon?: () => void;
  onDrain?: () => void;
  // CronJob actions
  onTrigger?: () => void;
  onSuspendToggle?: () => void;
  // Add-on (family) actions, by the ID the object's details offer them under
  onFamilyAction?: (familyActionId: string) => void;
  // Event actions - view the involved object
  onViewInvolvedObject?: () => void;
  // Namespace actions - open the namespace's own views
  onGoToNamespace?: () => void;
  // Object map - kind-agnostic so any view can opt in. v1 only wires
  // this from NsViewWorkloads; the menu item is hidden when no handler
  // is provided so other views are unaffected until they pass it.
  onObjectMap?: () => void;
}

let nextObjectDiffRequestId = 1;

export type { ObjectActionData, PermissionStatus };

// Options for building action items
export interface BuildObjectActionsOptions {
  object: ObjectActionData;
  context: ObjectActionContext;
  handlers: ObjectActionHandlers;
  permissions: {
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
  };
  actionLoading?: boolean;
}

const compactMenuItems = (items: Array<ContextMenuItem | null | undefined>): ContextMenuItem[] =>
  items.filter((item): item is ContextMenuItem => item !== null && item !== undefined);

const buildOpenItem = ({
  context,
  handlers,
}: Pick<BuildObjectActionsOptions, 'context' | 'handlers'>): ContextMenuItem | null => {
  if ((context !== 'gridtable' && context !== 'object-map') || !handlers.onOpen) {
    return null;
  }
  return {
    actionId: OBJECT_ACTION_IDS.viewDetails,
    label: objectActionLabel(OBJECT_ACTION_IDS.viewDetails),
    icon: <OpenIcon />,
    onClick: handlers.onOpen,
  };
};

const buildEditYamlItem = (
  policy: ObjectActionPolicy,
  handlers: ObjectActionHandlers
): ContextMenuItem | null => {
  if (!policy.editYamlEnabled || !handlers.onEditYaml) {
    return null;
  }
  return {
    actionId: OBJECT_ACTION_IDS.editYaml,
    label: objectActionLabel(OBJECT_ACTION_IDS.editYaml),
    icon: <YamlEditIcon />,
    onClick: handlers.onEditYaml,
  };
};

const buildObjectMapItem = (handlers: ObjectActionHandlers): ContextMenuItem | null => {
  if (!handlers.onObjectMap) {
    return null;
  }
  return {
    actionId: OBJECT_ACTION_IDS.viewMap,
    label: objectActionLabel(OBJECT_ACTION_IDS.viewMap),
    icon: <ObjectMapIcon />,
    onClick: handlers.onObjectMap,
  };
};

const buildViewLogsItem = (
  policy: ObjectActionPolicy,
  handlers: ObjectActionHandlers
): ContextMenuItem | null => {
  if (!policy.viewLogsEnabled || !handlers.onViewLogs) {
    return null;
  }
  return {
    actionId: OBJECT_ACTION_IDS.viewLogs,
    label: objectActionLabel(OBJECT_ACTION_IDS.viewLogs),
    icon: <LogsIcon />,
    onClick: handlers.onViewLogs,
  };
};

const buildViewEventsItem = (
  policy: ObjectActionPolicy,
  handlers: ObjectActionHandlers
): ContextMenuItem | null => {
  if (!policy.viewEventsEnabled || !handlers.onViewEvents) {
    return null;
  }
  return {
    actionId: OBJECT_ACTION_IDS.viewEvents,
    label: objectActionLabel(OBJECT_ACTION_IDS.viewEvents),
    icon: <LogsIcon />,
    onClick: handlers.onViewEvents,
  };
};

const buildViewShellItem = (
  policy: ObjectActionPolicy,
  handlers: ObjectActionHandlers
): ContextMenuItem | null => {
  if (!policy.viewShellEnabled || !handlers.onViewShell) {
    return null;
  }
  return {
    actionId: OBJECT_ACTION_IDS.viewShell,
    label: objectActionLabel(OBJECT_ACTION_IDS.viewShell),
    icon: <ShellIcon />,
    onClick: handlers.onViewShell,
  };
};

const buildTableNavigationItem = ({
  context,
  handlers,
}: Pick<BuildObjectActionsOptions, 'context' | 'handlers'>): ContextMenuItem | null => {
  if (context === 'gridtable' || !handlers.onNavigateView) {
    return null;
  }
  return {
    actionId: OBJECT_ACTION_IDS.goToTable,
    label: objectActionLabel(OBJECT_ACTION_IDS.goToTable),
    icon: <OpenIcon />,
    onClick: handlers.onNavigateView,
  };
};

// The core Event and Namespace kinds name their own menu items: the kind is the
// data. A custom resource that shares the name is not either.
const isCoreKind = (object: ObjectActionData, kind: 'Event' | 'Namespace'): boolean =>
  object.group === '' && object.kind === kind;

const buildDiffItem = (object: ObjectActionData): ContextMenuItem | null => {
  // An event row's menu acts on its involved object, which the row cannot diff.
  const selection =
    isCoreKind(object, 'Event') && object.involvedObject ? null : buildObjectDiffSelection(object);
  if (!selection) {
    return null;
  }
  return {
    actionId: OBJECT_ACTION_IDS.diff,
    label: objectActionLabel(OBJECT_ACTION_IDS.diff),
    icon: <DiffIcon />,
    onClick: () => {
      eventBus.emit('view:open-object-diff', {
        requestId: nextObjectDiffRequestId++,
        left: selection,
      });
    },
  };
};

const buildInvolvedObjectItem = (
  object: ObjectActionData,
  handlers: ObjectActionHandlers
): ContextMenuItem | null => {
  const hasInvolvedObject = Boolean(object.involvedObject || object.involvedObjectRef);
  if (!isCoreKind(object, 'Event') || !hasInvolvedObject || !handlers.onViewInvolvedObject) {
    return null;
  }
  // The label names the kind from the backend's involved-object link.
  const involvedKind = resourceLinkDisplayKind(object.involvedObjectRef);
  if (!involvedKind) {
    return null;
  }
  return {
    actionId: OBJECT_ACTION_IDS.viewInvolvedObject,
    label: objectActionInvolvedObjectLabel(involvedKind),
    icon: <OpenIcon />,
    onClick: handlers.onViewInvolvedObject,
  };
};

const buildGoToNamespaceItem = (
  object: ObjectActionData,
  handlers: ObjectActionHandlers
): ContextMenuItem | null => {
  if (!isCoreKind(object, 'Namespace') || !handlers.onGoToNamespace) {
    return null;
  }
  return {
    actionId: OBJECT_ACTION_IDS.goToNamespace,
    label: objectActionLabel(OBJECT_ACTION_IDS.goToNamespace),
    icon: <OpenIcon />,
    onClick: handlers.onGoToNamespace,
  };
};

// Pages of an add-on's own web UI open in the user's browser, leaving the app, so
// they close the navigation section.
const buildFamilyWebLinkItems = (policy: ObjectActionPolicy): ContextMenuItem[] =>
  policy.familyWebLinks.map(({ id, label, url, disabledReason }) => ({
    actionId: id,
    label,
    icon: <OpenIcon />,
    onClick: url
      ? () => {
          void openURL(url).catch((error) =>
            reportOperationalError(error, { source: 'ObjectActions', action: 'openFamilyWebLink' })
          );
        }
      : undefined,
    disabled: !url,
    disabledReason,
  }));

const buildNavigationItems = ({
  object,
  context,
  handlers,
  policy,
}: Pick<BuildObjectActionsOptions, 'object' | 'context' | 'handlers'> & {
  policy: ObjectActionPolicy;
}): ContextMenuItem[] =>
  compactMenuItems([
    buildOpenItem({ context, handlers }),
    buildObjectMapItem(handlers),
    buildViewLogsItem(policy, handlers),
    buildViewEventsItem(policy, handlers),
    buildEditYamlItem(policy, handlers),
    buildTableNavigationItem({ context, handlers }),
    buildGoToNamespaceItem(object, handlers),
    buildDiffItem(object),
    buildInvolvedObjectItem(object, handlers),
    ...buildFamilyWebLinkItems(policy),
  ]);

const buildCronJobItems = (
  policy: ObjectActionPolicy,
  handlers: ObjectActionHandlers,
  actionLoading: boolean
): ContextMenuItem[] => {
  // The policy enables these only for kinds whose trigger/suspend facets allow them.
  const triggerItem = policy.triggerEnabled
    ? {
        actionId: OBJECT_ACTION_IDS.triggerNow,
        label: objectActionLabel(OBJECT_ACTION_IDS.triggerNow),
        icon: '▶',
        onClick: handlers.onTrigger,
        disabled: policy.triggerDisabled,
      }
    : null;
  const suspendItem = policy.suspendActionId
    ? {
        actionId: policy.suspendActionId,
        label: objectActionLabel(policy.suspendActionId),
        icon: policy.suspendActionId === OBJECT_ACTION_IDS.resume ? '▶' : '⏸',
        onClick: handlers.onSuspendToggle,
        disabled: actionLoading,
      }
    : null;
  return compactMenuItems([triggerItem, suspendItem]);
};

const buildRestartItem = (
  policy: ObjectActionPolicy,
  handlers: ObjectActionHandlers,
  actionLoading: boolean
): ContextMenuItem | null => {
  if (!policy.restartEnabled || !handlers.onRestart) {
    return null;
  }
  return {
    actionId: OBJECT_ACTION_IDS.restart,
    label: objectActionLabel(OBJECT_ACTION_IDS.restart),
    icon: <RestartIcon />,
    onClick: handlers.onRestart,
    disabled: actionLoading,
  };
};

const buildRollbackItem = (
  policy: ObjectActionPolicy,
  handlers: ObjectActionHandlers,
  actionLoading: boolean
): ContextMenuItem | null => {
  if (!policy.rollbackEnabled || !handlers.onRollback) {
    return null;
  }
  return {
    actionId: OBJECT_ACTION_IDS.rollback,
    label: objectActionLabel(OBJECT_ACTION_IDS.rollback),
    icon: <RollbackIcon />,
    onClick: handlers.onRollback,
    disabled: actionLoading,
  };
};

const scaleHandlerFor = (
  actionId: ObjectActionPolicy['scaleActionId'],
  handlers: ObjectActionHandlers
): ObjectActionHandlers['onScale'] => {
  switch (actionId) {
    case OBJECT_ACTION_IDS.resumeFromZero:
      return handlers.onResumeFromZero;
    case OBJECT_ACTION_IDS.scaleToZero:
      return handlers.onScaleToZero;
    default:
      return handlers.onScale;
  }
};

const buildScaleItem = (
  policy: ObjectActionPolicy,
  handlers: ObjectActionHandlers
): ContextMenuItem | null => {
  if (!policy.scaleActionId) {
    return null;
  }
  return {
    actionId: policy.scaleActionId,
    label: objectActionLabel(policy.scaleActionId),
    icon: <ScaleIcon />,
    onClick: scaleHandlerFor(policy.scaleActionId, handlers),
    disabled: policy.scaleActionDisabled,
  };
};

const buildNodeItems = (
  policy: ObjectActionPolicy,
  handlers: ObjectActionHandlers,
  actionLoading: boolean
): ContextMenuItem[] => {
  const cordonItem =
    policy.cordonActionId && handlers.onCordon
      ? {
          actionId: policy.cordonActionId,
          label: objectActionLabel(policy.cordonActionId),
          icon: <CordonIcon />,
          onClick: handlers.onCordon,
          disabled: actionLoading,
        }
      : null;
  const drainItem =
    policy.drainEnabled && handlers.onDrain
      ? {
          actionId: OBJECT_ACTION_IDS.drain,
          label: objectActionLabel(OBJECT_ACTION_IDS.drain),
          icon: <DrainIcon />,
          onClick: handlers.onDrain,
          disabled: actionLoading,
        }
      : null;
  return compactMenuItems([cordonItem, drainItem]);
};

const buildPortForwardItem = (
  policy: ObjectActionPolicy,
  handlers: ObjectActionHandlers,
  actionLoading: boolean
): ContextMenuItem | null => {
  if (policy.portForward.show && !policy.portForward.enabled) {
    return {
      actionId: OBJECT_ACTION_IDS.portForward,
      label: objectActionLabel(policy.portForward.actionId),
      icon: <PortForwardIcon />,
      disabled: true,
    };
  }
  if (!policy.portForwardEnabled || !handlers.onPortForward) {
    return null;
  }
  return {
    actionId: OBJECT_ACTION_IDS.portForward,
    label: objectActionLabel(policy.portForward.actionId),
    icon: <PortForwardIcon />,
    onClick: handlers.onPortForward,
    disabled: actionLoading,
  };
};

const buildCopyFilesItem = (
  policy: ObjectActionPolicy,
  handlers: ObjectActionHandlers,
  actionLoading: boolean
): ContextMenuItem | null => {
  if (!policy.copyFilesEnabled || !handlers.onCopyFiles) {
    return null;
  }
  return {
    actionId: OBJECT_ACTION_IDS.copyFiles,
    label: objectActionLabel(OBJECT_ACTION_IDS.copyFiles),
    icon: <CopyFilesIcon />,
    onClick: handlers.onCopyFiles,
    disabled: actionLoading,
  };
};

// Family actions share the circular-arrow icon: each one declared so far has the
// add-on reconcile the object again.
const buildFamilyActionItems = (
  policy: ObjectActionPolicy,
  handlers: ObjectActionHandlers,
  actionLoading: boolean
): ContextMenuItem[] => {
  const run = handlers.onFamilyAction;
  if (!run) {
    return [];
  }
  return policy.familyActions.map(({ id, label, disabledReason }) => ({
    actionId: id,
    label,
    icon: <RestartIcon />,
    onClick: () => run(id),
    disabled: actionLoading || Boolean(disabledReason),
    disabledReason,
  }));
};

const buildMutationItems = (
  policy: ObjectActionPolicy,
  handlers: ObjectActionHandlers,
  actionLoading: boolean
): ContextMenuItem[] =>
  compactMenuItems([
    ...buildCronJobItems(policy, handlers, actionLoading),
    buildRestartItem(policy, handlers, actionLoading),
    buildRollbackItem(policy, handlers, actionLoading),
    buildScaleItem(policy, handlers),
    ...buildNodeItems(policy, handlers, actionLoading),
    buildViewShellItem(policy, handlers),
    buildPortForwardItem(policy, handlers, actionLoading),
    buildCopyFilesItem(policy, handlers, actionLoading),
    ...buildFamilyActionItems(policy, handlers, actionLoading),
  ]);

const appendDeleteItem = (
  menuItems: ContextMenuItem[],
  policy: ObjectActionPolicy,
  handlers: ObjectActionHandlers,
  actionLoading: boolean
): void => {
  if (!policy.deleteEnabled || !handlers.onDelete) {
    return;
  }
  const hasOtherActions = menuItems.some((item) => !('header' in item) && !('divider' in item));
  const lastItem = menuItems[menuItems.length - 1];
  if (hasOtherActions && !(lastItem && 'divider' in lastItem && lastItem.divider)) {
    menuItems.push({ divider: true });
  }
  menuItems.push({
    actionId: OBJECT_ACTION_IDS.delete,
    label: objectActionLabel(OBJECT_ACTION_IDS.delete),
    icon: <DeleteIcon />,
    danger: true,
    onClick: handlers.onDelete,
    disabled: actionLoading,
  });
};

/**
 * Build menu items for an object. Production callers should go through
 * useObjectActionController so permission lookup and action execution stay centralized.
 */
export function buildObjectActionItems({
  object,
  context,
  handlers,
  permissions,
  actionLoading = false,
}: BuildObjectActionsOptions): ContextMenuItem[] {
  const policy = resolveObjectActionPolicy({
    object,
    context,
    handlers: {
      restart: Boolean(handlers.onRestart),
      rollback: Boolean(handlers.onRollback),
      scale: Boolean(handlers.onScale),
      scaleToZero: Boolean(handlers.onScaleToZero),
      resumeFromZero: Boolean(handlers.onResumeFromZero),
      delete: Boolean(handlers.onDelete),
      portForward: Boolean(handlers.onPortForward),
      copyFiles: Boolean(handlers.onCopyFiles),
      editYaml: Boolean(handlers.onEditYaml),
      viewLogs: Boolean(handlers.onViewLogs),
      viewEvents: Boolean(handlers.onViewEvents),
      viewShell: Boolean(handlers.onViewShell),
      cordon: Boolean(handlers.onCordon),
      drain: Boolean(handlers.onDrain),
      trigger: Boolean(handlers.onTrigger),
      suspendToggle: Boolean(handlers.onSuspendToggle),
      familyAction: Boolean(handlers.onFamilyAction),
    },
    permissions,
    actionLoading,
  });
  const menuItems = buildNavigationItems({ object, context, handlers, policy });
  if (menuItems.length > 0 && policy.hasActionSection) {
    menuItems.push({ divider: true });
  }
  if (policy.anyPending) {
    menuItems.push({ header: true, label: 'Awaiting permissions...' });
  }
  menuItems.push(...buildMutationItems(policy, handlers, actionLoading));
  appendDeleteItem(menuItems, policy, handlers, actionLoading);
  return menuItems;
}
