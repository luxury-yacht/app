import { act } from 'react';
import { vi } from 'vitest';

const TOOLTIP_DELAY_MS = 250;

/**
 * Returns to real timers after running what is still pending. jsdom schedules
 * animation frames with setTimeout and asks for no new one while it waits, so a
 * frame left on a fake timer would stop frames for the rest of the test file.
 */
const restoreRealTimers = async () => {
  // A frame can render something that asks for another; a few rounds settle it.
  for (let round = 0; round < 5 && vi.getTimerCount() > 0; round += 1) {
    await act(async () => {
      vi.runOnlyPendingTimers();
    });
  }
  vi.useRealTimers();
};

/** The text of the tooltip an element shows on hover, or undefined when it shows none. */
export const hoverTooltip = async (element: Element): Promise<string | null | undefined> => {
  const wasFake = vi.isFakeTimers();
  if (!wasFake) {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
  }
  try {
    await act(async () => {
      element.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }));
    });
    await act(async () => {
      vi.advanceTimersByTime(TOOLTIP_DELAY_MS);
    });
    const text = document.body.querySelector('.tooltip')?.textContent;
    await act(async () => {
      element.dispatchEvent(new MouseEvent('mouseout', { bubbles: true }));
      vi.advanceTimersByTime(TOOLTIP_DELAY_MS);
    });
    return text;
  } finally {
    if (!wasFake) {
      await restoreRealTimers();
    }
  }
};
