import type { types } from '@core/backend-api/models';
import { describe, expect, it } from 'vitest';
import { clusterLabels, resolveClusterMeta, selectedClusterIdsFor } from './kubeconfigSelection';

const config = (path: string, clusterId: string): types.KubeconfigInfo => ({
  name: 'config',
  path,
  context: 'default',
  clusterId,
  isDefault: false,
  isCurrentContext: false,
  invalid: false,
  invalidReason: '',
});

describe('cluster identity of a kubeconfig selection', () => {
  const prod = config('/prod/config', 'prod-id');
  const dev = config('/dev/config', 'dev-id');

  it('keeps two files with the same name and context as separate clusters', () => {
    expect(
      selectedClusterIdsFor(['/prod/config:default', '/dev/config:default'], [prod, dev])
    ).toEqual(['prod-id', 'dev-id']);
  });

  it('gives a context discovery never listed no cluster to act on', () => {
    expect(resolveClusterMeta('/dev/config:default', [prod])).toEqual({ id: '', name: 'default' });
  });
});

describe('label that tells same-named clusters apart', () => {
  it('adds the file name, or the full path when the file names match too', () => {
    const open = [
      '/prod/config:default',
      '/dev/config:default',
      '/dev/other:default',
      '/dev/other:staging',
    ];
    expect([...clusterLabels(open).values()]).toEqual([
      '/prod/config:default',
      '/dev/config:default',
      'other:default',
      'staging',
    ]);
  });
});
