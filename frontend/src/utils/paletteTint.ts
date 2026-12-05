/**
 * frontend/src/utils/paletteTint.ts
 *
 * Generates tinted gray palettes using HSL and applies them as CSS custom
 * property overrides on document.documentElement. Startup FOUC prevention uses
 * the precomputed payload from appearanceBootstrap.ts.
 */

import { APP_PREFERENCE_SPECS } from '@/core/settings/appPreferences.generated';

// The palette preferences' ranges (backend preference schema): saturation runs
// 0..PALETTE_SATURATION_RANGE and brightness ±PALETTE_BRIGHTNESS_RANGE.
export const PALETTE_SATURATION_RANGE: number = APP_PREFERENCE_SPECS.paletteSaturationLight.max;
export const PALETTE_BRIGHTNESS_RANGE: number = APP_PREFERENCE_SPECS.paletteBrightnessLight.max;

// Gray scale token definitions with their original lightness values.
// Lightness is derived from the neutral hex values in colors.css (:root).
export const GRAY_STEPS: { token: string; lightness: number }[] = [
  { token: '--color-base-950', lightness: 4 },
  { token: '--color-base-900', lightness: 10 },
  { token: '--color-base-800', lightness: 18 },
  { token: '--color-base-700', lightness: 25 },
  { token: '--color-base-600', lightness: 32 },
  { token: '--color-base-500', lightness: 44 },
  { token: '--color-base-400', lightness: 54 },
  { token: '--color-base-300', lightness: 69 },
  { token: '--color-base-200', lightness: 82 },
  { token: '--color-base-100', lightness: 88 },
  { token: '--color-base-50', lightness: 96 },
];

// The gray step each mode's --color-bg uses (styles/appearance-modes/light.css
// and dark.css). Surfaces that share the background use the same step.
const MAIN_BACKGROUND_STEP = {
  light: '--color-base-50',
  dark: '--color-base-900',
} as const;

/** A mode's saved tint (backend preference schema palette keys). */
export interface PaletteTint {
  hue: number;
  saturation: number;
  brightness: number;
  /** Leaves the mode's main background step untinted. */
  preserveBackground: boolean;
}

// Maximum CSS saturation percentage when saturation is at its maximum.
// 20% is enough to tint without losing the "gray" feel.
export const MAX_SATURATION = 20;

// Maximum lightness offset in percentage points when brightness is at its
// extreme; brightness * (MAX_BRIGHTNESS_OFFSET / PALETTE_BRIGHTNESS_RANGE) gives
// the actual offset.
export const MAX_BRIGHTNESS_OFFSET = 10;

/**
 * Returns true when any palette customization is active and overrides
 * should be applied (saturation > 0 or brightness != 0).
 */
function isPaletteActive(saturation: number, brightness: number): boolean {
  return saturation > 0 || brightness !== 0;
}

/**
 * Generates an array of tinted palette entries from hue, saturation, and brightness values.
 * Each entry contains the CSS custom property token and its HSL value string.
 *
 * @param brightness - Lightness offset (±PALETTE_BRIGHTNESS_RANGE). Maps to ±MAX_BRIGHTNESS_OFFSET
 *                     percentage points of lightness. Each step is clamped to 1-99%.
 */
export function generateTintedPalette(
  hue: number,
  saturation: number,
  brightness: number = 0
): { token: string; value: string }[] {
  const saturationOffset = (saturation / PALETTE_SATURATION_RANGE) * MAX_SATURATION;
  const lightnessOffset = (brightness / PALETTE_BRIGHTNESS_RANGE) * MAX_BRIGHTNESS_OFFSET;
  return GRAY_STEPS.map(({ token, lightness }) => {
    // Clamp adjusted lightness to 1-99% to avoid pure black/white.
    const adjusted = Math.min(99, Math.max(1, lightness + lightnessOffset));
    return {
      token,
      value: `hsl(${hue}, ${saturationOffset}%, ${adjusted}%)`,
    };
  });
}

/**
 * Returns the palette entries a mode's tint overrides: none when the tint is
 * inactive, and every gray step except the mode's main background step when
 * the tint preserves the background.
 */
export function tintedPaletteForMode(
  tint: PaletteTint,
  mode: 'light' | 'dark'
): { token: string; value: string }[] {
  if (!isPaletteActive(tint.saturation, tint.brightness)) {
    return [];
  }
  const palette = generateTintedPalette(tint.hue, tint.saturation, tint.brightness);
  if (!tint.preserveBackground) {
    return palette;
  }
  return palette.filter(({ token }) => token !== MAIN_BACKGROUND_STEP[mode]);
}

/**
 * Applies a mode's tint as inline style overrides on the document root. Gray
 * steps the tint leaves alone (all of them when it is inactive) lose any
 * earlier override, restoring the original CSS values.
 */
export function applyTintedPalette(tint: PaletteTint, mode: 'light' | 'dark'): void {
  const values = new Map(
    tintedPaletteForMode(tint, mode).map(({ token, value }) => [token, value])
  );
  const root = document.documentElement;
  for (const { token } of GRAY_STEPS) {
    const value = values.get(token);
    if (value === undefined) {
      root.style.removeProperty(token);
    } else {
      root.style.setProperty(token, value);
    }
  }
}

/**
 * Removes all tinted palette inline style overrides from the document root,
 * restoring the original hex values declared in colors.css.
 */
export function clearTintedPalette(): void {
  const root = document.documentElement;
  for (const { token } of GRAY_STEPS) {
    root.style.removeProperty(token);
  }
}
