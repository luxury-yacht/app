/**
 * frontend/src/utils/accentColor.ts
 *
 * Generates accent color shade scales from a base hex color using HSL lightness
 * offsets and applies them as CSS custom property overrides on
 * document.documentElement. Startup FOUC prevention uses the precomputed
 * payload from appearanceBootstrap.ts.
 */

// Lightness offsets for the light accent palette (base maps to 600 shade).
export const LIGHT_OFFSETS: Record<string, number> = {
  '--color-accent-light-700': -8,
  '--color-accent-light-600': 0, // base
  '--color-accent-light-500': 10,
  '--color-accent-light-400': 20,
  '--color-accent-light-300': 32,
};

// Lightness offsets for the dark accent palette (base maps to 500 shade).
export const DARK_OFFSETS: Record<string, number> = {
  '--color-accent-dark-700': -14,
  '--color-accent-dark-600': -7,
  '--color-accent-dark-500': 0, // base
  '--color-accent-dark-400': 7,
  '--color-accent-dark-300': 15,
  '--color-accent-dark-200': 27,
};

// The shades that controls draw text or icons on. Each has its own text color, `<shade>-text`,
// because two shades of one accent can need opposite colors.
const TEXT_SHADES = new Set([
  '--color-accent-light-600',
  '--color-accent-dark-600',
  '--color-accent-dark-500',
]);

const LIGHT_TEXT = '#ffffff';
const DARK_TEXT = '#1a1a1a';

/**
 * Parse a #rrggbb hex string to HSL values.
 * Returns { h: 0-360, s: 0-100, l: 0-100 }.
 */
export function hexToHsl(hex: string): { h: number; s: number; l: number } {
  const r = Number.parseInt(hex.slice(1, 3), 16) / 255;
  const g = Number.parseInt(hex.slice(3, 5), 16) / 255;
  const b = Number.parseInt(hex.slice(5, 7), 16) / 255;

  const max = Math.max(r, g, b);
  const min = Math.min(r, g, b);
  const l = (max + min) / 2;

  if (max === min) {
    return { h: 0, s: 0, l: l * 100 };
  }

  const d = max - min;
  const s = l > 0.5 ? d / (2 - max - min) : d / (max + min);

  let h = 0;
  if (max === r) {
    h = ((g - b) / d + (g < b ? 6 : 0)) / 6;
  } else if (max === g) {
    h = ((b - r) / d + 2) / 6;
  } else {
    h = ((r - g) / d + 4) / 6;
  }

  return {
    h: Math.round(h * 360),
    s: Math.round(s * 100),
    l: Math.round(l * 100),
  };
}

/**
 * Convert HSL values to a #rrggbb hex string.
 */
export function hslToHex(h: number, s: number, l: number): string {
  const sN = s / 100;
  const lN = l / 100;

  const c = (1 - Math.abs(2 * lN - 1)) * sN;
  const x = c * (1 - Math.abs(((h / 60) % 2) - 1));
  const m = lN - c / 2;

  let r1 = 0,
    g1 = 0,
    b1 = 0;
  if (h < 60) {
    r1 = c;
    g1 = x;
  } else if (h < 120) {
    r1 = x;
    g1 = c;
  } else if (h < 180) {
    g1 = c;
    b1 = x;
  } else if (h < 240) {
    g1 = x;
    b1 = c;
  } else if (h < 300) {
    r1 = x;
    b1 = c;
  } else {
    r1 = c;
    b1 = x;
  }

  const toHex = (v: number) => {
    const hex = Math.round((v + m) * 255).toString(16);
    return hex.length === 1 ? `0${hex}` : hex;
  };

  return `#${toHex(r1)}${toHex(g1)}${toHex(b1)}`;
}

/**
 * Parse a #rrggbb hex string to { r, g, b } integers (0-255).
 */
export function hexToRgb(hex: string): { r: number; g: number; b: number } {
  return {
    r: Number.parseInt(hex.slice(1, 3), 16),
    g: Number.parseInt(hex.slice(3, 5), 16),
    b: Number.parseInt(hex.slice(5, 7), 16),
  };
}

/** WCAG relative luminance of a #rrggbb color: 0 for black, 1 for white. */
function relativeLuminance(hex: string): number {
  const { r, g, b } = hexToRgb(hex);
  const linear = (channel: number) => {
    const value = channel / 255;
    return value <= 0.04045 ? value / 12.92 : ((value + 0.055) / 1.055) ** 2.4;
  };
  return 0.2126 * linear(r) + 0.7152 * linear(g) + 0.0722 * linear(b);
}

function contrastRatio(first: string, second: string): number {
  const a = relativeLuminance(first) + 0.05;
  const b = relativeLuminance(second) + 0.05;
  return Math.max(a, b) / Math.min(a, b);
}

/** White or near-black, whichever is easier to read on `fill`. */
const readableTextOn = (fill: string): string =>
  contrastRatio(LIGHT_TEXT, fill) >= contrastRatio(DARK_TEXT, fill) ? LIGHT_TEXT : DARK_TEXT;

/**
 * Generate accent shade scale from a base hex color for a given mode, and the text color
 * of each shade that carries text.
 * Each shade applies a lightness offset to the base HSL, clamped to 5%-95%.
 */
export function generateAccentShades(
  hex: string,
  mode: 'light' | 'dark'
): { token: string; value: string }[] {
  const { h, s, l } = hexToHsl(hex);
  const offsets = mode === 'light' ? LIGHT_OFFSETS : DARK_OFFSETS;

  return Object.entries(offsets).flatMap(([token, offset]) => {
    const adjusted = Math.min(95, Math.max(5, l + offset));
    const value = hslToHex(h, s, adjusted);
    return TEXT_SHADES.has(token)
      ? [
          { token, value },
          { token: `${token}-text`, value: readableTextOn(value) },
        ]
      : [{ token, value }];
  });
}

/**
 * Generate the --color-accent-bg override for the given accent hex and mode.
 * Alpha is 0.1 for light, 0.15 for dark.
 */
export function generateAccentBg(
  hex: string,
  mode: 'light' | 'dark'
): { token: string; value: string } {
  const { r, g, b } = hexToRgb(hex);
  const alpha = mode === 'light' ? 0.1 : 0.15;
  return { token: '--color-accent-bg', value: `rgba(${r}, ${g}, ${b}, ${alpha})` };
}

/**
 * Apply accent shade overrides for BOTH palettes on document.documentElement.style.
 * For each non-empty hex, generate shades and set CSS custom properties.
 * If a hex is empty, remove those overrides to restore CSS defaults.
 */
export function applyAccentColor(lightHex: string, darkHex: string): void {
  applyAccentPalette(lightHex, 'light');
  applyAccentPalette(darkHex, 'dark');
}

function applyAccentPalette(hex: string, mode: 'light' | 'dark'): void {
  const style = document.documentElement.style;
  if (hex) {
    for (const { token, value } of generateAccentShades(hex, mode)) {
      style.setProperty(token, value);
    }
    return;
  }
  const offsets = mode === 'light' ? LIGHT_OFFSETS : DARK_OFFSETS;
  for (const token of Object.keys(offsets)) {
    style.removeProperty(token);
    style.removeProperty(`${token}-text`);
  }
}

/**
 * Set or remove --color-accent-bg override based on the current mode's accent hex.
 * Called on mode switch and when accent color changes.
 */
export function applyAccentBg(hex: string, resolvedMode: 'light' | 'dark'): void {
  const root = document.documentElement;
  if (hex) {
    const { value } = generateAccentBg(hex, resolvedMode);
    root.style.setProperty('--color-accent-bg', value);
  } else {
    root.style.removeProperty('--color-accent-bg');
  }
}

/**
 * Remove all accent palette overrides and --color-accent-bg from inline styles.
 */
export function clearAccentColor(): void {
  applyAccentColor('', '');
  document.documentElement.style.removeProperty('--color-accent-bg');
}
