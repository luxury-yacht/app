/**
 * frontend/src/utils/appearanceMode.ts
 *
 * Utility helpers for appearance modes.
 * Provides shared helper functions for the frontend.
 */

import { applyAccentBg, applyAccentColor } from '@utils/accentColor';
import { applyLinkColor } from '@utils/linkColor';
import { applyTintedPalette } from '@utils/paletteTint';
import {
  type AppearanceMode,
  isAppearanceMode,
  setAppearanceModePreference,
} from '@/core/settings/appPreferences';
import { themeModeColors } from '@/core/settings/themeFields';
import { getWindowTheme } from '@/core/settings/windowTheme';

export const resolveAppearanceMode = (): 'light' | 'dark' =>
  document.documentElement.dataset.appearanceMode === 'dark' ? 'dark' : 'light';

/**
 * Paints this window's theme for `mode`. Until the window has a theme, the
 * first paint (index.html) stays as it is.
 */
export const applyAppearanceOverrides = (mode: 'light' | 'dark'): void => {
  const theme = getWindowTheme();
  if (!theme) {
    return;
  }
  const colors = themeModeColors(theme, mode);
  applyTintedPalette(colors.tint, mode);
  applyAccentColor(theme.accentColorLight, theme.accentColorDark);
  applyAccentBg(colors.accent, mode);
  applyLinkColor(colors.link, mode);
};

/**
 * Changes the application appearance mode.
 * AppearanceModeProvider observes the preference event and owns document updates.
 */
export const changeAppearanceMode = async (mode: AppearanceMode): Promise<void> => {
  if (!isAppearanceMode(mode)) {
    throw new Error(`Invalid appearance mode: ${mode}`);
  }

  // Persist preference in backend and update cached state.
  await setAppearanceModePreference(mode);
};
