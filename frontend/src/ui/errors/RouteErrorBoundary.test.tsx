import { act } from 'react';
import { expect, it } from 'vitest';
import { useViewState } from '@/core/contexts/ViewStateContext';
import { installAppStateHarness } from '@/test-utils/appState/harness';
import { requireValue } from '@/test-utils/requireValue';
import { RouteErrorBoundary } from './RouteErrorBoundary';

const app = installAppStateHarness();

it('leaves the failed route for Overview and checkpoints recovery for the active cluster', async () => {
  const alpha = app.cluster({ name: 'dev', context: 'alpha' });
  const beta = app.cluster({ name: 'dev', context: 'beta' });
  app.namespaces(alpha, ['one']);
  app.namespaces(beta, ['two']);
  const crash = new Error('namespace rendering failed');
  function Page() {
    if (useViewState().viewType === 'namespace') {
      throw crash;
    }
    return null;
  }
  const view = await app.render(
    <RouteErrorBoundary routeName="namespace">
      <Page />
    </RouteErrorBoundary>
  );
  await act(async () => view.owners().viewState?.onClusterObjectsClick());
  await view.selectCluster(beta);
  await act(async () => view.owners().viewState?.onNamespaceSelect('two'));
  await app.settle();
  expect(app.errors.take((r) => r.error === crash).length).toBeGreaterThan(0);
  const home = requireValue(
    Array.from(view.container.querySelectorAll<HTMLElement>('a,button')).find(
      (el) => el.textContent === 'Go to Home'
    ),
    'recovery action'
  );
  await act(async () => home.click());
  await app.settle();
  expect(view.owners().viewState?.viewType).toBe('overview');
  expect(view.owners().kubeconfig.selectedClusterId).toBe(beta.clusterId);
  expect(view.container.contains(home)).toBe(false);
  const checkpoints = app.backend
    .calls('ApplyWorkspaceCommand')
    .flatMap(([, edit]) => edit.views ?? []);
  expect(checkpoints[checkpoints.length - 1]?.clusters?.map((c) => c.clusterId)).toEqual([
    alpha.clusterId,
  ]);
  await view.selectCluster(alpha);
  expect(view.owners().viewState?.viewType).toBe('cluster');
});
