/**
 * frontend/src/modules/object-panel/components/ObjectPanel/Details/FamilyTab.test.tsx
 *
 * An add-on family's panel tab (Argo CD) holds the family's in-depth sections, while Details
 * keeps the object's status and single-value rows. Rendered inside the real app shell and
 * object panel; only the backend boundary is faked (test-utils/appState).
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
      resourceCount: 3,
      resources: [
        managed('Deployment', 'web', 'OutOfSync'),
        managed('Deployment', 'api', 'Synced'),
        managed('StatefulSet', 'db', 'Synced'),
      ],
      history: [
        { id: 4, revisions: ['abc123'], deployedAt: '2026-12-03T12:00:00Z', automated: true },
      ],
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

const selectTab = async (label: string) => {
  const tab = requireValue(
    [...body().querySelectorAll<HTMLElement>('[role="tab"]')].find((t) => t.textContent === label),
    `expected the ${label} tab`
  );
  await act(async () => {
    tab.click();
  });
  await app.settle();
};

beforeEach(() => {
  dev = app.cluster({ name: 'dev', context: 'alpha' });
  app.namespaces(dev, ['argocd', 'store']);
  app.startScreen(dev);
});

describe('the Argo CD tab', () => {
  it('holds an Application’s sections while Details keeps its status and rows', async () => {
    await openApplication();

    expect(rowValue('Sync')).toBe('OutOfSync');
    expect(rowValue('Project')).toBe('production');
    expect(rowValue('Managed Resources')).toBe('3 · 1 out of sync');
    expect(sectionTitles()).toEqual([]);

    await selectTab('Argo CD');

    expect(sectionTitles()).toEqual([
      'Sync Policy',
      'Sources',
      'Managed Resources',
      'Sync History',
    ]);
    expect(rowValue('Project')).toBeUndefined();
  });
});
