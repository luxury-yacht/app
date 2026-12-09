import { backend } from '@core/backend-api/models';
import { makeClusterNodeSnapshotPayload } from '@core/refresh/refreshContractTestBuilders';
import { buildClusterRefreshScope } from '@core/refresh/scopeSelector';
import { act } from 'react';
import { afterEach, expect, it, vi } from 'vitest';
import { installAppStateHarness } from '@/test-utils/appState/harness';
import { requireValue } from '@/test-utils/requireValue';

const app = installAppStateHarness();
const Status = backend.ClusterCostReportStatus;

afterEach(() => vi.useRealTimers());

it('reuses a recent report and reconciles a stale report without clearing its rows', async () => {
  vi.useFakeTimers({ toFake: ['Date'] });
  const cluster = app.cluster({ name: 'dev', context: 'aws' });
  app.namespaces(cluster, ['apps']);
  app.startScreen(cluster);
  const namespace = {
    ref: {
      clusterId: cluster.clusterId,
      group: '',
      version: 'v1',
      kind: 'Namespace',
      name: 'apps',
    },
    hourlyUSD: 2,
  };
  const breakdown = { idleHourlyUSD: 0, namespaces: [namespace], workloads: [], pods: [] };
  const original: backend.ClusterCostReport = {
    clusterId: cluster.clusterId,
    status: Status.ClusterCostReportStatusReady,
    ownerResolutionLimited: false,
    totalNodes: 1,
    pricedNodes: 1,
    totalHourlyUSD: 2,
    nodes: [],
    requestBased: breakdown,
    capacityBased: breakdown,
  };
  app.backend.answer('GetClusterCostReport', () => original);
  const view = await app.mountApp();
  const summary = () => view.container.querySelector('.cluster-costs-summary dd')?.textContent;
  const rowPrice = () =>
    view.container.querySelector('.gridtable-row [data-column="cost"]')?.textContent;
  await view.goTo({ clusterView: 'costs' });
  expect(summary()).toContain('$2.00');

  let settleReport!: (report: backend.ClusterCostReport) => void;
  const pending = new Promise<backend.ClusterCostReport>((resolve) => {
    settleReport = resolve;
  });
  const reads = app.backend.calls('GetClusterCostReport').length;
  app.backend.answer('GetClusterCostReport', () => pending);
  await view.goTo({ clusterView: 'namespaces' });
  await view.goTo({ clusterView: 'costs' });
  expect(rowPrice()).toBe('$2.00');
  expect(app.backend.calls('GetClusterCostReport')).toHaveLength(reads);

  await view.goTo({ clusterView: 'namespaces' });
  vi.setSystemTime(Date.now() + 15 * 60_000);
  await view.goTo({ clusterView: 'costs' });
  expect(rowPrice()).toBe('$2.00');
  expect(app.backend.calls('GetClusterCostReport')).toHaveLength(reads + 1);

  await view.goTo({ clusterView: 'namespaces' });
  await view.goTo({ clusterView: 'costs' });
  expect(summary()).toContain('$2.00');
  expect(app.backend.calls('GetClusterCostReport')).toHaveLength(reads + 1);
  await act(async () =>
    settleReport({
      ...original,
      totalHourlyUSD: 3,
      requestBased: { ...breakdown, namespaces: [{ ...namespace, hourlyUSD: 3 }] },
    })
  );
  await app.settle();
  expect(rowPrice()).toBe('$3.00');

  let settleOldScope!: (report: backend.ClusterCostReport) => void;
  const oldScopeRead = new Promise<backend.ClusterCostReport>((resolve) => {
    settleOldScope = resolve;
  });
  app.backend.answer('GetClusterCostReport', () => oldScopeRead);
  const refresh = requireValue(
    view.container.querySelector<HTMLButtonElement>('.cluster-costs button'),
    'refresh estimates'
  );
  await act(async () => refresh.click());
  expect(rowPrice()).toBe('$3.00');

  await view.goTo({ clusterView: 'namespaces' });
  app.backend.answer('GetClusterCostReport', () => ({
    ...original,
    status: Status.ClusterCostReportStatusScoped,
  }));
  await act(async () => app.events.emit('cluster:scope:changed', { clusterId: cluster.clusterId }));
  await view.goTo({ clusterView: 'costs' });
  await act(async () => settleOldScope(original));
  await app.settle();
  expect(summary()).toBeUndefined();
});

it('coalesces node and scheduled pod signals into one recalculation a minute after the last check', async () => {
  const cluster = app.cluster({ name: 'dev', context: 'aws' });
  app.namespaces(cluster, ['apps']);
  app.startScreen(cluster);
  const breakdown = { idleHourlyUSD: 0, namespaces: [], workloads: [], pods: [] };
  app.backend.answer('GetClusterCostReport', () => ({
    clusterId: cluster.clusterId,
    status: Status.ClusterCostReportStatusReady,
    ownerResolutionLimited: false,
    totalNodes: 1,
    pricedNodes: 1,
    totalHourlyUSD: 2,
    nodes: [],
    requestBased: breakdown,
    capacityBased: breakdown,
  }));
  const view = await app.mountApp();
  await view.goTo({ clusterView: 'costs' });
  const scope = buildClusterRefreshScope('nodes', cluster.clusterId);
  expect(app.streams.active()).toContain(`nodes ${scope}`);
  const reads = () => app.backend.calls('GetClusterCostReport').length;
  const initialReads = reads();
  const ring = async (clock: 'object' | 'metric', version: string) => {
    await act(async () => app.streams.ring('nodes', scope, clock, version));
    await act(async () => {
      await vi.advanceTimersByTimeAsync(250);
    });
    await app.settle();
  };
  const elapse = async (ms: number) => {
    await act(async () => {
      await vi.advanceTimersByTimeAsync(ms);
    });
    await app.settle();
  };

  vi.useFakeTimers();
  await ring('metric', 'metrics-1');
  await ring('object', 'scheduled-pod-change');
  await ring('object', 'node-change');
  // Pod churn must not rebuild the report on every change.
  expect(reads()).toBe(initialReads);
  await elapse(60_000);
  expect(reads()).toBe(initialReads + 1);
  await elapse(60_000);
  expect(reads()).toBe(initialReads + 1);

  await view.goTo({ clusterView: 'namespaces' });
  expect(app.streams.active()).toContain(`nodes ${scope}`);
  await ring('object', 'change-while-away');
  await elapse(60_000);
  expect(reads()).toBe(initialReads + 1);
  await view.goTo({ clusterView: 'costs' });
  expect(reads()).toBe(initialReads + 2);

  await elapse(15 * 60_000 - 1);
  expect(reads()).toBe(initialReads + 2);
  await elapse(1);
  expect(reads()).toBe(initialReads + 3);
});

it('does not watch cluster changes when no node can be priced', async () => {
  const cluster = app.cluster({ name: 'dev', context: 'gke' });
  app.namespaces(cluster, ['apps']);
  app.startScreen(cluster);
  const breakdown = { idleHourlyUSD: 0, namespaces: [], workloads: [], pods: [] };
  app.backend.answer('GetClusterCostReport', () => ({
    clusterId: cluster.clusterId,
    status: Status.ClusterCostReportStatusUnsupported,
    ownerResolutionLimited: false,
    totalNodes: 3,
    pricedNodes: 0,
    totalHourlyUSD: 0,
    nodes: [],
    requestBased: breakdown,
    capacityBased: breakdown,
  }));
  const view = await app.mountApp();
  await view.goTo({ clusterView: 'costs' });
  expect(app.backend.calls('GetClusterCostReport')).not.toHaveLength(0);
  expect(app.streams.active()).not.toContain(
    `nodes ${buildClusterRefreshScope('nodes', cluster.clusterId)}`
  );
});

it('changes displayed precision from Cost Data settings using the loaded report', async () => {
  const cluster = app.cluster({ name: 'dev', context: 'aws' });
  app.namespaces(cluster, ['apps']);
  app.startScreen(cluster);
  const namespace = {
    ref: {
      clusterId: cluster.clusterId,
      group: '',
      version: 'v1',
      kind: 'Namespace',
      name: 'apps',
    },
    hourlyUSD: 0.0765,
  };
  const breakdown = { idleHourlyUSD: 0, namespaces: [namespace], workloads: [], pods: [] };
  app.backend.answer('GetClusterCostReport', () => ({
    clusterId: cluster.clusterId,
    status: Status.ClusterCostReportStatusReady,
    ownerResolutionLimited: false,
    pricedNodes: 1,
    totalNodes: 1,
    totalHourlyUSD: namespace.hourlyUSD,
    nodes: [],
    requestBased: breakdown,
    capacityBased: breakdown,
  }));
  app.backend.answer('GetAWSProfileSettings', () => ({ assignedProfile: '', profiles: [] }));
  app.backend.answer('UpdateAppPreferences', (request) => {
    const changedKeys = (request.changes ?? []).map(({ key }) => key);
    const precision = request.changes?.find(({ key }) => key === 'costDisplayPrecision')?.value;
    if (precision === 'exact' || precision === 'rounded') {
      app.preferences({ costDisplayPrecision: precision });
    }
    return { settings: null, changedKeys };
  });
  const view = await app.mountApp();
  await view.goTo({ clusterView: 'costs' });
  const hourlyCell = () =>
    view.container.querySelector('.gridtable-row [data-column="cost"]')?.textContent;
  expect(hourlyCell()).toBe('$0.0765');
  const reads = app.backend.calls('GetClusterCostReport').length;

  await act(async () => app.events.emit('open-settings'));
  await app.settle();
  const category = requireValue(
    [...document.querySelectorAll<HTMLButtonElement>('.modal-sidebar-item')].find(
      (button) => button.textContent === 'Cost Data'
    ),
    'Cost Data settings category'
  );
  await act(async () => category.click());
  const choice = (label: string) =>
    requireValue(
      [
        ...document.querySelectorAll<HTMLButtonElement>('[aria-label="Cost precision"] button'),
      ].find((button) => button.textContent === label),
      label
    );
  expect(choice('Exact').getAttribute('aria-pressed')).toBe('true');
  await act(async () => choice('Rounded').click());
  await app.settle();
  expect(app.backend.calls('UpdateAppPreferences')).toContainEqual([
    { changes: [{ key: 'costDisplayPrecision', value: 'rounded' }] },
  ]);
  expect(hourlyCell()).toBe('$0.08');
  expect(
    view.container.querySelector('.gridtable-row [data-column="dailyCost"]')?.textContent
  ).toBe('$1.84');
  expect(
    view.container.querySelector('.gridtable-row [data-column="monthlyCost"]')?.textContent
  ).toBe('$55.85');
  await act(async () => choice('Exact').click());
  await app.settle();
  expect(hourlyCell()).toBe('$0.0765');
  expect(app.backend.calls('GetClusterCostReport')).toHaveLength(reads);

  await act(async () => app.events.emit('settings:aws-providers-changed', 'another:cluster'));
  await app.settle();
  expect(app.backend.calls('GetClusterCostReport')).toHaveLength(reads);
  await act(async () => app.events.emit('settings:aws-providers-changed', cluster.clusterId));
  await app.settle();
  expect(app.backend.calls('GetClusterCostReport')).toHaveLength(reads + 1);
});

it('switches allocation modes on the same cluster price report', async () => {
  const cluster = app.cluster({ name: 'dev', context: 'aws' });
  app.namespaces(cluster, ['apps']);
  app.startScreen(cluster);
  const worker = {
    ref: {
      clusterId: cluster.clusterId,
      group: '',
      version: 'v1',
      kind: 'Node',
      namespace: '',
      name: 'worker',
    },
    hourlyUSD: 2,
  };
  const clusterIdentity = { clusterId: cluster.clusterId, clusterName: cluster.clusterName };
  app.snapshots.serve(
    'nodes',
    buildClusterRefreshScope('nodes', cluster.clusterId),
    makeClusterNodeSnapshotPayload(clusterIdentity)
  );
  app.snapshots.serve(
    'object-maintenance',
    buildClusterRefreshScope('object-maintenance', cluster.clusterId),
    {
      ...clusterIdentity,
      drains: [],
    }
  );
  app.servePanel(cluster, worker.ref, {
    detailType: 'node',
    details: { name: worker.ref.name },
  } as never);
  app.backend.answer('DiscoverNodeLogs', () => ({ supported: false }));
  const ns = {
    ref: {
      clusterId: cluster.clusterId,
      group: '',
      version: 'v1',
      kind: 'Namespace',
      name: 'apps',
    },
    hourlyUSD: 2,
  };
  const workload = {
    ref: { ...ns.ref, group: 'apps', kind: 'Deployment', namespace: 'apps', name: 'web' },
    hourlyUSD: 1,
  };
  const pod = {
    ref: { ...ns.ref, kind: 'Pod', namespace: 'apps', name: 'web-123' },
    hourlyUSD: 1,
  };
  app.backend.answer('GetClusterCostReport', () => ({
    clusterId: cluster.clusterId,
    status: Status.ClusterCostReportStatusReady,
    ownerResolutionLimited: false,
    pricedNodes: 1,
    totalNodes: 1,
    totalHourlyUSD: 2,
    nodes: [worker],
    requestBased: { idleHourlyUSD: 0, namespaces: [ns], workloads: [], pods: [] },
    capacityBased: {
      idleHourlyUSD: 1,
      namespaces: [{ ...ns, hourlyUSD: 1 }],
      workloads: [workload],
      pods: [pod],
    },
  }));
  const view = await app.mountApp();
  await view.goTo({ clusterView: 'costs' });
  const costRow = () =>
    requireValue(view.container.querySelector('.gridtable-row'), 'namespace cost row');
  const cost = (column: string) =>
    costRow().querySelector(`[data-column="${column}"]`)?.textContent;
  expect([cost('cost'), cost('dailyCost'), cost('monthlyCost')]).toEqual([
    '$2.00',
    '$48.00',
    '$1,460.00',
  ]);
  const initialReads = app.backend.calls('GetClusterCostReport').length;
  const capacityBased = requireValue(
    [
      ...view.container.querySelectorAll<HTMLButtonElement>(
        '[aria-label="Allocation algorithm"] button'
      ),
    ].find((button) => button.textContent === 'Capacity-based'),
    'capacity allocation'
  );
  await act(async () => capacityBased.click());
  await app.settle();
  expect([cost('cost'), cost('dailyCost'), cost('monthlyCost')]).toEqual([
    '$1.00',
    '$24.00',
    '$730.00',
  ]);
  expect(app.backend.calls('GetClusterCostReport')).toHaveLength(initialReads);
  const refresh = requireValue(
    [...view.container.querySelectorAll<HTMLButtonElement>('button')].find(
      (button) => button.textContent === 'Refresh estimates'
    ),
    'refresh control'
  );
  await act(async () => refresh.click());
  await app.settle();
  expect(costRow().textContent).toContain('$1.00');
  const requests = app.backend.calls('GetClusterCostReport');
  expect(requests).not.toHaveLength(0);
  expect(requests).toEqual(requests.map(() => [cluster.clusterId]));

  const breakdownButtons = [
    ...view.container.querySelectorAll<HTMLButtonElement>('[aria-label="Cost breakdown"] button'),
  ];
  expect(breakdownButtons.map((button) => button.textContent)).toEqual([
    'Namespaces',
    'Workloads',
    'Pods',
    'Nodes',
  ]);
  expect(breakdownButtons[0].getAttribute('aria-pressed')).toBe('true');
  for (const [choice, rowName] of [
    ['Workloads', 'web'],
    ['Pods', 'web-123'],
    ['Nodes', 'worker'],
  ]) {
    const button = requireValue(
      breakdownButtons.find((item) => item.textContent === choice),
      choice
    );
    await act(async () => button.click());
    expect(breakdownButtons.filter((item) => item.getAttribute('aria-pressed') === 'true')).toEqual(
      [button]
    );
    expect(costRow().querySelector('.object-panel-link')?.textContent).toBe(rowName);
  }
  expect(app.backend.calls('GetClusterCostReport')).toHaveLength(requests.length);
  const nameCell = requireValue(
    costRow().querySelector<HTMLElement>('.object-panel-link'),
    'node details link'
  );
  await act(async () => nameCell.click());
  await app.settle();
  expect(
    document.querySelector('.object-panel-dockable .object-panel-header')?.textContent
  ).toContain('worker');
});

it('keeps missing prices distinct from zero and lets the operator retry', async () => {
  const cluster = app.cluster({ name: 'dev', context: 'aws' });
  app.namespaces(cluster, ['apps']);
  app.startScreen(cluster);
  const breakdown = { idleHourlyUSD: 0, namespaces: [], workloads: [], pods: [] };
  const report: backend.ClusterCostReport = {
    clusterId: cluster.clusterId,
    status: Status.ClusterCostReportStatusUnavailable,
    pricingIssue: backend.CostPricingIssue.CostPricingIssueAccessDenied,
    ownerResolutionLimited: false,
    totalNodes: 2,
    pricedNodes: 0,
    totalHourlyUSD: 0,
    nodes: [],
    requestBased: breakdown,
    capacityBased: breakdown,
  };
  let resolveFirstRead!: (value: backend.ClusterCostReport) => void;
  const firstRead = new Promise<backend.ClusterCostReport>((resolve) => {
    resolveFirstRead = resolve;
  });
  app.backend.answer('GetClusterCostReport', () => firstRead);
  const view = await app.mountApp();
  await view.goTo({ clusterView: 'costs' });
  const costs = requireValue(
    view.container.querySelector('[aria-label="Cluster compute costs"]'),
    'costs view'
  );
  const refresh = requireValue(costs.querySelector('button'), 'refresh estimates button');
  expect(refresh.disabled).toBe(true);

  await act(async () => resolveFirstRead(report));
  await app.settle();
  // The reason names the permission the provider is missing.
  expect(costs.querySelector('[role="status"]')?.textContent).toContain('pricing:GetProducts');
  expect(costs.querySelector('.cluster-costs-summary')).toBeNull();
  expect(refresh.disabled).toBe(false);

  app.backend.answer('GetClusterCostReport', () => ({
    ...report,
    status: Status.ClusterCostReportStatusReady,
    pricedNodes: 1,
    pricingIssue: backend.CostPricingIssue.CostPricingIssueRateMissing,
  }));
  await act(async () => refresh.click());
  await app.settle();
  expect(costs.querySelector('.cluster-costs-summary')?.textContent).toContain('$0.00');
  expect(costs.querySelector('.cluster-costs-pricing-issue')?.textContent).toContain(
    'on-demand rate'
  );
  expect(costs.querySelector('.gridtable-row')).toBeNull();
});

it('discards a cluster-wide report when the workspace narrows that cluster’s namespace scope', async () => {
  const cluster = app.cluster({ name: 'dev', context: 'aws' });
  app.namespaces(cluster, ['apps']);
  app.startScreen(cluster);
  const breakdown = { idleHourlyUSD: 2, namespaces: [], workloads: [], pods: [] };
  let report: backend.ClusterCostReport = {
    clusterId: cluster.clusterId,
    status: Status.ClusterCostReportStatusReady,
    ownerResolutionLimited: false,
    totalNodes: 1,
    pricedNodes: 1,
    totalHourlyUSD: 2,
    nodes: [],
    requestBased: breakdown,
    capacityBased: breakdown,
  };
  app.backend.answer('GetClusterCostReport', () => report);
  const view = await app.mountApp();
  await view.goTo({ clusterView: 'costs' });
  expect(view.container.querySelector('.cluster-costs-summary')?.textContent).toContain('$2.00');

  report = { ...report, status: Status.ClusterCostReportStatusScoped };
  await act(async () => app.events.emit('cluster:scope:changed', { clusterId: cluster.clusterId }));
  await app.settle();
  expect(view.container.querySelector('.cluster-costs-summary')).toBeNull();
  expect(view.container.querySelector('.cluster-costs [role="status"]')).not.toBeNull();
});
