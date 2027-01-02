/**
 * A paused workspace still refreshes on demand. The result of that read
 * belongs in the open tab even after Refresh Now finishes.
 */
import { act } from 'react';
import { expect, it } from 'vitest';
import { requestContextRefresh } from '@/core/data-access';
import { installAppStateHarness } from '@/test-utils/appState/harness';
import { makeErrorStatus } from '@/test-utils/errorStatusFixtures';
import { requireValue } from '@/test-utils/requireValue';

const app = installAppStateHarness();

it.each([
  ['Details', 'object-details', 'detailScope'],
  ['Map', 'object-map', 'mapScope'],
  ['Manifest', 'object-helm-manifest', 'helmScope'],
  ['Values', 'object-helm-values', 'helmScope'],
  ['Events', 'object-events', 'eventsScope'],
  ['YAML', 'object-yaml', 'detailScope'],
] as const)('keeps a denied manual read visible in %s while paused', async (label, domain, key) => {
  const dev = app.cluster({ name: 'dev', context: 'alpha' });
  app.preferences({ autoRefreshEnabled: false });
  app.namespaces(dev, ['team-a']);
  app.startScreen(dev);
  const target =
    key === 'helmScope'
      ? { group: 'helm.sh', version: 'v3', kind: 'HelmRelease' }
      : { group: '', version: 'v1', kind: 'ConfigMap' };
  const object = app.servePanel(dev, { ...target, namespace: 'team-a', name: 'demo' });
  const scope = requireValue(object.scopes[key], 'expected object tab scope');
  app.snapshots.fail(domain, scope, makeErrorStatus('Forbidden', 'read denied'));
  const view = await app.mountApp();
  await act(async () => {
    view.owners().objectPanel.openWithObject(object.ref);
  });
  await app.settle();
  const panel = requireValue(view.container.querySelector('.object-panel-body'), 'open panel');
  const tab = requireValue(
    [...panel.querySelectorAll<HTMLElement>('[role="tab"]')].find(
      (element) => element.textContent?.trim() === label
    ),
    label
  );
  await act(async () => tab.click());
  await app.settle();
  expect(app.snapshots.reads(domain)).toHaveLength(0);
  await act(async () => {
    await requestContextRefresh({ reason: 'user', clusterId: dev.clusterId });
  });
  await app.settle();
  expect(app.snapshots.reads(domain).map((read) => read.scope)).toContain(scope);
  app.errors.take((record) => record.context?.domain === domain);
  expect(panel.textContent).toContain('read denied');
});
