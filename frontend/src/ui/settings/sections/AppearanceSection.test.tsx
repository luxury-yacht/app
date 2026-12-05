/**
 * frontend/src/ui/settings/sections/AppearanceSection.test.tsx
 *
 * The Appearance settings: every input is named; the chosen mode is saved and
 * applied to the page. The color controls start on the theme this window
 * uses and save every tint, preserve-background, accent, and link edit or
 * reset to that saved theme as you go (bounded, normalized, and keeping its
 * other fields); picking another theme edits that one instead and previews it
 * in this window until Settings closes, and a waiting edit of the first theme
 * still saves. A failed save is reported and the
 * controls return to the saved theme; deleting a theme drops its unsaved
 * edits. Saved themes reorder from the keyboard with the default theme last,
 * rename and change pattern from the keyboard after the pattern validates,
 * cancel without saving, show an invalid pattern inline, and a new theme
 * copies the edited theme's colors. Runs inside the production shell with the
 * real preference, window-theme, and appearance owners over the faked backend
 * (test-utils/appState). reorderThemeByOffset is tested directly.
 */

import type { types } from '@core/backend-api/models';
import { act } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { installAppStateHarness, type MountedApp } from '@/test-utils/appState/harness';
import { controlName } from '@/test-utils/controlName';
import { requireValue } from '@/test-utils/requireValue';
import { themeFixture } from '@/test-utils/themeFixture';
import AppearanceSection, { reorderThemeByOffset } from './AppearanceSection';

const app = installAppStateHarness();
let view: MountedApp;

// The light and dark values every test theme starts with.
const appearance = {
  paletteHueLight: 20,
  paletteSaturationLight: 0,
  paletteBrightnessLight: 0,
  paletteHueDark: 210,
  paletteSaturationDark: 12,
  paletteBrightnessDark: -3,
  palettePreserveBackgroundLight: false,
  palettePreserveBackgroundDark: true,
  accentColorLight: '#123456',
  accentColorDark: '#abcdef',
  linkColorLight: '#654321',
  linkColorDark: '#fedcba',
};

const theme = (fields: Partial<types.Theme> & Pick<types.Theme, 'id' | 'name'>) =>
  themeFixture({ ...appearance, ...fields });

// This window has no cluster, so it uses the first theme whose pattern
// matches any name: Paper.
const paper = theme({ id: 'paper', name: 'Paper', clusterPattern: '*' });
const dev = theme({
  id: 'dev',
  name: 'Dev',
  clusterPattern: 'dev-*',
  paletteHueLight: 200,
  linkColorLight: '#222222',
});
const defaultTheme = theme({ id: 'default', name: 'default' });

/** Themes the app saved, in order. */
const savedThemes = () => app.backend.calls('SaveTheme').map(([sent]) => sent);
const lastSaved = () => savedThemes().slice(-1)[0];

const setInputValue = (input: HTMLInputElement, value: string): void => {
  Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(input, value);
  input.dispatchEvent(new Event('input', { bubbles: true }));
};

const press = async (target: HTMLElement, key: string) => {
  await act(async () => {
    target.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true }));
  });
  await app.settle();
};

const click = async (target: HTMLElement) => {
  await act(async () => target.click());
  await app.settle();
};

// Searches the whole document: confirmation dialogs render outside the section.
const buttonWithText = (text: string) =>
  requireValue(
    Array.from(document.body.querySelectorAll<HTMLButtonElement>('button')).find(
      (button) => button.textContent === text
    ),
    `expected the ${text} button`
  );

/** The saved theme row showing `name`, or editing it in the name field. */
const themeRow = (name: string) =>
  requireValue(
    Array.from(view.container.querySelectorAll<HTMLElement>('.themes-table-row')).find(
      (row) =>
        row.querySelector('.theme-name')?.textContent === name ||
        row.querySelector<HTMLInputElement>('.theme-name-input')?.value === name
    ),
    `expected the ${name} theme row`
  );

const editTheme = (name: string) =>
  click(
    requireValue(
      themeRow(name).querySelector<HTMLButtonElement>('button[aria-label="Edit theme"]'),
      `expected the ${name} edit button`
    )
  );

const preserveBackgroundSwitch = () =>
  requireValue(
    view.container.querySelector<HTMLButtonElement>(
      'button[role="switch"][aria-label="Preserve background"]'
    ),
    'expected the preserve-background switch'
  );

const slider = (field: string) =>
  requireValue(
    view.container.querySelector<HTMLInputElement>(`[id$="-palette-${field}"]`),
    `expected the palette ${field} slider`
  );

const slide = async (field: string, value: string) => {
  await act(async () => setInputValue(slider(field), value));
};

const rootStyle = (property: string) => document.documentElement.style.getPropertyValue(property);
const link = () => rootStyle('--color-object-panel-link');

/** Lets the debounced theme saves run. */
const flushDebouncedSaves = async () => {
  await act(async () => {
    await vi.advanceTimersByTimeAsync(300);
  });
  await app.settle();
};

const showSection = async () => {
  view = await app.render(null);
  await view.show(<AppearanceSection />);
};

beforeEach(() => {
  document.documentElement.removeAttribute('style');
  app.preferences({ appearanceMode: 'light' });
  app.themes([paper, dev, defaultTheme]);
});

afterEach(() => {
  vi.useRealTimers();
});

describe('AppearanceSection', () => {
  // The tint and color value editors and the new-theme editor appear on
  // demand; their inputs are named too.
  it('gives every input a name, including the value and theme editors', async () => {
    await showSection();
    const unnamedInputs = () =>
      Array.from(view.container.querySelectorAll('input'))
        .filter((input) => controlName(input) === '')
        .map((input) => input.className || input.type);
    expect(unnamedInputs()).toEqual([]);

    const valueEditors = view.container.querySelectorAll('.palette-hex-clickable').length;
    expect(valueEditors).toBeGreaterThan(3);
    for (let index = 0; index < valueEditors; index += 1) {
      await click(
        requireValue(
          view.container.querySelectorAll<HTMLButtonElement>('.palette-hex-clickable')[index],
          `expected value button ${index}`
        )
      );
      const editor = requireValue(
        view.container.querySelector<HTMLInputElement>('.palette-hex-input'),
        `expected value editor ${index}`
      );
      expect(unnamedInputs()).toEqual([]);
      await press(editor, 'Escape');
    }

    await click(buttonWithText('Save new theme'));
    expect(view.container.querySelector('.theme-name-input')).not.toBeNull();
    expect(unnamedInputs()).toEqual([]);
  });

  it('saves the chosen appearance mode and applies it to the page', async () => {
    // Mirrors backend/preferences_settings.go UpdateAppPreferences.
    app.backend.answer('UpdateAppPreferences', (request) => ({
      settings: null,
      changedKeys: (request.changes ?? []).map(({ key }) => key),
    }));
    await showSection();
    const mode = (label: string) =>
      requireValue(
        Array.from(
          view.container.querySelectorAll<HTMLButtonElement>(
            'fieldset[aria-label="Appearance mode"] button'
          )
        ).find((button) => button.textContent === label),
        `expected the ${label} mode`
      );
    expect(mode('Light').getAttribute('aria-pressed')).toBe('true');

    await click(mode('Dark'));

    expect(
      app.backend.calls('UpdateAppPreferences').flatMap(([request]) => request.changes ?? [])
    ).toEqual([{ key: 'appearanceMode', value: 'dark' }]);
    expect(document.documentElement.dataset.appearanceMode).toBe('dark');
    expect(mode('Dark').getAttribute('aria-pressed')).toBe('true');
  });

  it('starts on this window’s theme and saves a tint change to it as you go', async () => {
    await showSection();
    vi.useFakeTimers();
    expect(themeRow('Paper').getAttribute('aria-current')).toBe('true');
    expect(slider('hue').value).toBe('20');

    // Paper's light tint has no saturation yet, so nothing is tinted.
    expect(rootStyle('--color-base-500')).toBe('');

    await slide('saturation', '30');
    expect(rootStyle('--color-base-500')).toMatch(/^hsl\(20, /);
    await flushDebouncedSaves();

    expect(savedThemes()).toEqual([{ ...paper, paletteSaturationLight: 30 }]);
    expect(app.backend.calls('UpdateAppPreferences')).toEqual([]);
  });

  it('previews another theme while editing it, and returns to this window’s theme when Settings closes', async () => {
    await showSection();
    vi.useFakeTimers();
    expect(link()).toBe('#654321');

    await editTheme('Dev');

    expect(themeRow('Dev').getAttribute('aria-current')).toBe('true');
    expect(slider('hue').value).toBe('200');
    expect(link()).toBe('#222222');

    await slide('hue', '210');
    await flushDebouncedSaves();
    expect(savedThemes()).toEqual([{ ...dev, paletteHueLight: 210 }]);

    await editTheme('Paper');
    expect(link()).toBe('#654321');

    await editTheme('Dev');
    expect(link()).toBe('#222222');
    act(() => view.clear());

    expect(link()).toBe('#654321');
  });

  it('saves the visible mode’s preserved background to the edited theme', async () => {
    app.preferences({ appearanceMode: 'dark' });
    await showSection();
    // --color-bg is --color-base-900 in dark mode (styles/appearance-modes/dark.css).
    expect(preserveBackgroundSwitch().getAttribute('aria-checked')).toBe('true');
    expect(rootStyle('--color-base-900')).toBe('');
    expect(rootStyle('--color-base-800')).toMatch(/^hsl\(210, /);

    await click(preserveBackgroundSwitch());

    expect(savedThemes()).toEqual([{ ...paper, palettePreserveBackgroundDark: false }]);
    expect(preserveBackgroundSwitch().getAttribute('aria-checked')).toBe('false');
    expect(rootStyle('--color-base-900')).toMatch(/^hsl\(210, /);
  });

  it('resets the tint, accent, and link fields of the edited theme to their defaults', async () => {
    await showSection();
    for (const reset of ['Reset Hue', 'Reset Accent color', 'Reset Link color']) {
      await click(
        requireValue(
          view.container.querySelector<HTMLButtonElement>(`button[title="${reset}"]`),
          `expected the ${reset} button`
        )
      );
    }

    expect(lastSaved()).toEqual({
      ...paper,
      paletteHueLight: 0,
      accentColorLight: '',
      linkColorLight: '',
    });
  });

  it.each([
    ['accent', 0, 'accentColorLight'],
    ['link', 1, 'linkColorLight'],
  ] as const)(
    'saves a normalized %s hex draft and discards invalid or canceled drafts',
    async (_name, index, key) => {
      await showSection();
      vi.useFakeTimers();
      const field = requireValue(
        view.container.querySelectorAll('.palette-color-field')[index],
        'expected color control'
      );
      const edit = async (draft: string) => {
        await click(
          requireValue(
            field.querySelector<HTMLButtonElement>('.palette-hex-clickable'),
            'expected hex edit button'
          )
        );
        const input = requireValue(
          field.querySelector<HTMLInputElement>('.palette-hex-input'),
          'expected hex input'
        );
        await act(async () => setInputValue(input, draft));
        return input;
      };

      await press(await edit('AbC'), 'Enter');
      await press(await edit('xyz'), 'Enter');
      await press(await edit('#112233'), 'Escape');
      const blurred = await edit('#445566');
      await act(async () => {
        blurred.dispatchEvent(new FocusEvent('focusout', { bubbles: true }));
      });
      await flushDebouncedSaves();

      expect(savedThemes()).toEqual([{ ...paper, [key]: '#aabbcc' }]);
      expect(field.querySelector('.palette-hex-input')).toBeNull();
      expect(field.querySelector<HTMLInputElement>('input[type="color"]')?.value).toBe('#aabbcc');
    }
  );

  it('keeps the other tint fields when one is edited or reset', async () => {
    await showSection();
    vi.useFakeTimers();
    /** The light tint the latest save wrote, as [hue, saturation, brightness]. */
    const savedTint = () => {
      const saved = requireValue(lastSaved(), 'expected a saved theme');
      return [saved.paletteHueLight, saved.paletteSaturationLight, saved.paletteBrightnessLight];
    };
    await slide('hue', '120');
    await slide('saturation', '35');
    await slide('brightness', '-10');
    await flushDebouncedSaves();
    expect(savedThemes()).toHaveLength(1);
    expect(savedTint()).toEqual([120, 35, -10]);

    for (const [field, expected] of [
      ['Saturation', [120, 0, -10]],
      ['Brightness', [120, 0, 0]],
      ['Hue', [0, 0, 0]],
    ] as const) {
      await click(
        requireValue(
          view.container.querySelector<HTMLButtonElement>(`button[title="Reset ${field}"]`),
          'expected palette reset'
        )
      );
      await flushDebouncedSaves();
      expect(savedTint()).toEqual(expected);
    }
  });

  it('saves bounded inline tint values while canceled and invalid edits change nothing', async () => {
    await showSection();
    vi.useFakeTimers();
    const edit = async (index: number, value: string, key: string) => {
      await click(
        requireValue(
          view.container.querySelectorAll<HTMLButtonElement>('.palette-slider-value')[index],
          'expected editable tint'
        )
      );
      const input = requireValue(
        view.container.querySelector<HTMLInputElement>('.palette-tint-controls .palette-hex-input'),
        'expected tint editor'
      );
      await act(async () => setInputValue(input, value));
      await press(input, key);
      await flushDebouncedSaves();
    };

    // Above the hue maximum (the backend schema's theme field bounds).
    await edit(0, '500', 'Enter');
    await edit(1, '34', 'Enter');
    await edit(2, '25', 'Escape');
    await edit(2, 'bad', 'Enter');

    expect(savedThemes()).toEqual([
      { ...paper, paletteHueLight: 360 },
      { ...paper, paletteHueLight: 360, paletteSaturationLight: 34 },
    ]);
    expect(view.container.querySelector('.palette-tint-controls .palette-hex-input')).toBeNull();
  });

  it('reports a failed save and returns the controls to the saved theme', async () => {
    app.backend.answer('SaveTheme', () => {
      throw new Error('settings.json is read-only');
    });
    await showSection();

    await click(preserveBackgroundSwitch());

    expect(app.errors.take((record) => record.context?.action === 'saveTheme')).toHaveLength(1);
    expect(preserveBackgroundSwitch().getAttribute('aria-checked')).toBe('false');
  });

  it('saves a waiting edit of one theme when another theme is edited before it saves', async () => {
    await showSection();
    vi.useFakeTimers();
    await editTheme('Dev');
    await slide('hue', '90');

    await editTheme('Paper');
    await slide('hue', '40');
    await flushDebouncedSaves();

    expect(savedThemes()).toEqual([
      { ...dev, paletteHueLight: 90 },
      { ...paper, paletteHueLight: 40 },
    ]);
  });

  it('drops a deleted theme’s unsaved edits instead of saving them back', async () => {
    await showSection();
    vi.useFakeTimers();
    await editTheme('Dev');
    await slide('hue', '90');
    // Editing Dev opened its name and pattern; close them to reach Delete.
    await click(
      requireValue(
        themeRow('Dev').querySelector<HTMLButtonElement>('button[aria-label="Cancel"]'),
        'expected the Dev name editor Cancel button'
      )
    );

    await click(
      requireValue(
        themeRow('Dev').querySelector<HTMLButtonElement>('button[aria-label="Delete theme"]'),
        'expected the Dev delete button'
      )
    );
    await click(buttonWithText('Confirm'));
    await flushDebouncedSaves();

    expect(app.backend.calls('DeleteTheme')).toEqual([['dev']]);
    expect(savedThemes()).toEqual([]);
    expect(themeRow('Paper').getAttribute('aria-current')).toBe('true');
  });

  it('saves keyboard theme priority changes and keeps the default theme last', async () => {
    app.themes([
      theme({ id: 'one', name: 'One' }),
      theme({ id: 'two', name: 'Two' }),
      defaultTheme,
    ]);
    await showSection();
    const handle = (name: string) =>
      requireValue(
        view.container.querySelector<HTMLButtonElement>(`[aria-label^="Reorder ${name}."]`),
        `expected the ${name} reorder control`
      );

    const order = () =>
      Array.from(view.container.querySelectorAll('.themes-table-row .theme-name')).map(
        (name) => name.textContent
      );

    await press(handle('One'), 'ArrowDown');
    expect(app.backend.calls('ReorderThemes')).toEqual([[['two', 'one', 'default']]]);
    expect(order()).toEqual(['Two', 'One', 'default']);

    // Two is now first and One is the last custom theme, which cannot move below the default.
    await press(handle('Two'), 'ArrowUp');
    await press(handle('One'), 'ArrowDown');
    expect(app.backend.calls('ReorderThemes')).toHaveLength(1);
    expect(view.container.querySelector('[aria-label^="Reorder default."]')).toBeNull();
  });

  it.each(['new', 'existing'] as const)(
    'validates and saves %s theme fields from the keyboard, and cancels without saving',
    async (kind) => {
      await showSection();
      const openEditor = async (name: string) =>
        kind === 'new' ? click(buttonWithText('Save new theme')) : editTheme(name);
      const inputs = () => ({
        name: requireValue(
          view.container.querySelector<HTMLInputElement>('.theme-name-input'),
          'expected name'
        ),
        pattern: requireValue(
          view.container.querySelector<HTMLInputElement>('.theme-pattern-input'),
          'expected pattern'
        ),
      });

      await openEditor('Dev');
      const fields = inputs();
      await act(async () => {
        setInputValue(fields.name, 'Production');
        setInputValue(fields.pattern, 'prod-*');
      });
      await press(fields.pattern, 'Enter');

      expect(app.backend.calls('ValidateThemeClusterPattern').slice(-1)).toEqual([['prod-*']]);
      // A new theme copies the colors of the theme being edited (this window's).
      const colors = kind === 'new' ? paper : dev;
      expect(savedThemes()).toEqual([
        {
          ...colors,
          id: kind === 'existing' ? 'dev' : expect.any(String),
          name: 'Production',
          clusterPattern: 'prod-*',
        },
      ]);

      await openEditor('Production');
      const cancelled = inputs();
      await act(async () => setInputValue(cancelled.name, 'Do not save'));
      await press(cancelled.name, 'Escape');

      expect(savedThemes()).toHaveLength(1);
      expect(view.container.querySelector('.theme-name-input')).toBeNull();
    }
  );

  it('shows an invalid theme pattern inline instead of reporting it', async () => {
    app.backend.answer('ValidateThemeClusterPattern', () => ({
      valid: false,
      message: 'Invalid cluster pattern: missing closing bracket.',
    }));
    await showSection();

    await click(buttonWithText('Save new theme'));
    const nameInput = requireValue(
      view.container.querySelector<HTMLInputElement>('.theme-name-input'),
      'expected the theme name input'
    );
    const patternInput = requireValue(
      view.container.querySelector<HTMLInputElement>('.theme-pattern-input'),
      'expected the theme cluster-pattern input'
    );
    expect(document.activeElement).toBe(nameInput);

    await act(async () => {
      setInputValue(nameInput, 'Prod');
      setInputValue(patternInput, 'prod-[');
    });
    await click(
      requireValue(
        view.container.querySelector<HTMLButtonElement>('button[aria-label="Save new theme"]'),
        'expected the open theme editor Save button'
      )
    );

    expect(app.backend.calls('ValidateThemeClusterPattern')).toEqual([['prod-[']]);
    expect(view.container.textContent).toContain('missing closing bracket');
    expect(patternInput.getAttribute('aria-invalid')).toBe('true');
    expect(savedThemes()).toEqual([]);
    expect(app.errors.records()).toEqual([]);

    await act(async () => setInputValue(patternInput, 'prod-*'));

    expect(view.container.textContent).not.toContain('missing closing bracket');
    expect(patternInput.hasAttribute('aria-invalid')).toBe(false);
  });
});

describe('reorderThemeByOffset', () => {
  it('moves custom themes while keeping the default theme last', () => {
    const ids = ['one', 'two', 'default'];
    expect(reorderThemeByOffset(ids, 'one', 1)).toEqual(['two', 'one', 'default']);
    expect(reorderThemeByOffset(ids, 'two', -1)).toEqual(['two', 'one', 'default']);
    expect(reorderThemeByOffset(ids, 'one', -1)).toBeNull();
    expect(reorderThemeByOffset(ids, 'two', 1)).toBeNull();
    expect(reorderThemeByOffset(ids, 'default', -1)).toBeNull();
  });
});
