/**
 * frontend/src/utils/appearanceBootstrap.test.ts
 *
 * Tests for the precomputed appearance bootstrap payload used by index.html.
 */

import { describe, expect, it } from 'vitest';
import {
  buildAppearanceBootstrapPayload,
  buildAppearanceBootstrapVariables,
} from './appearanceBootstrap';

describe('appearanceBootstrap', () => {
  it('builds palette, accent, and link variables for a mode', () => {
    const variables = buildAppearanceBootstrapVariables('light', {
      paletteHue: 210,
      paletteSaturation: 50,
      paletteBrightness: 10,
      palettePreserveBackground: false,
      accentColor: '#326ce5',
      linkColor: '#525252',
    });

    expect(variables['--color-base-950']).toMatch(/^hsl\(210,/);
    expect(variables['--color-accent-light-600']).toMatch(/^#[0-9a-f]{6}$/);
    expect(variables['--color-accent-bg']).toBe('rgba(50, 108, 229, 0.1)');
    expect(variables['--color-object-panel-link']).toBe('#525252');
    expect(variables['--color-object-panel-link-hover']).toMatch(/^#[0-9a-f]{6}$/);
    expect(variables['--color-accent-dark-500']).toBeUndefined();
  });

  // The first paint must match the live page, which keeps --color-bg's step
  // (light: --color-base-50, dark: --color-base-900) untinted when preserved.
  it.each([
    ['light', '--color-base-50', '--color-base-900'],
    ['dark', '--color-base-900', '--color-base-50'],
  ] as const)(
    'leaves the %s main background step untinted when preserved',
    (mode, background, other) => {
      const variables = buildAppearanceBootstrapVariables(mode, {
        paletteHue: 210,
        paletteSaturation: 50,
        paletteBrightness: 0,
        palettePreserveBackground: true,
        accentColor: '',
        linkColor: '',
      });

      expect(variables[background]).toBeUndefined();
      expect(variables[other]).toMatch(/^hsl\(210,/);
    }
  );

  it('omits inactive palette and empty color overrides', () => {
    const variables = buildAppearanceBootstrapVariables('dark', {
      paletteHue: 0,
      paletteSaturation: 0,
      paletteBrightness: 0,
      palettePreserveBackground: false,
      accentColor: '',
      linkColor: '',
    });

    expect(variables).toEqual({});
  });

  it('builds a versioned two-mode payload', () => {
    const payload = buildAppearanceBootstrapPayload({
      light: {
        paletteHue: 0,
        paletteSaturation: 0,
        paletteBrightness: 0,
        palettePreserveBackground: false,
        accentColor: '#326ce5',
        linkColor: '',
      },
      dark: {
        paletteHue: 30,
        paletteSaturation: 25,
        paletteBrightness: -5,
        palettePreserveBackground: false,
        accentColor: '#f59e0b',
        linkColor: '#aaaaaa',
      },
    });

    expect(payload.version).toBe(1);
    expect(payload.light['--color-accent-light-600']).toMatch(/^#[0-9a-f]{6}$/);
    expect(payload.dark['--color-base-950']).toMatch(/^hsl\(30,/);
    expect(payload.dark['--color-accent-dark-500']).toMatch(/^#[0-9a-f]{6}$/);
    expect(payload.dark['--color-object-panel-link']).toBe('#aaaaaa');
  });
});
