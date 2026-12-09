/**
 * frontend/src/ui/settings/sections/CostProviders.test.ts
 *
 * Settings shows providers grouped by cloud, but the backend keeps one list:
 * the first provider of each cloud in that list is the cloud's default, and
 * reordering one cloud's group must not move another cloud's providers.
 */

import { describe, expect, it } from 'vitest';
import { groupProvidersByCloud, reorderWithinCloud } from './CostProviders';

const providers = [
  { id: 'aws-1', cloud: 'aws' },
  { id: 'gcp-1', cloud: 'gcp' },
  { id: 'aws-2', cloud: 'aws' },
  { id: 'gcp-2', cloud: 'gcp' },
];

describe('cost provider groups', () => {
  it('groups each cloud in list order, so its first provider is the default', () => {
    const groups = groupProvidersByCloud(providers, ['aws', 'azure', 'gcp']);
    expect(groups.map(({ cloud, providers: rows }) => [cloud, rows.map(({ id }) => id)])).toEqual([
      ['aws', ['aws-1', 'aws-2']],
      ['gcp', ['gcp-1', 'gcp-2']],
    ]);
  });

  it("keeps other clouds' providers in place when one cloud is reordered", () => {
    expect(reorderWithinCloud(providers, 'aws', ['aws-2', 'aws-1'])).toEqual([
      'aws-2',
      'gcp-1',
      'aws-1',
      'gcp-2',
    ]);
  });
});
