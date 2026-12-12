/**
 * frontend/src/modules/object-panel/components/ObjectPanel/Details/ManagedBySection.test.tsx
 *
 * An object Argo CD deploys names the Application that manages it in its
 * Details tab. Rendered inside the real app shell and object panel; only the
 * backend boundary is faked (test-utils/appState).
 */

import { act } from 'react';
import { beforeEach, describe, expect, it } from 'vitest';
import type { ObjectManagerLink } from '@/core/refresh/types';
import {
  installAppStateHarness,
  type MountedApp,
  type TestCluster,
} from '@/test-utils/appState/harness';
import { objectDetailOf } from '@/test-utils/objectDetail';
import { requireValue } from '@/test-utils/requireValue';

const app = installAppStateHarness();
let dev: TestCluster;
let view: MountedApp;

const deployment = {
  group: 'apps',
  version: 'v1',
  kind: 'Deployment',
  namespace: 'store',
  name: 'web',
};
const application = () => ({
  clusterId: dev.clusterId,
  group: 'argoproj.io',
  version: 'v1alpha1',
  kind: 'Application',
  namespace: 'argocd',
  name: 'shop',
});

const openDeployment = async (managedBy?: ObjectManagerLink[]) => {
  const object = app.servePanel(dev, deployment, {
    ...objectDetailOf('deployment', { name: 'web', namespace: 'store' }),
    ...(managedBy ? { managedBy } : {}),
  });
  view = await app.mountApp();
  await act(async () => {
    view.owners().objectPanel.openWithObject(object.ref);
  });
  await app.settle();
};

const managedBySection = () =>
  Array.from(
    view.container.querySelectorAll<HTMLElement>('.object-panel-body .object-panel-section')
  ).find(
    (section) =>
      section.querySelector('.object-panel-section-title')?.textContent?.trim() === 'Managed By'
  );

beforeEach(() => {
  dev = app.cluster({ name: 'dev', context: 'alpha' });
  app.namespaces(dev, ['store', 'argocd']);
  app.startScreen(dev);
  // backend/autoscaling_details.go IsWorkloadHPAManaged: the Deployment panel asks; no HPA.
  app.backend.answer('IsWorkloadHPAManaged', () => false);
});

describe('the Managed By section', () => {
  it('opens the Argo CD Application that manages the object', async () => {
    await openDeployment([
      { manager: 'Argo CD', object: { ref: { ...application(), resource: 'applications' } } },
    ]);

    const section = requireValue(managedBySection(), 'expected the Managed By section');
    expect(section.textContent).toContain('Argo CD');
    const link = requireValue(
      section.querySelector<HTMLElement>('.object-panel-link'),
      'expected the Application link'
    );
    expect(link.textContent).toBe('shop');
    const { clusterId: _clusterId, ...applicationIdentity } = application();
    app.servePanel(dev, applicationIdentity);
    await act(async () => {
      link.click();
    });
    await app.settle();

    expect(view.openPanels()).toContainEqual(expect.objectContaining(application()));
  });

  it('names an Application it cannot confirm in this cluster without linking it', async () => {
    await openDeployment([
      {
        manager: 'Argo CD',
        object: {
          display: {
            clusterId: dev.clusterId,
            group: 'argoproj.io',
            kind: 'Application',
            namespace: 'team-a',
            name: 'shop',
          },
        },
      },
    ]);

    const section = requireValue(managedBySection(), 'expected the Managed By section');
    expect(section.textContent).toContain('shop');
    expect(section.querySelector('.object-panel-link')).toBeNull();
  });

  it('is absent for an object nothing recorded a manager on', async () => {
    await openDeployment();

    expect(view.container.querySelector('.object-panel-body')).not.toBeNull();
    expect(managedBySection()).toBeUndefined();
  });
});
