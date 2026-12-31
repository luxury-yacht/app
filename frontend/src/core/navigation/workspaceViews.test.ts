import { describe, expect, it } from 'vitest';
import { type ClusterRoute, resolveNavigationWorkspace, WorkspaceViews } from './workspaceViews';

const clusterA: ClusterRoute = {
  clusterId: 'cluster-a',
  sidebar: null,
  navigation: {
    viewType: 'cluster',
    previousView: 'overview',
    activeNamespaceView: 'workloads',
    activeClusterView: 'browse',
  },
};

describe('cross-cluster navigation', () => {
  it('prepares only the requested cluster while preserving its other tab state', () => {
    const views = new WorkspaceViews();
    views.restoreTab(clusterA);
    views.restoreTab({
      clusterId: 'cluster-b',
      sidebar: null,
      navigation: {
        viewType: 'namespace',
        previousView: 'overview',
        activeNamespaceView: 'network',
        activeClusterView: 'nodes',
      },
    });
    views.prepareTarget('cluster-b', { viewType: 'cluster', activeClusterView: 'storage' });
    expect(views.getNavigation('cluster-a')).toEqual(clusterA.navigation);
    expect(views.getNavigation('cluster-b')).toEqual({
      viewType: 'cluster',
      previousView: 'namespace',
      activeNamespaceView: 'network',
      activeClusterView: 'storage',
    });
  });
  it('prepares a namespace destination without changing another cluster', () => {
    const views = new WorkspaceViews();
    views.restoreTab(clusterA);
    views.prepareTarget('cluster-b', { viewType: 'namespace', activeNamespaceView: 'browse' });
    expect(views.getNavigation('cluster-a')).toEqual(clusterA.navigation);
    expect(views.getNavigation('cluster-b')).toEqual({
      viewType: 'namespace',
      previousView: 'overview',
      activeNamespaceView: 'browse',
      activeClusterView: null,
    });
  });
});

describe('resolveNavigationWorkspace', () => {
  it('keeps Global active while multiple clusters remain open', () => {
    expect(resolveNavigationWorkspace('global', 3)).toBe('global');
    expect(resolveNavigationWorkspace('global', 2)).toBe('global');
  });

  it('falls back to the cluster workspace when Global is no longer available', () => {
    expect(resolveNavigationWorkspace('global', 1)).toBe('cluster');
    expect(resolveNavigationWorkspace('global', 0)).toBe('cluster');
    expect(resolveNavigationWorkspace('cluster', 2)).toBe('cluster');
  });
});

it('imports only route metadata from a transfer and keeps prior revisions unchanged', () => {
  const views = new WorkspaceViews();
  const incoming = {
    ...clusterA,
    tables: { filter: 'private' },
    navigation: { ...clusterA.navigation, draft: 'private' },
  };
  views.restoreTab(incoming);
  const earlier = views.getSnapshot();
  const view = earlier.clusters.get(clusterA.clusterId);
  expect(view).toEqual({
    navigation: clusterA.navigation,
    sidebar: { type: 'overview', value: 'overview' },
  });
  views.selectNamespace(clusterA.clusterId, 'blue');
  expect(views.getSnapshot().clusters.get(clusterA.clusterId)?.namespace).toBe('blue');
  expect(earlier.clusters.get(clusterA.clusterId)?.namespace).toBeUndefined();
});
