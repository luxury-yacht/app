import { describe, expect, it } from 'vitest';
import { clusterDisplayNames, nameClustersInText } from './clusterDisplayName';

describe('clusterDisplayNames', () => {
  it('names clusters that share a display name by their kubeconfig file', () => {
    const clusters = new Map([
      ['id-1', { clusterName: 'production', kubeconfig: '/kube/east:production' }],
      ['id-2', { clusterName: 'production', kubeconfig: '/kube/west:production' }],
      ['id-3', { clusterName: 'staging', kubeconfig: '/kube/east:staging' }],
    ]);

    expect(clusterDisplayNames(clusters).get('id-1')).toBe('east:production');
    expect(clusterDisplayNames(clusters).get('id-3')).toBe('staging');
  });

  it('gives the full path when the file names match too', () => {
    const clusters = new Map([
      ['id-1', { clusterName: 'production', kubeconfig: '/a/config:production' }],
      ['id-2', { clusterName: 'production', kubeconfig: '/b/config:production' }],
    ]);

    expect(clusterDisplayNames(clusters).get('id-1')).toBe('/a/config:production');
  });
});

// Error details carry cluster IDs and refresh scopes, which nobody can recognize.
describe('nameClustersInText', () => {
  it('replaces the ID of each known cluster with its name', () => {
    const clusters = new Map([
      ['id-1', { clusterName: 'production', kubeconfig: '/kube/east:production' }],
    ]);

    expect(
      nameClustersInText('{"scope":"id-1|namespace:default","clusterId":"id-9"}', clusters)
    ).toBe('{"scope":"production|namespace:default","clusterId":"id-9"}');
  });
});
