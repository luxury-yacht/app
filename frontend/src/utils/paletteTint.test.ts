/**
 * frontend/src/utils/paletteTint.test.ts
 *
 * Tests for palette tint generation and DOM application.
 */

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  applyTintedPalette,
  clearTintedPalette,
  GRAY_STEPS,
  generateTintedPalette,
  MAX_SATURATION,
  type PaletteTint,
} from './paletteTint';

const tint = (fields: Partial<PaletteTint>): PaletteTint => ({
  hue: 0,
  saturation: 0,
  brightness: 0,
  preserveBackground: false,
  ...fields,
});

describe('paletteTint', () => {
  // Store original style methods so we can spy/restore
  let setPropertySpy: ReturnType<typeof vi.spyOn>;
  let removePropertySpy: ReturnType<typeof vi.spyOn>;

  beforeEach(() => {
    setPropertySpy = vi.spyOn(document.documentElement.style, 'setProperty');
    removePropertySpy = vi.spyOn(document.documentElement.style, 'removeProperty');
  });

  afterEach(() => {
    // Clean up any inline styles set during tests
    for (const { token } of GRAY_STEPS) {
      document.documentElement.style.removeProperty(token);
    }
    vi.restoreAllMocks();
    localStorage.clear();
  });

  describe('generateTintedPalette', () => {
    it('produces 0% saturation when saturation is 0', () => {
      const palette = generateTintedPalette(180, 0);
      for (const entry of palette) {
        expect(entry.value).toMatch(/hsl\(180, 0%, \d+%\)/);
      }
    });

    it('produces MAX_SATURATION% saturation when saturation is 100', () => {
      const palette = generateTintedPalette(90, 100);
      for (const entry of palette) {
        expect(entry.value).toMatch(new RegExp(`hsl\\(90, ${MAX_SATURATION}%, \\d+%\\)`));
      }
    });

    it('scales saturation proportionally for saturation=50', () => {
      const palette = generateTintedPalette(120, 50);
      const expectedSaturation = (50 / 100) * MAX_SATURATION; // 10
      for (const entry of palette) {
        expect(entry.value).toContain(`${expectedSaturation}%`);
      }
    });

    it('shifts lightness up with positive brightness', () => {
      // brightness=50 → offset = +10 percentage points
      const palette = generateTintedPalette(0, 0, 50);
      // gray-950 (L=4) → 4+10=14
      expect(palette[0].value).toContain('14%');
      // gray-500 (L=44) → 44+10=54
      expect(palette[5].value).toContain('54%');
    });

    it('shifts lightness down with negative brightness', () => {
      // brightness=-50 → offset = -10 percentage points
      const palette = generateTintedPalette(0, 0, -50);
      // gray-900 (L=10) → 10-10=0 → clamped to 1
      expect(palette[1].value).toContain('1%');
      // gray-500 (L=44) → 44-10=34
      expect(palette[5].value).toContain('34%');
    });

    it('clamps adjusted lightness to 1-99%', () => {
      // brightness=+50 → gray-50 (L=96) → 96+10=106 → clamped to 99
      const paletteUp = generateTintedPalette(0, 0, 50);
      expect(paletteUp[10].value).toContain('99%');

      // brightness=-50 → gray-950 (L=4) → 4-10=-6 → clamped to 1
      const paletteDown = generateTintedPalette(0, 0, -50);
      expect(paletteDown[0].value).toContain('1%');
    });
  });

  describe('applyTintedPalette', () => {
    it('sets style properties for each gray step when saturation > 0', () => {
      applyTintedPalette(tint({ hue: 200, saturation: 50 }), 'light');
      expect(setPropertySpy).toHaveBeenCalledTimes(GRAY_STEPS.length);
      for (const { token } of GRAY_STEPS) {
        expect(setPropertySpy).toHaveBeenCalledWith(token, expect.stringContaining('hsl('));
      }
    });

    it('sets style properties when only brightness is non-zero', () => {
      applyTintedPalette(tint({ brightness: 20 }), 'light');
      expect(setPropertySpy).toHaveBeenCalledTimes(GRAY_STEPS.length);
    });

    it('clears style properties when saturation is 0 and brightness is 0', () => {
      // First apply a palette
      applyTintedPalette(tint({ hue: 200, saturation: 50 }), 'light');
      setPropertySpy.mockClear();
      removePropertySpy.mockClear();

      // Now apply with saturation=0, brightness=0 which should clear
      applyTintedPalette(tint({ hue: 200 }), 'light');
      expect(setPropertySpy).not.toHaveBeenCalled();
      expect(removePropertySpy).toHaveBeenCalledTimes(GRAY_STEPS.length);
    });
  });

  describe('clearTintedPalette', () => {
    it('removes all gray step style properties', () => {
      applyTintedPalette(tint({ hue: 100, saturation: 80 }), 'light');
      removePropertySpy.mockClear();

      clearTintedPalette();
      expect(removePropertySpy).toHaveBeenCalledTimes(GRAY_STEPS.length);
      for (const { token } of GRAY_STEPS) {
        expect(removePropertySpy).toHaveBeenCalledWith(token);
      }
    });
  });
});
