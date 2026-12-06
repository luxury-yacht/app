/**
 * frontend/src/utils/appearanceBootstrap.ts
 *
 * Persists computed appearance CSS variable overrides so the inline startup
 * script can replay them before React mounts without duplicating color math.
 */

import type { ThemeFieldValues } from '@/core/settings/appPreferences.generated';
import { type ThemeModeColors, themeModeColors } from '@/core/settings/themeFields';
import { generateAccentBg, generateAccentShades } from './accentColor';
import { generateLinkHoverColor } from './linkColor';
import { tintedPaletteForMode } from './paletteTint';

export const APPEARANCE_BOOTSTRAP_STORAGE_KEY = 'app-appearance-bootstrap-v1';

export type ResolvedAppearanceMode = 'light' | 'dark';

export interface AppearanceBootstrapPayload {
  version: 1;
  light: Record<string, string>;
  dark: Record<string, string>;
}

export function buildAppearanceBootstrapVariables(
  mode: ResolvedAppearanceMode,
  colors: ThemeModeColors
): Record<string, string> {
  const variables: Record<string, string> = {};

  for (const { token, value } of tintedPaletteForMode(colors.tint, mode)) {
    variables[token] = value;
  }

  if (colors.accent) {
    for (const { token, value } of generateAccentShades(colors.accent, mode)) {
      variables[token] = value;
    }
    const { token, value } = generateAccentBg(colors.accent, mode);
    variables[token] = value;
  }

  if (colors.link) {
    variables['--color-object-panel-link'] = colors.link;
    variables['--color-object-panel-link-hover'] = generateLinkHoverColor(colors.link, mode);
  }

  return variables;
}

export function buildAppearanceBootstrapPayload(
  theme: ThemeFieldValues
): AppearanceBootstrapPayload {
  return {
    version: 1,
    light: buildAppearanceBootstrapVariables('light', themeModeColors(theme, 'light')),
    dark: buildAppearanceBootstrapVariables('dark', themeModeColors(theme, 'dark')),
  };
}

/** Records `theme` as the colors the next window's first paint replays. */
export const storeAppearanceBootstrap = (theme: ThemeFieldValues): void => {
  try {
    localStorage.setItem(
      APPEARANCE_BOOTSTRAP_STORAGE_KEY,
      JSON.stringify(buildAppearanceBootstrapPayload(theme))
    );
  } catch {
    // Storage can be unavailable in tests, private browsing, or locked-down environments.
  }
};
