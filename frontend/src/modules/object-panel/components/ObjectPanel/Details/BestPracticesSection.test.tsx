/**
 * frontend/src/modules/object-panel/components/ObjectPanel/Details/BestPracticesSection.test.tsx
 *
 * A pod or workload's Details tab lists the Best Practices checks it fails as
 * cards, as the Best Practices view shows them: each names the object and where
 * it fails, carries the check's severity, and opens to say why the check
 * matters and how to fix it. Below them, apart and without severity, is what
 * the object would also need to meet Restricted. A pod a workload created
 * defers to the workload's template, and kinds the view does not check have no
 * section. Rendered inside the real app shell and object panel; only the
 * backend boundary is faked (test-utils/appState).
 */

import { BEST_PRACTICE_CHECKS } from '@shared/bestPractices/bestPracticeChecks.generated';
import { act } from 'react';
import { beforeEach, describe, expect, it } from 'vitest';
import type { ObjectBestPractices } from '@/core/refresh/types';
import {
  installAppStateHarness,
  type MountedApp,
  type ObjectIdentity,
  type TestCluster,
} from '@/test-utils/appState/harness';
import { objectDetailOf } from '@/test-utils/objectDetail';
import { requireValue } from '@/test-utils/requireValue';

const app = installAppStateHarness();
let dev: TestCluster;
let view: MountedApp;

const deployment: ObjectIdentity = {
  group: 'apps',
  version: 'v1',
  kind: 'Deployment',
  namespace: 'store',
  name: 'web',
};

// As backend/refresh/snapshot/cluster_best_practices.go JoinObjectBestPractices builds it.
const failing: ObjectBestPractices = {
  findings: [
    {
      type: 'best-practice-host-namespaces',
      category: 'security',
      label: "Shares the node's namespaces",
      message: 'hostNetwork=true',
    },
    { type: 'best-practice-best-effort', category: 'resources', label: 'BestEffort', message: '' },
  ],
  restricted: [
    {
      type: 'best-practice-run-as-non-root',
      category: 'security',
      label: 'Can run as root',
      message: 'pod or container "app" must set securityContext.runAsNonRoot=true',
    },
  ],
};

const open = async (identity: ObjectIdentity, bestPractices?: ObjectBestPractices) => {
  const object = app.servePanel(dev, identity, {
    ...objectDetailOf(identity.kind.toLowerCase() as 'deployment', {
      name: identity.name,
      namespace: identity.namespace,
    }),
    ...(bestPractices ? { bestPractices } : {}),
  });
  view = await app.mountApp();
  await act(async () => {
    view.owners().objectPanel.openWithObject(object.ref);
  });
  await app.settle();
};

const section = () =>
  view.container.querySelector<HTMLElement>(
    '.object-panel-body .object-panel-section[aria-label="Best Practices"]'
  );
const cards = (within: Element | null) =>
  Array.from(within?.querySelectorAll<HTMLElement>('.best-practice-card') ?? []);
const checkLabels = (within: Element | null) =>
  cards(within).map((card) => card.querySelector('.overview-card-title')?.textContent);
const chipOf = (card: HTMLElement) =>
  card.querySelector('.status-chip')?.textContent?.toLowerCase();
const headingOf = (card: HTMLElement) =>
  requireValue(card.querySelector<HTMLButtonElement>('button[aria-expanded]'), 'card heading');

beforeEach(() => {
  dev = app.cluster({ name: 'dev', context: 'alpha' });
  app.namespaces(dev, ['store']);
  app.startScreen(dev);
  // backend/autoscaling_details.go IsWorkloadHPAManaged: the Deployment panel asks; no HPA.
  app.backend.answer('IsWorkloadHPAManaged', () => false);
});

describe('the Best Practices section', () => {
  it('lists the checks the object fails and, apart, what it would need to meet Restricted', async () => {
    await open(deployment, failing);

    const restricted =
      section()?.querySelector('[aria-label="Restricted policy requirements"]') ?? null;
    expect(checkLabels(restricted)).toEqual(['Can run as root']);
    expect(checkLabels(section())).toEqual([
      "Shares the node's namespaces",
      'BestEffort',
      'Can run as root',
    ]);
    const [hostNamespaces, bestEffort, root] = cards(section());
    // Severity comes from the backend check registry, through the generated table.
    expect(chipOf(requireValue(hostNamespaces, 'card'))).toBe(
      BEST_PRACTICE_CHECKS['best-practice-host-namespaces']?.severity
    );
    expect(chipOf(requireValue(bestEffort, 'card'))).toBe(
      BEST_PRACTICE_CHECKS['best-practice-best-effort']?.severity
    );
    // Restricted gaps are not findings, so they carry no severity.
    expect(chipOf(requireValue(root, 'card'))).toBe('restricted');
  });

  it('shows where a check fails, and opens it to show its risk and how to fix it', async () => {
    await open(deployment, failing);
    const card = requireValue(cards(section())[0], 'the host-namespaces card');
    const guidance = requireValue(
      BEST_PRACTICE_CHECKS['best-practice-host-namespaces'],
      'guidance'
    );
    const cause = () => card.querySelector('.best-practice-card__cause')?.textContent;
    // A closed card still says where it fails, without the object's name: the
    // panel already names it.
    expect(cause()).toBe('hostNetwork=true');
    expect(card.textContent).not.toContain(guidance.why);

    await act(async () => headingOf(card).click());

    expect(headingOf(card).getAttribute('aria-expanded')).toBe('true');
    expect(cause()).toBe('hostNetwork=true');
    expect(card.textContent).toContain(guidance.why);
    for (const step of guidance.fix) {
      expect(card.textContent).toContain(step);
    }
    expect(card.querySelector('pre')?.textContent).toBe(guidance.example);

    await act(async () => headingOf(card).click());

    expect(cause()).toBe('hostNetwork=true');
    expect(card.textContent).not.toContain(guidance.why);
  });

  // An object that fails nothing passes only if every check ran on it and no
  // ignore rule hid a finding; otherwise the section must not claim a pass.
  it.each([
    { name: 'every check ran', extra: {}, passes: true },
    { name: 'ignore rules hid findings', extra: { ignored: 2 }, passes: false },
    {
      name: 'a join check was skipped',
      extra: {
        issues: [
          {
            kind: 'PodDisruptionBudget',
            summary: 'Some checks skipped',
            message:
              "PodDisruptionBudgets can't be listed, so the disruption budget check is skipped.",
          },
        ],
      },
      passes: false,
    },
  ])('claims a pass only when $name', async ({ extra, passes }) => {
    await open(deployment, { findings: [], restricted: [], ...extra });

    expect(section()?.textContent?.includes('Passes every check')).toBe(passes);
    if ('ignored' in extra) {
      expect(section()?.textContent).toMatch(/2 .*ignored/i);
    }
  });

  it('defers a pod a workload created to the workload’s template', async () => {
    await open(
      { group: '', version: 'v1', kind: 'Pod', namespace: 'store', name: 'web-abc' },
      { delegated: true, findings: null, restricted: null }
    );

    expect(section()).not.toBeNull();
    expect(checkLabels(section())).toEqual([]);
  });

  it('is absent for a kind the Best Practices view does not check', async () => {
    await open(deployment);

    expect(view.container.querySelector('.object-panel-body')).not.toBeNull();
    expect(section()).toBeNull();
  });
});
