/**
 * frontend/src/modules/object-panel/components/ObjectPanel/Details/BestPracticesSection.test.tsx
 *
 * A pod or workload's Details tab lists the Best Practices checks it fails, as
 * the Best Practices view shows them, and below them what it would also need
 * to meet Restricted. A pod a workload created defers to the workload's
 * template, and kinds the view does not check have no section. Rendered inside
 * the real app shell and object panel; only the backend boundary is faked
 * (test-utils/appState).
 */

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
      label: 'Host namespaces',
      message: 'hostNetwork=true',
    },
    { type: 'best-practice-best-effort', category: 'resources', label: 'BestEffort', message: '' },
  ],
  restricted: [
    {
      type: 'best-practice-run-as-non-root',
      category: 'security',
      label: 'Running as root',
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
const checkLabels = (within: Element | null) =>
  Array.from(within?.querySelectorAll('.best-practice-check-label') ?? []).map(
    (label) => label.textContent
  );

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

    const restricted = section()?.querySelector('[aria-label="To meet Restricted"]') ?? null;
    expect(checkLabels(restricted)).toEqual(['Running as root']);
    expect(section()?.textContent).toContain('hostNetwork=true');
    expect(checkLabels(section())).toEqual(['Host namespaces', 'BestEffort', 'Running as root']);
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
