/**
 * frontend/src/ui/settings/sections/KubeconfigsSection.test.tsx
 *
 * The kubeconfig folders in Settings: the folder picked in the native dialog is
 * saved as it is named on disk. Runs inside the production shell over the faked
 * backend (test-utils/appState).
 */

import { act } from 'react';
import { expect, it } from 'vitest';
import { installAppStateHarness } from '@/test-utils/appState/harness';
import { requireValue } from '@/test-utils/requireValue';
import KubeconfigsSection from './KubeconfigsSection';

const app = installAppStateHarness();

it('adds a folder whose name ends in a space, next to one that differs only in that', async () => {
  let saved: string[] = ['/kube/shared'];
  app.backend.answer('GetKubeconfigSearchPaths', () => saved);
  app.backend.answer('SetKubeconfigSearchPaths', (paths) => {
    saved = paths ?? [];
  });
  app.backend.answer('OpenKubeconfigSearchPathDialog', () => '/kube/shared ');
  const view = await app.render(null);
  await view.show(<KubeconfigsSection />);
  const add = requireValue(
    Array.from(view.container.querySelectorAll('button')).find((button) =>
      button.textContent?.includes('Add path')
    ),
    'expected the Add path button'
  );

  await act(async () => add.click());
  await app.settle();

  expect(saved).toEqual(['/kube/shared', '/kube/shared ']);
});

it('keeps a closed tab out of the workspace when Settings adds a search path', async () => {
  const a = app.cluster({ name: 'dev', context: 'alpha' });
  const b = app.cluster({ name: 'dev', context: 'beta' });
  for (const cluster of [a, b]) {
    app.namespaces(cluster, ['default']);
    app.startScreen(cluster);
  }
  app.backend.answer('GetKubeconfigSearchPaths', () => ['/kube']);
  app.backend.answer('SetKubeconfigSearchPaths', () => undefined);
  app.backend.answer('OpenKubeconfigSearchPathDialog', () => '/second');
  const view = await app.mountApp(<KubeconfigsSection />);
  await act(async () => view.owners().kubeconfig.closeKubeconfig(a.selection));
  await app.settle();
  expect(view.owners().kubeconfig.managedClusterIds).toEqual([b.clusterId]);
  const add = requireValue(
    view.container.querySelector<HTMLButtonElement>('.kubeconfig-path-add'),
    'add path'
  );
  await act(async () => add.click());
  await app.settle();
  expect(view.owners().kubeconfig.managedClusterIds).toEqual([b.clusterId]);
});
