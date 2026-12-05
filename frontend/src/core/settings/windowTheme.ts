/**
 * frontend/src/core/settings/windowTheme.ts
 *
 * The saved theme this window paints. Each app window (its own module
 * instance) owns one: the theme matched for its cluster (useWindowTheme), or,
 * while Settings edits a theme, that theme as a preview. Nothing here is
 * saved; saved themes are the only stored colors. The matched theme also
 * becomes the next window's first paint (index.html replays it).
 *
 * The theme library signal tells this window's theme readers that the saved
 * themes may have changed: after this window writes them, after an import,
 * and when another window says it saved settings.
 */

import type { types } from '@core/backend-api/models';
import { storeAppearanceBootstrap } from '@/utils/appearanceBootstrap';

let matchedTheme: types.Theme | null = null;
let previewTheme: types.Theme | null = null;
const windowThemeListeners = new Set<() => void>();
const themeLibraryListeners = new Set<() => void>();

const notify = (listeners: ReadonlySet<() => void>): void => {
  for (const listener of [...listeners]) {
    listener();
  }
};

const subscribe = (listeners: Set<() => void>, listener: () => void): (() => void) => {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
};

/** The theme to paint: Settings' preview, else the matched theme; null until matched. */
export const getWindowTheme = (): types.Theme | null => previewTheme ?? matchedTheme;

/** The theme matched for this window's cluster; null until the first match. */
export const getMatchedWindowTheme = (): types.Theme | null => matchedTheme;

export const setMatchedWindowTheme = (theme: types.Theme): void => {
  matchedTheme = theme;
  storeAppearanceBootstrap(theme);
  notify(windowThemeListeners);
};

/** Paints `theme` in this window in place of the matched theme; null ends the preview. */
export const setWindowThemePreview = (theme: types.Theme | null): void => {
  if (previewTheme === theme) {
    return;
  }
  previewTheme = theme;
  notify(windowThemeListeners);
};

export const subscribeWindowTheme = (listener: () => void): (() => void) =>
  subscribe(windowThemeListeners, listener);

export const notifyThemeLibraryChanged = (): void => {
  notify(themeLibraryListeners);
};

export const subscribeThemeLibrary = (listener: () => void): (() => void) =>
  subscribe(themeLibraryListeners, listener);

/** Test helper: forgets the matched and previewed themes. */
export const resetWindowThemeForTesting = (): void => {
  matchedTheme = null;
  previewTheme = null;
};
