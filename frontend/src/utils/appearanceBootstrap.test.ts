/**
 * frontend/src/utils/appearanceBootstrap.test.ts
 *
 * The precomputed first-paint payload index.html replays: a theme's tint,
 * accent, and link variables for each mode.
 */

import { describe, expect, it } from 'vitest';
import { themeFixture } from '@/test-utils/themeFixture';
import {
  buildAppearanceBootstrapPayload,
  buildAppearanceBootstrapVariables,
} from './appearanceBootstrap';

const colors = (
  hue: number,
  saturation: number,
  brightness: number,
  preserveBackground: boolean,
  accent: string,
  link: string
) => ({ tint: { hue, saturation, brightness, preserveBackground }, accent, link });

describe('appearanceBootstrap', () => {
  it('builds palette, accent, and link variables for a mode', () => {
    const variables = buildAppearanceBootstrapVariables(
      'light',
      colors(210, 50, 10, false, '#326ce5', '#525252')
    );

    expect(variables['--color-base-950']).toMatch(/^hsl\(210,/);
    expect(variables['--color-accent-light-600']).toMatch(/^#[0-9a-f]{6}$/);
    expect(variables['--color-accent-bg']).toBe('rgba(50, 108, 229, 0.1)');
    expect(variables['--color-object-panel-link']).toBe('#525252');
    expect(variables['--color-object-panel-link-hover']).toMatch(/^#[0-9a-f]{6}$/);
    expect(variables['--color-accent-dark-500']).toBeUndefined();
  });

  it('gives the first paint readable text on the accent', () => {
    const variables = buildAppearanceBootstrapVariables(
      'light',
      colors(0, 0, 0, false, '#facc15', '')
    );

    expect(variables['--color-accent-light-600-text']).toBe('#1a1a1a');
  });

  // The first paint must match the live page, which keeps --color-bg's step
  // (light: --color-base-50, dark: --color-base-900) untinted when preserved.
  it.each([
    ['light', '--color-base-50', '--color-base-900'],
    ['dark', '--color-base-900', '--color-base-50'],
  ] as const)(
    'leaves the %s main background step untinted when preserved',
    (mode, background, other) => {
      const variables = buildAppearanceBootstrapVariables(mode, colors(210, 50, 0, true, '', ''));

      expect(variables[background]).toBeUndefined();
      expect(variables[other]).toMatch(/^hsl\(210,/);
    }
  );

  it('omits inactive palette and empty color overrides', () => {
    const variables = buildAppearanceBootstrapVariables('dark', colors(0, 0, 0, false, '', ''));

    expect(variables).toEqual({});
  });

  it('builds a versioned two-mode payload from a theme', () => {
    const payload = buildAppearanceBootstrapPayload(
      themeFixture({
        id: 'custom',
        name: 'Custom',
        accentColorLight: '#326ce5',
        paletteHueDark: 30,
        paletteSaturationDark: 25,
        paletteBrightnessDark: -5,
        palettePreserveBackgroundDark: false,
        accentColorDark: '#f59e0b',
        linkColorDark: '#aaaaaa',
      })
    );

    expect(payload.version).toBe(1);
    expect(payload.light['--color-accent-light-600']).toMatch(/^#[0-9a-f]{6}$/);
    expect(payload.dark['--color-base-950']).toMatch(/^hsl\(30,/);
    expect(payload.dark['--color-accent-dark-500']).toMatch(/^#[0-9a-f]{6}$/);
    expect(payload.dark['--color-object-panel-link']).toBe('#aaaaaa');
  });
});
