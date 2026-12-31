import { describe, expect, it } from 'vitest';

import { resolveModeDetails } from './modeDetails';

describe('resolveModeDetails', () => {
  it('labels a healthy stream as streaming', () => {
    const details = resolveModeDetails({
      streamMode: 'streaming',
      streamActive: true,
      streamHealthy: true,
      pollingEnabled: true,
    });
    expect(details.label).toBe('streaming');
  });

  it('reports server refresh separately while the subscription starts', () => {
    const details = resolveModeDetails({
      streamMode: null,
      streamActive: false,
      streamHealthy: false,
      pollingEnabled: true,
    });
    expect(details.label).toBe('periodic');
  });

  it('keeps subscription health distinct from scheduled refresh', () => {
    const details = resolveModeDetails({
      streamMode: 'streaming',
      streamActive: true,
      streamHealthy: false,
      pollingEnabled: true,
    });
    expect(details.label).toBe('streaming');
  });

  it('keeps the stream-only and on-demand labels', () => {
    expect(
      resolveModeDetails({
        streamMode: 'streaming',
        streamActive: true,
        streamHealthy: true,
        pollingEnabled: false,
        streamOnly: true,
      }).label
    ).toBe('streaming');
    expect(
      resolveModeDetails({
        streamMode: null,
        streamActive: false,
        streamHealthy: false,
        pollingEnabled: false,
      }).label
    ).toBe('snapshot');
  });
});
