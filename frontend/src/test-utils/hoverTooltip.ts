import { act } from 'react';
import { vi } from 'vitest';

const TOOLTIP_DELAY_MS = 250;

/**
 * Waits out the tooltip's delay on whichever timers the test already uses. It
 * must not switch to fake ones itself: jsdom runs animation frames on setTimeout,
 * and a frame caught on a fake timer stops frames for the rest of the test file.
 */
const waitForTooltipDelay = async () => {
  await act(async () => {
    if (vi.isFakeTimers()) {
      vi.advanceTimersByTime(TOOLTIP_DELAY_MS);
      return;
    }
    await new Promise((resolve) => setTimeout(resolve, TOOLTIP_DELAY_MS));
  });
};

/** The text of the tooltip an element shows on hover, or undefined when it shows none. */
export const hoverTooltip = async (element: Element): Promise<string | null | undefined> => {
  await act(async () => {
    element.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }));
  });
  await waitForTooltipDelay();
  const text = document.body.querySelector('.tooltip')?.textContent;
  await act(async () => {
    element.dispatchEvent(new MouseEvent('mouseout', { bubbles: true }));
  });
  await waitForTooltipDelay();
  return text;
};
