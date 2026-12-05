/**
 * frontend/src/ui/settings/sections/useThemeAutosave.ts
 *
 * Saves Settings' theme edits as you go. One edit waits at a time (a newer
 * edit replaces it); saves run one after another in the order they were
 * made, and Settings closing saves the waiting edit. A failed save is
 * reported. `onIdle` runs whenever the last queued save finishes, so the
 * caller can drop its unsaved copy and show the saved theme again.
 */

import type { types } from '@core/backend-api/models';
import { errorHandler } from '@utils/errorHandler';
import { useCallback, useEffect, useRef } from 'react';

export interface ThemeAutosave {
  /**
   * Saves `theme` after `delayMs` unless a newer edit of it replaces it first.
   * A waiting edit of another theme is saved now rather than dropped.
   */
  queue: (theme: types.Theme, delayMs: number) => void;
  /** Saves `theme` now; resolves to whether it saved. */
  save: (theme: types.Theme) => Promise<boolean>;
  /** Forgets the waiting edit of a theme that no longer exists. */
  discard: (themeId: string) => void;
}

export function useThemeAutosave(
  saveTheme: (theme: types.Theme) => Promise<void>,
  onIdle: () => void
): ThemeAutosave {
  const saveThemeRef = useRef(saveTheme);
  saveThemeRef.current = saveTheme;
  const onIdleRef = useRef(onIdle);
  onIdleRef.current = onIdle;
  const waitingRef = useRef<types.Theme | null>(null);
  const timerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const chainRef = useRef<Promise<unknown>>(Promise.resolve());
  const runningRef = useRef(0);

  const clearTimer = useCallback(() => {
    if (timerRef.current) {
      clearTimeout(timerRef.current);
      timerRef.current = null;
    }
  }, []);

  // Starts the waiting edit's save after any save still running.
  const flush = useCallback((): Promise<boolean> => {
    clearTimer();
    const theme = waitingRef.current;
    if (!theme) {
      return Promise.resolve(true);
    }
    waitingRef.current = null;
    runningRef.current++;
    const saved = chainRef.current
      .then(() => saveThemeRef.current(theme))
      .then(
        () => true,
        (error: unknown) => {
          errorHandler.handle(error, { action: 'saveTheme' });
          return false;
        }
      );
    chainRef.current = saved.then(() => {
      runningRef.current--;
      if (runningRef.current === 0 && !waitingRef.current) {
        onIdleRef.current();
      }
    });
    return saved;
  }, [clearTimer]);

  // Makes `theme` the waiting edit, first saving a waiting edit of another theme.
  const wait = useCallback(
    (theme: types.Theme) => {
      if (waitingRef.current && waitingRef.current.id !== theme.id) {
        void flush();
      }
      waitingRef.current = theme;
    },
    [flush]
  );

  const queue = useCallback(
    (theme: types.Theme, delayMs: number) => {
      wait(theme);
      clearTimer();
      timerRef.current = setTimeout(() => void flush(), delayMs);
    },
    [clearTimer, flush, wait]
  );

  const save = useCallback(
    (theme: types.Theme) => {
      wait(theme);
      return flush();
    },
    [flush, wait]
  );

  const discard = useCallback(
    (themeId: string) => {
      if (waitingRef.current?.id === themeId) {
        waitingRef.current = null;
        clearTimer();
      }
    },
    [clearTimer]
  );

  // Closing Settings saves the edit that is still waiting.
  useEffect(() => () => void flush(), [flush]);

  return { queue, save, discard };
}
