/**
 * frontend/src/core/refresh/components/diagnostics/diagnosticsPanelConfig.test.ts
 *
 * Pins diagnostics domain-behavior sets derived from the refresh domain
 * contract so polling and streaming behavior cannot drift silently.
 */

import { describe, expect, test } from 'vitest';
import { getScopedFeaturesForView, STREAM_ONLY_DOMAINS } from './diagnosticsPanelConfig';

const sortedDomains = (domains: Set<string>) => Array.from(domains).sort();

describe('diagnosticsPanelConfig domain behavior sets', () => {
  test('pins stream-only domains derived from the contract', () => {
    expect(sortedDomains(STREAM_ONLY_DOMAINS)).toEqual(['container-logs']);
  });

  test('does not project selected-cluster permissions onto the Global workspace', () => {
    expect(getScopedFeaturesForView('global', null, 'workloads')).toEqual([]);
  });
});
