import type { types } from '@core/backend-api/models';
import { describe, expect, it } from 'vitest';
import {
  clusterLabels,
  kubeconfigFileName,
  kubeconfigSelectionText,
  normalizeSelections,
  resolveClusterMeta,
  selectedClusterIdsFor,
} from './kubeconfigSelection';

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

  it('finds clusters whose folder or context has a colon or ends in a space', () => {
    const configs = [
      { path: '/kube/team:a/config', context: 'dev', clusterId: 'colon' },
      { path: '/kube/team', context: 'a/config:dev', clusterId: 'reads-like-colon' },
      { path: '/kube/config', context: 'dev', clusterId: 'plain' },
      { path: '/kube/config', context: 'dev ', clusterId: 'space' },
    ];
    const selections = normalizeSelections(configs.map(kubeconfigSelectionText));
    expect(selectedClusterIdsFor(selections, configs)).toEqual([
      'colon',
      'reads-like-colon',
      'plain',
      'space',
    ]);
    expect(resolveClusterMeta(selections[0], configs).name).toBe('dev');
    expect(kubeconfigFileName(selections[0], [])).toBe('config');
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
