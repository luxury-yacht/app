import { act } from 'react';
import { vi } from 'vitest';

const TOOLTIP_DELAY_MS = 250;

/**
 * Sends the mouse event and waits out the tooltip's delay on whichever timers the
 * test already uses. It must not switch to fake ones itself: jsdom runs animation
 * frames on setTimeout, and a frame caught on a fake timer stops frames for the
 * rest of the test file.
 */
const moveMouse = async (element: Element, type: 'mouseover' | 'mouseout') => {
  await act(async () => {
    element.dispatchEvent(new MouseEvent(type, { bubbles: true }));
    if (vi.isFakeTimers()) {
      vi.advanceTimersByTime(TOOLTIP_DELAY_MS);
      return;
    }
    await new Promise((resolve) => setTimeout(resolve, TOOLTIP_DELAY_MS));
  });
};

/** The text of the tooltip an element shows on hover, or undefined when it shows none. */
export const hoverTooltip = async (element: Element): Promise<string | null | undefined> => {
  await moveMouse(element, 'mouseover');
  const text = document.body.querySelector('.tooltip')?.textContent;
  await moveMouse(element, 'mouseout');
  return text;
};
