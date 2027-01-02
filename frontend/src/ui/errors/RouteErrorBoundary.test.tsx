import { useKubeconfig } from '@modules/kubernetes/config/KubeconfigContext';
import { withLazyBoundary } from '@shared/utils/react/withLazyBoundary';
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

it('isolates a failed namespace route from the same route in a healthy cluster', async () => {
  const alpha = app.cluster({ name: 'dev', context: 'alpha' });
  const beta = app.cluster({ name: 'dev', context: 'beta' });
  app.namespaces(alpha, ['one']);
  app.namespaces(beta, ['two']);
  const crash = new Error('alpha render failed');
  function Page() {
    const { viewType } = useViewState();
    const { selectedClusterId } = useKubeconfig();
    if (selectedClusterId === alpha.clusterId && viewType === 'namespace') {
      throw crash;
    }
    return <span>{viewType}</span>;
  }
  const view = await app.render(
    <RouteErrorBoundary routeName="namespace">
      <Page />
    </RouteErrorBoundary>
  );
  await view.selectCluster(beta);
  await act(async () => view.owners().viewState?.onNamespaceSelect('two'));
  await view.selectCluster(alpha);
  await act(async () => view.owners().viewState?.onNamespaceSelect('one'));
  await app.settle();
  expect(app.errors.take((r) => r.error === crash).length).toBeGreaterThan(0);
  await view.selectCluster(beta);
  expect(view.container.querySelector('.route-error-fallback')).toBeNull();
  expect(view.owners().viewState?.viewType).toBe('namespace');
  await view.selectCluster(alpha);
  await app.settle();
  expect(app.errors.take((r) => r.error === crash).length).toBeGreaterThan(0);
  await act(async () =>
    requireValue(
      view.container.querySelector<HTMLAnchorElement>('.route-error-fallback a'),
      'Go to Home'
    ).click()
  );
  await app.settle();
  expect(view.owners().viewState?.viewType).toBe('overview');
  await view.selectCluster(beta);
  expect(view.owners().viewState?.viewType).toBe('namespace');
});

it('does not carry a nested lazy view failure into the other cluster', async () => {
  const alpha = app.cluster({ name: 'dev', context: 'alpha' });
  const beta = app.cluster({ name: 'dev', context: 'beta' });
  app.namespaces(alpha, ['one']);
  app.namespaces(beta, ['two']);
  const crash = new Error('failed to render the first cluster');
  function Table() {
    const { selectedClusterId } = useKubeconfig();
    if (selectedClusterId === alpha.clusterId) {
      throw crash;
    }
    return <table aria-label="cluster resources" />;
  }
  const LazyTable = withLazyBoundary(async () => ({ default: Table }));
  const view = await app.render(
    <RouteErrorBoundary routeName="cluster">
      <LazyTable />
    </RouteErrorBoundary>
  );
  await app.settle();
  expect(app.errors.take((r) => r.error === crash).length).toBeGreaterThan(0);
  await view.selectCluster(beta);
  await app.settle();
  expect(view.container.querySelector('table[aria-label="cluster resources"]')).not.toBeNull();
});
