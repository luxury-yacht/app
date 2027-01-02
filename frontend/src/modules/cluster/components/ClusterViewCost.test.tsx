import { backend } from '@core/backend-api/models';
import { clusterReadiness } from '@core/refresh/clusterReadiness';
import { makeClusterNodeSnapshotPayload } from '@core/refresh/refreshContractTestBuilders';
import { buildClusterRefreshScope } from '@core/refresh/scopeSelector';
import { describePricingIssue } from '@core/settings/costDisplay';
import { act } from 'react';
import { afterEach, beforeEach, expect, it, onTestFinished, vi } from 'vitest';
import {
  installAppStateHarness,
  setAutoRefresh,
  type TestCluster,
} from '@/test-utils/appState/harness';
import { bindingRejection, makeErrorStatus } from '@/test-utils/errorStatusFixtures';
import { hoverTooltip } from '@/test-utils/hoverTooltip';
import { requireValue } from '@/test-utils/requireValue';
import { restoreWindowVisibility, setWindowHidden } from '@/test-utils/windowVisibility';

const app = installAppStateHarness();
const Status = backend.ClusterCostReportStatus;

// The Cost group starts closed; open it so navigation can reach its views.
beforeEach(() => app.preferences({ sidebarClusterCostExpanded: true }));
afterEach(() => vi.useRealTimers());

type MountedApp = Awaited<ReturnType<typeof app.mountApp>>;

/** The footer facts a Cost view shows for its report, or undefined without one. */
const costTotals = (view: MountedApp) => view.container.querySelector('.cost-totals')?.textContent;
/** The hourly, daily, and monthly amounts of the footer fact labelled `label`. */
const footerAmounts = (view: MountedApp, label: string) => {
  const term = Array.from(view.container.querySelectorAll('.cost-totals dt')).find(
    (element) => element.textContent === label
  );
  // The term's descriptions are the dd elements that follow it, up to the next term.
  const amounts: Element[] = [];
  for (
    let next = term?.nextElementSibling;
    next?.tagName === 'DD';
    next = next.nextElementSibling
  ) {
    amounts.push(...next.querySelectorAll('[data-cost-period]'));
  }
  return amounts.map(
    (amount) => `${amount.getAttribute('data-cost-period')} ${amount.textContent}`
  );
};
/** Types `text` into the table's search filter. */
const filterRows = async (view: MountedApp, text: string) => {
  const search = requireValue(
    view.container.querySelector<HTMLInputElement>('[data-gridtable-filter-role="search"] input'),
    'search box'
  );
  await act(async () => {
    search.focus();
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(search, text);
    search.dispatchEvent(new Event('input', { bubbles: true }));
  });
  await app.settle();
};
const renderedRowCount = (view: MountedApp) =>
  view.container.querySelectorAll('.gridtable-row').length;
const firstRowCost = (view: MountedApp) =>
  view.container.querySelector('.gridtable-row [data-column="cost"]')?.textContent;
/** The first row's hourly, daily, and monthly cost cells. */
const periodCosts = (view: MountedApp) =>
  ['cost', 'dailyCost', 'monthlyCost'].map(
    (column) =>
      view.container.querySelector(`.gridtable-row [data-column="${column}"]`)?.textContent
  );
/** The tooltip a footer chip shows on hover. */
const chipTooltip = async (view: MountedApp, label: string) => {
  const chip = requireValue(
    Array.from(view.container.querySelectorAll('.cost-totals .status-chip')).find(
      (element) => element.textContent === label
    ),
    `${label} chip`
  );
  return hoverTooltip(chip);
};
const toolbarButton = (view: MountedApp, label: string) =>
  requireValue(
    view.container.querySelector<HTMLButtonElement>(`button[aria-label^="${label}"]`),
    `${label} toolbar button`
  );
const refreshButton = (view: MountedApp) => toolbarButton(view, 'Recalculate estimates');

/** Turns on Separate idle costs in Settings → Cost Data, then closes Settings. */
const separateIdleCosts = async () => {
  await act(async () => app.events.emit('open-settings'));
  await app.settle();
  const category = requireValue(
    [...document.querySelectorAll<HTMLButtonElement>('.modal-sidebar-item')].find(
      (button) => button.textContent === 'Cost Data'
    ),
    'Cost Data settings category'
  );
  await act(async () => category.click());
  const toggle = requireValue(
    document.querySelector<HTMLButtonElement>('[role="switch"][aria-label="Separate idle costs"]'),
    'Separate idle costs switch'
  );
  await act(async () => toggle.click());
  await app.settle();
  const close = requireValue(
    document.querySelector<HTMLButtonElement>('button[aria-label="Close Settings"]'),
    'Close Settings button'
  );
  await act(async () => close.click());
  await app.settle();
};

/** A ready report pricing the `apps` namespace at `hourlyUSD`. */
const appsReport = (cluster: TestCluster, hourlyUSD: number): backend.ClusterCostReport => {
  const breakdown = {
    idleHourlyUSD: 0,
    namespaces: [
      {
        ref: {
          clusterId: cluster.clusterId,
          group: '',
          version: 'v1',
          kind: 'Namespace',
          name: 'apps',
        },
        namespace: 'apps',
        hourlyUSD,
      },
    ],
    workloads: [],
    pods: [],
  };
  return {
    clusterId: cluster.clusterId,
    status: Status.ClusterCostReportStatusReady,
    ownerResolutionLimited: false,
    totalNodes: 1,
    pricedNodes: 1,
    totalHourlyUSD: hourlyUSD,
    nodes: [],
    requestBased: breakdown,
    capacityBased: breakdown,
  };
};
const notReady = () => {
  throw bindingRejection(makeErrorStatus('ClusterNotReady', 'cluster dev not active'));
};
const Lifecycle = backend.ClusterLifecycleState;

/** Saves preference changes the way the backend does, so the store keeps them. */
const answerPreferenceUpdates = () =>
  app.backend.answer('UpdateAppPreferences', (request) => {
    const changes = request.changes ?? [];
    app.preferences(Object.fromEntries(changes.map(({ key, value }) => [key, value])));
    return { settings: null, changedKeys: changes.map(({ key }) => key) };
  });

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
    namespace: 'apps',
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
  const summary = () => costTotals(view);
  const rowPrice = () => firstRowCost(view);
  await view.goTo({ clusterView: 'cost-namespaces' });
  expect(summary()).toContain('$2.00');

  let settleReport!: (report: backend.ClusterCostReport) => void;
  const pending = new Promise<backend.ClusterCostReport>((resolve) => {
    settleReport = resolve;
  });
  const reads = app.backend.calls('GetClusterCostReport').length;
  app.backend.answer('GetClusterCostReport', () => pending);
  await view.goTo({ clusterView: 'namespaces' });
  await view.goTo({ clusterView: 'cost-namespaces' });
  expect(rowPrice()).toBe('$2.00');
  expect(app.backend.calls('GetClusterCostReport')).toHaveLength(reads);

  await view.goTo({ clusterView: 'namespaces' });
  vi.setSystemTime(Date.now() + 15 * 60_000);
  await view.goTo({ clusterView: 'cost-namespaces' });
  expect(rowPrice()).toBe('$2.00');
  expect(app.backend.calls('GetClusterCostReport')).toHaveLength(reads + 1);

  await view.goTo({ clusterView: 'namespaces' });
  await view.goTo({ clusterView: 'cost-namespaces' });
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
  await act(async () => refreshButton(view).click());
  expect(rowPrice()).toBe('$3.00');

  await view.goTo({ clusterView: 'namespaces' });
  app.backend.answer('GetClusterCostReport', () => ({
    ...original,
    status: Status.ClusterCostReportStatusScoped,
  }));
  await act(async () => app.events.emit('cluster:scope:changed', { clusterId: cluster.clusterId }));
  await view.goTo({ clusterView: 'cost-namespaces' });
  await act(async () => settleOldScope(original));
  await app.settle();
  expect(summary()).toBeUndefined();
});

it('coalesces node and scheduled pod signals into one recalculation a minute after the last check', async () => {
  // Advance the heartbeat and its deadline with the report clock, without
  // running fifteen minutes of unrelated periodic subscriptions in the shell.
  vi.useFakeTimers({ toFake: ['Date', 'setTimeout', 'clearTimeout'] });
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
  await view.goTo({ clusterView: 'cost-namespaces' });
  const scope = buildClusterRefreshScope('nodes', cluster.clusterId);
  expect(app.streams.active()).toContain(`nodes ${scope}`);
  const nodeObservers = () =>
    app.streams.requests().filter((watch) => watch.scope === scope && watch.changesOnly);
  expect(nodeObservers()).toHaveLength(1);
  const reads = () => app.backend.calls('GetClusterCostReport').length;
  const initialReads = reads();
  const ring = async (clock: 'object' | 'metric', version: string) => {
    await act(async () => app.streams.ring('nodes', scope, clock, version));
    await act(async () => {
      await vi.advanceTimersByTimeAsync(250);
    });
    await app.settle();
  };
  await ring('metric', 'metrics-1');
  await ring('object', 'scheduled-pod-change');
  await ring('object', 'node-change');
  // Pod churn must not rebuild the report on every change.
  expect(reads()).toBe(initialReads);
  await elapse(60_000);
  expect(reads()).toBe(initialReads + 1);
  await elapse(60_000);
  expect(nodeObservers()).toHaveLength(1);
  expect(reads()).toBe(initialReads + 1);

  await view.goTo({ clusterView: 'namespaces' });
  expect(app.streams.active()).toContain(`nodes ${scope}`);
  await ring('object', 'change-while-away');
  await elapse(60_000);
  expect(reads()).toBe(initialReads + 1);
  await view.goTo({ clusterView: 'cost-namespaces' });
  expect(reads()).toBe(initialReads + 2);

  await elapse(15 * 60_000 - 1);
  expect(reads()).toBe(initialReads + 2);
  await elapse(1);
  expect(reads()).toBe(initialReads + 3);
});

it('reconciles Cost once after a silent stream outage without polling node pages', async () => {
  vi.useFakeTimers({ toFake: ['Date', 'setTimeout', 'clearTimeout'] });
  const cluster = app.cluster({ name: 'dev', context: 'aws' });
  app.namespaces(cluster, ['apps']);
  app.startScreen(cluster);
  app.backend.answer('GetClusterCostReport', () => appsReport(cluster, 2));
  const view = await app.mountApp();
  await view.goTo({ clusterView: 'cost-namespaces' });
  const reads = () => app.backend.calls('GetClusterCostReport').length;
  const initialReads = reads();
  app.snapshots.clearReads();
  app.streams.stall();
  await act(async () => {
    await vi.advanceTimersByTimeAsync(120_000);
  });
  expect(reads()).toBe(initialReads);
  expect(app.snapshots.reads('nodes')).toHaveLength(0);

  await act(async () => {
    app.streams.disconnect();
    await vi.advanceTimersByTimeAsync(120_000);
  });
  expect(reads()).toBe(initialReads + 1);
  expect(app.snapshots.reads('nodes')).toHaveLength(0);
});

it('rechecks Cost when a new observer joins during a stream outage', async () => {
  vi.useFakeTimers({ toFake: ['Date', 'setTimeout', 'clearTimeout'] });
  const cluster = app.cluster({ name: 'dev', context: 'gke' });
  app.namespaces(cluster, ['apps']);
  app.startScreen(cluster);
  const view = await app.mountApp();
  await view.goTo({ clusterView: 'cost-namespaces' });
  const scope = buildClusterRefreshScope('nodes', cluster.clusterId);
  const observers = () =>
    app.streams.requests().filter((watch) => watch.scope === scope && watch.changesOnly);
  // The first (unpriced) report has released its temporary subscription.
  const beforeOutage = observers().length;
  expect(app.streams.active()).not.toContain(`nodes ${scope}`);
  await act(async () => app.streams.disconnect());
  app.backend.answer('GetClusterCostReport', () => appsReport(cluster, 2));
  await act(async () => refreshButton(view).click());
  await app.settle();
  expect(costTotals(view)).toContain('$2.00');
  expect(observers()).toHaveLength(beforeOutage);

  // The only node change happened before the server accepted this watch.
  const reads = app.backend.calls('GetClusterCostReport').length;
  app.backend.answer('GetClusterCostReport', () => appsReport(cluster, 3));
  await elapse(59_999);
  expect(observers()).toHaveLength(beforeOutage + 1);
  expect(app.backend.calls('GetClusterCostReport')).toHaveLength(reads);
  await elapse(1);
  expect(costTotals(view)).toContain('$3.00');
  expect(app.backend.calls('GetClusterCostReport')).toHaveLength(reads + 1);
});

const showPricedCluster = async () => {
  vi.useFakeTimers({ toFake: ['Date', 'setTimeout', 'clearTimeout'] });
  const cluster = app.cluster({ name: 'dev', context: 'gke' });
  app.namespaces(cluster, ['apps']);
  app.startScreen(cluster);
  app.backend.answer('GetClusterCostReport', () => appsReport(cluster, 2));
  const view = await app.mountApp();
  await view.goTo({ clusterView: 'cost-namespaces' });
  const scope = buildClusterRefreshScope('nodes', cluster.clusterId);
  const observing = () => app.streams.active().includes(`nodes ${scope}`);
  return { cluster, scope, view, observing };
};

const elapse = async (ms: number) => {
  await act(async () => {
    await vi.advanceTimersByTimeAsync(ms);
  });
  await app.settle();
};

it.each(['node changed', 'window hidden', 'quiet'])(
  'checks for changes during the first Cost calculation (%s)',
  async (duringRead) => {
    onTestFinished(restoreWindowVisibility);
    vi.useFakeTimers({ toFake: ['Date', 'setTimeout', 'clearTimeout'] });
    const cluster = app.cluster({ name: 'dev', context: 'gke' });
    app.namespaces(cluster, ['apps']);
    app.startScreen(cluster);
    app.backend.answer('GetClusterCostReport', () => appsReport(cluster, 2));
    const reply = app.backend.hold('GetClusterCostReport');
    const view = await app.mountApp();
    await view.goTo({ clusterView: 'cost-namespaces' });
    const reads = () => app.backend.calls('GetClusterCostReport').length;
    expect(reads()).toBe(1);

    // Pricing can still be running after the backend has listed the nodes.
    if (duringRead === 'node changed') {
      const scope = buildClusterRefreshScope('nodes', cluster.clusterId);
      await act(async () => app.streams.ring('nodes', scope, 'object', 'new-node'));
    } else if (duringRead === 'window hidden') {
      await setWindowHidden(true);
      await setWindowHidden(false);
    }
    app.backend.answer('GetClusterCostReport', () => appsReport(cluster, 3));
    await act(async () => reply());
    await app.settle();
    expect(costTotals(view)).toContain('$2.00');
    await elapse((duringRead === 'quiet' ? 15 : 1) * 60_000 - 1);
    expect(reads()).toBe(1);
    await elapse(1);
    expect(reads()).toBe(2);
    expect(costTotals(view)).toContain('$3.00');
  }
);

it.each(['quiet', 'node added', 'reconnected'])(
  'refreshes an empty Cost report on the right interval after a manual read (%s)',
  async (duringRead) => {
    vi.useFakeTimers({ toFake: ['Date', 'setTimeout', 'clearTimeout'] });
    const cluster = app.cluster({ name: 'dev', context: 'gke' });
    app.namespaces(cluster, ['apps']);
    app.startScreen(cluster);
    const breakdown = { idleHourlyUSD: 0, namespaces: [], workloads: [], pods: [] };
    app.backend.answer('GetClusterCostReport', () => ({
      clusterId: cluster.clusterId,
      status: Status.ClusterCostReportStatusEmpty,
      ownerResolutionLimited: false,
      totalNodes: 0,
      pricedNodes: 0,
      totalHourlyUSD: 0,
      nodes: [],
      requestBased: breakdown,
      capacityBased: breakdown,
    }));
    const view = await app.mountApp();
    await view.goTo({ clusterView: 'cost-namespaces' });
    const reads = () => app.backend.calls('GetClusterCostReport').length;
    const before = reads();
    const reply = app.backend.hold('GetClusterCostReport');
    await act(async () => refreshButton(view).click());
    expect(reads()).toBe(before + 1);

    const scope = buildClusterRefreshScope('nodes', cluster.clusterId);
    if (duringRead === 'node added') {
      await act(async () => app.streams.ring('nodes', scope, 'object', 'first-node'));
    } else if (duringRead === 'reconnected') {
      await act(async () => app.streams.disconnect());
      await elapse(5_000);
    }
    // The in-flight read still answers empty. Only a changed node clock or
    // a gap in observation should shorten the next check to one minute.
    app.backend.answer('GetClusterCostReport', () => appsReport(cluster, 3));
    await act(async () => reply());
    await app.settle();
    await elapse((duringRead === 'quiet' ? 15 : 1) * 60_000 - 1);
    expect(reads()).toBe(before + 1);
    await elapse(1);
    expect(reads()).toBe(before + 2);
    expect(costTotals(view)).toContain('$3.00');
  }
);

it('reconciles one missed Cost update after both pause and window visibility allow it', async () => {
  onTestFinished(restoreWindowVisibility);
  const { cluster, scope, observing, view } = await showPricedCluster();
  expect(observing()).toBe(true);
  const reads = app.backend.calls('GetClusterCostReport').length;
  await setWindowHidden(true);
  expect(observing()).toBe(false);
  await act(async () => setAutoRefresh(false));
  await setWindowHidden(false);
  expect(observing()).toBe(false);
  await elapse(60_000);
  expect(app.backend.calls('GetClusterCostReport')).toHaveLength(reads);
  app.backend.answer('GetClusterCostReport', () => appsReport(cluster, 3));
  await act(async () => setAutoRefresh(true));
  await elapse(60_000);
  expect(costTotals(view)).toContain('$3.00');
  expect(app.backend.calls('GetClusterCostReport')).toHaveLength(reads + 1);
  expect(
    app.streams.requests().filter((watch) => watch.scope === scope && watch.changesOnly)
  ).toHaveLength(2);
});

it('withdraws Cost immediately on a permission change while hidden and rechecks once shown', async () => {
  onTestFinished(restoreWindowVisibility);
  const { cluster, observing, view } = await showPricedCluster();
  const reads = app.backend.calls('GetClusterCostReport').length;
  expect(costTotals(view)).toContain('$2.00');
  await setWindowHidden(true);
  await act(async () =>
    app.events.emit('cluster:permissions:changed', { clusterId: cluster.clusterId })
  );
  await app.settle();
  expect(app.backend.calls('GetClusterCostReport')).toHaveLength(reads);
  expect(observing()).toBe(false);
  expect(costTotals(view)).toBeUndefined();
  expect(renderedRowCount(view)).toBe(0);

  app.backend.answer('GetClusterCostReport', () => appsReport(cluster, 3));
  await setWindowHidden(false);
  await app.settle();
  expect(costTotals(view)).toContain('$3.00');
  expect(app.backend.calls('GetClusterCostReport')).toHaveLength(reads + 1);
  expect(observing()).toBe(true);
});

it('waits for activation and credentials before reattaching the Cost observer', async () => {
  const { cluster, observing, view } = await showPricedCluster();
  expect(observing()).toBe(true);
  const reads = app.backend.calls('GetClusterCostReport').length;
  clusterReadiness.beginForegroundActivation(cluster.clusterId);
  expect(observing()).toBe(false);
  await app.setClusterState(cluster, { auth: { state: 'invalid', reason: 'expired' } });
  await act(async () => clusterReadiness.endForegroundActivation(cluster.clusterId));
  expect(observing()).toBe(false);
  await elapse(60_000);
  expect(app.backend.calls('GetClusterCostReport')).toHaveLength(reads);
  app.backend.answer('GetClusterCostReport', () => appsReport(cluster, 3));
  await app.setClusterState(cluster, { auth: { state: 'valid' } });
  await elapse(1_000);
  expect(observing()).toBe(true);
  expect(costTotals(view)).toContain('$3.00');
  expect(app.backend.calls('GetClusterCostReport')).toHaveLength(reads + 1);
});

it.each(['prices pending', 'cluster not ready'])(
  'keeps an explicit Cost retry through node changes with auto-refresh paused (%s)',
  async (result) => {
    const { cluster, scope, view } = await showPricedCluster();
    expect(costTotals(view)).toContain('$2.00');
    await act(async () => setAutoRefresh(false));
    app.backend.answer('GetClusterCostReport', () =>
      result === 'cluster not ready'
        ? notReady()
        : {
            ...appsReport(cluster, 0),
            status: Status.ClusterCostReportStatusPending,
            pricedNodes: 0,
          }
    );
    await act(async () => refreshButton(view).click());
    await app.settle();
    const reads = app.backend.calls('GetClusterCostReport').length;
    app.backend.answer('GetClusterCostReport', () => appsReport(cluster, 3));
    await act(async () => app.streams.ring('nodes', scope, 'object', 'scheduled-pod'));
    await elapse(1_000);
    expect(costTotals(view)).toContain('$3.00');
    expect(app.backend.calls('GetClusterCostReport')).toHaveLength(reads + 1);
    // The new report also missed any changes after its retry, so resume
    // must check it once, respecting the minimum interval.
    app.backend.answer('GetClusterCostReport', () => appsReport(cluster, 4));
    await elapse(30_000);
    await act(async () => setAutoRefresh(true));
    await elapse(29_999);
    expect(app.backend.calls('GetClusterCostReport')).toHaveLength(reads + 1);
    await elapse(1);
    expect(costTotals(view)).toContain('$4.00');
    expect(app.backend.calls('GetClusterCostReport')).toHaveLength(reads + 2);
  }
);

it('keeps a pending user retry when the window reopens and the observer wakes', async () => {
  onTestFinished(restoreWindowVisibility);
  const { cluster, scope, view } = await showPricedCluster();
  app.backend.answer('GetClusterCostReport', notReady);
  await act(async () => refreshButton(view).click());
  await app.settle();
  const reads = app.backend.calls('GetClusterCostReport').length;
  app.backend.answer('GetClusterCostReport', () => appsReport(cluster, 3));
  await setWindowHidden(true);
  await setWindowHidden(false);
  await act(async () => app.streams.ring('nodes', scope, 'object', 'scheduled-pod'));
  await elapse(999);
  expect(app.backend.calls('GetClusterCostReport')).toHaveLength(reads);
  await elapse(1);
  expect(costTotals(view)).toContain('$3.00');
  expect(app.backend.calls('GetClusterCostReport')).toHaveLength(reads + 1);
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
  await view.goTo({ clusterView: 'cost-nodes' });
  expect(app.backend.calls('GetClusterCostReport')).not.toHaveLength(0);
  expect(app.streams.active()).not.toContain(
    `nodes ${buildClusterRefreshScope('nodes', cluster.clusterId)}`
  );
});

it('rounds every period to two decimal places until rounding is turned off, using the loaded report', async () => {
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
    namespace: 'apps',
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
  answerPreferenceUpdates();
  const view = await app.mountApp();
  await view.goTo({ clusterView: 'cost-namespaces' });
  expect(periodCosts(view)).toEqual(['$0.08', '$1.84', '$55.85']);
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
  const round = requireValue(
    document.querySelector<HTMLButtonElement>(
      '[role="switch"][aria-label="Round to two decimal places"]'
    ),
    'Round to two decimal places switch'
  );
  // The Settings switch and the toolbar button are the same control, so they agree.
  const toolbarPressed = () =>
    requireValue(
      view.container.querySelector<HTMLButtonElement>(
        'button[aria-label^="Round to two decimal places"]:not([role="switch"])'
      ),
      'Round to two decimal places toolbar button'
    ).getAttribute('aria-pressed');
  expect(round.getAttribute('aria-checked')).toBe('true');
  expect(toolbarPressed()).toBe('true');
  await act(async () => round.click());
  await app.settle();
  expect(app.backend.calls('UpdateAppPreferences')).toContainEqual([
    { changes: [{ key: 'useExactCostPrecision', value: true }] },
  ]);
  expect(round.getAttribute('aria-checked')).toBe('false');
  expect(toolbarPressed()).toBe('false');
  expect(firstRowCost(view)).toBe('$0.0765');

  await act(async () => round.click());
  await app.settle();
  expect(periodCosts(view)).toEqual(['$0.08', '$1.84', '$55.85']);
  expect(app.backend.calls('GetClusterCostReport')).toHaveLength(reads);

  // Any provider change can change which provider prices this cluster.
  await act(async () => app.events.emit('settings:cost-providers-changed', undefined));
  await app.settle();
  expect(app.backend.calls('GetClusterCostReport')).toHaveLength(reads + 1);
});

it('applies Separate idle costs from Settings across the Cost views of one cluster price report', async () => {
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
    namespace: '',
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
  answerPreferenceUpdates();
  const ns = {
    ref: {
      clusterId: cluster.clusterId,
      group: '',
      version: 'v1',
      kind: 'Namespace',
      name: 'apps',
    },
    namespace: 'apps',
    hourlyUSD: 2,
  };
  const workload = {
    ref: { ...ns.ref, group: 'apps', kind: 'Deployment', namespace: 'apps', name: 'web' },
    namespace: 'apps',
    hourlyUSD: 1,
  };
  const pod = {
    ref: { ...ns.ref, kind: 'Pod', namespace: 'apps', name: 'web-123' },
    namespace: 'apps',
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
  await view.goTo({ clusterView: 'cost-namespaces' });
  const costRow = () =>
    requireValue(view.container.querySelector('.gridtable-row'), 'first cost row');
  expect(periodCosts(view)).toEqual(['$2.00', '$48.00', '$1,460.00']);
  const initialReads = app.backend.calls('GetClusterCostReport').length;

  await separateIdleCosts();
  expect(periodCosts(view)).toEqual(['$1.00', '$24.00', '$730.00']);
  expect(app.backend.calls('UpdateAppPreferences')).toContainEqual([
    { changes: [{ key: 'separateIdleCost', value: true }] },
  ]);
  expect(app.backend.calls('GetClusterCostReport')).toHaveLength(initialReads);

  await act(async () => refreshButton(view).click());
  await app.settle();
  expect(costRow().textContent).toContain('$1.00');
  const requests = app.backend.calls('GetClusterCostReport');
  expect(requests).not.toHaveLength(0);
  expect(requests).toEqual(requests.map(() => [cluster.clusterId]));

  // The request-based breakdown has no workloads or pods, so these rows prove
  // each view reads the capacity-based breakdown chosen on another view.
  for (const [clusterView, rowName] of [
    ['cost-workloads', 'web'],
    ['cost-pods', 'web-123'],
    ['cost-nodes', 'worker'],
  ] as const) {
    await view.goTo({ clusterView });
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

it('changes the Cost Data settings from the toolbar, for every Cost view they affect', async () => {
  const cluster = app.cluster({ name: 'dev', context: 'aws' });
  app.namespaces(cluster, ['apps']);
  app.startScreen(cluster);
  answerPreferenceUpdates();
  const row = (kind: string, name: string, hourlyUSD: number) => ({
    ref: { clusterId: cluster.clusterId, group: '', version: 'v1', kind, name },
    namespace: 'apps',
    hourlyUSD,
  });
  const breakdown = (idleHourlyUSD: number, hourlyUSD: number) => ({
    idleHourlyUSD,
    namespaces: [row('Namespace', 'apps', hourlyUSD)],
    workloads: [row('Pod', 'web', hourlyUSD)],
    pods: [row('Pod', 'web', hourlyUSD)],
  });
  app.backend.answer('GetClusterCostReport', () => ({
    ...appsReport(cluster, 2),
    nodes: [row('Node', 'worker', 2.0625)],
    requestBased: breakdown(0, 2.0625),
    capacityBased: breakdown(1, 1.0625),
  }));
  const view = await app.mountApp();
  const pressed = (label: string) => toolbarButton(view, label).getAttribute('aria-pressed');
  const press = async (label: string) => {
    await act(async () => toolbarButton(view, label).click());
    await app.settle();
  };

  await view.goTo({ clusterView: 'cost-namespaces' });
  expect(pressed('Separate idle costs')).toBe('false');
  expect(pressed('Round to two decimal places')).toBe('true');
  expect(firstRowCost(view)).toBe('$2.06');
  const reads = app.backend.calls('GetClusterCostReport').length;

  await press('Separate idle costs');
  await press('Round to two decimal places');
  expect(app.backend.calls('UpdateAppPreferences')).toEqual([
    [{ changes: [{ key: 'separateIdleCost', value: true }] }],
    [{ changes: [{ key: 'useExactCostPrecision', value: true }] }],
  ]);
  expect(footerAmounts(view, 'Idle')[0]).toBe('hour $1.00');

  for (const clusterView of ['cost-namespaces', 'cost-workloads', 'cost-pods'] as const) {
    await view.goTo({ clusterView });
    expect(pressed('Separate idle costs')).toBe('true');
    expect(pressed('Round to two decimal places')).toBe('false');
    expect(firstRowCost(view)).toBe('$1.0625');
  }

  // Node prices are the same however idle cost is handled.
  await view.goTo({ clusterView: 'cost-nodes' });
  expect(view.container.querySelector('button[aria-label="Separate idle costs"]')).toBeNull();
  expect(firstRowCost(view)).toBe('$2.0625');
  await press('Round to two decimal places');
  expect(firstRowCost(view)).toBe('$2.06');
  expect(app.backend.calls('GetClusterCostReport')).toHaveLength(reads);
});

it('totals every row of a view beside its page controls, with idle cost shared or separate', async () => {
  const cluster = app.cluster({ name: 'dev', context: 'aws' });
  app.namespaces(cluster, ['apps']);
  app.startScreen(cluster);
  app.preferences({ defaultTablePageSize: 25 });
  answerPreferenceUpdates();
  const namespaceRow = (index: number, hourlyUSD: number) => ({
    ref: {
      clusterId: cluster.clusterId,
      group: '',
      version: 'v1',
      kind: 'Namespace',
      name: `team-${String(index).padStart(2, '0')}`,
    },
    namespace: `team-${String(index).padStart(2, '0')}`,
    hourlyUSD,
  });
  const indexes = Array.from({ length: 30 }, (_, index) => index);
  app.backend.answer('GetClusterCostReport', () => ({
    clusterId: cluster.clusterId,
    status: Status.ClusterCostReportStatusReady,
    ownerResolutionLimited: false,
    pricedNodes: 3,
    totalNodes: 3,
    totalHourlyUSD: 30,
    nodes: [],
    requestBased: {
      idleHourlyUSD: 0,
      namespaces: indexes.map((index) => namespaceRow(index, 1)),
      workloads: [],
      pods: [],
    },
    capacityBased: {
      idleHourlyUSD: 18,
      namespaces: indexes.map((index) => namespaceRow(index, 0.4)),
      workloads: [],
      pods: [],
    },
  }));
  const view = await app.mountApp();
  await view.goTo({ clusterView: 'cost-namespaces' });

  const footer = requireValue(
    view.container.querySelector<HTMLElement>('.gridtable-pagination'),
    'table footer'
  );
  expect(footer.querySelector('.cost-totals')).not.toBeNull();
  expect(footer.querySelector('.table-pagination-controls')).not.toBeNull();
  // The page shows 25 rows; the total covers all 30, in every period.
  expect(footerAmounts(view, 'Total')).toEqual(['hour $30.00', 'day $720.00', 'month $21,900.00']);
  // Sharing idle cost charges every occupied node in full, so there is no
  // idle figure to show.
  expect(costTotals(view)).not.toContain('Idle');

  await separateIdleCosts();
  expect(footerAmounts(view, 'Total')).toEqual(['hour $12.00', 'day $288.00', 'month $8,760.00']);
  expect(footerAmounts(view, 'Idle')).toEqual(['hour $18.00', 'day $432.00', 'month $13,140.00']);
});

it('totals only the rows the filters keep, across every page', async () => {
  // Clearing a filter after its debounced save deletes the saved layout.
  app.backend.answer('DeleteGridTablePersistence', () => undefined);
  const cluster = app.cluster({ name: 'dev', context: 'aws' });
  app.namespaces(cluster, ['apps']);
  app.startScreen(cluster);
  app.preferences({ defaultTablePageSize: 25 });
  answerPreferenceUpdates();
  const namespaceRow = (name: string, hourlyUSD: number) => ({
    ref: { clusterId: cluster.clusterId, group: '', version: 'v1', kind: 'Namespace', name },
    namespace: name,
    hourlyUSD,
  });
  // 30 team namespaces fill more than one page; 5 ops namespaces never match "team".
  const rows = (team: number, ops: number) => [
    ...Array.from({ length: 30 }, (_, index) =>
      namespaceRow(`team-${String(index).padStart(2, '0')}`, team)
    ),
    ...Array.from({ length: 5 }, (_, index) => namespaceRow(`ops-${index}`, ops)),
  ];
  app.backend.answer('GetClusterCostReport', () => ({
    clusterId: cluster.clusterId,
    status: Status.ClusterCostReportStatusReady,
    ownerResolutionLimited: false,
    pricedNodes: 3,
    totalNodes: 3,
    totalHourlyUSD: 40,
    nodes: [],
    requestBased: { idleHourlyUSD: 0, namespaces: rows(1, 2), workloads: [], pods: [] },
    capacityBased: { idleHourlyUSD: 25.5, namespaces: rows(0.4, 0.5), workloads: [], pods: [] },
  }));
  const view = await app.mountApp();
  await view.goTo({ clusterView: 'cost-namespaces' });
  expect(footerAmounts(view, 'Total')).toEqual(['hour $40.00', 'day $960.00', 'month $29,200.00']);

  await filterRows(view, 'team');
  // The page shows 25 of the 30 matching rows; the total covers all 30.
  expect(renderedRowCount(view)).toBe(25);
  expect(footerAmounts(view, 'Total')).toEqual(['hour $30.00', 'day $720.00', 'month $21,900.00']);

  // Idle capacity belongs to no row, so a filtered total leaves it out.
  await separateIdleCosts();
  expect(footerAmounts(view, 'Total')).toEqual(['hour $12.00', 'day $288.00', 'month $8,760.00']);
  expect(footerAmounts(view, 'Idle')).toEqual([]);

  await filterRows(view, '');
  expect(footerAmounts(view, 'Total')).toEqual(['hour $14.50', 'day $348.00', 'month $10,585.00']);
  expect(footerAmounts(view, 'Idle')).toEqual(['hour $25.50', 'day $612.00', 'month $18,615.00']);
});

it('keeps a cluster-scoped owner’s cost under each namespace its pods run in', async () => {
  const cluster = app.cluster({ name: 'dev', context: 'aws' });
  app.namespaces(cluster, ['apps', 'kube-system']);
  app.startScreen(cluster);
  const row = (
    ref: { group: string; kind: string; namespace?: string; name: string },
    namespace: string,
    hourlyUSD: number
  ) => ({ ref: { clusterId: cluster.clusterId, version: 'v1', ...ref }, namespace, hourlyUSD });
  // A Node controls its mirror pods, so its rows keep a cluster-scoped Node reference.
  const node = { group: '', kind: 'Node', name: 'worker' };
  const breakdown = {
    idleHourlyUSD: 0,
    namespaces: [],
    workloads: [
      row({ group: 'apps', kind: 'Deployment', namespace: 'apps', name: 'web' }, 'apps', 1),
      row(node, 'kube-system', 0.5),
      row(node, 'apps', 0.25),
    ],
    pods: [],
  };
  app.backend.answer('GetClusterCostReport', () => ({
    clusterId: cluster.clusterId,
    status: Status.ClusterCostReportStatusReady,
    ownerResolutionLimited: false,
    totalNodes: 1,
    pricedNodes: 1,
    totalHourlyUSD: 1.75,
    nodes: [],
    requestBased: breakdown,
    capacityBased: breakdown,
  }));
  const view = await app.mountApp();
  await view.goTo({ clusterView: 'cost-workloads' });
  expect(renderedRowCount(view)).toBe(3);

  const namespaceFilter = requireValue(
    view.container.querySelector<HTMLButtonElement>(
      '[data-gridtable-filter-role="namespace"] button.dropdown-trigger'
    ),
    'Namespace filter'
  );
  await act(async () => namespaceFilter.click());
  await act(async () =>
    requireValue(
      document.body.querySelector<HTMLButtonElement>('button[aria-label="Select only apps"]'),
      'the apps option’s Only action'
    ).click()
  );
  await app.settle();
  expect(renderedRowCount(view)).toBe(2);
  expect(footerAmounts(view, 'Total')).toEqual(['hour $1.25', 'day $30.00', 'month $912.50']);
});

it('lists each Cost view by name until the user sorts it', async () => {
  const cluster = app.cluster({ name: 'dev', context: 'aws' });
  app.namespaces(cluster, ['apps']);
  app.startScreen(cluster);
  const row = (kind: string, name: string, hourlyUSD: number) => ({
    ref: { clusterId: cluster.clusterId, group: '', version: 'v1', kind, name },
    namespace: kind === 'Namespace' ? name : '',
    hourlyUSD,
  });
  // The backend sends rows most expensive first.
  const breakdown = {
    idleHourlyUSD: 0,
    namespaces: [
      row('Namespace', 'zeta', 5),
      row('Namespace', 'mid', 3),
      row('Namespace', 'alpha', 1),
    ],
    workloads: [],
    pods: [],
  };
  app.backend.answer('GetClusterCostReport', () => ({
    clusterId: cluster.clusterId,
    status: Status.ClusterCostReportStatusReady,
    ownerResolutionLimited: false,
    totalNodes: 2,
    pricedNodes: 2,
    totalHourlyUSD: 9,
    nodes: [row('Node', 'worker-b', 6), row('Node', 'worker-a', 3)],
    requestBased: breakdown,
    capacityBased: breakdown,
  }));
  const view = await app.mountApp();
  const names = () =>
    Array.from(view.container.querySelectorAll('.gridtable-row [data-column="name"]')).map(
      (cell) => cell.textContent
    );

  await view.goTo({ clusterView: 'cost-namespaces' });
  expect(names()).toEqual(['alpha', 'mid', 'zeta']);
  await view.goTo({ clusterView: 'cost-nodes' });
  expect(names()).toEqual(['worker-a', 'worker-b']);
});

it('opens Cost Data settings from the message for a cluster no provider covers', async () => {
  const cluster = app.cluster({ name: 'dev', context: 'aws' });
  app.namespaces(cluster, ['apps']);
  app.startScreen(cluster);
  const breakdown = { idleHourlyUSD: 0, namespaces: [], workloads: [], pods: [] };
  app.backend.answer('GetClusterCostReport', () => ({
    clusterId: cluster.clusterId,
    status: Status.ClusterCostReportStatusUnconfigured,
    ownerResolutionLimited: false,
    totalNodes: 2,
    pricedNodes: 0,
    totalHourlyUSD: 0,
    nodes: [],
    requestBased: breakdown,
    capacityBased: breakdown,
  }));
  const view = await app.mountApp();
  await view.goTo({ clusterView: 'cost-namespaces' });

  const link = requireValue(
    view.container.querySelector<HTMLButtonElement>('.gridtable-empty button'),
    'Cost Data settings link'
  );
  expect(link.textContent).toBe('Settings → Cost Data');
  await act(async () => link.click());
  await app.settle();
  // Settings otherwise opens on its last section, Appearance by default.
  expect(document.querySelector('.settings-modal-content .settings-panel-title')?.textContent).toBe(
    'Cost Data'
  );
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
  await view.goTo({ clusterView: 'cost-namespaces' });

  await act(async () => resolveFirstRead(report));
  await app.settle();
  // The reason names the permission the provider is missing.
  expect(view.container.querySelector('.gridtable-empty')?.textContent).toContain(
    'pricing:GetProducts'
  );
  expect(costTotals(view)).toBeUndefined();
  expect(refreshButton(view).disabled).toBe(false);

  app.backend.answer('GetClusterCostReport', () => ({
    ...report,
    status: Status.ClusterCostReportStatusReady,
    pricedNodes: 1,
    pricingIssue: backend.CostPricingIssue.CostPricingIssueRateMissing,
  }));
  await act(async () => refreshButton(view).click());
  await app.settle();
  expect(costTotals(view)).toContain('$0.00');
  // One of the two nodes has no price; it is reported, never counted as $0,
  // and the warning names the failed lookup.
  expect(await chipTooltip(view, '1 node not priced')).toBe(
    describePricingIssue(backend.CostPricingIssue.CostPricingIssueRateMissing)
  );
  // Coverage is shown only when it is partial.
  expect(costTotals(view)).not.toContain('Nodes priced');
  expect(view.container.querySelector('.gridtable-row')).toBeNull();

  // A node the provider cannot price (Windows, not on AWS, unlabelled) has no
  // lookup to blame.
  app.backend.answer('GetClusterCostReport', () => ({
    ...report,
    status: Status.ClusterCostReportStatusReady,
    pricedNodes: 1,
    pricingIssue: undefined,
  }));
  await act(async () => refreshButton(view).click());
  await app.settle();
  const reason = await chipTooltip(view, '1 node not priced');
  expect(reason).toBeTruthy();
  expect(reason).not.toBe(describePricingIssue(undefined));
});

it('treats a not-ready answer as warm-up and reads again once the cluster serves', async () => {
  const cluster = app.cluster({ name: 'dev', context: 'aws' });
  app.namespaces(cluster, ['apps']);
  app.startScreen(cluster);
  app.backend.answer('GetClusterCostReport', notReady);
  const view = await app.mountApp();
  await view.goTo({ clusterView: 'cost-namespaces' });
  expect(view.container.textContent).toContain('Calculating compute costs…');
  expect(view.container.textContent).not.toContain('cluster dev not active');

  app.backend.answer('GetClusterCostReport', () => appsReport(cluster, 2));
  const reads = app.backend.calls('GetClusterCostReport').length;
  await app.setClusterState(cluster, { lifecycle: Lifecycle.ClusterStateConnecting });
  expect(app.backend.calls('GetClusterCostReport')).toHaveLength(reads);
  await app.setClusterState(cluster, { lifecycle: Lifecycle.ClusterStateReady });
  expect(app.backend.calls('GetClusterCostReport')).toHaveLength(reads + 1);
  expect(costTotals(view)).toContain('$2.00');
});

it('retries a not-ready answer that arrives after its cluster already serves again', async () => {
  const cluster = app.cluster({ name: 'dev', context: 'aws' });
  app.namespaces(cluster, ['apps']);
  app.startScreen(cluster);
  app.backend.answer('GetClusterCostReport', () => appsReport(cluster, 2));
  const view = await app.mountApp();
  await view.goTo({ clusterView: 'cost-namespaces' });
  expect(costTotals(view)).toContain('$2.00');

  // A recalculation is in flight while the cluster reconnects; its
  // ClusterNotReady reply lands after the cluster serves again.
  app.backend.answer('GetClusterCostReport', notReady);
  const reply = app.backend.hold('GetClusterCostReport');
  await act(async () => refreshButton(view).click());
  await app.setClusterState(cluster, { lifecycle: Lifecycle.ClusterStateConnecting });
  await app.setClusterState(cluster, { lifecycle: Lifecycle.ClusterStateReady });
  app.backend.answer('GetClusterCostReport', () => appsReport(cluster, 3));
  const reads = app.backend.calls('GetClusterCostReport').length;
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
  await act(async () => reply());
  await app.settle();
  expect(costTotals(view)).toContain('$2.00');
  expect(view.container.textContent).not.toContain('cluster dev not active');

  await act(async () => {
    await vi.advanceTimersByTimeAsync(1_000);
  });
  await app.settle();
  expect(app.backend.calls('GetClusterCostReport')).toHaveLength(reads + 1);
  expect(costTotals(view)).toContain('$3.00');
});

const pressRefreshShortcut = () =>
  act(async () => {
    document.dispatchEvent(
      new KeyboardEvent('keydown', { key: 'r', ctrlKey: true, bubbles: true })
    );
  });

it('shows a report still waiting on its price list as calculating, and reads it again', async () => {
  const cluster = app.cluster({ name: 'dev', context: 'gke' });
  app.namespaces(cluster, ['apps']);
  app.startScreen(cluster);
  let loaded = false;
  app.backend.answer('GetClusterCostReport', () =>
    loaded
      ? appsReport(cluster, 2)
      : { ...appsReport(cluster, 0), status: Status.ClusterCostReportStatusPending, pricedNodes: 0 }
  );
  const reply = app.backend.hold('GetClusterCostReport');
  const view = await app.mountApp();
  await view.goTo({ clusterView: 'cost-namespaces' });
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
  await act(async () => reply());
  await app.settle();
  expect(view.container.textContent).toContain('Calculating compute costs…');

  // The backend's price list read finishes; the next read gets its prices.
  loaded = true;
  const reads = app.backend.calls('GetClusterCostReport').length;
  await act(async () => {
    await vi.advanceTimersByTimeAsync(1_000);
  });
  await app.settle();
  expect(app.backend.calls('GetClusterCostReport')).toHaveLength(reads + 1);
  expect(costTotals(view)).toContain('$2.00');
});

it('stops reading a pending report once no view shows it, and reads it on return', async () => {
  const cluster = app.cluster({ name: 'dev', context: 'gke' });
  app.namespaces(cluster, ['apps']);
  app.startScreen(cluster);
  // The Nodes view the user leaves for.
  app.serveTable(cluster, 'nodes');
  app.snapshots.serve(
    'object-maintenance',
    buildClusterRefreshScope('object-maintenance', cluster.clusterId),
    { clusterId: cluster.clusterId, clusterName: cluster.clusterName, drains: [] }
  );
  let loaded = false;
  app.backend.answer('GetClusterCostReport', () =>
    loaded
      ? appsReport(cluster, 2)
      : { ...appsReport(cluster, 0), status: Status.ClusterCostReportStatusPending, pricedNodes: 0 }
  );
  const reply = app.backend.hold('GetClusterCostReport');
  const view = await app.mountApp();
  await view.goTo({ clusterView: 'cost-namespaces' });
  // The user leaves the Cost views before the pending reply lands.
  await view.goTo({ clusterView: 'nodes' });
  const reads = app.backend.calls('GetClusterCostReport').length;
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
  await act(async () => reply());
  await act(async () => {
    await vi.advanceTimersByTimeAsync(120_000);
  });
  await app.settle();
  expect(app.backend.calls('GetClusterCostReport')).toHaveLength(reads);

  loaded = true;
  vi.useRealTimers();
  await view.goTo({ clusterView: 'cost-namespaces' });
  expect(app.backend.calls('GetClusterCostReport')).toHaveLength(reads + 1);
  expect(costTotals(view)).toContain('$2.00');
});

it('holds a read for a cluster that serves while the window is hidden until it shows', async () => {
  onTestFinished(restoreWindowVisibility);
  const cluster = app.cluster({ name: 'dev', context: 'aws' });
  app.namespaces(cluster, ['apps']);
  app.startScreen(cluster);
  app.backend.answer('GetClusterCostReport', notReady);
  const view = await app.mountApp();
  await view.goTo({ clusterView: 'cost-namespaces' });
  expect(view.container.textContent).toContain('Calculating compute costs…');

  app.backend.answer('GetClusterCostReport', () => appsReport(cluster, 2));
  const reads = app.backend.calls('GetClusterCostReport').length;
  await setWindowHidden(true);
  await app.setClusterState(cluster, { lifecycle: Lifecycle.ClusterStateConnecting });
  await app.setClusterState(cluster, { lifecycle: Lifecycle.ClusterStateReady });
  expect(app.backend.calls('GetClusterCostReport')).toHaveLength(reads);

  await setWindowHidden(false);
  await app.settle();
  expect(app.backend.calls('GetClusterCostReport')).toHaveLength(reads + 1);
  expect(costTotals(view)).toContain('$2.00');
});

it('waits for a hidden window to show before retrying an automatic read', async () => {
  onTestFinished(restoreWindowVisibility);
  const cluster = app.cluster({ name: 'dev', context: 'aws' });
  app.namespaces(cluster, ['apps']);
  app.startScreen(cluster);
  app.backend.answer('GetClusterCostReport', () => appsReport(cluster, 2));
  const view = await app.mountApp();
  await view.goTo({ clusterView: 'cost-namespaces' });
  expect(costTotals(view)).toContain('$2.00');

  // A provider change recalculates in the background. The window hides
  // before the reply, a ClusterNotReady from a cluster that serves again.
  app.backend.answer('GetClusterCostReport', notReady);
  const reply = app.backend.hold('GetClusterCostReport');
  await act(async () => app.events.emit('settings:cost-providers-changed', undefined));
  await setWindowHidden(true);
  app.backend.answer('GetClusterCostReport', () => appsReport(cluster, 3));
  const reads = app.backend.calls('GetClusterCostReport').length;
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
  await act(async () => reply());
  await act(async () => {
    await vi.advanceTimersByTimeAsync(60_000);
  });
  await app.settle();
  expect(app.backend.calls('GetClusterCostReport')).toHaveLength(reads);

  await setWindowHidden(false);
  await app.settle();
  expect(app.backend.calls('GetClusterCostReport')).toHaveLength(reads + 1);
  expect(costTotals(view)).toContain('$3.00');
});

it('recalculates once more when the user refreshes during an automatic read', async () => {
  const cluster = app.cluster({ name: 'dev', context: 'aws' });
  app.namespaces(cluster, ['apps']);
  app.startScreen(cluster);
  app.backend.answer('GetClusterCostReport', () => appsReport(cluster, 2));
  const view = await app.mountApp();
  await view.goTo({ clusterView: 'cost-namespaces' });
  expect(costTotals(view)).toContain('$2.00');

  // A provider change recalculates in the background, with the old prices.
  const reply = app.backend.hold('GetClusterCostReport');
  await act(async () => app.events.emit('settings:cost-providers-changed', undefined));
  app.backend.answer('GetClusterCostReport', () => appsReport(cluster, 3));
  const reads = app.backend.calls('GetClusterCostReport').length;
  await pressRefreshShortcut();
  await app.settle();
  expect(app.backend.calls('GetClusterCostReport')).toHaveLength(reads);

  await act(async () => reply());
  await app.settle();
  expect(app.backend.calls('GetClusterCostReport')).toHaveLength(reads + 1);
  expect(costTotals(view)).toContain('$3.00');
});

it('drops a held read when the workspace replaces the cluster’s namespace scope', async () => {
  const cluster = app.cluster({ name: 'dev', context: 'aws' });
  app.namespaces(cluster, ['apps']);
  app.startScreen(cluster);
  app.backend.answer('GetClusterCostReport', notReady);
  const view = await app.mountApp();
  await view.goTo({ clusterView: 'cost-namespaces' });

  app.backend.answer('GetClusterCostReport', () => appsReport(cluster, 2));
  await act(async () => app.events.emit('cluster:scope:changed', { clusterId: cluster.clusterId }));
  await app.settle();
  expect(costTotals(view)).toContain('$2.00');

  await app.setClusterState(cluster, { lifecycle: Lifecycle.ClusterStateConnecting });
  await app.setClusterState(cluster, { lifecycle: Lifecycle.ClusterStateReady });
  expect(costTotals(view)).toContain('$2.00');
});

it('discards a cluster-wide report when the workspace narrows that cluster’s namespace scope', async () => {
  const cluster = app.cluster({ name: 'dev', context: 'aws' });
  app.namespaces(cluster, ['apps']);
  app.startScreen(cluster);
  const apps = {
    ref: {
      clusterId: cluster.clusterId,
      group: '',
      version: 'v1',
      kind: 'Namespace',
      name: 'apps',
    },
    namespace: 'apps',
    hourlyUSD: 2,
  };
  const breakdown = { idleHourlyUSD: 0, namespaces: [apps], workloads: [], pods: [] };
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
  await view.goTo({ clusterView: 'cost-namespaces' });
  expect(costTotals(view)).toContain('$2.00');

  report = { ...report, status: Status.ClusterCostReportStatusScoped };
  await act(async () => app.events.emit('cluster:scope:changed', { clusterId: cluster.clusterId }));
  await app.settle();
  expect(costTotals(view)).toBeUndefined();
  expect(view.container.querySelector('.gridtable-empty')).not.toBeNull();
});
