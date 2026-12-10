import { act } from 'react';

/**
 * Hides or shows the window, as the operating system does. The callback
 * returns a promise so act settles the work the event starts, as the harness's
 * applyInAct does.
 */
export function setWindowHidden(hidden: boolean): Promise<void> {
  Object.defineProperty(document, 'hidden', { configurable: true, get: () => hidden });
  return act(() => {
    document.dispatchEvent(new Event('visibilitychange'));
    return Promise.resolve();
  });
}

/** Shows the window again and restores jsdom's own visibility. */
export async function restoreWindowVisibility() {
  await setWindowHidden(false);
  Reflect.deleteProperty(document, 'hidden');
}
