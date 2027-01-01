/**
 * frontend/src/shared/hooks/useNodeMaintenanceActions.lifecycle.test.tsx
 *
 * Node maintenance (cordon, uncordon, drain) inside a panel's lifecycle: the
 * hook polls the maintenance state of each watched cluster (however its id is
 * written) and exposes only the running drains of those clusters, stops
 * polling when its consumer goes away, and keeps its panel from closing while
 * a cordon, uncordon, or drain request is in flight (overlapping drains
 * included), releasing it when the request settles even after switching
 * clusters. Runs the hook inside the production shell (refresh, permissions,
 * panel lifecycle guards) with its real confirmation and drain modals, over a
 * faked backend (test-utils/appState); the requests are the backend's
 * RunObjectAction.
 */

import { act } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  type PanelLifecycleGuardRegistry,
  usePanelLifecycleGuardRegistry,
} from '@/core/panel-windows/panelLifecycleGuards';
import { buildRefreshScope } from '@/core/refresh/scopeSelector';
import type { NodeMaintenanceDrainJob } from '@/core/refresh/types';
import {
  installAppStateHarness,
  type MountedApp,
  type TestCluster,
} from '@/test-utils/appState/harness';
import { requireValue } from '@/test-utils/requireValue';
import {
  buildNodeMaintenanceAggregateScope,
  type NodeActionTarget,
  useNodeMaintenanceActions,
} from './useNodeMaintenanceActions';

const app = installAppStateHarness();
let dev: TestCluster;
let view: MountedApp;
let actions: ReturnType<typeof useNodeMaintenanceActions> | undefined;
let guards: PanelLifecycleGuardRegistry | undefined;
const afterAction = vi.fn();

function Probe({
  watchClusterIds,
  panelId = 'node-panel',
}: Readonly<{ watchClusterIds?: string[]; panelId?: string | null }>) {
  guards = usePanelLifecycleGuardRegistry();
  actions = useNodeMaintenanceActions({
    panelId,
    watchClusterIds,
    onAfterAction: afterAction,
  });
  return actions.modals;
}

const maintenance = () => requireValue(actions, 'mounted node maintenance');
const blocker = (panelId: string) =>
  requireValue(guards, 'guard registry').firstBlocker([panelId])?.reason ?? null;

const target = (): NodeActionTarget => ({ clusterId: dev.clusterId, name: 'worker-1' });
const nodeRef = () => ({
  clusterId: dev.clusterId,
  group: '',
  version: 'v1',
  kind: 'Node',
  namespace: '',
  name: 'worker-1',
});

const drainJob = (clusterId: string): NodeMaintenanceDrainJob => ({
  id: 'job',
  clusterId,
  nodeName: 'worker-1',
  status: 'running',
  startedAt: 1,
  completedAt: 0,
  message: '',
  events: [],
  options: {
    ignoreDaemonSets: true,
    deleteEmptyDirData: false,
    force: false,
    disableEviction: false,
    skipWaitForPodsToTerminate: false,
  },
});

/** The node's own maintenance state, which the drain dialog reads. */
const serveNoDrains = (node = 'worker-1') => {
  const scope = buildRefreshScope('object-maintenance', {
    clusterId: dev.clusterId,
    selector: { kind: 'node', node },
  });
  app.snapshots.serve('object-maintenance', scope, { clusterId: dev.clusterId, drains: [] });
};

/** Answers RunObjectAction with requests the test settles one at a time. */
const pendingActions = () => {
  const pending: Array<{ resolve: () => void; reject: (error: Error) => void }> = [];
  app.backend.answer(
    'RunObjectAction',
    () =>
      new Promise((resolve, reject) => {
        pending.push({ resolve: () => resolve({}), reject });
      })
  );
  return {
    count: () => pending.length,
    settle: async (index: number, error?: Error) => {
      const request = requireValue(pending[index], `request ${index}`);
      await act(async () => {
        if (error) {
          request.reject(error);
        } else {
          request.resolve();
        }
      });
      await app.settle();
    },
  };
};

const start = async (watchClusterIds?: string[]) => {
  view = await app.render(null);
  await view.show(<Probe watchClusterIds={watchClusterIds} />);
};

const clickButton = async (selector: string, label: string) => {
  const button = requireValue(
    Array.from(document.querySelectorAll<HTMLButtonElement>(selector)).find(
      (candidate) => candidate.textContent?.trim() === label
    ),
    `expected the ${label} button`
  );
  await act(async () => button.click());
  await app.settle();
};

const closeCordon = async () => {
  const close = requireValue(
    document.querySelector<HTMLButtonElement>('.confirmation-modal .modal-close'),
    'close node confirmation'
  );
  await act(async () => close.click());
  await app.settle();
};

beforeEach(() => {
  dev = app.cluster({ name: 'dev', context: 'alpha' });
  app.namespaces(dev, ['default']);
  afterAction.mockClear();
});

afterEach(() => {
  vi.useRealTimers();
});

describe('node maintenance panel lifecycle', () => {
  it('polls each watched cluster’s maintenance state, exposes only its running drains, and stops when unmounted', async () => {
    vi.useFakeTimers();
    const stg = app.cluster({ name: 'stg', context: 'beta' });
    app.namespaces(stg, ['default']);
    const devScope = buildNodeMaintenanceAggregateScope(dev.clusterId);
    const stgScope = buildNodeMaintenanceAggregateScope(stg.clusterId);
    const drain = drainJob(dev.clusterId);
    app.snapshots.serve('object-maintenance', devScope, {
      clusterId: dev.clusterId,
      drains: [drain],
    });
    app.snapshots.serve('object-maintenance', stgScope, { clusterId: stg.clusterId, drains: [] });
    const maintenanceScopes = () =>
      new Set(app.snapshots.reads('object-maintenance').map((read) => read.scope));

    await start([` ${dev.clusterId} `, dev.clusterId, '', stg.clusterId]);

    expect(maintenanceScopes()).toEqual(new Set([devScope, stgScope]));
    expect(maintenance().activeDrainFor(dev.clusterId, 'worker-1')).toEqual(drain);
    expect(maintenance().activeDrainFor(stg.clusterId, 'worker-1')).toBeNull();
    expect(maintenance().activeDrainFor('', 'worker-1')).toBeNull();

    // object-maintenance polls every 5 s while leased (types.generated.ts).
    const pollFor = async (ms: number) => {
      app.snapshots.clearReads();
      await act(async () => {
        await vi.advanceTimersByTimeAsync(ms);
      });
      return maintenanceScopes();
    };
    expect(await pollFor(12_000)).toContain(devScope);
    view.clear();
    expect(await pollFor(12_000)).toEqual(new Set());
  });

  it('says which of two clusters that share a name is being drained', async () => {
    app.namespaces(app.cluster({ name: 'stg', context: 'alpha' }), ['default']);
    serveNoDrains();
    await start();
    await act(async () => maintenance().openDrainFor({ ...target(), clusterName: 'alpha' }));
    await app.settle();

    expect(document.querySelector('[role="dialog"]')?.textContent).toContain('dev:alpha');
  });

  it.each([false, true])(
    'keeps the panel open while a cordon or uncordon is in flight (unschedulable=%s)',
    async (unschedulable) => {
      const requests = pendingActions();
      await start();
      await act(async () => maintenance().openCordonFor({ ...target(), unschedulable }));
      await app.settle();

      await clickButton('.confirmation-modal-footer button', unschedulable ? 'Uncordon' : 'Cordon');

      expect(app.backend.calls('RunObjectAction')).toEqual([
        [{ action: unschedulable ? 'uncordon' : 'cordon', target: nodeRef() }],
      ]);
      expect(blocker('node-panel')).toBe('mutation-in-flight');
      expect(blocker('other-panel')).toBeNull();

      await requests.settle(0);

      expect(blocker('node-panel')).toBeNull();
      expect(afterAction).toHaveBeenCalledWith(unschedulable ? 'uncordon' : 'cordon', {
        ...target(),
        unschedulable,
      });
    }
  );

  it('shares a pending cordon with the table while allowing the same node name in another cluster', async () => {
    const stg = app.cluster({ name: 'stg', context: 'beta' });
    app.namespaces(stg, ['default']);
    const requests = pendingActions();
    await start();
    const open = async (clusterId: string) => {
      await act(async () => maintenance().openCordonFor({ ...target(), clusterId }));
      await app.settle();
      return requireValue(
        document.querySelector<HTMLButtonElement>('.confirmation-modal-footer button:last-child'),
        'cordon'
      );
    };
    const first = await open(dev.clusterId);
    await act(async () => first.click());
    await closeCordon();
    await view.show(<Probe panelId={null} />);
    const duplicate = await open(dev.clusterId);
    expect(duplicate.disabled).toBe(true);
    await act(async () => duplicate.click());
    expect(requests.count()).toBe(1);
    await closeCordon();
    const second = await open(stg.clusterId);
    expect(second.disabled).toBe(false);
    await act(async () => second.click());
    expect(requests.count()).toBe(2);
    await requests.settle(0);
    expect(second.disabled).toBe(true);
    await requests.settle(1);
    expect((await open(dev.clusterId)).disabled).toBe(false);
  });

  it('leaves another node’s dialog open and usable when an earlier cordon finishes', async () => {
    const requests = pendingActions();
    await start();
    await act(async () => maintenance().openCordonFor(target()));
    await app.settle();
    await clickButton('.confirmation-modal-footer button', 'Cordon');
    await closeCordon();
    await act(async () => maintenance().openCordonFor({ ...target(), name: 'worker-2' }));
    await app.settle();

    await requests.settle(0);

    expect(document.querySelector('[role="dialog"]')?.textContent).toContain('worker-2');
    await clickButton('.confirmation-modal-footer button', 'Cordon');
    expect(app.backend.calls('RunObjectAction')[1]?.[0].target.name).toBe('worker-2');
    await requests.settle(1);
    expect(document.querySelector('[role="dialog"]')).toBeNull();
  });

  it('cordons another node while an earlier cordon is still running', async () => {
    const requests = pendingActions();
    await start();
    await act(async () => maintenance().openCordonFor(target()));
    await app.settle();
    await clickButton('.confirmation-modal-footer button', 'Cordon');
    await closeCordon();
    await act(async () => maintenance().openCordonFor({ ...target(), name: 'worker-2' }));
    await app.settle();

    await clickButton('.confirmation-modal-footer button', 'Cordon');

    expect(requests.count()).toBe(2);
    await requests.settle(0);
    await requests.settle(1);
  });

  it('never shows one node’s drain as another’s', async () => {
    serveNoDrains();
    serveNoDrains('worker-2');
    app.backend.answer('ListNodeDrains', (_clusterId, nodeName) => ({
      version: 1_000,
      drains: nodeName === 'worker-1' ? ([drainJob(dev.clusterId)] as never) : [],
    }));
    await start();
    await act(async () => maintenance().openDrainFor(target()));
    await app.settle();
    expect(document.querySelector('[data-test="drain-job-status"]')).not.toBeNull();

    const release = app.backend.hold('ListNodeDrains');
    await act(async () => maintenance().openDrainFor({ ...target(), name: 'worker-2' }));

    expect(document.querySelector('[data-test="drain-job-status"]')).toBeNull();
    await act(async () => release());
    await app.settle();
  });

  it('releases the panel after a refused cordon without reporting success', async () => {
    const requests = pendingActions();
    await start();
    await act(async () => maintenance().openCordonFor(target()));
    await app.settle();
    await clickButton('.confirmation-modal-footer button', 'Cordon');
    expect(blocker('node-panel')).toBe('mutation-in-flight');

    await requests.settle(0, new Error('API request rejected'));

    expect(blocker('node-panel')).toBeNull();
    expect(afterAction).not.toHaveBeenCalled();
    const failures = app.errors.take((record) => record.context?.source === 'node-maintenance');
    expect(failures).toHaveLength(1);
    expect(failures[0].context).toMatchObject(nodeRef());
  });

  it('keeps the panel open until overlapping drains both finish, including after switching views', async () => {
    serveNoDrains();
    const requests = pendingActions();
    await start();
    const startDrain = async () => {
      await act(async () => maintenance().openDrainFor(target()));
      await app.settle();
      await act(async () => {
        requireValue(
          document.querySelector<HTMLButtonElement>('[data-test="drain-modal-start"]'),
          'expected the drain start button'
        ).click();
      });
      await app.settle();
    };
    const closeDrainModal = () => clickButton('.drain-node-modal-footer button', 'Cancel');

    // The user starts a drain, dismisses the modal while it runs, and starts another.
    await startDrain();
    await closeDrainModal();
    await startDrain();
    expect(requests.count()).toBe(2);
    expect(blocker('node-panel')).toBe('mutation-in-flight');

    await requests.settle(0);
    expect(blocker('node-panel')).toBe('mutation-in-flight');
    await requests.settle(1);
    expect(blocker('node-panel')).toBeNull();

    await closeDrainModal();
    await startDrain();
    expect(blocker('node-panel')).toBe('mutation-in-flight');
    view.clear();
    expect(blocker('node-panel')).toBe('mutation-in-flight');
    await requests.settle(2);
    expect(blocker('node-panel')).toBeNull();
  });
});
