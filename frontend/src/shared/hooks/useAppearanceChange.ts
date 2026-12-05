/**
 * frontend/src/shared/hooks/useAppearanceChange.ts
 *
 * One signal for "the page's colors may have changed". Light/dark switches set
 * the root's `data-appearance-mode` and class; palette, accent, and link
 * overrides are inline styles on the root. Code that resolves colors in
 * JavaScript (terminals, the object-map canvas) re-reads them on this signal;
 * styles written as `var(...)` follow on their own.
 */

import { useEffect } from 'react';

const listeners = new Set<() => void>();
let observer: MutationObserver | null = null;

const notifyListeners = () => {
  for (const listener of listeners) {
    listener();
  }
};

const subscribeAppearanceChanges = (listener: () => void): (() => void) => {
  listeners.add(listener);
  if (!observer) {
    observer = new MutationObserver(notifyListeners);
    observer.observe(document.documentElement, {
      attributes: true,
      attributeFilter: ['style', 'class', 'data-appearance-mode'],
    });
  }
  return () => {
    listeners.delete(listener);
    if (listeners.size === 0) {
      observer?.disconnect();
      observer = null;
    }
  };
};

/** Calls `onChange` after each change to the page's appearance. */
export const useAppearanceChange = (onChange: () => void): void => {
  useEffect(() => subscribeAppearanceChanges(onChange), [onChange]);
};
