/**
 * Settings lives in the workspace window, so a detached panel window shows a
 * Settings section's name as text instead of a link it cannot follow.
 */

import { expect, it } from 'vitest';
import { installAppStateHarness } from '@/test-utils/appState/harness';
import { requireValue } from '@/test-utils/requireValue';
import { SettingsSectionLink } from './SettingsSectionLink';

const app = installAppStateHarness();

it('names the section without a link in a panel window, which has no Settings', async () => {
  const dev = app.cluster({ name: 'dev', context: 'alpha' });
  app.namespaces(dev, ['default']);
  app.panelWindow(dev);
  const view = await app.render(null);

  await view.show(
    <p>
      Add a provider in{' '}
      <SettingsSectionLink section="cost-data">Settings → Cost Data</SettingsSectionLink>.
    </p>
  );

  const message = requireValue(
    [...view.container.querySelectorAll('p')].find((paragraph) =>
      paragraph.textContent?.startsWith('Add a provider')
    ),
    'message naming the Settings section'
  );
  expect(message.textContent).toBe('Add a provider in Settings → Cost Data.');
  expect(message.querySelector('button')).toBeNull();
});
