/**
 * frontend/src/shared/hooks/useObjectActionController.tsx
 *
 * Coordinates shared Kubernetes object actions for table rows and object-panel
 * headers, including permission-aware menus, modals, object-map navigation,
 * port-forward setup, container file copy, and destructive action confirmation.
 */

import { FileCopyModal, type FileCopyTarget } from '@modules/file-copy';
import { useObjectPanel } from '@modules/object-panel/hooks/useObjectPanel';
import { isObjectMapSupportedRef } from '@modules/object-panel/objectPanelRef';
import { PortForwardModal, type PortForwardTarget } from '@modules/port-forward';
import {
  lookupObjectActionKindCapability,
  type ObjectActionKindCapability,
} from '@shared/actions/objectActionCapabilities';
import {
  buildObjectActionTarget,
  type FinalizerPath,
  type ObjectActionResponse,
  runCronJobSuspend,
  runCronJobTrigger,
  runObjectDelete,
  runObjectFamilyAction,
  runObjectFinalizerRemoval,
  runObjectRestart,
  runObjectScale,
} from '@shared/actions/objectActionClient';
import {
  buildEditYamlPermissionDescriptor,
  buildNodeActionPermissionDescriptorMap,
  buildObjectActionPermissionDescriptor,
  buildPodExecPermissionDescriptors,
  buildViewLogsPermissionDescriptor,
  OBJECT_ACTION_IDS,
  type ObjectActionIdentitySource,
  objectActionPermissionStatus,
} from '@shared/actions/objectActionContract';
import type {
  ObjectActionContext,
  ObjectActionPermissionStatuses,
  PermissionStatus,
} from '@shared/actions/objectActionPolicy';
import type { ContextMenuItem } from '@shared/components/ContextMenu';
import ConfirmationModal, {
  type ConfirmationModalTargetDetail,
} from '@shared/components/modals/ConfirmationModal';
import RollbackModal from '@shared/components/modals/RollbackModal';
import ScaleModal from '@shared/components/modals/ScaleModal';
import { clampReplicas } from '@shared/components/modals/scaleModalModel';
import {
  combineAlternativePermissions,
  nodeActionPermissionInputs,
  resolveNodeActionPermissionStatuses,
} from '@shared/hooks/nodeActionPermissions';
import { useNavigateToView } from '@shared/hooks/useNavigateToView';
import {
  buildObjectActionItems,
  type ObjectActionData,
  type ObjectActionHandlers,
} from '@shared/hooks/useObjectActions';
import { lookupKindFacets, offersYamlTab } from '@shared/kinds/kindFacets';
import { buildCanonicalObjectRowKey } from '@shared/utils/objectIdentity';
import { useCallback, useMemo, useState } from 'react';
import {
  type PermissionCheck,
  type PermissionMap,
  queryPermissionChecks,
  useUserPermissions,
} from '@/core/capabilities';
import { useClusterNameResolver } from '@/core/cluster-workspace/useClusterWorkspace';
import { usePanelWindowRole } from '@/core/panel-windows/PanelWindowRoleContext';
import { usePanelMutationGuard } from '@/core/panel-windows/usePanelMutationGuard';
import type { KubernetesObjectReference } from '@/types/view-state';
import { errorHandler } from '@/utils/errorHandler';

type ObjectActionReference = ObjectActionData & KubernetesObjectReference;

export const resolveNavigateViewHandler = (
  explicitHandler: (() => void) | undefined,
  fallbackHandler: () => void,
  fallbackAvailable: boolean
): (() => void) | undefined => explicitHandler ?? (fallbackAvailable ? fallbackHandler : undefined);

interface PerObjectHandlers {
  onCordon?: (object: ObjectActionData) => void;
  onDrain?: (object: ObjectActionData) => void;
}

interface ObjectActionControllerOptions {
  context: ObjectActionContext;
  actionLoading?: boolean;
  useDefaultHandlers?: boolean;
  onOpen?: (object: ObjectActionReference) => void;
  onOpenObjectMap?: (object: ObjectActionReference) => void;
  onNavigateView?: (object: ObjectActionReference) => void;
  onViewInvolvedObject?: (object: ObjectActionReference) => void;
  onGoToNamespace?: (object: ObjectActionReference) => void;
  handlerOverrides?: ObjectActionHandlers;
  /**
   * Per-row handlers that receive the resolved object when the menu item
   * is clicked. Use this for kind-specific actions (cordon/drain) where
   * each row needs to dispatch with its own context.
   */
  perObjectHandlers?: PerObjectHandlers;
  onAfterAction?: (object: ObjectActionData, action: string) => void;
  onAfterDelete?: (object: ObjectActionData) => void;
}

interface ScaleState {
  object: ObjectActionData | null;
  value: number;
  loading: boolean;
  error: string | null;
}

type ConfirmedAction = 'restart' | 'delete' | 'trigger' | 'scale' | 'removeFinalizer';

interface ConfirmationSpec {
  action: ConfirmedAction;
  title: string;
  target: ObjectActionData;
  targetDetail?: ConfirmationModalTargetDetail;
  message?: string;
  notice?: string;
  warning?: string;
  confirmText: string;
  /** Replaces confirmText while the confirmed action runs. */
  runningText: string;
  confirmButtonClass?: string;
  onConfirm: () => void;
  onCancel: () => void;
}

const restartConfirmation = (
  target: ObjectActionData,
  onConfirm: () => void,
  onCancel: () => void
): ConfirmationSpec => ({
  action: 'restart',
  title: `Restart ${target.kind || 'Workload'}`,
  target,
  message: 'This will perform a rolling restart of all pods.',
  confirmText: 'Restart',
  runningText: 'Restarting…',
  confirmButtonClass: 'danger',
  onConfirm,
  onCancel,
});

export const isDrainableNode = (object: ObjectActionData): boolean =>
  Boolean(lookupObjectActionKindCapability(object)?.drain);

// Shown on every node delete. Nothing the app can read proves a node stays empty
// until the delete lands, so the warning states what will happen to any pods left.
export const nodeRemovalWarning = (nodes: number): string | undefined => {
  if (nodes === 0) {
    return undefined;
  }
  return nodes === 1
    ? 'Workload pods still on this node will be terminated abruptly when it is removed.'
    : 'Workload pods still on these nodes will be terminated abruptly when they are removed.';
};

const deleteConfirmation = (
  target: ObjectActionData,
  onConfirm: () => void,
  onCancel: () => void
): ConfirmationSpec => {
  return {
    action: 'delete',
    title: `Delete ${target.kind || 'Resource'}`,
    target,
    message: 'This action cannot be undone.',
    warning: nodeRemovalWarning(isDrainableNode(target) ? 1 : 0),
    confirmText: 'Delete',
    runningText: 'Deleting…',
    confirmButtonClass: 'danger',
    onConfirm,
    onCancel,
  };
};

const triggerConfirmation = (
  target: ObjectActionData,
  onConfirm: () => void,
  onCancel: () => void
): ConfirmationSpec => ({
  action: 'trigger',
  title: 'Trigger CronJob',
  target,
  message: 'This will create a new Job immediately.',
  confirmText: 'Trigger',
  runningText: 'Triggering…',
  confirmButtonClass: undefined,
  onConfirm,
  onCancel,
});

const scaleToZeroConfirmation = (
  object: ObjectActionData,
  onConfirm: () => void,
  onCancel: () => void
): ConfirmationSpec => ({
  action: 'scale',
  title: 'Scale to 0',
  target: object,
  warning: 'This will stop currently running pods for this workload.',
  confirmText: 'Scale to 0',
  runningText: 'Scaling…',
  confirmButtonClass: 'danger',
  onConfirm,
  onCancel,
});

interface ScaleConfirmationState {
  object: ObjectActionData;
  replicas: number;
}

interface FinalizerRemovalTarget {
  object: ObjectActionData;
  finalizer: string;
  path: FinalizerPath;
  deletionTimestamp?: string;
}

const FINALIZER_CLEANUP_GRACE_MS = 5 * 60 * 1000;
const RECENT_FINALIZER_REMOVAL_NOTICE =
  'Less than 5 minutes has elapsed since the delete was requested. Are you sure you want to delete the finalizer now, without giving the controller more time to clean up?';

const deletionIsWithinFinalizerCleanupGrace = (deletionTimestamp?: string): boolean => {
  if (!deletionTimestamp) {
    return false;
  }
  const requestedAt = Date.parse(deletionTimestamp);
  return Number.isFinite(requestedAt) && Date.now() < requestedAt + FINALIZER_CLEANUP_GRACE_MS;
};

const finalizerRemovalConfirmation = (
  { object, finalizer, deletionTimestamp }: FinalizerRemovalTarget,
  onConfirm: () => void,
  onCancel: () => void
): ConfirmationSpec => ({
  action: 'removeFinalizer',
  title: 'Remove Finalizer',
  target: object,
  targetDetail: { label: 'Finalizer', value: finalizer },
  notice: deletionIsWithinFinalizerCleanupGrace(deletionTimestamp)
    ? RECENT_FINALIZER_REMOVAL_NOTICE
    : undefined,
  warning:
    'This may leave objects in an unknown or bad state. Only continue if the responsible controller cannot complete cleanup.',
  confirmText: 'Remove',
  runningText: 'Removing…',
  confirmButtonClass: 'danger',
  onConfirm,
  onCancel,
});

const extractDesiredReplicas = (object: ObjectActionData): number => {
  if (typeof object.desiredReplicas === 'number' && Number.isFinite(object.desiredReplicas)) {
    return clampReplicas(object.desiredReplicas);
  }
  const ready = object.ready?.trim();
  if (!ready) {
    return 0;
  }
  const segments = ready.split('/');
  const candidate = Number.parseInt(segments[segments.length - 1]?.trim() ?? '', 10);
  return Number.isFinite(candidate) ? clampReplicas(candidate) : 0;
};

const portForwardTargetFor = (
  object: ObjectActionData,
  clusterName: string
): PortForwardTarget => ({
  kind: object.kind,
  group: object.group,
  version: object.version,
  name: object.name,
  namespace: object.namespace ?? '',
  clusterId: object.clusterId,
  clusterName,
  ports: [],
});

const fileCopyTargetFor = (object: ObjectActionData): FileCopyTarget => ({
  clusterId: object.clusterId,
  clusterName: object.clusterName,
  group: object.group,
  version: object.version,
  kind: object.kind,
  namespace: object.namespace ?? '',
  name: object.name,
});

export const actionTargetFor = (object: ObjectActionData, action: string) => {
  if (object.requiresExplicitVersion && !object.explicitVersionProvided) {
    throw new Error(
      `Cannot ${action} ${object.kind}/${object.name}: version missing on custom resource row`
    );
  }
  return buildObjectActionTarget(object, action);
};

// A family action is held to the object its offering details describe.
const familyActionTargetFor = (object: ObjectActionData) => {
  const target = actionTargetFor(object, 'familyAction');
  const uid = object.familyActions?.uid;
  return uid ? { ...target, uid } : target;
};

const resolveNodePermissions = (
  permissionMap: PermissionMap,
  source: ObjectActionIdentitySource,
  capability: ObjectActionKindCapability | null
): Pick<ObjectActionPermissionStatuses, 'cordon' | 'drain'> => {
  if (!capability?.cordon && !capability?.drain) {
    return { cordon: null, drain: null };
  }
  return resolveNodeActionPermissionStatuses(nodeActionPermissionInputs(permissionMap, source));
};

// Copy Files and Open Shell need exec into the pod; either of the generated
// grants allows it.
const resolvePodExecPermission = (
  permissionMap: PermissionMap,
  source: ObjectActionIdentitySource
): PermissionStatus | null =>
  combineAlternativePermissions(
    buildPodExecPermissionDescriptors(source).map((descriptor) =>
      objectActionPermissionStatus(permissionMap, descriptor)
    )
  );

const actionPermissionStatus = (
  permissionMap: PermissionMap,
  actionId: Parameters<typeof buildObjectActionPermissionDescriptor>[0],
  source: ObjectActionIdentitySource
): PermissionStatus | null =>
  objectActionPermissionStatus(
    permissionMap,
    buildObjectActionPermissionDescriptor(actionId, source)
  );

// Permissions are keyed by the kind's canonical spelling, except delete, which
// targets the object's own kind.
const actionIdentitySources = (object: ObjectActionData) => {
  const capability = lookupObjectActionKindCapability(object);
  const normalizedKind = capability?.kind ?? object.kind;
  const source: ObjectActionIdentitySource = {
    clusterId: object.clusterId,
    group: object.group,
    version: object.version,
    kind: normalizedKind,
    namespace: object.namespace ?? null,
    name: object.name,
  };
  const facets = lookupKindFacets(object);
  return {
    capability,
    source,
    targetSource: { ...source, kind: object.kind },
    logs: facets?.panel.logs ?? 'none',
    // Open Shell is offered where the shell execs into the object (pods).
    podShell: facets?.panel.shell === 'exec',
  };
};

export const resolveObjectActionPermissions = (
  object: ObjectActionData,
  permissionMap: PermissionMap
): ObjectActionPermissionStatuses => {
  const { capability, source, targetSource, logs, podShell } = actionIdentitySources(object);
  const nodePermissions = resolveNodePermissions(permissionMap, source, capability);
  const podExec =
    capability?.copyFiles || podShell ? resolvePodExecPermission(permissionMap, source) : null;

  return {
    restart: actionPermissionStatus(permissionMap, OBJECT_ACTION_IDS.restart, source),
    rollback: actionPermissionStatus(permissionMap, OBJECT_ACTION_IDS.rollback, source),
    delete: actionPermissionStatus(permissionMap, OBJECT_ACTION_IDS.delete, targetSource),
    scale: actionPermissionStatus(permissionMap, OBJECT_ACTION_IDS.scale, source),
    trigger: capability?.trigger
      ? actionPermissionStatus(permissionMap, OBJECT_ACTION_IDS.triggerNow, source)
      : null,
    suspend: capability?.suspend
      ? actionPermissionStatus(permissionMap, OBJECT_ACTION_IDS.suspend, source)
      : null,
    portForward: actionPermissionStatus(permissionMap, OBJECT_ACTION_IDS.portForward, source),
    copyFiles: capability?.copyFiles ? podExec : null,
    viewShell: podShell ? podExec : null,
    editYaml: objectActionPermissionStatus(
      permissionMap,
      buildEditYamlPermissionDescriptor(targetSource)
    ),
    familyAction: object.familyActions?.offered.length
      ? actionPermissionStatus(permissionMap, OBJECT_ACTION_IDS.familyAction, targetSource)
      : null,
    viewLogs: objectActionPermissionStatus(
      permissionMap,
      buildViewLogsPermissionDescriptor(targetSource, logs)
    ),
    ...nodePermissions,
  };
};

// The checks behind every action the object's kind supports, keyed exactly as
// resolveObjectActionPermissions reads them.
const actionPermissionDescriptors = (object: ObjectActionData) => {
  const { capability, source, targetSource, logs, podShell } = actionIdentitySources(object);
  const supported = [
    capability?.restart && OBJECT_ACTION_IDS.restart,
    capability?.rollback && OBJECT_ACTION_IDS.rollback,
    capability?.scale && OBJECT_ACTION_IDS.scale,
    capability?.trigger && OBJECT_ACTION_IDS.triggerNow,
    capability?.suspend && OBJECT_ACTION_IDS.suspend,
    capability?.portForward && OBJECT_ACTION_IDS.portForward,
  ].filter((actionId) => typeof actionId === 'string');
  const nodeChecks =
    capability?.cordon || capability?.drain
      ? Object.values(buildNodeActionPermissionDescriptorMap(source))
      : [];
  const execChecks =
    capability?.copyFiles || podShell ? buildPodExecPermissionDescriptors(source) : [];
  // Edit YAML patches the object itself, and only kinds with a YAML tab offer it.
  const editYamlCheck = offersYamlTab(lookupKindFacets(object))
    ? buildEditYamlPermissionDescriptor(targetSource)
    : null;
  // Family actions patch the object too, so they share Edit YAML's answer.
  const familyActionCheck = object.familyActions?.offered.length
    ? buildObjectActionPermissionDescriptor(OBJECT_ACTION_IDS.familyAction, targetSource)
    : null;
  return [
    ...supported.map((actionId) => buildObjectActionPermissionDescriptor(actionId, source)),
    buildObjectActionPermissionDescriptor(OBJECT_ACTION_IDS.delete, targetSource),
    editYamlCheck,
    familyActionCheck,
    // Null unless the kind's panel streams container logs.
    buildViewLogsPermissionDescriptor(targetSource, logs),
    ...nodeChecks,
    ...execChecks,
  ].filter((descriptor) => descriptor !== null);
};

// The checks the permission map has no answer for yet.
export const missingPermissionChecks = (
  object: ObjectActionData,
  permissionMap: PermissionMap
): PermissionCheck[] =>
  actionPermissionDescriptors(object)
    .filter((descriptor) => objectActionPermissionStatus(permissionMap, descriptor) === null)
    .map((descriptor) => ({
      clusterId: descriptor.clusterId ?? '',
      resourceKind: descriptor.resourceKind,
      verb: descriptor.verb,
      namespace: descriptor.namespace ?? null,
      subresource: descriptor.subresource ?? null,
      group: descriptor.group ?? null,
      version: descriptor.version ?? null,
    }));

interface NavigationHandlerOptions {
  object: ObjectActionData;
  onOpen: ObjectActionControllerOptions['onOpen'];
  onOpenObjectMap: ObjectActionControllerOptions['onOpenObjectMap'];
  onNavigateView: ObjectActionControllerOptions['onNavigateView'];
  onViewInvolvedObject: ObjectActionControllerOptions['onViewInvolvedObject'];
  onGoToNamespace: ObjectActionControllerOptions['onGoToNamespace'];
  openWithObject: ReturnType<typeof useObjectPanel>['openWithObject'];
  navigateToView: ReturnType<typeof useNavigateToView>['navigateToView'];
  navigateToViewAvailable: boolean;
}

const buildNavigationHandlers = ({
  object,
  onOpen,
  onOpenObjectMap,
  onNavigateView,
  onViewInvolvedObject,
  onGoToNamespace,
  openWithObject,
  navigateToView,
  navigateToViewAvailable,
}: NavigationHandlerOptions): ObjectActionHandlers => {
  const actionObject = object as ObjectActionReference;
  return {
    onOpen: onOpen ? () => onOpen(actionObject) : undefined,
    onEditYaml: () => openWithObject(actionObject, { initialTab: 'yaml', editYaml: true }),
    onViewLogs: () => openWithObject(actionObject, { initialTab: 'logs' }),
    onViewEvents: () => openWithObject(actionObject, { initialTab: 'events' }),
    // Shows the Shell tab only; the user connects from there.
    onViewShell: () => openWithObject(actionObject, { initialTab: 'shell' }),
    onNavigateView: resolveNavigateViewHandler(
      onNavigateView ? () => onNavigateView(actionObject) : undefined,
      () => navigateToView(actionObject),
      navigateToViewAvailable
    ),
    onObjectMap: isObjectMapSupportedRef(object)
      ? () => {
          if (onOpenObjectMap) {
            onOpenObjectMap(actionObject);
            return;
          }
          openWithObject(actionObject, { initialTab: 'map' });
        }
      : undefined,
    onViewInvolvedObject: onViewInvolvedObject
      ? () => onViewInvolvedObject(actionObject)
      : undefined,
    onGoToNamespace: onGoToNamespace ? () => onGoToNamespace(actionObject) : undefined,
  };
};

interface ActionExecutionOptions {
  object: ObjectActionData;
  action: string;
  // null when the panel's mutation guard held the action back.
  execute: () => Promise<ObjectActionResponse | null>;
  onAfterAction: ObjectActionControllerOptions['onAfterAction'];
  onSettled?: () => void;
  resolveClusterName: (clusterId: string) => string | undefined;
}

const executeObjectAction = async ({
  object,
  action,
  execute,
  onAfterAction,
  onSettled,
  resolveClusterName,
}: ActionExecutionOptions): Promise<void> => {
  try {
    const response = await execute();
    onAfterAction?.(object, action);
    // The action succeeded but left work undone, such as objects a Helm
    // release delete left in the cluster; the user has to read it. The notice
    // stays until dismissed, and objects with the same name can exist on
    // several clusters, so it names the cluster.
    if (response?.warning) {
      const cluster = resolveClusterName(object.clusterId) ?? object.clusterId;
      errorHandler.warn(`On cluster ${cluster}: ${response.warning}`, {
        title: 'Completed with warnings',
        autoDismiss: false,
        context: { action, clusterId: object.clusterId, kind: object.kind, name: object.name },
      });
    }
  } catch (error) {
    errorHandler.handle(error, { action, kind: object.kind, name: object.name });
  } finally {
    onSettled?.();
  }
};

const runningActionKey = (action: ConfirmedAction, object: ObjectActionData): string =>
  `${action}:${buildCanonicalObjectRowKey(object)}`;

/**
 * Runs confirmed actions and says which are still running. An action can take
 * minutes (a Helm chart hook) and its dialog can be closed and opened again
 * meanwhile, so the running state belongs to the object and not to the dialog.
 */
const useConfirmedActions = () => {
  const [running, setRunning] = useState<ReadonlySet<string>>(() => new Set());
  const runConfirmedAction = useCallback(
    async (options: ActionExecutionOptions & { action: ConfirmedAction }): Promise<void> => {
      const key = runningActionKey(options.action, options.object);
      setRunning((current) => new Set(current).add(key));
      try {
        await executeObjectAction(options);
      } finally {
        setRunning((current) => new Set([...current].filter((entry) => entry !== key)));
      }
    },
    []
  );
  return { running, runConfirmedAction };
};

/** Closes the dialog of a finished action, unless it now asks about another object. */
const closeDialogFor =
  <T,>(object: ObjectActionData, objectOf: (target: T) => ObjectActionData) =>
  (current: T | null): T | null =>
    current && buildCanonicalObjectRowKey(objectOf(current)) !== buildCanonicalObjectRowKey(object)
      ? current
      : null;

const itself = (object: ObjectActionData): ObjectActionData => object;

interface DefaultHandlerSetters {
  setRestartTarget: (object: ObjectActionData) => void;
  setRollbackTarget: (object: ObjectActionData) => void;
  setScaleTarget: (state: ScaleState) => void;
  setScaleConfirmation: (state: ScaleConfirmationState) => void;
  setDeleteTarget: (object: ObjectActionData) => void;
  setPortForwardTarget: (target: PortForwardTarget) => void;
  setFileCopyTarget: (target: FileCopyTarget) => void;
  setTriggerTarget: (object: ObjectActionData) => void;
  executeMutation: (execute: () => Promise<unknown>) => Promise<unknown>;
  resolveClusterName: (clusterId: string) => string | undefined;
}

const buildDefaultActionHandlers = (
  object: ObjectActionData,
  enabled: boolean,
  setters: DefaultHandlerSetters,
  onAfterAction?: ObjectActionControllerOptions['onAfterAction']
): ObjectActionHandlers => {
  if (!enabled) {
    return {};
  }
  return {
    onRestart: () => setters.setRestartTarget(object),
    onRollback: () => setters.setRollbackTarget(object),
    onScale: () =>
      setters.setScaleTarget({
        object,
        value: extractDesiredReplicas(object),
        loading: false,
        error: null,
      }),
    onScaleToZero: () => setters.setScaleConfirmation({ object, replicas: 0 }),
    onResumeFromZero: () =>
      setters.executeMutation(() =>
        executeObjectAction({
          object,
          action: 'scale',
          execute: () => runObjectScale(actionTargetFor(object, 'scale'), 1),
          onAfterAction,
          resolveClusterName: setters.resolveClusterName,
        })
      ),
    onDelete: () => setters.setDeleteTarget(object),
    onPortForward: () => {
      try {
        const clusterName =
          setters.resolveClusterName(object.clusterId) ?? object.clusterName ?? object.clusterId;
        setters.setPortForwardTarget(portForwardTargetFor(object, clusterName));
      } catch (error) {
        errorHandler.handle(error, {
          action: 'portForward',
          kind: object.kind,
          name: object.name,
        });
      }
    },
    onCopyFiles: () => setters.setFileCopyTarget(fileCopyTargetFor(object)),
    onTrigger: () => setters.setTriggerTarget(object),
    onFamilyAction: (familyActionId) =>
      setters.executeMutation(() =>
        executeObjectAction({
          object,
          action: 'familyAction',
          execute: () => runObjectFamilyAction(familyActionTargetFor(object), familyActionId),
          onAfterAction,
          resolveClusterName: setters.resolveClusterName,
        })
      ),
    onSuspendToggle: () => {
      const isSuspended = object.status === 'Suspended';
      const action = isSuspended ? 'resume' : 'suspend';
      return setters.executeMutation(() =>
        executeObjectAction({
          object,
          action,
          execute: () => runCronJobSuspend(actionTargetFor(object, action), !isSuspended),
          onAfterAction,
          resolveClusterName: setters.resolveClusterName,
        })
      );
    },
  };
};

const buildPerObjectHandlers = (
  object: ObjectActionData,
  handlers?: PerObjectHandlers
): Pick<ObjectActionHandlers, 'onCordon' | 'onDrain'> => ({
  onCordon: handlers?.onCordon ? () => handlers.onCordon?.(object) : undefined,
  onDrain: handlers?.onDrain ? () => handlers.onDrain?.(object) : undefined,
});

interface ControllerHandlerOptions extends NavigationHandlerOptions {
  useDefaultHandlers: boolean;
  handlerOverrides?: ObjectActionHandlers;
  perObjectHandlers?: PerObjectHandlers;
  setters: DefaultHandlerSetters;
  onAfterAction: ObjectActionControllerOptions['onAfterAction'];
}

// Each default action handler, unless the caller overrides it.
const overrideDefaultHandlers = (
  defaults: ObjectActionHandlers,
  overrides: ObjectActionHandlers | undefined
): ObjectActionHandlers => ({
  onRestart: overrides?.onRestart ?? defaults.onRestart,
  onRollback: overrides?.onRollback ?? defaults.onRollback,
  onScale: overrides?.onScale ?? defaults.onScale,
  onScaleToZero: overrides?.onScaleToZero ?? defaults.onScaleToZero,
  onResumeFromZero: overrides?.onResumeFromZero ?? defaults.onResumeFromZero,
  onDelete: overrides?.onDelete ?? defaults.onDelete,
  onPortForward: overrides?.onPortForward ?? defaults.onPortForward,
  onCopyFiles: overrides?.onCopyFiles ?? defaults.onCopyFiles,
  onTrigger: overrides?.onTrigger ?? defaults.onTrigger,
  onSuspendToggle: overrides?.onSuspendToggle ?? defaults.onSuspendToggle,
  onFamilyAction: overrides?.onFamilyAction ?? defaults.onFamilyAction,
});

const buildControllerHandlers = (options: ControllerHandlerOptions): ObjectActionHandlers => {
  const navigation = buildNavigationHandlers(options);
  const defaults = buildDefaultActionHandlers(
    options.object,
    options.useDefaultHandlers,
    options.setters,
    options.onAfterAction
  );
  const perObject = buildPerObjectHandlers(options.object, options.perObjectHandlers);
  const overrides = options.handlerOverrides;

  return {
    ...navigation,
    ...overrideDefaultHandlers(defaults, overrides),
    onCordon: overrides?.onCordon ?? perObject.onCordon,
    onDrain: overrides?.onDrain ?? perObject.onDrain,
  };
};

export const useObjectActionController = ({
  context,
  actionLoading = false,
  useDefaultHandlers = true,
  onOpen,
  onOpenObjectMap,
  onNavigateView,
  onViewInvolvedObject,
  onGoToNamespace,
  handlerOverrides,
  perObjectHandlers,
  onAfterAction,
  onAfterDelete,
}: ObjectActionControllerOptions) => {
  const permissionMap = useUserPermissions();
  const { openWithObject, panelId } = useObjectPanel();
  const panelWindowRole = usePanelWindowRole();
  const { available: navigateToViewAvailable, navigateToView } = useNavigateToView();
  const navigateFallbackAvailable = panelWindowRole === null || navigateToViewAvailable;
  const resolveClusterName = useClusterNameResolver();
  const [restartTarget, setRestartTarget] = useState<ObjectActionData | null>(null);
  const [deleteTarget, setDeleteTarget] = useState<ObjectActionData | null>(null);
  const [triggerTarget, setTriggerTarget] = useState<ObjectActionData | null>(null);
  const [rollbackTarget, setRollbackTarget] = useState<ObjectActionData | null>(null);
  const [portForwardTarget, setPortForwardTarget] = useState<PortForwardTarget | null>(null);
  const [fileCopyTarget, setFileCopyTarget] = useState<FileCopyTarget | null>(null);
  const [finalizerRemovalTarget, setFinalizerRemovalTarget] =
    useState<FinalizerRemovalTarget | null>(null);
  const [scaleConfirmation, setScaleConfirmation] = useState<ScaleConfirmationState | null>(null);
  const [scaleState, setScaleState] = useState<ScaleState>({
    object: null,
    value: 1,
    loading: false,
    error: null,
  });
  const { executeMutation, onMutationChange: setNestedMutationInFlight } = usePanelMutationGuard(
    panelId,
    actionLoading
  );

  const { running, runConfirmedAction } = useConfirmedActions();

  const closeScale = useCallback(() => {
    if (scaleState.loading) {
      return;
    }
    setScaleState({ object: null, value: 1, loading: false, error: null });
  }, [scaleState.loading]);

  const getMenuItems = useCallback(
    (object: ObjectActionData | null): ContextMenuItem[] => {
      if (!object) {
        return [];
      }
      const permissions = resolveObjectActionPermissions(object, permissionMap);
      const missing = missingPermissionChecks(object, permissionMap);
      if (missing.length > 0) {
        // Menus build their items while rendering; ask once the render is done.
        queueMicrotask(() => queryPermissionChecks(missing));
      }
      return buildObjectActionItems({
        object,
        context,
        handlers: buildControllerHandlers({
          object,
          useDefaultHandlers,
          handlerOverrides,
          perObjectHandlers,
          onAfterAction,
          onOpen,
          onOpenObjectMap,
          onNavigateView,
          onViewInvolvedObject,
          onGoToNamespace,
          openWithObject,
          navigateToView,
          navigateToViewAvailable: navigateFallbackAvailable,
          setters: {
            setRestartTarget,
            setRollbackTarget,
            setScaleTarget: setScaleState,
            setScaleConfirmation,
            setDeleteTarget,
            setPortForwardTarget,
            setFileCopyTarget,
            setTriggerTarget,
            executeMutation,
            resolveClusterName,
          },
        }),
        permissions,
        actionLoading,
      });
    },
    [
      actionLoading,
      context,
      handlerOverrides,
      perObjectHandlers,
      onAfterAction,
      onOpen,
      onOpenObjectMap,
      onNavigateView,
      onViewInvolvedObject,
      onGoToNamespace,
      openWithObject,
      permissionMap,
      navigateToView,
      navigateFallbackAvailable,
      useDefaultHandlers,
      executeMutation,
      resolveClusterName,
    ]
  );

  const confirmRestart = useCallback(async () => {
    const object = restartTarget;
    if (!object) {
      return;
    }
    await runConfirmedAction({
      object,
      action: 'restart',
      execute: () => executeMutation(() => runObjectRestart(actionTargetFor(object, 'restart'))),
      onAfterAction,
      onSettled: () => setRestartTarget(closeDialogFor(object, itself)),
      resolveClusterName,
    });
  }, [executeMutation, onAfterAction, resolveClusterName, restartTarget, runConfirmedAction]);

  const confirmDelete = useCallback(async () => {
    const object = deleteTarget;
    if (!object) {
      return;
    }
    await runConfirmedAction({
      object,
      action: 'delete',
      execute: () => executeMutation(() => runObjectDelete(actionTargetFor(object, 'delete'))),
      onAfterAction: () => {
        onAfterDelete?.(object);
        onAfterAction?.(object, 'delete');
      },
      onSettled: () => setDeleteTarget(closeDialogFor(object, itself)),
      resolveClusterName,
    });
  }, [
    deleteTarget,
    executeMutation,
    onAfterAction,
    onAfterDelete,
    resolveClusterName,
    runConfirmedAction,
  ]);

  const confirmTrigger = useCallback(async () => {
    const object = triggerTarget;
    if (!object) {
      return;
    }
    await runConfirmedAction({
      object,
      action: 'trigger',
      execute: () => executeMutation(() => runCronJobTrigger(actionTargetFor(object, 'trigger'))),
      onAfterAction,
      onSettled: () => setTriggerTarget(closeDialogFor(object, itself)),
      resolveClusterName,
    });
  }, [executeMutation, onAfterAction, resolveClusterName, runConfirmedAction, triggerTarget]);

  const applyScaleValue = useCallback(
    async (replicas: number) => {
      const object = scaleState.object;
      if (!object) {
        return;
      }
      setScaleState((previous) => ({ ...previous, loading: true, error: null }));
      try {
        await executeMutation(() => runObjectScale(actionTargetFor(object, 'scale'), replicas));
        onAfterAction?.(object, 'scale');
        setScaleState({ object: null, value: 1, loading: false, error: null });
      } catch (error) {
        const message = error instanceof Error ? error.message : String(error);
        setScaleState((previous) => ({ ...previous, loading: false, error: message }));
        errorHandler.handle(error, { action: 'scale', kind: object.kind, name: object.name });
      }
    },
    [executeMutation, onAfterAction, scaleState.object]
  );

  const confirmScale = useCallback(async () => {
    await applyScaleValue(scaleState.value);
  }, [applyScaleValue, scaleState.value]);

  const confirmScaleToZero = useCallback(async () => {
    const confirmation = scaleConfirmation;
    if (!confirmation) {
      return;
    }
    const { object, replicas } = confirmation;
    await runConfirmedAction({
      object,
      action: 'scale',
      execute: () =>
        executeMutation(() => runObjectScale(actionTargetFor(object, 'scale'), replicas)),
      onAfterAction,
      onSettled: () => setScaleConfirmation(closeDialogFor(object, (scale) => scale.object)),
      resolveClusterName,
    });
  }, [executeMutation, onAfterAction, resolveClusterName, runConfirmedAction, scaleConfirmation]);

  const requestFinalizerRemoval = useCallback(
    (
      object: ObjectActionData,
      finalizer: string,
      path: FinalizerPath,
      deletionTimestamp?: string
    ) => {
      setFinalizerRemovalTarget({ object, finalizer, path, deletionTimestamp });
    },
    []
  );

  const confirmFinalizerRemoval = useCallback(async () => {
    const target = finalizerRemovalTarget;
    if (!target) {
      return;
    }
    const { object, finalizer, path } = target;
    await runConfirmedAction({
      object,
      action: 'removeFinalizer',
      execute: () =>
        executeMutation(() =>
          runObjectFinalizerRemoval(actionTargetFor(object, 'remove finalizer'), finalizer, path)
        ),
      onAfterAction,
      onSettled: () =>
        setFinalizerRemovalTarget(closeDialogFor(object, (removal) => removal.object)),
      resolveClusterName,
    });
  }, [
    executeMutation,
    finalizerRemovalTarget,
    onAfterAction,
    resolveClusterName,
    runConfirmedAction,
  ]);

  const confirmation = useMemo((): ConfirmationSpec | null => {
    if (finalizerRemovalTarget) {
      return finalizerRemovalConfirmation(finalizerRemovalTarget, confirmFinalizerRemoval, () =>
        setFinalizerRemovalTarget(null)
      );
    }
    if (restartTarget) {
      return restartConfirmation(restartTarget, confirmRestart, () => setRestartTarget(null));
    }
    if (deleteTarget) {
      return deleteConfirmation(deleteTarget, confirmDelete, () => setDeleteTarget(null));
    }
    if (triggerTarget) {
      return triggerConfirmation(triggerTarget, confirmTrigger, () => setTriggerTarget(null));
    }
    if (scaleConfirmation) {
      return scaleToZeroConfirmation(scaleConfirmation.object, confirmScaleToZero, () =>
        setScaleConfirmation(null)
      );
    }
    return null;
  }, [
    confirmDelete,
    confirmFinalizerRemoval,
    confirmRestart,
    confirmScaleToZero,
    confirmTrigger,
    deleteTarget,
    finalizerRemovalTarget,
    restartTarget,
    scaleConfirmation,
    triggerTarget,
  ]);

  const confirming =
    confirmation !== null &&
    running.has(runningActionKey(confirmation.action, confirmation.target));

  const modals = useMemo(
    () => (
      <>
        <ConfirmationModal
          isOpen={Boolean(confirmation)}
          title={confirmation?.title ?? ''}
          target={confirmation?.target}
          targetDetail={confirmation?.targetDetail}
          message={confirmation?.message}
          notice={confirmation?.notice}
          warning={confirmation?.warning}
          confirmText={
            (confirming ? confirmation?.runningText : confirmation?.confirmText) ?? 'Confirm'
          }
          busy={confirming}
          cancelText="Cancel"
          confirmButtonClass={confirmation?.confirmButtonClass}
          onConfirm={confirmation?.onConfirm ?? (() => undefined)}
          onCancel={confirmation?.onCancel ?? (() => undefined)}
        />
        <ScaleModal
          isOpen={Boolean(scaleState.object)}
          kind={scaleState.object?.kind ?? ''}
          name={scaleState.object?.name}
          namespace={scaleState.object?.namespace}
          value={scaleState.value}
          loading={scaleState.loading}
          error={scaleState.error}
          onCancel={closeScale}
          onApply={confirmScale}
          onScaleToZero={() => {
            if (!scaleState.object) {
              return;
            }
            setScaleConfirmation({ object: scaleState.object, replicas: 0 });
            setScaleState({ object: null, value: 1, loading: false, error: null });
          }}
          onValueChange={(value) =>
            setScaleState((previous) => ({ ...previous, value: clampReplicas(value) }))
          }
        />
        <PortForwardModal
          target={portForwardTarget}
          onClose={() => setPortForwardTarget(null)}
          onMutationChange={setNestedMutationInFlight}
        />
        <FileCopyModal target={fileCopyTarget} onClose={() => setFileCopyTarget(null)} />
        {!!(rollbackTarget?.clusterId && rollbackTarget.namespace && rollbackTarget.version) && (
          <RollbackModal
            isOpen={true}
            onClose={() => setRollbackTarget(null)}
            clusterId={rollbackTarget.clusterId}
            namespace={rollbackTarget.namespace}
            group={rollbackTarget.group ?? ''}
            version={rollbackTarget.version}
            name={rollbackTarget.name}
            kind={rollbackTarget.kind}
            onMutationChange={setNestedMutationInFlight}
          />
        )}
      </>
    ),
    [
      closeScale,
      confirmation,
      confirming,
      confirmScale,
      fileCopyTarget,
      portForwardTarget,
      rollbackTarget,
      scaleState.error,
      scaleState.loading,
      scaleState.object,
      scaleState.value,
      setNestedMutationInFlight,
    ]
  );

  return { getMenuItems, modals, requestFinalizerRemoval };
};
