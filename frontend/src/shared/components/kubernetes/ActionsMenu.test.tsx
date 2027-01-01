/**
 * frontend/src/shared/components/kubernetes/ActionsMenu.test.tsx
 *
 * An object panel's Actions menu, where the app shows it: in the Overview of
 * a real panel opened in the full app. The menu offers what the object's
 * kind, state, and permissions allow; restarts, deletes, scales, triggers,
 * suspends, resumes, and cordons go to the backend's RunObjectAction with the
 * object's complete identity (restart, delete, scale, scale to zero, trigger,
 * and cordon only once confirmed; nothing runs on Cancel); the panel re-reads
 * its object after a change and closes after a delete. Scale
 * choices follow the backend's HPA ownership answer and offer nothing while
 * it is unknown. Open Map switches the panel to its Map tab. Finalizer
 * removal, run by the same action controller from the Details tab, warns when
 * the delete is recent and reports a refused removal. Only the backend
 * boundary is faked (test-utils/appState).
 */

import { OBJECT_ACTION_IDS } from '@shared/actions/objectActionContract';
import { buildNodeMaintenanceAggregateScope } from '@shared/hooks/useNodeMaintenanceActions';
import { Browser } from '@wailsio/runtime';
import { act } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { makeClusterNodeSnapshotPayload } from '@/core/refresh/refreshContractTestBuilders';
import { buildClusterRefreshScope } from '@/core/refresh/scopeSelector';
import type { DomainPayloadMap, ObjectDetail } from '@/core/refresh/types';
import { objectPanelId } from '@/modules/object-panel/objectPanelRef';
import {
  installAppStateHarness,
  type MountedApp,
  type ObjectIdentity,
  type TestCluster,
  type TestObject,
} from '@/test-utils/appState/harness';
import { bindingRejection, makeErrorStatus } from '@/test-utils/errorStatusFixtures';
import { objectDetailOf } from '@/test-utils/objectDetail';
import { requireValue } from '@/test-utils/requireValue';

const app = installAppStateHarness();
let dev: TestCluster;
let view: MountedApp;

const deployment: ObjectIdentity = {
  group: 'apps',
  version: 'v1',
  kind: 'Deployment',
  namespace: 'default',
  name: 'web',
};
const cronJob: ObjectIdentity = {
  group: 'batch',
  version: 'v1',
  kind: 'CronJob',
  namespace: 'default',
  name: 'nightly',
};

/** The panel's object-details payload: a typed detail, its object's UID, and deletion metadata when terminating. */
type Detail = ObjectDetail & Pick<Partial<DomainPayloadMap['object-details']>, 'deletion' | 'uid'>;

/** Opens the object's panel in the full app; its details are `detail`. */
const openPanel = async (identity: ObjectIdentity, detail: Detail): Promise<TestObject> => {
  const object = app.servePanel(
    dev,
    identity,
    detail as Partial<DomainPayloadMap['object-details']>
  );
  view = await app.mountApp();
  await act(async () => {
    view.owners().objectPanel.openWithObject(object.ref);
  });
  await app.settle();
  return object;
};

const deploymentDetail = (
  replicas: { ready: string; desiredReplicas: number } = {
    ready: '3/3',
    desiredReplicas: 3,
  }
): Detail => objectDetailOf('deployment', { name: 'web', namespace: 'default', ...replicas });

const cronJobDetail = (suspend: boolean): Detail =>
  objectDetailOf('cronjob', {
    name: 'nightly',
    namespace: 'default',
    schedule: '0 0 * * *',
    suspend,
  });

const click = async (element: HTMLElement) => {
  await act(async () => element.click());
  await app.settle();
};

const openActions = () =>
  click(
    requireValue(
      view.container.querySelector<HTMLButtonElement>('.object-panel-body .actions-menu-button'),
      'expected the panel’s Actions menu'
    )
  );

const menuItems = () =>
  Array.from(document.body.querySelectorAll<HTMLButtonElement>('[role="menu"] .context-menu-item'));
const menuLabels = () =>
  menuItems().map((item) => item.querySelector('.context-menu-label')?.textContent?.trim());
const menuItem = (label: string) =>
  requireValue(
    menuItems().find(
      (item) => item.querySelector('.context-menu-label')?.textContent?.trim() === label
    ),
    `expected the ${label} menu item`
  );

const dialogButton = (label: string) =>
  requireValue(
    Array.from(document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')).find(
      (button) => button.textContent?.trim() === label
    ),
    `expected the dialog’s ${label} button`
  );

const dismissRunningConfirmation = () =>
  click(
    requireValue(
      document.querySelector<HTMLButtonElement>('.confirmation-modal .modal-close'),
      'close confirmation'
    )
  );

const confirmationTarget = () => {
  const block = requireValue(
    document.querySelector('.confirmation-modal-target'),
    'expected the confirmation to name its target'
  );
  return {
    kind: block.querySelector('.kind-badge')?.textContent,
    name: block.querySelector('.confirmation-modal-target-name')?.textContent,
    lines: Array.from(block.querySelectorAll('.confirmation-modal-target-line')).map(
      (line) => line.textContent
    ),
  };
};

const addStagingCluster = () => {
  const stg = app.cluster({ name: 'stg', context: 'beta' });
  app.namespaces(stg, ['default']);
  app.startScreen(stg);
  return stg;
};

const actionCalls = () => app.backend.calls('RunObjectAction').map(([request]) => request);
const target = (identity: ObjectIdentity) => ({ clusterId: dev.clusterId, ...identity });
const detailReads = (object: TestObject) =>
  app.snapshots.reads('object-details').filter((read) => read.scope === object.scopes.detailScope)
    .length;

beforeEach(() => {
  dev = app.cluster({ name: 'dev', context: 'alpha' });
  app.namespaces(dev, ['default']);
  app.startScreen(dev);
  app.backend.answer('IsWorkloadHPAManaged', () => false);
  app.backend.answer('RunObjectAction', () => ({}));
});

afterEach(() => {
  vi.useRealTimers();
});

describe('an object panel’s Actions menu', () => {
  it('opens as a menu of buttons outside the panel’s scrolling body', async () => {
    await openPanel(deployment, deploymentDetail());

    await openActions();

    const menu = requireValue(document.body.querySelector('[role="menu"]'), 'expected the menu');
    expect(view.container.querySelector('.object-panel-body')?.contains(menu)).toBe(false);
    expect(menuItems().length).toBeGreaterThan(0);
    expect(menuItems().every((item) => item.tagName === 'BUTTON' && item.type === 'button')).toBe(
      true
    );
  });

  it('restarts the workload after confirmation, then re-reads it', async () => {
    const object = await openPanel(deployment, deploymentDetail());
    const reads = detailReads(object);
    await openActions();

    await click(menuItem('Restart'));
    expect(actionCalls()).toEqual([]);
    await click(dialogButton('Restart'));

    expect(actionCalls()).toEqual([{ action: 'restart', target: target(deployment) }]);
    expect(detailReads(object)).toBeGreaterThan(reads);
  });

  it('keeps a running restart disabled after switching away from the panel and back', async () => {
    const stg = addStagingCluster();
    const finish = app.backend.hold('RunObjectAction');
    await openPanel(deployment, deploymentDetail());
    await openActions();
    await click(menuItem('Restart'));
    await click(dialogButton('Restart'));
    await dismissRunningConfirmation();
    await view.selectCluster(stg);
    await view.selectCluster(dev);
    await openActions();
    await click(menuItem('Restart'));
    const confirm = requireValue(
      document.querySelector<HTMLButtonElement>('.confirmation-modal-footer button:last-child'),
      'restart'
    );
    expect(confirm.disabled).toBe(true);
    await click(confirm);
    expect(actionCalls()).toHaveLength(1);
    await act(async () => finish());
    await app.settle();
    expect(document.querySelector('.confirmation-modal')).toBeNull();
  });

  it('identifies the original cluster when a restart times out after switching away', async () => {
    const stg = addStagingCluster();
    app.backend.answer('RunObjectAction', () => {
      throw bindingRejection(
        makeErrorStatus('DeadlineExceeded', 'No answer', {
          userAction: true,
          retryable: false,
          expected: true,
        })
      );
    });
    const finish = app.backend.hold('RunObjectAction');
    await openPanel(deployment, deploymentDetail());
    await openActions();
    await click(menuItem('Restart'));
    await click(dialogButton('Restart'));
    await dismissRunningConfirmation();
    await view.selectCluster(stg);
    await act(async () => finish());
    await app.settle();

    const [failure] = app.errors.take((record) => record.context?.action === 'restart');
    const notification = requireValue(
      document.querySelector('.error-notification--active'),
      'failure'
    );
    expect(notification.querySelector('.error-notification-message')?.textContent).toContain(
      dev.clusterName
    );
    expect(notification.querySelector('.error-notification-retry')).toBeNull();
    expect(failure.context).toMatchObject(target(deployment));
  });

  // A panel stays open by name while its object is replaced, and an event names a static
  // pod by the kubelet's own ID. So only the details say which object the panel shows.
  it.each([
    ['the object its details describe', 'uid-shown', { uid: 'uid-shown' }],
    ['the name while its details name no object', undefined, {}],
  ])('acts on %s, not on the UID it was opened with', async (_name, uid, sent) => {
    const panelDetail: Detail = { ...deploymentDetail(), uid };
    const object = app.servePanel(
      dev,
      deployment,
      panelDetail as Partial<DomainPayloadMap['object-details']>
    );
    view = await app.mountApp();
    await act(async () => {
      view.owners().objectPanel.openWithObject({ ...object.ref, uid: 'uid-opened' });
    });
    await app.settle();

    await openActions();
    await click(menuItem('Restart'));
    await click(dialogButton('Restart'));

    expect(actionCalls()).toEqual([
      { action: 'restart', target: { ...target(deployment), ...sent } },
    ]);
  });

  it('deletes the object after confirmation and closes its panel', async () => {
    await openPanel(deployment, deploymentDetail());
    await openActions();

    await click(menuItem('Delete'));
    await click(dialogButton('Delete'));

    expect(actionCalls()).toEqual([{ action: 'delete', target: target(deployment) }]);
    expect(view.openPanels()).toEqual([]);
  });

  it('names the object, its namespace, and its cluster before a delete', async () => {
    await openPanel(deployment, deploymentDetail());
    await openActions();

    await click(menuItem('Delete'));

    expect(confirmationTarget()).toEqual({
      kind: 'Deployment',
      name: 'web',
      lines: ['Namespace default', `Cluster ${dev.clusterName}`],
    });
  });

  it('names the kind by its short name when short resource names are on', async () => {
    app.preferences({ useShortResourceNames: true });
    await openPanel(deployment, deploymentDetail());
    await openActions();

    await click(menuItem('Restart'));

    expect(confirmationTarget().kind).toBe('deploy');
  });

  it('runs nothing when the user cancels a restart or delete', async () => {
    await openPanel(deployment, deploymentDetail());

    for (const label of ['Restart', 'Delete']) {
      await openActions();
      await click(menuItem(label));
      await click(dialogButton('Cancel'));
      expect(document.querySelector('[role="dialog"]')).toBeNull();
    }

    expect(actionCalls()).toEqual([]);
    expect(view.openPanels()).toHaveLength(1);
  });

  // A custom resource's delete permission is outside the namespace permissions
  // the panel queries on open, so the menu asks for it under the resource's
  // own group/version key, and offers Delete only where the answer allows it.
  it.each([
    ['offers Delete for a custom resource where its permission allows it', true],
    ['offers no Delete for a custom resource where its permission denies it', false],
  ])('%s', async (_case, allowed) => {
    const dbInstance: ObjectIdentity = {
      group: 'rds.services.k8s.aws',
      version: 'v1alpha1',
      kind: 'DBInstance',
      namespace: 'default',
      name: 'orders',
    };
    if (!allowed) {
      app.denyPermissions([{ verb: 'delete', resourceKind: 'DBInstance', namespace: 'default' }]);
    }
    const object = app.servePanel(
      dev,
      dbInstance,
      objectDetailOf('customresource', { kind: 'DBInstance', name: 'orders' })
    );
    view = await app.mountApp();
    await act(async () => {
      view.owners().objectPanel.openWithObject(object.ref);
    });
    await app.settle();

    await openActions();

    expect(menuLabels().includes('Delete')).toBe(allowed);
  });

  const replicaInput = () =>
    requireValue(
      document.querySelector<HTMLInputElement>('[role="dialog"] input'),
      'replica count'
    );
  const editReplicaCount = async (value: string) => {
    const replicas = replicaInput();
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(
        replicas,
        value
      );
      replicas.dispatchEvent(new Event('input', { bubbles: true }));
    });
    return replicas;
  };

  it('scales the workload to the replicas the user enters, then re-reads it', async () => {
    const object = await openPanel(deployment, deploymentDetail());
    const reads = detailReads(object);
    await openActions();
    await click(menuItem('Scale'));
    expect(document.querySelector('.scale-modal')?.textContent).toContain(dev.clusterName);
    expect(replicaInput().value).toBe('3');
    await editReplicaCount('7');
    await click(dialogButton('Scale'));

    expect(actionCalls()).toEqual([{ action: 'scale', target: target(deployment), replicas: 7 }]);
    expect(detailReads(object)).toBeGreaterThan(reads);
  });

  it('confirms before scaling a workload to zero from the scale dialog', async () => {
    await openPanel(deployment, deploymentDetail({ ready: '2/4', desiredReplicas: 4 }));
    await openActions();
    await click(menuItem('Scale'));

    await click(dialogButton('Scale to 0'));
    expect(actionCalls()).toEqual([]);
    await click(dialogButton('Scale to 0'));

    expect(actionCalls()).toEqual([{ action: 'scale', target: target(deployment), replicas: 0 }]);
  });

  it('blocks a conflicting replica count until the pending scale to zero settles', async () => {
    const finish = app.backend.hold('RunObjectAction');
    await openPanel(deployment, deploymentDetail());
    await openActions();
    await click(menuItem('Scale'));
    await click(dialogButton('Scale to 0'));
    await click(dialogButton('Scale to 0'));
    await dismissRunningConfirmation();

    await openActions();
    await click(menuItem('Scale'));
    const input = await editReplicaCount('5');
    await act(async () => {
      input.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }));
    });
    expect(actionCalls().map((request) => request.replicas)).toEqual([0]);
    expect(dialogButton('Scaling…').disabled).toBe(true);
    await act(async () => finish());
    await app.settle();
    await click(dialogButton('Scale'));
    expect(actionCalls().map((request) => request.replicas)).toEqual([0, 5]);
  });

  it('cannot bypass a pending scale to zero by typing zero, even after changing clusters', async () => {
    const stg = addStagingCluster();
    const other = app.servePanel(stg, deployment, deploymentDetail());
    const finish = app.backend.hold('RunObjectAction');
    await openPanel(deployment, deploymentDetail());
    await openActions();
    await click(menuItem('Scale'));
    await click(dialogButton('Scale to 0'));
    await click(dialogButton('Scale to 0'));
    await dismissRunningConfirmation();

    await view.selectCluster(stg);
    await act(async () => view.owners().objectPanel.openWithObject(other.ref));
    await app.settle();
    await openActions();
    await click(menuItem('Scale'));
    const input = await editReplicaCount('0');
    await act(async () => {
      input.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }));
    });
    expect(actionCalls()).toHaveLength(1);
    expect(confirmationTarget().lines).toContain(`Cluster ${stg.clusterName}`);
    expect(dialogButton('Scale to 0').disabled).toBe(false);
    await click(dialogButton('Cancel'));

    await view.selectCluster(dev);
    await openActions();
    await click(menuItem('Scale'));
    await editReplicaCount('0');
    await click(dialogButton('Scale'));
    expect(actionCalls()).toHaveLength(1);
    expect(dialogButton('Scaling…').disabled).toBe(true);
    await act(async () => finish());
    await app.settle();
    expect(document.querySelector('[role="dialog"]')).toBeNull();
  });

  it('keeps the requested replica count editable for retry when scaling fails', async () => {
    await openPanel(deployment, deploymentDetail());
    await openActions();
    await click(menuItem('Scale'));
    const replicas = await editReplicaCount('5');
    app.backend.answer('RunObjectAction', () => {
      throw new Error('request refused');
    });
    await click(dialogButton('Scale'));
    expect(app.errors.take((record) => record.context?.action === 'scale')).toHaveLength(1);
    expect(replicas.value).toBe('5');
    expect(replicas.disabled).toBe(false);
    app.backend.answer('RunObjectAction', () => ({}));
    await click(dialogButton('Scale'));
    expect(actionCalls().map((request) => request.replicas)).toEqual([5, 5]);
    expect(document.querySelector('[role="dialog"]')).toBeNull();
  });

  it('offers only Scale to 0, confirmed first, for an HPA-managed workload that is running', async () => {
    app.backend.answer('IsWorkloadHPAManaged', () => true);
    await openPanel(deployment, deploymentDetail({ ready: '2/4', desiredReplicas: 4 }));
    await openActions();

    expect(menuLabels()).toContain('Scale to 0');
    expect(menuLabels()).not.toContain('Scale');
    expect(menuLabels()).not.toContain('Resume from 0');
    await click(menuItem('Scale to 0'));
    expect(actionCalls()).toEqual([]);
    await click(dialogButton('Scale to 0'));

    expect(actionCalls()).toEqual([{ action: 'scale', target: target(deployment), replicas: 0 }]);
  });

  it('offers only Resume from 0 for an HPA-managed workload at zero, and resumes it to one', async () => {
    app.backend.answer('IsWorkloadHPAManaged', () => true);
    await openPanel(deployment, deploymentDetail({ ready: '0/0', desiredReplicas: 0 }));
    await openActions();

    expect(menuLabels()).toContain('Resume from 0');
    expect(menuLabels()).not.toContain('Scale to 0');
    await click(menuItem('Resume from 0'));

    expect(actionCalls()).toEqual([{ action: 'scale', target: target(deployment), replicas: 1 }]);
  });

  it('does not resume an HPA-managed workload twice while the first scale is pending', async () => {
    app.backend.answer('IsWorkloadHPAManaged', () => true);
    const finish = app.backend.hold('RunObjectAction');
    await openPanel(deployment, deploymentDetail({ ready: '0/0', desiredReplicas: 0 }));
    for (let attempt = 0; attempt < 2; attempt++) {
      await openActions();
      await click(menuItem('Resume from 0'));
    }
    expect(actionCalls().map((request) => request.replicas)).toEqual([1]);
    await act(async () => finish());
    await app.settle();
  });

  it('offers no scale action while the workload’s HPA ownership is unknown', async () => {
    const release = app.backend.hold('IsWorkloadHPAManaged');
    await openPanel(deployment, deploymentDetail({ ready: '2/4', desiredReplicas: 4 }));
    await openActions();

    expect(menuLabels()).toContain('Restart');
    expect(menuLabels()).not.toContain('Scale');
    expect(menuLabels()).not.toContain('Scale to 0');
    expect(menuLabels()).not.toContain('Resume from 0');
    release();
    await app.settle();
  });

  it('disables Port Forward for a pod with no forwardable ports', async () => {
    await openPanel(
      { group: '', version: 'v1', kind: 'Pod', namespace: 'default', name: 'batch-1' },
      objectDetailOf('pod', {
        name: 'batch-1',
        namespace: 'default',
        containers: [{ name: 'batch', image: 'batch:1', ports: [] }],
      })
    );
    await openActions();

    expect(menuItem('Port Forward').disabled).toBe(true);
  });

  it('switches the panel to its Map tab from Open Map and closes the menu', async () => {
    const configMap: ObjectIdentity = {
      group: '',
      version: 'v1',
      kind: 'ConfigMap',
      namespace: 'default',
      name: 'settings',
    };
    const object = app.object(dev, configMap);
    // backend/refresh/snapshot/object_map.go: the map seeded at the panel's object.
    app.snapshots.serve('object-map', requireValue(object.scopes.mapScope, 'map scope'), {
      clusterId: dev.clusterId,
      clusterName: dev.clusterName,
      seed: target(configMap),
      nodes: [],
      edges: [],
      maxNodes: 250,
      truncated: false,
    });
    await openPanel(
      configMap,
      objectDetailOf('configmap', { name: 'settings', namespace: 'default', usedBy: [] })
    );
    await openActions();

    await click(
      requireValue(
        menuItems().find((item) => item.dataset.contextActionId === OBJECT_ACTION_IDS.viewMap),
        'expected Open Map'
      )
    );

    expect(
      view.owners().objectPanels.getOwnedPanel(dev.clusterId, objectPanelId(object.ref))?.activeView
    ).toBe('map');
    expect(document.body.querySelector('[role="menu"]')).toBeNull();
  });

  const openNodePanel = async () => {
    const node: ObjectIdentity = {
      group: '',
      version: 'v1',
      kind: 'Node',
      namespace: '',
      name: 'node-1',
    };
    // A Node panel watches its cluster's drains (useNodeMaintenanceActions.tsx)
    // and collects the node's metrics from the cluster's nodes (core/resource-metrics/scope.ts).
    app.snapshots.serve('object-maintenance', buildNodeMaintenanceAggregateScope(dev.clusterId), {
      clusterId: dev.clusterId,
      drains: [],
    });
    app.snapshots.serve(
      'nodes',
      buildClusterRefreshScope('nodes', dev.clusterId),
      makeClusterNodeSnapshotPayload({ clusterId: dev.clusterId, clusterName: dev.clusterName })
    );
    // A Node panel asks which node logs it can offer.
    app.backend.answer('DiscoverNodeLogs', () => ({ supported: false, reason: 'unavailable' }));
    await openPanel(node, {
      ...objectDetailOf('node', { name: 'node-1', unschedulable: false }),
      uid: 'uid-node-1',
    });
    return node;
  };

  it('cordons a node after confirmation', async () => {
    const node = await openNodePanel();
    await openActions();

    await click(menuItem('Cordon'));
    // A node has no namespace, so the confirmation names only its cluster.
    expect(confirmationTarget()).toEqual({
      kind: 'Node',
      name: 'node-1',
      lines: [`Cluster ${dev.clusterName}`],
    });
    await click(dialogButton('Cordon'));

    expect(actionCalls()).toEqual([
      { action: 'cordon', target: { ...target(node), uid: 'uid-node-1' } },
    ]);
  });

  it('vetoes a folder removal for a cordon in a hidden cluster until the request settles', async () => {
    const stg = addStagingCluster();
    app.backend.answer('AcknowledgeClusterPanelClose', () => undefined);
    const finishCordon = app.backend.hold('RunObjectAction');
    await openNodePanel();
    await openActions();
    await click(menuItem('Cordon'));
    await click(dialogButton('Cordon'));
    await dismissRunningConfirmation();
    await view.selectCluster(stg);
    const requestRemoval = async (transactionId: string) => {
      await act(async () => {
        app.events.emit(
          'cluster-panel-close:requested',
          {
            transactionId,
            clusterId: dev.clusterId,
            windowName: app.windowName,
          },
          { sender: app.windowName }
        );
      });
      await app.settle();
    };
    await requestRemoval('during');
    expect(app.backend.calls('AcknowledgeClusterPanelClose')).toEqual([
      [app.windowName, 'during', false],
    ]);
    expect(app.errors.take((record) => record.kinds.includes('warning'))).toHaveLength(1);
    expect(view.owners().kubeconfig.selectedClusterId).toBe(dev.clusterId);
    await openActions();
    await click(menuItem('Cordon'));
    expect(dialogButton('Cordon').disabled).toBe(true);
    await click(dialogButton('Cordon'));
    expect(actionCalls()).toHaveLength(1);
    await act(async () => finishCordon());
    await app.settle();
    await requestRemoval('after');
    expect(app.backend.calls('AcknowledgeClusterPanelClose')[1]).toEqual([
      app.windowName,
      'after',
      true,
    ]);
  });

  describe('for a CronJob', () => {
    it('suspends an active CronJob, and triggers it only once the user confirms', async () => {
      await openPanel(cronJob, cronJobDetail(false));
      await openActions();
      expect(menuItem('Trigger Now').disabled).toBe(false);

      await click(menuItem('Suspend'));
      expect(actionCalls()).toEqual([
        { action: 'suspend', target: target(cronJob), suspend: true },
      ]);

      await openActions();
      await click(menuItem('Trigger Now'));
      await click(dialogButton('Cancel'));
      await openActions();
      await click(menuItem('Trigger Now'));
      await click(dialogButton('Trigger'));

      expect(actionCalls().slice(1)).toEqual([{ action: 'trigger', target: target(cronJob) }]);
    });

    it('offers Resume, and no Trigger Now, for a suspended CronJob, and resumes it', async () => {
      await openPanel(cronJob, cronJobDetail(true));
      await openActions();

      expect(menuLabels()).not.toContain('Suspend');
      expect(menuItem('Trigger Now').disabled).toBe(true);
      await click(menuItem('Resume'));

      expect(actionCalls()).toEqual([
        { action: 'suspend', target: target(cronJob), suspend: false },
      ]);
    });
  });
});

// Add-on families declare their own actions in the backend; the object's details
// say which it offers and why any is unavailable. The menu labels them from the
// generated vocabulary and runs them as the generic family action, with the ID and
// the UID of the object the details describe.
describe('an add-on object’s family actions', () => {
  const application: ObjectIdentity = {
    group: 'argoproj.io',
    version: 'v1alpha1',
    kind: 'Application',
    namespace: 'argocd',
    name: 'shop',
  };
  const applicationDetail = (): Detail =>
    objectDetailOf('customresource', {
      kind: 'Application',
      name: 'shop',
      resourceFamily: 'argocd',
      ref: { uid: 'uid-shop' },
      familyActions: [
        { id: 'argocd-refresh' },
        { id: 'argocd-hard-refresh', disabledReason: 'A refresh is already pending.' },
      ],
    });

  it('runs an offered action on the object the user saw, then re-reads it', async () => {
    const object = await openPanel(application, applicationDetail());
    const reads = detailReads(object);
    await openActions();

    const hardRefresh = menuItem('Hard Refresh');
    expect(hardRefresh.disabled).toBe(true);
    expect(hardRefresh.querySelector('.context-menu-reason')?.textContent).toBe(
      'A refresh is already pending.'
    );
    await click(menuItem('Refresh'));

    expect(actionCalls()).toEqual([
      {
        action: 'familyAction',
        target: { ...target(application), uid: 'uid-shop' },
        familyActionId: 'argocd-refresh',
      },
    ]);
    expect(detailReads(object)).toBeGreaterThan(reads);
  });

  it('offers no family action where the user may not patch the object', async () => {
    app.denyPermissions([{ verb: 'patch', resourceKind: 'Application', namespace: 'argocd' }]);
    await openPanel(application, applicationDetail());
    await openActions();

    expect(menuLabels()).not.toContain('Refresh');
    expect(menuLabels()).not.toContain('Hard Refresh');
  });

  // A family may also offer a page of the add-on's own web UI. Opening it writes
  // nothing, so it needs no patch access and never reaches RunObjectAction.
  const argoPage = 'https://argo.example.com/applications/argocd/shop';
  const withArgoLink = (link: { id: string; url: string }): Detail =>
    objectDetailOf('customresource', {
      kind: 'Application',
      name: 'shop',
      resourceFamily: 'argocd',
      ref: { uid: 'uid-shop' },
      familyWebLinks: [link],
    });

  it('opens the Application in Argo CD’s web UI without patch access', async () => {
    vi.mocked(Browser.OpenURL).mockClear().mockResolvedValue(undefined);
    app.denyPermissions([{ verb: 'patch', resourceKind: 'Application', namespace: 'argocd' }]);
    await openPanel(application, withArgoLink({ id: 'argocd-open', url: argoPage }));
    await openActions();

    await click(menuItem('Open in Argo CD'));

    expect(vi.mocked(Browser.OpenURL)).toHaveBeenCalledWith(argoPage);
    expect(actionCalls()).toEqual([]);
  });
});

describe('finalizer removal from a terminating object’s Details', () => {
  const openTerminating = async () =>
    openPanel(deployment, {
      ...deploymentDetail(),
      deletion: { deletionTimestamp: '2026-08-10T12:00:00Z', finalizers: ['example.com/cleanup'] },
    });
  const requestRemoval = () =>
    click(
      requireValue(
        view.container.querySelector<HTMLButtonElement>(
          'button[aria-label="Remove finalizer example.com/cleanup"]'
        ),
        'expected the finalizer’s Remove button'
      )
    );

  it.each([
    ['warns that the controller may still be cleaning up', '2026-08-10T12:04:59Z', true],
    ['does not warn once five minutes have passed', '2026-08-10T12:05:00Z', false],
  ])('%s since the delete was requested', async (_case, now, warns) => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date(now));
    await openTerminating();

    await requestRemoval();

    const dialog = requireValue(document.querySelector('[role="dialog"]'), 'expected the dialog');
    expect(dialog.textContent?.includes('Less than 5 minutes has elapsed')).toBe(warns);
  });

  it('names the finalizer being removed alongside its object', async () => {
    await openTerminating();

    await requestRemoval();

    expect(confirmationTarget()).toEqual({
      kind: 'Deployment',
      name: 'web',
      lines: ['Namespace default', `Cluster ${dev.clusterName}`, 'Finalizer example.com/cleanup'],
    });
  });

  it('runs nothing on Cancel, and reports a refused removal without re-reading the object', async () => {
    const object = await openTerminating();
    await requestRemoval();
    await click(dialogButton('Cancel'));
    expect(actionCalls()).toEqual([]);

    app.backend.answer('RunObjectAction', () => {
      throw new Error('conflict');
    });
    const reads = detailReads(object);
    await requestRemoval();
    await click(dialogButton('Remove'));

    expect(actionCalls()).toEqual([
      {
        action: 'removeFinalizer',
        target: target(deployment),
        finalizer: 'example.com/cleanup',
        finalizerPath: 'metadata.finalizers',
      },
    ]);
    expect(app.errors.take((record) => record.context?.action === 'removeFinalizer')).toEqual([
      expect.objectContaining({ context: expect.objectContaining({ name: 'web' }) }),
    ]);
    expect(detailReads(object)).toBe(reads);
  });
});
