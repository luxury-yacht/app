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
