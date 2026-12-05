/**
 * frontend/src/shared/hooks/useObjectActions.test.tsx
 *
 * Verifies object action menu construction from the shared action contract.
 */

import {
  OBJECT_ACTION_IDS,
  type ObjectActionId,
  objectActionLabel,
} from '@shared/actions/objectActionContract';
import type { ContextMenuItem } from '@shared/components/ContextMenu';
import { afterEach, describe, expect, it } from 'vitest';
import { eventBus } from '@/core/events';
import { buildObjectActionItems } from './useObjectActions';

const findAction = (
  items: ContextMenuItem[],
  actionId: ObjectActionId
): ContextMenuItem | undefined => items.find((item) => item.actionId === actionId);

describe('buildObjectActionItems', () => {
  afterEach(() => {
    eventBus.clear();
  });

  it('omits the map panel item when no handler is provided (default for unsupported views)', () => {
    const items = buildObjectActionItems({
      object: {
        kind: 'Deployment',
        group: 'apps',
        version: 'v1',
        name: 'api',
        namespace: 'apps',
        clusterId: 'cluster-a',
      },
      context: 'gridtable',
      handlers: {
        onOpen: () => undefined,
      },
      permissions: {},
    });
    const item = findAction(items, OBJECT_ACTION_IDS.viewMap);
    expect(item).toBeUndefined();
  });

  it('adds the map panel item when a handler is provided and invokes it on click', () => {
    let invoked = false;
    const items = buildObjectActionItems({
      object: {
        kind: 'Deployment',
        group: 'apps',
        version: 'v1',
        name: 'api',
        namespace: 'apps',
        clusterId: 'cluster-a',
      },
      context: 'gridtable',
      handlers: {
        onOpen: () => undefined,
        onObjectMap: () => {
          invoked = true;
        },
      },
      permissions: {},
    });
    const item = findAction(items, OBJECT_ACTION_IDS.viewMap);
    expect(item).toBeTruthy();
    if (!item || !('onClick' in item)) {
      throw new Error('map panel item missing onClick');
    }
    item.onClick?.();
    expect(invoked).toBe(true);
  });

  it('adds shared object navigation labels without shortcut hints', () => {
    const items = buildObjectActionItems({
      object: {
        kind: 'Deployment',
        group: 'apps',
        version: 'v1',
        name: 'api',
        namespace: 'apps',
        clusterId: 'cluster-a',
      },
      context: 'object-map',
      handlers: {
        onOpen: () => undefined,
        onObjectMap: () => undefined,
        onNavigateView: () => undefined,
      },
      permissions: {},
    });

    expect(items.slice(0, 3)).toMatchObject([
      {
        actionId: OBJECT_ACTION_IDS.viewDetails,
        label: objectActionLabel(OBJECT_ACTION_IDS.viewDetails),
      },
      { actionId: OBJECT_ACTION_IDS.viewMap, label: objectActionLabel(OBJECT_ACTION_IDS.viewMap) },
      {
        actionId: OBJECT_ACTION_IDS.goToTable,
        label: objectActionLabel(OBJECT_ACTION_IDS.goToTable),
      },
    ]);
    expect(items.slice(0, 3).some((item) => 'shortcut' in item)).toBe(false);
  });

  it('omits table navigation when already in a grid table', () => {
    const items = buildObjectActionItems({
      object: {
        kind: 'Deployment',
        group: 'apps',
        version: 'v1',
        name: 'api',
        namespace: 'apps',
        clusterId: 'cluster-a',
      },
      context: 'gridtable',
      handlers: {
        onOpen: () => undefined,
        onObjectMap: () => undefined,
        onNavigateView: () => undefined,
      },
      permissions: {},
    });

    expect(findAction(items, OBJECT_ACTION_IDS.goToTable)).toBeUndefined();
  });

  it('builds the involved-object navigation item without treating the Event as diffable', () => {
    let opened = false;
    const items = buildObjectActionItems({
      object: {
        kind: 'Event',
        group: '',
        version: 'v1',
        name: 'api-created',
        namespace: 'apps',
        clusterId: 'cluster-a',
        // The Events grid passes the display text together with the backend link.
        involvedObject: 'Pod/api-123',
        involvedObjectRef: {
          ref: {
            clusterId: 'cluster-a',
            group: '',
            version: 'v1',
            kind: 'Pod',
            resource: 'pods',
            namespace: 'apps',
            name: 'api-123',
          },
        },
      },
      context: 'gridtable',
      handlers: {
        onViewInvolvedObject: () => {
          opened = true;
        },
      },
      permissions: {},
    });

    const involvedItem = findAction(items, OBJECT_ACTION_IDS.viewInvolvedObject);
    expect(involvedItem).toMatchObject({ label: 'View Pod' });
    involvedItem?.onClick?.();
    expect(opened).toBe(true);
    expect(findAction(items, OBJECT_ACTION_IDS.diff)).toBeUndefined();
  });

  it('offers Go to Namespace in the navigation section only for Namespace objects', () => {
    let opened = false;
    const handlers = {
      onOpen: () => undefined,
      onGoToNamespace: () => {
        opened = true;
      },
    };
    const namespaceItems = buildObjectActionItems({
      object: {
        kind: 'Namespace',
        group: '',
        version: 'v1',
        name: 'payments',
        clusterId: 'cluster-a',
      },
      context: 'gridtable',
      handlers,
      permissions: {},
    });
    const goToItem = findAction(namespaceItems, OBJECT_ACTION_IDS.goToNamespace);
    expect(goToItem).toMatchObject({ label: 'Go to Namespace' });
    expect(namespaceItems.indexOf(goToItem as ContextMenuItem)).toBeLessThan(
      namespaceItems.findIndex((item) => item.actionId === OBJECT_ACTION_IDS.diff)
    );
    goToItem?.onClick?.();
    expect(opened).toBe(true);

    const podItems = buildObjectActionItems({
      object: {
        kind: 'Pod',
        group: '',
        version: 'v1',
        name: 'api-123',
        namespace: 'payments',
        clusterId: 'cluster-a',
      },
      context: 'gridtable',
      handlers,
      permissions: {},
    });
    expect(findAction(podItems, OBJECT_ACTION_IDS.goToNamespace)).toBeUndefined();
  });

  it('places the pending-permission header after the navigation divider', () => {
    const items = buildObjectActionItems({
      object: {
        kind: 'Deployment',
        group: 'apps',
        version: 'v1',
        name: 'api',
        namespace: 'apps',
        clusterId: 'cluster-a',
      },
      context: 'gridtable',
      handlers: { onRestart: () => undefined },
      permissions: { restart: { allowed: false, pending: true } },
    });

    expect(items.map((item) => ('divider' in item ? 'divider' : item.label))).toEqual([
      objectActionLabel(OBJECT_ACTION_IDS.diff),
      'divider',
      'Awaiting permissions...',
    ]);
  });

  it('adds a Diff action for gridtable objects with a resolvable identity', () => {
    const items = buildObjectActionItems({
      object: {
        kind: 'Deployment',
        group: 'apps',
        version: 'v1',
        name: 'api',
        namespace: 'apps',
        clusterId: 'cluster-a',
      },
      context: 'gridtable',
      handlers: {
        onOpen: () => undefined,
      },
      permissions: {},
    });

    const diffItem = findAction(items, OBJECT_ACTION_IDS.diff);
    expect(diffItem).toBeTruthy();

    let payload: unknown;
    const unsubscribe = eventBus.on('view:open-object-diff', (next) => {
      payload = next;
    });
    try {
      if (!diffItem || !('onClick' in diffItem)) {
        throw new Error('Diff item missing onClick handler');
      }
      diffItem.onClick?.();
    } finally {
      unsubscribe();
    }

    expect(payload).toMatchObject({
      left: {
        clusterId: 'cluster-a',
        namespace: 'apps',
        group: 'apps',
        version: 'v1',
        kind: 'Deployment',
        name: 'api',
      },
    });
  });

  it('adds a Diff action in object-panel context when the object identity is resolvable', () => {
    const items = buildObjectActionItems({
      object: {
        kind: 'Deployment',
        group: 'apps',
        version: 'v1',
        name: 'api',
        namespace: 'apps',
        clusterId: 'cluster-a',
      },
      context: 'object-panel',
      handlers: {
        onOpen: () => undefined,
      },
      permissions: {},
    });

    const diffItem = findAction(items, OBJECT_ACTION_IDS.diff);
    expect(diffItem).toBeTruthy();
  });

  it('preserves optional catalog identity on emitted diff requests', () => {
    const items = buildObjectActionItems({
      object: {
        kind: 'Deployment',
        group: 'apps',
        version: 'v1',
        name: 'api',
        namespace: 'apps',
        clusterId: 'cluster-a',
        clusterName: 'Cluster A',
        resource: 'deployments',
        uid: 'deploy-uid',
      },
      context: 'gridtable',
      handlers: {
        onOpen: () => undefined,
      },
      permissions: {},
    });

    const diffItem = findAction(items, OBJECT_ACTION_IDS.diff);
    expect(diffItem).toBeTruthy();

    let payload: unknown;
    const unsubscribe = eventBus.on('view:open-object-diff', (next) => {
      payload = next;
    });
    try {
      if (!diffItem || !('onClick' in diffItem)) {
        throw new Error('Diff item missing onClick handler');
      }
      diffItem.onClick?.();
    } finally {
      unsubscribe();
    }

    expect(payload).toMatchObject({
      left: {
        clusterId: 'cluster-a',
        clusterName: 'Cluster A',
        namespace: 'apps',
        group: 'apps',
        version: 'v1',
        kind: 'Deployment',
        name: 'api',
        resource: 'deployments',
        uid: 'deploy-uid',
      },
    });
  });

  it('places the divider below the ungated navigation and Diff section', () => {
    const items = buildObjectActionItems({
      object: {
        kind: 'Deployment',
        group: 'apps',
        version: 'v1',
        name: 'api',
        namespace: 'apps',
        clusterId: 'cluster-a',
      },
      context: 'gridtable',
      handlers: {
        onOpen: () => undefined,
        onRestart: () => undefined,
      },
      permissions: {
        restart: { allowed: true, pending: false },
      },
    });

    expect(items[0]).toMatchObject({ actionId: OBJECT_ACTION_IDS.viewDetails });
    expect(items[1]).toMatchObject({ actionId: OBJECT_ACTION_IDS.diff });
    expect(items[2]).toMatchObject({ divider: true });
    expect(items[3]).toMatchObject({ label: 'Restart' });
  });

  it('uses one divider between navigation actions and Delete when no custom actions render', () => {
    const items = buildObjectActionItems({
      object: {
        kind: 'ConfigMap',
        group: '',
        version: 'v1',
        name: 'app-config',
        namespace: 'apps',
        clusterId: 'cluster-a',
      },
      context: 'gridtable',
      handlers: {
        onOpen: () => undefined,
        onDelete: () => undefined,
      },
      permissions: {
        delete: { allowed: true, pending: false },
      },
    });

    expect(items.map((item) => ('divider' in item ? 'divider' : item.label))).toEqual([
      objectActionLabel(OBJECT_ACTION_IDS.viewDetails),
      objectActionLabel(OBJECT_ACTION_IDS.diff),
      'divider',
      objectActionLabel(OBJECT_ACTION_IDS.delete),
    ]);
  });

  it('shows normal Scale only when HPA ownership is explicitly known false', () => {
    const items = buildObjectActionItems({
      object: {
        kind: 'Deployment',
        group: 'apps',
        version: 'v1',
        name: 'api',
        namespace: 'apps',
        clusterId: 'cluster-a',
        hpaManaged: false,
      },
      context: 'gridtable',
      handlers: {
        onScale: () => undefined,
      },
      permissions: {
        scale: { allowed: true, pending: false },
      },
    });

    expect(findAction(items, OBJECT_ACTION_IDS.scale)).toBeDefined();
    expect(findAction(items, OBJECT_ACTION_IDS.scaleToZero)).toBeUndefined();
  });

  it('hides scale actions when HPA ownership is unknown', () => {
    const items = buildObjectActionItems({
      object: {
        kind: 'Deployment',
        group: 'apps',
        version: 'v1',
        name: 'api',
        namespace: 'apps',
        clusterId: 'cluster-a',
      },
      context: 'gridtable',
      handlers: {
        onScale: () => undefined,
        onScaleToZero: () => undefined,
        onResumeFromZero: () => undefined,
      },
      permissions: {
        scale: { allowed: true, pending: false },
      },
    });

    expect(findAction(items, OBJECT_ACTION_IDS.scale)).toBeUndefined();
    expect(findAction(items, OBJECT_ACTION_IDS.scaleToZero)).toBeUndefined();
    expect(findAction(items, OBJECT_ACTION_IDS.resumeFromZero)).toBeUndefined();
  });

  it('shows only Scale to 0 for HPA-managed workloads above zero', () => {
    let scaledToZero = false;
    const items = buildObjectActionItems({
      object: {
        kind: 'Deployment',
        group: 'apps',
        version: 'v1',
        name: 'api',
        namespace: 'apps',
        clusterId: 'cluster-a',
        ready: '2/3',
        hpaManaged: true,
      },
      context: 'gridtable',
      handlers: {
        onScaleToZero: () => {
          scaledToZero = true;
        },
        onResumeFromZero: () => undefined,
      },
      permissions: {
        scale: { allowed: true, pending: false },
      },
    });

    const scaleToZeroItem = findAction(items, OBJECT_ACTION_IDS.scaleToZero);
    expect(scaleToZeroItem).toMatchObject({
      label: objectActionLabel(OBJECT_ACTION_IDS.scaleToZero),
      disabled: false,
    });
    scaleToZeroItem?.onClick?.();
    expect(scaledToZero).toBe(true);
    expect(findAction(items, OBJECT_ACTION_IDS.resumeFromZero)).toBeUndefined();
    expect(findAction(items, OBJECT_ACTION_IDS.scale)).toBeUndefined();
  });

  it('shows only Resume from 0 for HPA-managed workloads at zero', () => {
    const items = buildObjectActionItems({
      object: {
        kind: 'Deployment',
        group: 'apps',
        version: 'v1',
        name: 'api',
        namespace: 'apps',
        clusterId: 'cluster-a',
        ready: '0/0',
        hpaManaged: true,
      },
      context: 'gridtable',
      handlers: {
        onScaleToZero: () => undefined,
        onResumeFromZero: () => undefined,
      },
      permissions: {
        scale: { allowed: true, pending: false },
      },
    });

    const item = findAction(items, OBJECT_ACTION_IDS.resumeFromZero);
    expect(item).toMatchObject({
      label: objectActionLabel(OBJECT_ACTION_IDS.resumeFromZero),
      disabled: false,
    });
    expect(findAction(items, OBJECT_ACTION_IDS.scaleToZero)).toBeUndefined();
    expect(findAction(items, OBJECT_ACTION_IDS.scale)).toBeUndefined();
  });

  it('uses explicit desired replicas when choosing the HPA-managed scale action', () => {
    const items = buildObjectActionItems({
      object: {
        kind: 'Deployment',
        group: 'apps',
        version: 'v1',
        name: 'api',
        namespace: 'apps',
        clusterId: 'cluster-a',
        desiredReplicas: 3,
        hpaManaged: true,
      },
      context: 'object-panel',
      handlers: {
        onScaleToZero: () => undefined,
        onResumeFromZero: () => undefined,
      },
      permissions: {
        scale: { allowed: true, pending: false },
      },
    });

    expect(findAction(items, OBJECT_ACTION_IDS.scaleToZero)).toBeDefined();
    expect(findAction(items, OBJECT_ACTION_IDS.resumeFromZero)).toBeUndefined();
  });

  it('uses explicit zero desired replicas when choosing the HPA-managed resume action', () => {
    const items = buildObjectActionItems({
      object: {
        kind: 'Deployment',
        group: 'apps',
        version: 'v1',
        name: 'api',
        namespace: 'apps',
        clusterId: 'cluster-a',
        desiredReplicas: 0,
        ready: '0/3',
        hpaManaged: true,
      },
      context: 'object-panel',
      handlers: {
        onScaleToZero: () => undefined,
        onResumeFromZero: () => undefined,
      },
      permissions: {
        scale: { allowed: true, pending: false },
      },
    });

    expect(findAction(items, OBJECT_ACTION_IDS.resumeFromZero)).toBeDefined();
    expect(findAction(items, OBJECT_ACTION_IDS.scaleToZero)).toBeUndefined();
  });

  it('does not leave a trailing divider when Delete is unavailable', () => {
    const items = buildObjectActionItems({
      object: {
        kind: 'Secret',
        group: '',
        version: 'v1',
        name: 'app-secret',
        namespace: 'apps',
        clusterId: 'cluster-a',
      },
      context: 'gridtable',
      handlers: {
        onOpen: () => undefined,
        onDelete: () => undefined,
      },
      permissions: {
        delete: { allowed: false, pending: false },
      },
    });

    expect(items.map((item) => ('divider' in item ? 'divider' : item.label))).toEqual([
      objectActionLabel(OBJECT_ACTION_IDS.viewDetails),
      objectActionLabel(OBJECT_ACTION_IDS.diff),
    ]);
  });

  it('omits port-forward when the target GVK is unsupported', () => {
    const items = buildObjectActionItems({
      object: {
        kind: 'Deployment',
        name: 'api',
        namespace: 'apps',
        clusterId: 'cluster-a',
        group: 'extensions',
        version: 'v1beta1',
      },
      context: 'object-panel',
      handlers: {
        onPortForward: () => undefined,
      },
      permissions: {
        portForward: { allowed: true, pending: false },
      },
    });

    const portForwardItem = items.find(
      (item) => 'label' in item && item.label?.includes('Port Forward')
    );
    expect(portForwardItem).toBeUndefined();
  });

  it('adds a disabled port-forward action when the target exposes no forwardable ports', () => {
    const items = buildObjectActionItems({
      object: {
        kind: 'Pod',
        group: '',
        version: 'v1',
        name: 'api-123',
        namespace: 'apps',
        clusterId: 'cluster-a',
        portForwardAvailable: false,
      },
      context: 'gridtable',
      handlers: {
        onPortForward: () => undefined,
      },
      permissions: {
        portForward: { allowed: true, pending: false },
      },
    });

    const portForwardItem = items.find(
      (item) => 'label' in item && item.label?.includes('Port Forward')
    );
    expect(portForwardItem).toMatchObject({
      label: 'Port Forward',
      disabled: true,
    });
  });

  it('requires Node get and patch permission before showing Cordon', () => {
    const items = buildObjectActionItems({
      object: {
        kind: 'Node',
        group: '',
        version: 'v1',
        name: 'worker-1',
        clusterId: 'cluster-a',
      },
      context: 'gridtable',
      handlers: {
        onCordon: () => undefined,
      },
      permissions: {
        cordon: { allowed: false, pending: false },
      },
    });

    expect(findAction(items, OBJECT_ACTION_IDS.cordon)).toBeUndefined();
  });

  it('requires Node and Pod drain permissions before showing Drain', () => {
    const base = {
      object: {
        kind: 'Node',
        group: '',
        version: 'v1',
        name: 'worker-1',
        clusterId: 'cluster-a',
      },
      context: 'gridtable' as const,
      handlers: {
        onDrain: () => undefined,
      },
    };

    expect(
      findAction(
        buildObjectActionItems({
          ...base,
          permissions: {
            drain: { allowed: false, pending: false },
          },
        }),
        OBJECT_ACTION_IDS.drain
      )
    ).toBeUndefined();

    expect(
      findAction(
        buildObjectActionItems({
          ...base,
          permissions: {
            drain: { allowed: true, pending: false },
          },
        }),
        OBJECT_ACTION_IDS.drain
      )
    ).toMatchObject({ actionId: OBJECT_ACTION_IDS.drain });
  });

  it('requires Job create permission before showing CronJob trigger', () => {
    const base = {
      object: {
        kind: 'CronJob',
        group: 'batch',
        version: 'v1',
        name: 'backup',
        namespace: 'default',
        clusterId: 'cluster-a',
      },
      context: 'gridtable' as const,
      handlers: {
        onTrigger: () => undefined,
      },
    };

    expect(
      findAction(
        buildObjectActionItems({
          ...base,
          permissions: {
            trigger: { allowed: false, pending: false },
          },
        }),
        OBJECT_ACTION_IDS.triggerNow
      )
    ).toBeUndefined();

    expect(
      findAction(
        buildObjectActionItems({
          ...base,
          permissions: {
            trigger: { allowed: true, pending: false },
          },
        }),
        OBJECT_ACTION_IDS.triggerNow
      )
    ).toMatchObject({ actionId: OBJECT_ACTION_IDS.triggerNow });
  });

  it('requires CronJob patch permission before showing suspend or resume', () => {
    const base = {
      object: {
        kind: 'CronJob',
        group: 'batch',
        version: 'v1',
        name: 'backup',
        namespace: 'default',
        clusterId: 'cluster-a',
      },
      context: 'gridtable' as const,
      handlers: {
        onSuspendToggle: () => undefined,
      },
    };

    expect(
      findAction(
        buildObjectActionItems({
          ...base,
          permissions: {
            suspend: { allowed: false, pending: false },
          },
        }),
        OBJECT_ACTION_IDS.suspend
      )
    ).toBeUndefined();

    expect(
      findAction(
        buildObjectActionItems({
          ...base,
          permissions: {
            suspend: { allowed: true, pending: false },
          },
        }),
        OBJECT_ACTION_IDS.suspend
      )
    ).toMatchObject({ actionId: OBJECT_ACTION_IDS.suspend });
  });

  describe('Edit YAML', () => {
    const configMap = {
      kind: 'ConfigMap',
      group: '',
      version: 'v1',
      name: 'app-config',
      namespace: 'team-a',
      clusterId: 'cluster-a',
    };
    const allowed = { allowed: true, pending: false };
    const labels = (items: ContextMenuItem[]) =>
      items.map((item) => ('divider' in item ? 'divider' : item.label));

    it('is offered where the user may patch the object, and runs its handler', () => {
      let invoked = false;
      const items = buildObjectActionItems({
        object: configMap,
        context: 'gridtable',
        handlers: {
          onOpen: () => undefined,
          onEditYaml: () => {
            invoked = true;
          },
        },
        permissions: { editYaml: allowed },
      });

      const item = findAction(items, OBJECT_ACTION_IDS.editYaml);
      if (!item || !('onClick' in item)) {
        throw new Error('Edit YAML item missing onClick');
      }
      item.onClick?.();
      expect(invoked).toBe(true);
    });

    it.each([
      ['a core Event', { ...configMap, kind: 'Event' }, false],
      [
        'a Helm release',
        { ...configMap, kind: 'HelmRelease', group: 'helm.sh', version: 'v3' },
        false,
      ],
      ['a custom resource', { ...configMap, kind: 'Widget', group: 'example.com' }, true],
    ])('is offered for %s only when its panel has a YAML tab', (_name, object, offered) => {
      const items = buildObjectActionItems({
        object,
        context: 'object-map',
        handlers: { onOpen: () => undefined, onEditYaml: () => undefined },
        permissions: { editYaml: allowed },
      });

      expect(Boolean(findAction(items, OBJECT_ACTION_IDS.editYaml))).toBe(offered);
    });

    it('is not offered in the object panel’s own Actions menu', () => {
      const items = buildObjectActionItems({
        object: configMap,
        context: 'object-panel',
        handlers: { onEditYaml: () => undefined },
        permissions: { editYaml: allowed },
      });

      expect(findAction(items, OBJECT_ACTION_IDS.editYaml)).toBeUndefined();
    });

    it('waits for the patch permission and is not offered when it is denied', () => {
      const build = (editYaml: { allowed: boolean; pending: boolean }) =>
        buildObjectActionItems({
          object: configMap,
          context: 'gridtable',
          handlers: { onOpen: () => undefined, onEditYaml: () => undefined },
          permissions: { editYaml },
        });

      const pending = build({ allowed: false, pending: true });
      expect(findAction(pending, OBJECT_ACTION_IDS.editYaml)).toBeUndefined();
      expect(labels(pending)).toContain('Awaiting permissions...');

      const denied = build({ allowed: false, pending: false });
      expect(findAction(denied, OBJECT_ACTION_IDS.editYaml)).toBeUndefined();
      expect(labels(denied)).not.toContain('Awaiting permissions...');
    });
  });

  describe('Open Logs and Open Events', () => {
    const object = (kind: string, group: string, version = 'v1', namespace?: string) => ({
      kind,
      group,
      version,
      name: 'web',
      namespace,
      clusterId: 'cluster-a',
    });
    const deployment = object('Deployment', 'apps', 'v1', 'team-a');
    const allowed = { allowed: true, pending: false };
    const handlers = { onViewLogs: () => undefined, onViewEvents: () => undefined };
    const labels = (items: ContextMenuItem[]) =>
      items.map((item) => ('divider' in item ? 'divider' : item.label));

    it('come after Open Map and before Edit YAML and Diff, and run their handlers', () => {
      const invoked: string[] = [];
      const items = buildObjectActionItems({
        object: deployment,
        context: 'gridtable',
        handlers: {
          onOpen: () => undefined,
          onObjectMap: () => undefined,
          onViewLogs: () => invoked.push('logs'),
          onViewEvents: () => invoked.push('events'),
          onEditYaml: () => undefined,
        },
        permissions: { viewLogs: allowed, editYaml: allowed },
      });

      expect(labels(items).slice(0, 6)).toEqual([
        objectActionLabel(OBJECT_ACTION_IDS.viewDetails),
        objectActionLabel(OBJECT_ACTION_IDS.viewMap),
        objectActionLabel(OBJECT_ACTION_IDS.viewLogs),
        objectActionLabel(OBJECT_ACTION_IDS.viewEvents),
        objectActionLabel(OBJECT_ACTION_IDS.editYaml),
        objectActionLabel(OBJECT_ACTION_IDS.diff),
      ]);
      for (const actionId of [OBJECT_ACTION_IDS.viewLogs, OBJECT_ACTION_IDS.viewEvents]) {
        const item = findAction(items, actionId);
        if (!item || !('onClick' in item)) {
          throw new Error(`${actionId} item missing onClick`);
        }
        item.onClick?.();
      }
      expect(invoked).toEqual(['logs', 'events']);
    });

    it.each([
      ['a pod', object('Pod', '', 'v1', 'team-a'), true],
      ['a workload', deployment, true],
      ['a node', object('Node', ''), true],
      ['a ConfigMap', object('ConfigMap', '', 'v1', 'team-a'), false],
      ['a custom resource named Pod', object('Pod', 'example.com', 'v1', 'team-a'), false],
    ])('offers Open Logs for %s only when its panel has a Logs tab', (_name, target, offered) => {
      const items = buildObjectActionItems({
        object: target,
        context: 'object-map',
        handlers,
        permissions: { viewLogs: allowed },
      });

      expect(Boolean(findAction(items, OBJECT_ACTION_IDS.viewLogs))).toBe(offered);
    });

    it.each([
      ['a ConfigMap', object('ConfigMap', '', 'v1', 'team-a'), true],
      ['a custom resource', object('Widget', 'example.com', 'v1', 'team-a'), true],
      ['a core Event', object('Event', '', 'v1', 'team-a'), false],
      ['a Helm release', object('HelmRelease', 'helm.sh', 'v3', 'team-a'), false],
    ])(
      'offers Open Events for %s only when its panel has an Events tab',
      (_name, target, offered) => {
        const items = buildObjectActionItems({
          object: target,
          context: 'gridtable',
          handlers,
          permissions: {},
        });

        expect(Boolean(findAction(items, OBJECT_ACTION_IDS.viewEvents))).toBe(offered);
      }
    );

    it('waits for the pod logs permission and is not offered when it is denied; a node’s logs need none', () => {
      const build = (target: ReturnType<typeof object>, viewLogs?: typeof allowed) =>
        buildObjectActionItems({
          object: target,
          context: 'gridtable',
          handlers,
          permissions: { viewLogs },
        });

      const pending = build(deployment, { allowed: false, pending: true });
      expect(findAction(pending, OBJECT_ACTION_IDS.viewLogs)).toBeUndefined();
      expect(labels(pending)).toContain('Awaiting permissions...');

      const denied = build(deployment, { allowed: false, pending: false });
      expect(findAction(denied, OBJECT_ACTION_IDS.viewLogs)).toBeUndefined();
      expect(labels(denied)).not.toContain('Awaiting permissions...');

      expect(findAction(build(object('Node', '')), OBJECT_ACTION_IDS.viewLogs)).toBeDefined();
    });

    it('are not offered in the object panel’s own Actions menu', () => {
      const items = buildObjectActionItems({
        object: deployment,
        context: 'object-panel',
        handlers,
        permissions: { viewLogs: allowed },
      });

      expect(findAction(items, OBJECT_ACTION_IDS.viewLogs)).toBeUndefined();
      expect(findAction(items, OBJECT_ACTION_IDS.viewEvents)).toBeUndefined();
    });
  });

  describe('Open Shell', () => {
    const pod = {
      kind: 'Pod',
      group: '',
      version: 'v1',
      name: 'web-0',
      namespace: 'team-a',
      clusterId: 'cluster-a',
      portForwardAvailable: true,
    };
    const allowed = { allowed: true, pending: false };
    const labels = (items: ContextMenuItem[]) =>
      items.map((item) => ('divider' in item ? 'divider' : item.label));

    it('sits above Port Forward for a pod the user may exec into, and runs its handler', () => {
      let invoked = false;
      const items = buildObjectActionItems({
        object: pod,
        context: 'gridtable',
        handlers: {
          onOpen: () => undefined,
          onViewShell: () => {
            invoked = true;
          },
          onPortForward: () => undefined,
          onCopyFiles: () => undefined,
        },
        permissions: { viewShell: allowed, portForward: allowed, copyFiles: allowed },
      });

      const menu = labels(items);
      const shellIndex = menu.indexOf(objectActionLabel(OBJECT_ACTION_IDS.viewShell));
      expect(shellIndex).toBeGreaterThan(-1);
      expect(menu[shellIndex + 1]).toBe(objectActionLabel(OBJECT_ACTION_IDS.portForward));
      const item = findAction(items, OBJECT_ACTION_IDS.viewShell);
      if (!item || !('onClick' in item)) {
        throw new Error('Open Shell item missing onClick');
      }
      item.onClick?.();
      expect(invoked).toBe(true);
    });

    it.each([
      ['a pod', pod, true],
      ['a node', { ...pod, kind: 'Node', namespace: undefined }, false],
      ['a workload', { ...pod, kind: 'Deployment', group: 'apps' }, false],
      ['a custom resource named Pod', { ...pod, group: 'example.com' }, false],
    ])('is offered for %s only when its panel execs into it', (_name, object, offered) => {
      const items = buildObjectActionItems({
        object,
        context: 'object-map',
        handlers: { onViewShell: () => undefined },
        permissions: { viewShell: allowed },
      });

      expect(Boolean(findAction(items, OBJECT_ACTION_IDS.viewShell))).toBe(offered);
    });

    it('waits for the pod exec permission and is not offered when it is denied', () => {
      const build = (viewShell: { allowed: boolean; pending: boolean }) =>
        buildObjectActionItems({
          object: pod,
          context: 'gridtable',
          handlers: { onOpen: () => undefined, onViewShell: () => undefined },
          permissions: { viewShell },
        });

      const pending = build({ allowed: false, pending: true });
      expect(findAction(pending, OBJECT_ACTION_IDS.viewShell)).toBeUndefined();
      expect(labels(pending)).toContain('Awaiting permissions...');

      const denied = build({ allowed: false, pending: false });
      expect(findAction(denied, OBJECT_ACTION_IDS.viewShell)).toBeUndefined();
      expect(labels(denied)).not.toContain('Awaiting permissions...');
    });

    it('is not offered in the object panel’s own Actions menu', () => {
      const items = buildObjectActionItems({
        object: pod,
        context: 'object-panel',
        handlers: { onViewShell: () => undefined },
        permissions: { viewShell: allowed },
      });

      expect(findAction(items, OBJECT_ACTION_IDS.viewShell)).toBeUndefined();
    });
  });
});
