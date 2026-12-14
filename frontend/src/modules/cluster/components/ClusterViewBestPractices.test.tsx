/**
 * frontend/src/modules/cluster/components/ClusterViewBestPractices.test.tsx
 *
 * The cluster Best Practices view: it sits right after Attention in the
 * sidebar with no count badge, lists the visible cluster's findings from the
 * backend query (worst check first), opens an object's row to show each check
 * it fails as a card (where it fails, why and how to fix it), opens a
 * finding's object with complete identity from its Name link,
 * ignores a check for the object, the cluster, or every cluster through the
 * ignore store it shares with Attention, reports an ignore or restore the
 * backend rejects, and lists and restores only its own rules from the
 * ignored-findings dialog. Runs in the full app, navigated
 * through the sidebar, over a faked backend (test-utils/appState).
 */

import { BEST_PRACTICE_CHECKS } from '@shared/bestPractices/bestPracticeChecks.generated';
import { act } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { eventBus } from '@/core/events';
import type {
  AttentionIgnoreRules,
  BestPracticeFinding,
  ClusterBestPracticesSnapshot,
} from '@/core/refresh/types';
import {
  installAppStateHarness,
  type MountedApp,
  type ObjectIdentity,
  type TestCluster,
} from '@/test-utils/appState/harness';
import { statusResponse } from '@/test-utils/appState/transport';
import { makeErrorStatus } from '@/test-utils/errorStatusFixtures';
import { requireValue } from '@/test-utils/requireValue';

const app = installAppStateHarness();
let dev: TestCluster;
let view: MountedApp;

const agent: ObjectIdentity = {
  group: 'apps',
  version: 'v1',
  kind: 'DaemonSet',
  namespace: 'kube-system',
  name: 'node-agent',
};

const agentRef = () => ({
  ...agent,
  clusterId: dev.clusterId,
  resource: 'daemonsets',
  uid: 'uid-node-agent',
});

/** A finding as backend/refresh/snapshot/cluster_best_practices.go projects it. */
const finding = (overrides: Partial<BestPracticeFinding> = {}): BestPracticeFinding => ({
  ref: agentRef(),
  causes: [
    {
      type: 'best-practice-privileged',
      category: 'security',
      label: 'Runs privileged',
      message: 'container "agent" must not set securityContext.privileged=true',
    },
    {
      type: 'best-practice-no-memory-limit',
      category: 'resources',
      label: 'No memory limit',
      message: 'container "agent"',
    },
  ],
  age: '12d',
  ...overrides,
});

const NO_RULES: AttentionIgnoreRules = {
  objectFindings: [],
  clusterFindingTypes: [],
  globalFindingTypes: [],
};

// The backend publishes every registry check; these are the ones the tests use.
const FINDING_TYPES = [
  { id: 'best-practice-privileged', label: 'Runs privileged' },
  { id: 'best-practice-image-tag', label: 'Image tag not pinned' },
  { id: 'best-practice-no-memory-limit', label: 'No memory limit' },
];

const serveFindings = (
  rows: BestPracticeFinding[],
  payload: Partial<ClusterBestPracticesSnapshot> = {}
) => {
  app.backend.answer('GetClusterFindingIgnores', () => ({
    clusterId: dev.clusterId,
    ignoreRules: payload.ignoreRules ?? NO_RULES,
    findingTypes: payload.findingTypes ?? FINDING_TYPES,
  }));
  return app.serveTable(dev, 'cluster-best-practices', {
    rows,
    ignoreRules: NO_RULES,
    findingTypes: FINDING_TYPES,
    ...payload,
  });
};

const start = async () => {
  view = await app.mountApp();
  await view.goTo({ clusterView: 'best-practices' });
};

const lastQuery = () => {
  const scope = requireValue(
    app.snapshots
      .reads('cluster-best-practices')
      .filter((read) => read.scope.includes('?'))
      .slice(-1)[0],
    'expected a Best Practices query'
  ).scope;
  return { scope, params: new URLSearchParams(scope.slice(scope.indexOf('?') + 1)) };
};

/** The Best Practices domain rings its clock; the view re-queries after the stream's coalescing window. */
const ringFindings = async (version: string) => {
  const subscription = requireValue(
    app.streams.active().find((key) => key.startsWith('cluster-best-practices ')),
    'expected the Best Practices stream'
  );
  await act(async () => {
    app.streams.ring(
      'cluster-best-practices',
      subscription.slice(subscription.indexOf(' ') + 1),
      'object',
      version
    );
    // Signals apply after the stream's coalescing window (resourceStreamManager.ts UPDATE_COALESCE_MS).
    await vi.advanceTimersByTimeAsync(500);
  });
  await app.settle();
};

const cardsOf = (name: string) =>
  view.container.querySelector(`[aria-label="Best practice checks for ${name}"]`);

const tableRows = () => Array.from(view.container.querySelectorAll<HTMLElement>('.gridtable-row'));
const cellOf = (row: HTMLElement, column: string) =>
  requireValue(
    row.querySelector<HTMLElement>(`.grid-cell[data-column="${column}"]`),
    `expected the ${column} cell`
  );

const click = async (element: Element | null | undefined, what: string) => {
  const target = requireValue(element as HTMLElement | null | undefined, `expected ${what}`);
  await act(async () => target.click());
  await app.settle();
};

const menuItems = () =>
  Array.from(document.body.querySelectorAll<HTMLElement>('[role="menu"] .context-menu-item'));
const menuLabel = (item: HTMLElement) =>
  item.querySelector('.context-menu-label')?.textContent?.trim();

const openRowMenu = async () => {
  await act(async () => {
    cellOf(requireValue(tableRows()[0], 'expected a finding'), 'name').dispatchEvent(
      new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: 10, clientY: 10 })
    );
  });
  await app.settle();
  return menuItems().map(menuLabel);
};

const buttonNamed = (label: string, within: ParentNode = document.body) =>
  Array.from(within.querySelectorAll<HTMLButtonElement>('button')).find(
    (button) => button.textContent?.trim() === label
  );

const ignoredDialog = () => document.body.querySelector<HTMLElement>('.attention-ignored-modal');

afterEach(() => {
  vi.useRealTimers();
});

beforeEach(() => {
  dev = app.cluster({ name: 'dev', context: 'alpha' });
  app.namespaces(dev, ['kube-system']);
  app.startScreen(dev);
});

describe('ClusterViewBestPractices', () => {
  it('can restore a persisted rule when the table is forbidden and stays open through revalidation', async () => {
    app.snapshots.respond(({ domain }) =>
      domain === 'cluster-best-practices' ? statusResponse(makeErrorStatus('Forbidden')) : undefined
    );
    app.backend.answer('GetClusterFindingIgnores', () => ({
      clusterId: dev.clusterId,
      findingTypes: FINDING_TYPES,
      ignoreRules: { ...NO_RULES, clusterFindingTypes: ['best-practice-image-tag'] },
    }));
    app.backend.answer('RestoreClusterAttentionFindingType', () => NO_RULES);
    await start();
    app.errors.take((error) => error.context?.domain === 'cluster-best-practices');
    await click(
      view.container.querySelector('[aria-label="Manage ignored findings"]'),
      'ignored findings'
    );
    const dialog = requireValue(
      ignoredDialog(),
      'expected the ignored-findings dialog even without a page'
    );
    expect(app.backend.calls('GetClusterFindingIgnores')).toEqual([
      [dev.clusterId, 'cluster-best-practices'],
    ]);
    await act(async () => {
      eventBus.emit('cluster:permissions-changed', { clusterId: dev.clusterId });
    });
    await app.settle();
    app.errors.take((error) => error.context?.domain === 'cluster-best-practices');
    expect(ignoredDialog()).toBe(dialog);
    await click(buttonNamed('Restore', dialog), 'restore ignored rule');
    expect(app.backend.calls('RestoreClusterAttentionFindingType')).toEqual([
      [dev.clusterId, 'best-practice-image-tag'],
    ]);
  });

  it('closing while preferences load prevents a late result from reopening the dialog', async () => {
    serveFindings([]);
    const release = app.backend.hold('GetClusterFindingIgnores');
    await start();
    await click(
      view.container.querySelector('[aria-label="Manage ignored findings"]'),
      'ignored findings'
    );
    const dialog = requireValue(ignoredDialog(), 'expected the dialog while loading');
    expect(dialog.querySelector('output')?.textContent).toContain('Loading ignored findings');
    await click(buttonNamed('Close', dialog), 'close ignored findings');
    await act(async () => release());
    await app.settle();
    expect(ignoredDialog()).toBeNull();
  });

  it('rejects preferences for a different cluster and retries the selected cluster', async () => {
    serveFindings([]);
    const rules = { ...NO_RULES, clusterFindingTypes: ['best-practice-image-tag'] };
    let clusterId = 'other';
    app.backend.answer('GetClusterFindingIgnores', () => ({
      clusterId,
      findingTypes: FINDING_TYPES,
      ignoreRules: rules,
    }));
    await start();
    await click(
      view.container.querySelector('[aria-label="Manage ignored findings"]'),
      'ignored findings'
    );
    const dialog = requireValue(ignoredDialog(), 'expected the dialog');
    expect(dialog.querySelector('[role="alert"]')).not.toBeNull();
    expect(buttonNamed('Restore', dialog)).toBeUndefined();
    app.errors.take((error) => error.context?.action === 'loadFindingIgnores');
    clusterId = dev.clusterId;
    await click(buttonNamed('Retry', dialog), 'retry settings');
    expect(buttonNamed('Restore', dialog)).toBeDefined();
  });

  it('scope revalidation cannot dismiss or reopen the dialog after the user closes it', async () => {
    serveFindings([finding()]);
    await start();
    await click(
      view.container.querySelector('[aria-label="Manage ignored findings"]'),
      'ignored findings'
    );
    const dialog = requireValue(ignoredDialog(), 'expected the ignored-findings dialog');
    await act(async () => {
      eventBus.emit('cluster:scope-changed', { clusterId: dev.clusterId });
    });
    await app.settle();
    expect(ignoredDialog()).toBe(dialog);
    await click(buttonNamed('Close', dialog), 'close ignored findings');
    expect(ignoredDialog()).toBeNull();
  });

  it('only offers row and restore actions for references owned by the queried cluster', async () => {
    const invalid = ['', 'other-cluster'].map((clusterId) => ({
      ...agentRef(),
      clusterId,
      name: clusterId || 'unknown',
    }));
    serveFindings([finding(), ...invalid.map((ref) => finding({ ref }))], {
      ignoreRules: {
        ...NO_RULES,
        objectFindings: [...invalid, agentRef()].map((ref) => ({
          ref,
          findingType: 'best-practice-image-tag',
        })),
      },
    });
    app.backend.answer('RestoreClusterAttentionObjectFinding', () => NO_RULES);
    await start();

    expect(tableRows().map((row) => cellOf(row, 'name').textContent)).toEqual([agent.name]);
    await click(
      view.container.querySelector('[aria-label="Manage ignored findings"]'),
      'ignored findings'
    );
    const dialog = requireValue(ignoredDialog(), 'expected ignored findings');
    expect(dialog.querySelectorAll('li')).toHaveLength(1);
    await click(buttonNamed('Restore', dialog), 'Restore');
    expect(app.backend.calls('RestoreClusterAttentionObjectFinding')).toEqual([
      [dev.clusterId, agentRef(), 'best-practice-image-tag'],
    ]);
  });

  it('sits right after Attention in the sidebar, with no count badge', async () => {
    serveFindings([finding()]);
    await start();

    const views = Array.from(
      view.container.querySelectorAll<HTMLElement>('[data-sidebar-target-view]')
    );
    const ids = views.map((item) => item.dataset.sidebarTargetView);
    expect(ids.indexOf('best-practices')).toBe(ids.indexOf('attention') + 1);
    const entry = requireValue(
      views.find((candidate) => candidate.dataset.sidebarTargetView === 'best-practices'),
      'expected the Best Practices entry'
    );
    expect(entry.getAttribute('aria-current')).toBe('page');
    expect(entry.querySelector('.status-chip')).toBeNull();
  });

  it('lists the visible cluster’s findings from its query, worst check first', async () => {
    serveFindings([finding()]);
    await start();

    expect(tableRows().map((row) => row.textContent)).toEqual([
      expect.stringContaining('node-agent'),
    ]);
    const { scope, params } = lastQuery();
    expect(scope.startsWith(`${dev.clusterId}|`)).toBe(true);
    expect(params.get('sort')).toBe('check');
    expect(params.get('sortDirection')).toBe('asc');
  });

  it('opens an object’s row to show each check it fails, where, and how to fix it', async () => {
    serveFindings([finding()]);
    await start();
    const row = requireValue(tableRows()[0], 'expected a finding');
    expect(cellOf(row, 'check').textContent).toBe('Runs privileged · No memory limit');

    await click(
      cellOf(row, 'checkCount').querySelector('[aria-label="Show 2 checks for node-agent"]'),
      'the checks toggle'
    );

    const detail = requireValue(
      view.container.querySelector<HTMLElement>(
        '[aria-label="Best practice checks for node-agent"]'
      ),
      'expected the row’s checks'
    );
    const cards = Array.from(detail.querySelectorAll<HTMLElement>('.best-practice-card'));
    expect(cards.map((card) => card.querySelector('.overview-card-title')?.textContent)).toEqual([
      'Runs privileged',
      'No memory limit',
    ]);
    // Where it fails shows on the closed card, without the object's name: the
    // row already names it.
    expect(cards[0]?.querySelector('.best-practice-card__cause')?.textContent).toBe(
      'container "agent" must not set securityContext.privileged=true'
    );
    const guidance = requireValue(BEST_PRACTICE_CHECKS['best-practice-privileged'], 'guidance');
    await click(cards[0]?.querySelector('button[aria-expanded]'), 'the Runs privileged card');
    expect(cards[0]?.textContent).toContain(guidance.why);

    await click(
      cellOf(row, 'checkCount').querySelector('[aria-label="Hide 2 checks for node-agent"]'),
      'the checks toggle'
    );

    expect(
      view.container.querySelector('[aria-label="Best practice checks for node-agent"]')
    ).toBeNull();
  });

  it('closes an object’s checks when its row leaves the table', async () => {
    vi.useFakeTimers();
    const stopServing = serveFindings([finding()]);
    await start();
    await click(
      cellOf(requireValue(tableRows()[0], 'expected a finding'), 'checkCount').querySelector(
        '[aria-label="Show 2 checks for node-agent"]'
      ),
      'the checks toggle'
    );
    expect(cardsOf('node-agent')).not.toBeNull();

    // node-agent is fixed: it no longer fails a check.
    stopServing();
    const stopServingNone = serveFindings([]);
    await ringFindings('2');
    expect(tableRows()).toEqual([]);

    // Should it fail again, it returns with its checks closed.
    stopServingNone();
    serveFindings([finding()]);
    await ringFindings('3');
    expect(tableRows()).toHaveLength(1);
    expect(cardsOf('node-agent')).toBeNull();
  });

  it('opens the finding’s object with complete identity from its Name link', async () => {
    app.servePanel(dev, agent);
    serveFindings([finding()]);
    await start();

    await click(cellOf(tableRows()[0] as HTMLElement, 'name').querySelector('button'), 'Name link');

    expect(view.openPanels()).toEqual([
      { ...agent, clusterId: dev.clusterId, clusterName: dev.clusterName },
    ]);
  });

  it('ignores a check for the object, the cluster, or every cluster', async () => {
    const answer = () => NO_RULES;
    app.backend.answer('IgnoreClusterAttentionObjectFinding', answer);
    app.backend.answer('IgnoreClusterAttentionFindingType', answer);
    app.backend.answer('IgnoreGlobalAttentionFindingType', answer);
    serveFindings([finding()]);
    await start();

    const labels = [
      'Ignore "Runs privileged" for this object only',
      'Ignore "Runs privileged" in this cluster',
      'Ignore "Runs privileged" in all clusters',
    ];
    expect(await openRowMenu()).toEqual(
      expect.arrayContaining([...labels, 'Ignore "No memory limit" in this cluster'])
    );
    for (const label of labels) {
      await openRowMenu();
      await click(
        menuItems().find((item) => menuLabel(item) === label),
        label
      );
    }

    expect(app.backend.calls('IgnoreClusterAttentionObjectFinding')).toEqual([
      [dev.clusterId, agentRef(), 'best-practice-privileged'],
    ]);
    expect(app.backend.calls('IgnoreClusterAttentionFindingType')).toEqual([
      [dev.clusterId, 'best-practice-privileged'],
    ]);
    expect(app.backend.calls('IgnoreGlobalAttentionFindingType')).toEqual([
      [dev.clusterId, 'best-practice-privileged'],
    ]);
  });

  it('reports an ignore or restore the backend rejects, and keeps the rule listed', async () => {
    const reject = () => {
      throw new Error('ignore store unavailable');
    };
    app.backend.answer('IgnoreClusterAttentionFindingType', reject);
    app.backend.answer('RestoreClusterAttentionFindingType', reject);
    const rules: AttentionIgnoreRules = {
      ...NO_RULES,
      clusterFindingTypes: ['best-practice-image-tag'],
    };
    serveFindings([finding()], { ignoreRules: rules });
    await start();

    await openRowMenu();
    const ignore = 'Ignore "Runs privileged" in this cluster';
    await click(
      menuItems().find((item) => menuLabel(item) === ignore),
      ignore
    );
    await click(
      view.container.querySelector('[aria-label="Manage ignored findings"]'),
      'the Manage ignored findings action'
    );
    const dialog = requireValue(ignoredDialog(), 'expected the ignored-findings dialog');
    await click(buttonNamed('Restore', dialog), 'Restore Image tag not pinned');

    const actions = app.errors.take(() => true).map((record) => record.context?.action);
    expect(actions).toEqual(['ignoreBestPracticeFindingType', 'restoreBestPracticeFindingType']);
    expect(Array.from(dialog.querySelectorAll('li')).map((li) => li.textContent)).toEqual([
      expect.stringContaining('Image tag not pinned'),
    ]);
  });

  it('lists and restores only its own rules in the ignored-findings dialog', async () => {
    // backend/refresh/snapshot/finding_ignore_targets.go: one store holds both views' rules.
    const rules: AttentionIgnoreRules = {
      objectFindings: [{ ref: agentRef(), findingType: 'best-practice-privileged' }],
      clusterFindingTypes: ['replica-mismatch', 'best-practice-image-tag'],
      globalFindingTypes: ['best-practice-no-memory-limit'],
    };
    const remaining = { ...rules };
    app.backend.answer('RestoreClusterAttentionObjectFinding', () => {
      remaining.objectFindings = [];
      return { ...remaining };
    });
    app.backend.answer('RestoreClusterAttentionFindingType', () => {
      remaining.clusterFindingTypes = ['replica-mismatch'];
      return { ...remaining };
    });
    app.backend.answer('RestoreGlobalAttentionFindingType', () => {
      remaining.globalFindingTypes = [];
      return { ...remaining };
    });
    serveFindings([], { ignoreRules: rules });
    await start();

    await click(
      view.container.querySelector('[aria-label="Manage ignored findings"]'),
      'the Manage ignored findings action'
    );
    const dialog = requireValue(ignoredDialog(), 'expected the ignored-findings dialog');
    const items = () => Array.from(dialog.querySelectorAll('li')).map((li) => li.textContent);
    expect(items()).toEqual([
      expect.stringContaining('Runs privileged'),
      expect.stringContaining('Image tag not pinned'),
      expect.stringContaining('No memory limit'),
    ]);
    for (const rule of ['Runs privileged', 'Image tag not pinned', 'No memory limit']) {
      const item = requireValue(
        Array.from(dialog.querySelectorAll('li')).find((li) => li.textContent?.includes(rule)),
        `expected the ${rule} rule`
      );
      await click(buttonNamed('Restore', item), `Restore ${rule}`);
    }

    expect(app.backend.calls('RestoreClusterAttentionObjectFinding')).toEqual([
      [dev.clusterId, agentRef(), 'best-practice-privileged'],
    ]);
    expect(app.backend.calls('RestoreClusterAttentionFindingType')).toEqual([
      [dev.clusterId, 'best-practice-image-tag'],
    ]);
    expect(app.backend.calls('RestoreGlobalAttentionFindingType')).toEqual([
      [dev.clusterId, 'best-practice-no-memory-limit'],
    ]);
    expect(items()).toEqual([]);
  });
});
