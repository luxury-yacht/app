/**
 * frontend/src/ui/settings/sections/KubeconfigsSection.test.tsx
 *
 * The kubeconfig folders in Settings: the folder picked in the native dialog is
 * saved as it is named on disk. Runs inside the production shell over the faked
 * backend (test-utils/appState).
 */

import { act } from 'react';
import { expect, it } from 'vitest';
import { backend } from '@/core/backend-api/models';
import { installAppStateHarness } from '@/test-utils/appState/harness';
import { requireValue } from '@/test-utils/requireValue';
import KubeconfigsSection from './KubeconfigsSection';

const app = installAppStateHarness();

it('keeps folder edits made by another window while the directory picker is open', async () => {
  let paths = ['/kube'];
  app.backend.answer('GetKubeconfigs', () => ({
    kubeconfigs: [],
    state: backend.KubeconfigDiscoveryState.KubeconfigDiscoveryStateNoKubeconfigs,
    searchPaths: paths,
  }));
  app.backend.answer('SetKubeconfigSearchPath', (path, included) => {
    paths = included ? [...paths, path] : paths.filter((entry) => entry !== path);
  });
  let select!: (path: string) => void;
  app.backend.answer(
    'OpenKubeconfigSearchPathDialog',
    () =>
      new Promise<string>((resolve) => {
        select = resolve;
      })
  );
  const view = await app.render(<KubeconfigsSection />);
  const list = () =>
    Array.from(
      view.container.querySelectorAll('.kubeconfig-path-value'),
      (item) => item.textContent
    );
  expect(list()).toEqual(['/kube']);
  const add = requireValue(
    view.container.querySelector<HTMLButtonElement>('.kubeconfig-path-add'),
    'add folder'
  );
  await act(async () => add.click());
  paths = [...paths, '/peer'];
  await act(async () => app.events.emit('kubeconfig:available-changed'));
  await app.settle();
  expect(list()).toEqual(['/kube', '/peer']);
  await act(async () => select('/mine'));
  await app.settle();
  expect(paths).toEqual(['/kube', '/peer', '/mine']);
  expect(list()).toEqual(paths);
  const removePeer = requireValue(
    view.container.querySelector<HTMLButtonElement>('[aria-label="Remove kubeconfig path 2"]'),
    'remove folder'
  );
  await act(async () => removePeer.click());
  await app.settle();
  expect(list()).toEqual(['/kube', '/mine']);
});

it('adds a folder whose name ends in a space, next to one that differs only in that', async () => {
  app.backend.answer('GetKubeconfigs', () => ({
    kubeconfigs: [],
    state: backend.KubeconfigDiscoveryState.KubeconfigDiscoveryStateNoKubeconfigs,
    searchPaths: ['/kube/shared'],
  }));
  app.backend.answer('SetKubeconfigSearchPath', () => undefined);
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

  expect(app.backend.calls('SetKubeconfigSearchPath')).toEqual([['/kube/shared ', true]]);
});

it('keeps a closed tab out of the workspace when Settings adds a search path', async () => {
  const a = app.cluster({ name: 'dev', context: 'alpha' });
  const b = app.cluster({ name: 'dev', context: 'beta' });
  for (const cluster of [a, b]) {
    app.namespaces(cluster, ['default']);
    app.startScreen(cluster);
  }
  app.backend.answer('SetKubeconfigSearchPath', () => undefined);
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
