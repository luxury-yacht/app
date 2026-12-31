export type ModeDetailsInput = {
  streamMode: 'streaming' | 'watch' | null;
  streamActive: boolean;
  streamHealthy: boolean;
  pollingEnabled: boolean;
  streamOnly?: boolean;
};

export type ModeDetails = { label: string; tooltip?: string };

// Periodic refresh is a source of replacement results. Recovery of the
// subscription is independent of that schedule.
export const resolveModeDetails = (input: ModeDetailsInput): ModeDetails => {
  const { streamMode, streamActive, streamHealthy, pollingEnabled, streamOnly } = input;
  if (streamMode && (streamActive || streamOnly)) {
    return {
      label: streamMode,
      tooltip: streamHealthy ? 'Subscription delivering updates' : 'Waiting for the subscription',
    };
  }
  if (pollingEnabled) {
    return { label: 'periodic', tooltip: 'Server refreshes this subscription periodically' };
  }
  return { label: 'snapshot', tooltip: 'No active subscription' };
};
