/**
 * frontend/src/core/contexts/clusterLifecycleState.test.ts
 *
 * Parse contract for the closed ClusterLifecycleState union: known states pass
 * through, absence ('' / null / undefined) is undefined WITHOUT a warning (the
 * wire uses '' for "no previous state"), and unknown values are dropped with a
 * once-per-value warning.
 */
import { backend } from '@core/backend-api/models';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { isClusterOperationalState, parseClusterLifecycleState } from './clusterLifecycleState';

describe('parseClusterLifecycleState', () => {
  afterEach(() => {
    vi.restoreAllMocks();
    vi.doUnmock('@core/backend-api/models');
  });

  it('passes every backend state through unchanged', () => {
    const { $zero, ...states } = backend.ClusterLifecycleState;
    for (const state of Object.values(states)) {
      expect(parseClusterLifecycleState(state)).toBe(state);
    }
  });

  // Dropping a state the backend added would leave the cluster showing its last one.
  it('accepts a state added in Go without a change here', async () => {
    vi.resetModules();
    vi.doMock('@core/backend-api/models', () => ({
      backend: { ClusterLifecycleState: { $zero: '', ClusterStateDraining: 'draining' } },
    }));
    const { parseClusterLifecycleState: parse } = await import('./clusterLifecycleState');

    expect(parse('draining')).toBe('draining');
    expect(parse('')).toBeUndefined();
  });

  it('treats degraded and ready clusters as operational without conflating them', () => {
    expect(isClusterOperationalState('degraded')).toBe(true);
    expect(isClusterOperationalState('ready')).toBe(true);
    expect(isClusterOperationalState('loading_slow')).toBe(false);
    expect(isClusterOperationalState(undefined)).toBe(false);
  });

  it('treats absence as undefined without warning', () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => undefined);
    expect(parseClusterLifecycleState('')).toBeUndefined();
    expect(parseClusterLifecycleState(undefined)).toBeUndefined();
    expect(parseClusterLifecycleState(null)).toBeUndefined();
    expect(warn).not.toHaveBeenCalled();
  });

  it('drops unknown states with a once-per-value warning', () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => undefined);

    expect(parseClusterLifecycleState('parse-test-bogus-a')).toBeUndefined();
    expect(parseClusterLifecycleState('parse-test-bogus-a')).toBeUndefined();
    expect(warn).toHaveBeenCalledTimes(1);

    expect(parseClusterLifecycleState('parse-test-bogus-b')).toBeUndefined();
    expect(warn).toHaveBeenCalledTimes(2);
  });
});
