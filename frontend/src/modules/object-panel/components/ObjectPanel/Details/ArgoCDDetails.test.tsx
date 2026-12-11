/**
 * frontend/src/modules/object-panel/components/ObjectPanel/Details/ArgoCDDetails.test.tsx
 *
 * An Argo CD object keeps everything in the Details tab: the Overview's status and rows, then its
 * own sections (Sync, Sources, Managed Resources), with no tab of its own. Rendered inside the real app shell and object panel; only the backend boundary
 * is faked (test-utils/appState).
 */

import { act } from 'react';
import { beforeEach, describe, expect, it } from 'vitest';
import type { CustomResourceDetails } from '@/core/refresh/types';
import {
  installAppStateHarness,
  type MountedApp,
  type TestCluster,
} from '@/test-utils/appState/harness';
import { requireValue } from '@/test-utils/requireValue';

const app = installAppStateHarness();
let dev: TestCluster;
let view: MountedApp;

const identity = {
  group: 'argoproj.io',
  version: 'v1alpha1',
  kind: 'Application',
  namespace: 'argocd',
  name: 'shop',
};

const managed = (kind: string, name: string, sync: string) => ({
  resource: {
    display: {
      clusterId: dev.clusterId,
      group: 'apps',
      version: 'v1',
      kind,
      namespace: 'store',
      name,
    },
  },
  sync,
  syncPresentation: sync === 'Synced' ? 'ready' : 'warning',
});

const details = (): CustomResourceDetails => ({
  ref: { clusterId: dev.clusterId, ...identity },
  resourceFamily: 'argocd',
  kind: 'Application',
  name: 'shop',
  status: 'Healthy',
  statusState: 'Healthy',
  statusPresentation: 'ready',
  argoCD: {
    application: {
      spec: {
        project: 'production',
        destination: { server: 'https://kubernetes.default.svc', namespace: 'store' },
        source: {
          repoURL: 'https://git.example.com/shop.git',
          path: 'deploy',
          targetRevision: 'main',
        },
        syncPolicy: { syncOptions: ['CreateNamespace=true'] },
      },
      health: 'Healthy',
      healthPresentation: 'ready',
      sync: 'OutOfSync',
      syncPresentation: 'warning',
      revisions: ['abc123'],
      resources: [
        managed('Deployment', 'web', 'OutOfSync'),
        managed('Deployment', 'api', 'Synced'),
        managed('StatefulSet', 'db', 'Synced'),
      ],
      operation: {
        phase: 'Succeeded',
        phasePresentation: 'ready',
        startedAt: '2026-12-03T11:59:50Z',
        finishedAt: '2026-12-03T12:00:00Z',
        automated: true,
      },
    },
  },
});

const openApplication = async () => {
  const object = app.servePanel(dev, identity, {
    detailType: 'customresource',
    details: details(),
  } as never);
  view = await app.mountApp();
  await act(async () => {
    view.owners().objectPanel.openWithObject(object.ref);
  });
  await app.settle();
};

const body = () =>
  requireValue(
    view.container.querySelector<HTMLElement>('.object-panel-body'),
    'expected the panel'
  );
const sectionTitles = () =>
  [...body().querySelectorAll('section[aria-label]')].map((section) =>
    section.getAttribute('aria-label')
  );
const rowValue = (label: string) =>
  [...body().querySelectorAll('.overview-item')]
    .find((item) => item.querySelector('.overview-label')?.textContent === label)
    ?.querySelector('.overview-value')?.textContent;

const tabLabels = () =>
  [...body().querySelectorAll<HTMLElement>('[role="tab"]')].map((tab) => tab.textContent);

beforeEach(() => {
  dev = app.cluster({ name: 'dev', context: 'alpha' });
  app.namespaces(dev, ['argocd', 'store']);
  app.startScreen(dev);
});

describe('an Argo CD Application in the object panel', () => {
  it('shows its status, rows and sections in Details, with no Argo CD tab', async () => {
    await openApplication();

    expect(rowValue('Status')).toBe('OutOfSync');
    expect(body().querySelector('fieldset[aria-label="Last Sync"]')?.textContent).toContain(
      'Automated'
    );
    expect(rowValue('Project')).toBe('production');
    // The Managed Resources section lists them, so the Overview has no count row.
    expect(rowValue('Managed Resources')).toBeUndefined();
    expect(sectionTitles()).toEqual(['Sync', 'Sources', 'Managed Resources']);
    expect(tabLabels()).not.toContain('Argo CD');
  });
});
