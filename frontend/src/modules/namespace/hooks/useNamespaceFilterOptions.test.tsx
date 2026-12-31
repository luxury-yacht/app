import { ALL_NAMESPACES_SCOPE } from '@modules/namespace/constants';
import { describe, expect, it } from 'vitest';
import { installAppStateHarness } from '@/test-utils/appState/harness';
import { useNamespaceFilterOptions } from './useNamespaceFilterOptions';

const app = installAppStateHarness();

async function filterOptions(namespaces: string[], scope: string, fallback: string[]) {
  const cluster = app.cluster({ name: 'dev', context: 'team' });
  app.namespaces(cluster, namespaces);
  let options: string[] = [];
  function Probe() {
    options = useNamespaceFilterOptions(scope, fallback);
    return null;
  }
  const view = await app.render(null);
  await view.show(<Probe />);
  return options;
}

describe('useNamespaceFilterOptions', () => {
  it('prefers explicit namespace metadata in All Namespaces views', async () => {
    const options = await filterOptions(['team-b', 'team-a'], ALL_NAMESPACES_SCOPE, [
      'fallback-z',
      'fallback-a',
    ]);
    expect(options).toEqual(['team-a', 'team-b']);
  });

  it('falls back to row-derived namespaces when explicit metadata is unavailable', async () => {
    const options = await filterOptions([], ALL_NAMESPACES_SCOPE, ['team-b', 'team-a', 'team-b']);
    expect(options).toEqual(['team-a', 'team-b']);
  });

  it('keeps namespace-scoped views on their local fallback list', async () => {
    const options = await filterOptions(['other'], 'team-a', ['team-a']);
    expect(options).toEqual(['team-a']);
  });
});
