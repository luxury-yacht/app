/**
 * frontend/src/shared/components/modals/DrainNodeModal.test.tsx
 *
 * The node drain workflow: the modal reads the node's maintenance state from
 * its cluster, starts a drain with the node's complete identity and the
 * options the user chose, refreshes that state afterward, reports its
 * mutation boundary to its owner, explains a permission that blocks the
 * drain, shows a running drain instead of the options, retries after a failed
 * drain and reports a refused one, and cancels a running drain. Runs inside
 * the production shell (refresh, data access, keyboard) over a faked backend
 * (test-utils/appState); the drain RPCs are the backend's RunObjectAction and
 * CancelDrainNodeJob.
 */

import { act, type ComponentProps } from 'react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { buildRefreshScope } from '@/core/refresh/scopeSelector';
import type { NodeMaintenanceDrainJob } from '@/core/refresh/types';
import {
  installAppStateHarness,
  type MountedApp,
  type TestCluster,
} from '@/test-utils/appState/harness';
import { requireValue } from '@/test-utils/requireValue';
import DrainNodeModal from './DrainNodeModal';

const app = installAppStateHarness();
let dev: TestCluster;
let view: MountedApp;
let maintenanceScope: string;

const drainJob = (status: NodeMaintenanceDrainJob['status']): NodeMaintenanceDrainJob => ({
  clusterId: dev.clusterId,
  id: 'drain-1',
  nodeName: 'node-a',
  status,
  startedAt: 1_700_000_000_000,
  options: {
    ignoreDaemonSets: true,
    deleteEmptyDirData: true,
    force: false,
    disableEviction: false,
    skipWaitForPodsToTerminate: false,
  },
  events: [],
});

/** The node's maintenance snapshot (backend/refresh/snapshot/object_maintenance.go). */
const serveDrains = (drains: NodeMaintenanceDrainJob[]) => {
  app.snapshots.serve('object-maintenance', maintenanceScope, {
    clusterId: dev.clusterId,
    clusterName: dev.clusterName,
    drains,
  });
};

/**
 * The drains of the node that the app itself keeps, whatever their cluster answers
 * (operations_drain_registration.go). They are newer than every snapshot served before.
 */
const keepDrains = (...drains: NodeMaintenanceDrainJob[]) => {
  const version = 1_000 + app.backend.calls('ListNodeDrains').length;
  app.backend.answer('ListNodeDrains', (clusterId, nodeName) =>
    clusterId === dev.clusterId && nodeName === 'node-a'
      ? ({ version, drains } as never)
      : { version, drains: [] }
  );
};

/** The backend publishes its operations when a drain starts, is cancelled or ends. */
const changeDrains = async (...drains: NodeMaintenanceDrainJob[]) => {
  keepDrains(...drains);
  await act(async () => app.events.emit('runtime-operations:list', []));
  await app.settle();
};

const drainStatus = () => control('[data-test="drain-job-status"]').textContent;

const showModal = async (props: Partial<ComponentProps<typeof DrainNodeModal>> = {}) => {
  view = await app.render(null);
  await view.show(
    <DrainNodeModal
      isOpen
      clusterId={dev.clusterId}
      clusterName={dev.clusterName}
      nodeName="node-a"
      onClose={() => undefined}
      {...props}
    />
  );
};

const control = <E extends HTMLElement>(selector: string) =>
  requireValue(document.querySelector<E>(selector), `expected ${selector}`);
const startButton = () =>
  document.querySelector<HTMLButtonElement>('[data-test="drain-modal-start"]');

const clickControl = async (selector: string) => {
  await act(async () => control(selector).click());
  await app.settle();
};

const maintenanceReads = () =>
  app.snapshots.reads('object-maintenance').filter((read) => read.scope === maintenanceScope);

const drainTarget = () => ({
  clusterId: dev.clusterId,
  group: '',
  version: 'v1',
  kind: 'Node',
  namespace: '',
  name: 'node-a',
});

beforeEach(() => {
  dev = app.cluster({ name: 'dev', context: 'alpha' });
  app.namespaces(dev, ['default']);
  maintenanceScope = buildRefreshScope('object-maintenance', {
    clusterId: dev.clusterId,
    selector: { kind: 'node', node: 'node-a' },
  });
  serveDrains([]);
  app.backend.answer('RunObjectAction', () => ({}));
});

describe('DrainNodeModal', () => {
  it('reads the node’s maintenance state in its cluster and offers to start a drain', async () => {
    await showModal();

    expect(maintenanceReads()).not.toEqual([]);
    expect(startButton()?.disabled).toBe(false);
  });

  it('explains the eviction permission the drain needs and does not start it', async () => {
    await showModal({
      permissions: {
        nodeMutation: { allowed: true, pending: false },
        podEvictionCreate: { allowed: false, pending: false },
        podDelete: { allowed: true, pending: false },
      },
    });

    expect(startButton()?.disabled).toBe(true);
    expect(control('[data-test="drain-modal-permission-reason"]').textContent).toContain(
      'Pod evictions'
    );
    await clickControl('[data-test="drain-modal-start"]');
    expect(app.backend.calls('RunObjectAction')).toEqual([]);
  });

  it('starts a drain of the node with its complete identity, then refreshes its maintenance state', async () => {
    await showModal();
    const readsBefore = maintenanceReads().length;

    await clickControl('[data-test="drain-modal-start"]');

    expect(app.backend.calls('RunObjectAction')).toEqual([
      [
        {
          action: 'startDrain',
          target: drainTarget(),
          drainOptions: expect.objectContaining({
            ignoreDaemonSets: true,
            deleteEmptyDirData: true,
            force: false,
            disableEviction: false,
            skipWaitForPodsToTerminate: false,
          }),
        },
      ],
    ]);
    expect(maintenanceReads().length).toBeGreaterThan(readsBefore);
  });

  it('reports its mutation boundary while the drain request is in flight', async () => {
    const finish = vi.fn();
    const beginMutation = vi.fn(() => finish);
    await showModal({ beginMutation });
    const release = app.backend.hold('RunObjectAction');

    await clickControl('[data-test="drain-modal-start"]');
    expect(beginMutation).toHaveBeenCalledOnce();
    expect(finish).not.toHaveBeenCalled();

    await act(async () => release());
    await app.settle();
    expect(finish).toHaveBeenCalledOnce();
  });

  it('sends the advanced options the user chose, normalized', async () => {
    await showModal();
    const changeNumber = async (input: HTMLInputElement, value: string) => {
      await act(async () => {
        Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(
          input,
          value
        );
        input.dispatchEvent(new Event('input', { bubbles: true }));
      });
    };

    for (const option of [
      'ignore-daemonsets',
      'delete-emptydir',
      'disable-eviction',
      'skip-wait',
      'force',
      'grace-toggle',
      'timeout-toggle',
    ]) {
      await clickControl(`[data-test="drain-modal-${option}"]`);
    }
    const [grace, timeout] = Array.from(
      document.querySelectorAll<HTMLInputElement>(
        '.drain-node-modal-grace input[inputmode="numeric"]'
      )
    );
    await changeNumber(requireValue(grace, 'grace input'), '1200');
    await changeNumber(requireValue(timeout, 'timeout input'), '9.8');
    await clickControl('[data-test="drain-modal-start"]');

    expect(app.backend.calls('RunObjectAction')[0]?.[0]).toMatchObject({
      action: 'startDrain',
      target: drainTarget(),
      drainOptions: {
        ignoreDaemonSets: false,
        deleteEmptyDirData: false,
        disableEviction: true,
        skipWaitForPodsToTerminate: true,
        force: true,
        gracePeriodSeconds: 900,
        timeoutSeconds: 9,
      },
    });
  });

  it('offers a retry after a failed drain and reports a refused retry', async () => {
    serveDrains([drainJob('failed'), { ...drainJob('succeeded'), id: 'drain-older' }]);
    app.backend.answer('RunObjectAction', () => {
      throw new Error('drain rejected');
    });
    await showModal();
    expect(document.querySelectorAll('.drain-node-modal-history-entry')).toHaveLength(1);

    await clickControl('[data-test="drain-modal-retry"]');

    expect(control('.drain-node-modal-error').textContent).toContain('drain rejected');
    expect(app.errors.take((record) => record.context?.source === 'drain-modal')).toEqual([
      expect.objectContaining({
        context: expect.objectContaining({ context: { nodeName: 'node-a' } }),
      }),
    ]);
  });

  it('shows a running drain instead of the controls for starting another', async () => {
    serveDrains([drainJob('running')]);

    await showModal();

    expect(control('[data-test="drain-job-status"]').textContent).toBe('Running');
    expect(startButton()).toBeNull();
    expect(document.querySelector('[data-test="drain-modal-ignore-daemonsets"]')).toBeNull();
  });

  it('cancels the running drain in its cluster, then refreshes its maintenance state', async () => {
    serveDrains([drainJob('running')]);
    app.backend.answer('CancelDrainNodeJob', () => undefined);
    await showModal();
    const readsBefore = maintenanceReads().length;

    await clickControl('[data-maintenance-action="cancel-drain"]');

    expect(app.backend.calls('CancelDrainNodeJob')).toEqual([[dev.clusterId, 'drain-1']]);
    expect(maintenanceReads().length).toBeGreaterThan(readsBefore);
  });

  it('keeps a running drain as it is when its cancel is refused', async () => {
    serveDrains([drainJob('running')]);
    app.backend.answer('CancelDrainNodeJob', () => {
      throw new Error('drain job drain-1 is not running');
    });
    await showModal();

    await clickControl('[data-maintenance-action="cancel-drain"]');

    expect(control('[data-test="drain-job-status"]').textContent).toBe('Running');
    expect(app.errors.take((record) => record.context?.source === 'drain-modal')).toHaveLength(1);
  });

  // The tests below leave the snapshot as it was: a cluster that is reconnecting serves
  // no new one, but its drain evicts pods all the same.
  it('lets a drain be cancelled that its cluster has not shown yet', async () => {
    const started = { ...drainJob('running'), id: 'drain-new' };
    app.backend.answer('RunObjectAction', () => {
      keepDrains(started);
      return { jobId: 'drain-new' };
    });
    app.backend.answer('CancelDrainNodeJob', () => keepDrains({ ...started, status: 'canceling' }));
    await showModal();

    await clickControl('[data-test="drain-modal-start"]');

    expect(drainStatus()).toBe('Running');
    expect(startButton()).toBeNull();
    await clickControl('[data-maintenance-action="cancel-drain"]');
    expect(app.backend.calls('CancelDrainNodeJob')).toEqual([[dev.clusterId, 'drain-new']]);
    expect(drainStatus()).toBe('Canceling');
    expect(control<HTMLButtonElement>('[data-maintenance-action="cancel-drain"]').disabled).toBe(
      true
    );
  });

  it('shows a drain that runs or is being cancelled when it is opened again', async () => {
    serveDrains([drainJob('failed')]);
    keepDrains({ ...drainJob('canceling'), id: 'drain-new' }, drainJob('failed'));

    await showModal();

    expect(drainStatus()).toBe('Canceling');
    expect(document.querySelector('[data-test="drain-modal-retry"]')).toBeNull();
  });

  it('shows how a drain ended, not how an older one did', async () => {
    const older = drainJob('succeeded');
    const newer = { ...drainJob('running'), id: 'drain-new' };
    serveDrains([newer, older]);
    await showModal();
    expect(drainStatus()).toBe('Running');

    await changeDrains({ ...newer, status: 'failed' }, older);

    expect(drainStatus()).toBe('Failed');
    expect(document.querySelector('[data-test="drain-modal-retry"]')).not.toBeNull();
  });

  it('keeps the progress of a running drain current', async () => {
    const plan = { id: 'event-1', timestamp: 1, kind: 'info', phase: 'plan' } as const;
    keepDrains({ ...drainJob('running'), events: [{ ...plan, message: 'Evicting 2 pods' }] });
    vi.useFakeTimers({ shouldAdvanceTime: true });
    await showModal();
    expect(control('[data-test="drain-progress-summary"]').textContent).toContain('0 of 2');

    keepDrains({
      ...drainJob('running'),
      events: [
        { ...plan, message: 'Evicting 2 pods' },
        { ...plan, id: 'event-2', kind: 'pod', phase: 'evicted', podNamespace: 'a', podName: 'b' },
      ],
    });
    await act(async () => vi.advanceTimersByTimeAsync(5_000));
    await app.settle();

    expect(control('[data-test="drain-progress-summary"]').textContent).toContain('1 of 2');
  });

  it('offers a drain only once it is known that none runs', async () => {
    const release = app.backend.hold('ListNodeDrains');
    await showModal();
    expect(startButton()?.disabled).toBe(true);

    await act(async () => release());
    await app.settle();

    expect(startButton()?.disabled).toBe(false);
  });

  it('offers a drain when it cannot be known whether one runs, and says so once', async () => {
    app.backend.answer('ListNodeDrains', () => {
      throw new Error('no answer');
    });
    await showModal();
    await act(async () => app.events.emit('runtime-operations:list', []));
    await app.settle();

    expect(startButton()?.disabled).toBe(false);
    expect(app.errors.take((record) => record.context?.source === 'node-drains-read')).toHaveLength(
      1
    );
  });

  it('is not misled by an older answer that comes late', async () => {
    keepDrains(drainJob('running'));
    const release = app.backend.hold('ListNodeDrains');
    await showModal();
    await changeDrains(drainJob('succeeded'));
    expect(drainStatus()).toBe('Completed');

    await act(async () => release());
    await app.settle();

    expect(drainStatus()).toBe('Completed');
  });

  it('asks for progress again only after the last answer, and not while its window is hidden', async () => {
    keepDrains(drainJob('running'));
    vi.useFakeTimers({ shouldAdvanceTime: true });
    await showModal();
    const readsIn = async (ms: number) => {
      const before = app.backend.calls('ListNodeDrains').length;
      await act(async () => vi.advanceTimersByTimeAsync(ms));
      return app.backend.calls('ListNodeDrains').length - before;
    };
    const hidden = vi.spyOn(document, 'hidden', 'get').mockReturnValue(true);
    expect(await readsIn(20_000)).toBe(0);
    hidden.mockRestore();
    expect(await readsIn(5_000)).toBe(1);

    const release = app.backend.hold('ListNodeDrains');
    expect(await readsIn(20_000)).toBe(1);
    await act(async () => release());
    await app.settle();
    expect(await readsIn(5_000)).toBe(1);
  });

  it('shows the running drain that another window started just before', async () => {
    app.backend.answer('RunObjectAction', () => {
      keepDrains(drainJob('running'));
      throw new Error('drain already running for node node-a');
    });
    await showModal();

    await clickControl('[data-test="drain-modal-start"]');

    expect(drainStatus()).toBe('Running');
    expect(app.errors.take((record) => record.context?.source === 'drain-modal')).toHaveLength(1);
  });

  // Pods would be evicted on where the drain began, whatever this account may do now.
  it('cancels a running drain without the permission to start one', async () => {
    serveDrains([drainJob('running')]);
    app.backend.answer('CancelDrainNodeJob', () => undefined);
    const denied = { allowed: false, pending: false } as never;
    await showModal({
      permissions: { nodeMutation: denied, podEvictionCreate: denied, podDelete: denied },
    });

    await clickControl('[data-maintenance-action="cancel-drain"]');

    expect(app.backend.calls('CancelDrainNodeJob')).toEqual([[dev.clusterId, 'drain-1']]);
  });
});
