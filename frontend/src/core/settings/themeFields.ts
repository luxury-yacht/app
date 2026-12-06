/**
 * frontend/src/core/settings/themeFields.ts
 *
 * The color fields a saved theme holds for each light/dark mode
 * (backend/internal/preferenceschema theme fields), read the same way by the
 * window's painter, the first-paint cache, and the Settings controls.
 */

import type { PaletteTint } from '@/utils/paletteTint';
import {
  THEME_FIELD_SPECS,
  type ThemeFieldKey,
  type ThemeFieldValues,
} from './appPreferences.generated';

export type ThemeMode = 'light' | 'dark';

/** The theme field behind each color control, per mode. */
export const themeFieldKeys = {
  light: {
    hue: 'paletteHueLight',
    saturation: 'paletteSaturationLight',
    brightness: 'paletteBrightnessLight',
    preserveBackground: 'palettePreserveBackgroundLight',
    accent: 'accentColorLight',
    link: 'linkColorLight',
  },
  dark: {
    hue: 'paletteHueDark',
    saturation: 'paletteSaturationDark',
    brightness: 'paletteBrightnessDark',
    preserveBackground: 'palettePreserveBackgroundDark',
    accent: 'accentColorDark',
    link: 'linkColorDark',
  },
} as const satisfies Record<ThemeMode, Record<string, ThemeFieldKey>>;

/** Every theme color field at its schema default. */
export const DEFAULT_THEME_FIELDS = Object.fromEntries(
  Object.values(THEME_FIELD_SPECS).map((spec) => [spec.key, spec.defaultValue])
) as unknown as ThemeFieldValues;

/** One mode's colors from a theme; empty accent or link means the built-in color. */
export interface ThemeModeColors {
  tint: PaletteTint;
  accent: string;
  link: string;
}

export const themeModeColors = (theme: ThemeFieldValues, mode: ThemeMode): ThemeModeColors => {
  const keys = themeFieldKeys[mode];
  return {
    tint: {
      hue: theme[keys.hue],
      saturation: theme[keys.saturation],
      brightness: theme[keys.brightness],
      preserveBackground: theme[keys.preserveBackground],
    },
    accent: theme[keys.accent],
    link: theme[keys.link],
  };
};
