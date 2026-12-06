/**
 * frontend/src/ui/settings/sections/useThemeAutosave.ts
 *
 * Saves Settings' theme edits as you go. An edit carries only the fields it
 * changed, so a save never writes back fields this window has not touched.
 * One theme's edit waits at a time (a newer edit of it adds its fields; an
 * edit of another theme saves the waiting one first); saves run one after
 * another in the order they were made, and Settings closing saves the waiting
 * edit. A failed save is reported, except one to a theme another window
 * deleted, which is dropped. `onIdle` runs whenever the last queued
 * save finishes, so the caller can drop its unsaved changes and show the
 * saved theme again.
 */

import { errorHandler } from '@utils/errorHandler';
import { useCallback, useEffect, useRef } from 'react';
import type { ThemeChanges } from '@/core/settings/appPreferences';
import { errorStatusOf } from '@/utils/errorStatus';

export interface ThemeAutosave {
  /**
   * Saves `changes` to a theme after `delayMs` unless a newer edit of it
   * arrives first, which adds its changes and restarts the wait.
   */
  queue: (themeId: string, changes: ThemeChanges, delayMs: number) => void;
  /** Saves `changes` to a theme now, with its waiting edit; resolves to whether it saved. */
  save: (themeId: string, changes: ThemeChanges) => Promise<boolean>;
  /** Forgets the waiting edit of a theme that is being deleted. */
  discard: (themeId: string) => void;
  /** Runs `task` once every save already made has finished. */
  afterSaves: <T>(task: () => Promise<T>) => Promise<T>;
}

interface WaitingEdit {
  themeId: string;
  changes: ThemeChanges;
}

export function useThemeAutosave(
  updateTheme: (themeId: string, changes: ThemeChanges) => Promise<void>,
  onIdle: () => void
): ThemeAutosave {
  const updateThemeRef = useRef(updateTheme);
  updateThemeRef.current = updateTheme;
  const onIdleRef = useRef(onIdle);
  onIdleRef.current = onIdle;
  const waitingRef = useRef<WaitingEdit | null>(null);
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
    const edit = waitingRef.current;
    if (!edit) {
      return Promise.resolve(true);
    }
    waitingRef.current = null;
    runningRef.current++;
    const saved = chainRef.current
      .then(() => updateThemeRef.current(edit.themeId, edit.changes))
      .then(
        () => true,
        (error: unknown) => {
          // A theme another window deleted has nothing left to save to.
          if (errorStatusOf(error)?.reason !== 'NotFound') {
            errorHandler.handle(error, { action: 'saveTheme' });
          }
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

  // Adds `changes` to the waiting edit, first saving a waiting edit of another theme.
  const wait = useCallback(
    (themeId: string, changes: ThemeChanges) => {
      if (waitingRef.current && waitingRef.current.themeId !== themeId) {
        void flush();
      }
      waitingRef.current = { themeId, changes: { ...waitingRef.current?.changes, ...changes } };
    },
    [flush]
  );

  const queue = useCallback(
    (themeId: string, changes: ThemeChanges, delayMs: number) => {
      wait(themeId, changes);
      clearTimer();
      timerRef.current = setTimeout(() => void flush(), delayMs);
    },
    [clearTimer, flush, wait]
  );

  const save = useCallback(
    (themeId: string, changes: ThemeChanges) => {
      wait(themeId, changes);
      return flush();
    },
    [flush, wait]
  );

  const discard = useCallback(
    (themeId: string) => {
      if (waitingRef.current?.themeId === themeId) {
        waitingRef.current = null;
        clearTimer();
      }
    },
    [clearTimer]
  );

  const afterSaves = useCallback(<T>(task: () => Promise<T>): Promise<T> => {
    const run = chainRef.current.then(task);
    chainRef.current = run.then(
      () => undefined,
      () => undefined
    );
    return run;
  }, []);

  // Closing Settings saves the edit that is still waiting.
  useEffect(() => () => void flush(), [flush]);

  return { queue, save, discard, afterSaves };
}
