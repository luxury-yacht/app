import { act } from 'react';

/** Hides or shows the window, as the operating system does. */
export async function setWindowHidden(hidden: boolean) {
  Object.defineProperty(document, 'hidden', { configurable: true, get: () => hidden });
  await act(async () => {
    document.dispatchEvent(new Event('visibilitychange'));
  });
}

/** Shows the window again and restores jsdom's own visibility. */
export async function restoreWindowVisibility() {
  await setWindowHidden(false);
  Reflect.deleteProperty(document, 'hidden');
}
