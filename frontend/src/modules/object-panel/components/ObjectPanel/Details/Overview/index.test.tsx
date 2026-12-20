/**
 * frontend/src/modules/object-panel/components/ObjectPanel/Details/Overview/index.test.tsx
 *
 * An opened object panel's Overview: it renders the kind's registered
 * descriptor (or the generic overview for an unregistered kind) and hands the
 * panel's object, replica counts, and lifecycle to the actions menu. The
 * Overview reads the open panel's object, so the suite mounts the full app and
 * opens real panels; only the backend boundary is faked (test-utils/appState).
 * The actions menu and generic overview are stubbed to capture what they are
 * given.
 */

import { backend } from '@core/backend-api/models';
import { makeClusterNodeSnapshotPayload } from '@core/refresh/refreshContractTestBuilders';
import { buildClusterRefreshScope } from '@core/refresh/scopeSelector';
import { act } from 'react';
import { beforeEach, describe, expect, it, onTestFinished, vi } from 'vitest';
import {
  installAppStateHarness,
  type MountedApp,
  type ObjectIdentity,
  type TestCluster,
} from '@/test-utils/appState/harness';
import { requireValue } from '@/test-utils/requireValue';
import { restoreWindowVisibility, setWindowHidden } from '@/test-utils/windowVisibility';

const captured = vi.hoisted(() => ({
  actionsMenu: [] as Array<Record<string, unknown>>,
  genericOverview: [] as Array<Record<string, unknown>>,
}));

vi.mock('@shared/components/kubernetes/ActionsMenu', () => ({
  ActionsMenu: (props: Record<string, unknown>) => {
    captured.actionsMenu.push(props);
    return <div data-testid="actions-menu" />;
  },
}));

vi.mock('./GenericOverview', () => ({
  GenericOverview: (props: Record<string, unknown>) => {
    captured.genericOverview.push(props);
    return <div data-testid="generic-overview" />;
  },
}));

const app = installAppStateHarness();
let dev: TestCluster;
let view: MountedApp;

const lastActionsMenu = () => captured.actionsMenu[captured.actionsMenu.length - 1];

/** Serves the panel's reads (test-utils/appState), with these details. */
const servePanel = (identity: ObjectIdentity, detailType: string, details: object) =>
  app.servePanel(dev, identity, { detailType, details } as never);

const openPanel = async (object: ReturnType<typeof servePanel>) => {
  view = await app.mountApp();
  await act(async () => {
    view.owners().objectPanel.openWithObject(object.ref);
  });
  await app.settle();
};

const workload = (kind: string, name: string): ObjectIdentity => ({
  group: 'apps',
  version: 'v1',
  kind,
  namespace: 'default',
  name,
});

beforeEach(() => {
  captured.actionsMenu = [];
  captured.genericOverview = [];
  dev = app.cluster({ name: 'dev', context: 'alpha' });
  app.namespaces(dev, ['default']);
  app.startScreen(dev);
  app.backend.answer('IsWorkloadHPAManaged', () => false);
});

describe('an opened panel’s Overview', () => {
  it('shows the hourly estimate resolved for the node in this panel', async () => {
    const cluster = { clusterId: dev.clusterId, clusterName: dev.clusterName };
    app.snapshots.serve(
      'nodes',
      buildClusterRefreshScope('nodes', dev.clusterId),
      makeClusterNodeSnapshotPayload(cluster)
    );
    app.snapshots.serve(
      'object-maintenance',
      buildClusterRefreshScope('object-maintenance', dev.clusterId),
      { ...cluster, drains: [] }
    );
    const target = { group: '', version: 'v1', kind: 'Node', namespace: '', name: 'worker' };
    const node = servePanel(target, 'node', { name: target.name, listPriceCapacity: 'on-demand' });
    app.backend.answer('DiscoverNodeLogs', () => ({ supported: false }));
    let pricingAvailable = false;
    app.backend.answer('GetNodeCostEstimate', () =>
      pricingAvailable
        ? {
            status: backend.NodeCostEstimateStatus.NodeCostEstimateStatusEstimated,
            hourlyUSD: 0.0416,
          }
        : {
            status: backend.NodeCostEstimateStatus.NodeCostEstimateStatusUnavailable,
            issue: backend.CostPricingIssue.CostPricingIssueCredentials,
          }
    );

    await openPanel(node);

    const retry = requireValue(
      Array.from(view.container.querySelectorAll<HTMLButtonElement>('button')).find(
        (button) => button.textContent === 'Retry price'
      ),
      'price retry control'
    );
    // The operator learns the provider's credentials are what to fix.
    expect(retry.closest('.overview-item')?.textContent).toContain('credentials');
    pricingAvailable = true;
    await act(async () => retry.click());
    await app.settle();
    const requests = app.backend.calls('GetNodeCostEstimate');
    expect(requests).not.toHaveLength(0);
    expect(requests).toEqual(requests.map(() => [{ ...target, clusterId: dev.clusterId }]));
    // Costs round to two decimal places unless rounding is turned off.
    expect(view.container.textContent).toContain('$0.04 USD/hour');
  });

  it('keeps reading the estimate while the node’s price list loads', async () => {
    const cluster = { clusterId: dev.clusterId, clusterName: dev.clusterName };
    app.snapshots.serve(
      'nodes',
      buildClusterRefreshScope('nodes', dev.clusterId),
      makeClusterNodeSnapshotPayload(cluster)
    );
    app.snapshots.serve(
      'object-maintenance',
      buildClusterRefreshScope('object-maintenance', dev.clusterId),
      { ...cluster, drains: [] }
    );
    const target = { group: '', version: 'v1', kind: 'Node', namespace: '', name: 'worker' };
    const node = servePanel(target, 'node', { name: target.name, listPriceCapacity: 'on-demand' });
    app.backend.answer('DiscoverNodeLogs', () => ({ supported: false }));
    let loaded = false;
    app.backend.answer('GetNodeCostEstimate', () =>
      loaded
        ? {
            status: backend.NodeCostEstimateStatus.NodeCostEstimateStatusEstimated,
            hourlyUSD: 0.0416,
          }
        : { status: backend.NodeCostEstimateStatus.NodeCostEstimateStatusPending }
    );
    const reply = app.backend.hold('GetNodeCostEstimate');
    await openPanel(node);
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
    await act(async () => reply());
    await app.settle();
    const cost = requireValue(
      Array.from(view.container.querySelectorAll('.overview-item')).find((item) =>
        item.textContent?.startsWith('Cost')
      ),
      'cost item'
    );
    expect(cost.textContent).toContain('Loading…');
    expect(cost.querySelector('button')).toBeNull();

    loaded = true;
    const reads = app.backend.calls('GetNodeCostEstimate').length;
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1_000);
    });
    await app.settle();
    expect(app.backend.calls('GetNodeCostEstimate')).toHaveLength(reads + 1);
    expect(view.container.textContent).toContain('$0.04 USD/hour (On-Demand)');
  });

  it('waits for a hidden window to show before reading a loading price again', async () => {
    onTestFinished(restoreWindowVisibility);
    const cluster = { clusterId: dev.clusterId, clusterName: dev.clusterName };
    app.snapshots.serve(
      'nodes',
      buildClusterRefreshScope('nodes', dev.clusterId),
      makeClusterNodeSnapshotPayload(cluster)
    );
    app.snapshots.serve(
      'object-maintenance',
      buildClusterRefreshScope('object-maintenance', dev.clusterId),
      { ...cluster, drains: [] }
    );
    const target = { group: '', version: 'v1', kind: 'Node', namespace: '', name: 'worker' };
    const node = servePanel(target, 'node', { name: target.name, listPriceCapacity: 'on-demand' });
    app.backend.answer('DiscoverNodeLogs', () => ({ supported: false }));
    let loaded = false;
    app.backend.answer('GetNodeCostEstimate', () =>
      loaded
        ? {
            status: backend.NodeCostEstimateStatus.NodeCostEstimateStatusEstimated,
            hourlyUSD: 0.0416,
          }
        : { status: backend.NodeCostEstimateStatus.NodeCostEstimateStatusPending }
    );
    const reply = app.backend.hold('GetNodeCostEstimate');
    await openPanel(node);
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
    await act(async () => reply());
    await app.settle();
    const cost = requireValue(
      Array.from(view.container.querySelectorAll('.overview-item')).find((item) =>
        item.textContent?.startsWith('Cost')
      ),
      'cost item'
    );
    expect(cost.textContent).toContain('Loading…');
    expect(cost.querySelector('button')).toBeNull();

    loaded = true;
    const reads = app.backend.calls('GetNodeCostEstimate').length;
    await setWindowHidden(true);
    await act(async () => {
      await vi.advanceTimersByTimeAsync(120_000);
    });
    await app.settle();
    expect(app.backend.calls('GetNodeCostEstimate')).toHaveLength(reads);

    await setWindowHidden(false);
    await app.settle();
    expect(app.backend.calls('GetNodeCostEstimate')).toHaveLength(reads + 1);
    expect(view.container.textContent).toContain('$0.04 USD/hour (On-Demand)');
  });

  it('opens Cost Data settings from a node no provider covers', async () => {
    const cluster = { clusterId: dev.clusterId, clusterName: dev.clusterName };
    app.snapshots.serve(
      'nodes',
      buildClusterRefreshScope('nodes', dev.clusterId),
      makeClusterNodeSnapshotPayload(cluster)
    );
    app.snapshots.serve(
      'object-maintenance',
      buildClusterRefreshScope('object-maintenance', dev.clusterId),
      { ...cluster, drains: [] }
    );
    const target = { group: '', version: 'v1', kind: 'Node', namespace: '', name: 'worker' };
    const node = servePanel(target, 'node', { name: target.name, listPriceCapacity: 'on-demand' });
    app.backend.answer('DiscoverNodeLogs', () => ({ supported: false }));
    app.backend.answer('GetNodeCostEstimate', () => ({
      status: backend.NodeCostEstimateStatus.NodeCostEstimateStatusUnconfigured,
    }));

    await openPanel(node);

    const link = requireValue(
      Array.from(view.container.querySelectorAll<HTMLButtonElement>('.overview-item button')).find(
        (button) => button.textContent === 'Settings → Cost Data'
      ),
      'Cost Data settings link'
    );
    await act(async () => link.click());
    await app.settle();
    expect(
      document.querySelector('.settings-modal-content .settings-panel-title')?.textContent
    ).toBe('Cost Data');
  });

  it('hands the panel’s object and desired replicas to the actions menu', async () => {
    const deployment = servePanel(workload('Deployment', 'demo'), 'deployment', {
      name: 'demo',
      namespace: 'default',
      desiredReplicas: 5,
      replicas: '5/5',
      ready: '5/5',
    });

    await openPanel(deployment);

    expect(view.container.querySelector('[data-testid="actions-menu"]')).not.toBeNull();
    expect(lastActionsMenu()).toMatchObject({
      object: expect.objectContaining({
        clusterId: dev.clusterId,
        kind: 'Deployment',
        name: 'demo',
      }),
      currentReplicas: 5,
    });
  });

  // Only a built-in scalable workload can be HPA-managed; a custom resource that
  // shares the Deployment kind name is not asked about.
  it('asks whether an HPA manages a scalable workload, not a custom resource named like one', async () => {
    const deployment = servePanel(workload('Deployment', 'demo'), 'deployment', {
      name: 'demo',
      namespace: 'default',
    });
    await openPanel(deployment);
    const deploymentQueries = app.backend.calls('IsWorkloadHPAManaged').length;
    expect(deploymentQueries).toBeGreaterThan(0);

    const lookalike = servePanel(
      {
        group: 'example.com',
        version: 'v1',
        kind: 'Deployment',
        namespace: 'default',
        name: 'look',
      },
      'customresource',
      { name: 'look', namespace: 'default' }
    );
    await act(async () => {
      view.owners().objectPanel.openWithObject(lookalike.ref);
    });
    await app.settle();

    expect(app.backend.calls('IsWorkloadHPAManaged')).toHaveLength(deploymentQueries);
  });

  it('hands a ReplicaSet’s desired replicas from its detail to the actions menu', async () => {
    const replicaSet = servePanel(workload('ReplicaSet', 'rs-demo'), 'replicaset', {
      name: 'rs-demo',
      namespace: 'default',
      desiredReplicas: 4,
      replicas: '2/4',
      ready: '2/4',
    });

    await openPanel(replicaSet);

    expect(lastActionsMenu()).toMatchObject({
      object: expect.objectContaining({ kind: 'ReplicaSet', name: 'rs-demo', ready: '2/4' }),
      currentReplicas: 4,
    });
  });

  it('closes the panel once the actions menu deletes its object', async () => {
    const statefulSet = servePanel(workload('StatefulSet', 'stateful-1'), 'statefulset', {
      name: 'stateful-1',
      namespace: 'default',
    });
    await openPanel(statefulSet);
    expect(view.openPanels()).toHaveLength(1);

    const onAfterDelete = requireValue(lastActionsMenu(), 'actions menu')
      .onAfterDelete as () => void;
    await act(async () => {
      onAfterDelete();
    });
    await app.settle();

    expect(view.openPanels()).toEqual([]);
  });

  it('renders a registered kind’s descriptor from its detail', async () => {
    const configMap = servePanel(
      { group: '', version: 'v1', kind: 'ConfigMap', namespace: 'default', name: 'action-target' },
      'configmap',
      { kind: 'ConfigMap', name: 'raw-detail-name', namespace: 'default', usedBy: [] }
    );

    await openPanel(configMap);

    expect(view.container.textContent).toContain('raw-detail-name');
    expect(view.container.querySelector('[data-testid="generic-overview"]')).toBeNull();
  });

  it('renders the generic overview, with the object’s group, for an unregistered kind', async () => {
    const widget = servePanel(
      {
        group: 'example.test',
        version: 'v1',
        kind: 'Widget',
        namespace: '',
        name: 'custom-target',
      },
      'unstructured',
      { kind: 'Widget', name: 'custom-target', labels: { owner: 'team-a' } }
    );

    await openPanel(widget);

    expect(captured.genericOverview).toContainEqual(
      expect.objectContaining({
        kind: 'Widget',
        name: 'custom-target',
        group: 'example.test',
      })
    );
  });
});
