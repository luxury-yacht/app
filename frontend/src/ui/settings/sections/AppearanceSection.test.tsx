/**
 * frontend/src/ui/settings/sections/AppearanceSection.test.tsx
 *
 * The Appearance settings: every input is named; the chosen mode is saved and
 * applied to the page. The color controls start on the theme this window
 * uses and save every tint, preserve-background, accent, and link edit or
 * reset to that saved theme as you go (bounded, normalized, and sending only
 * the fields changed, so a rename saved just before is kept). A tint color is
 * one click, and choosing one for an untinted theme (swatch or Tint slider)
 * also gives it medium strength; Strength and Brightness presets light only on
 * their exact values, and Fine-tune colors (which shows the tint sliders)
 * turns on by itself, never off, for a tint between the presets. Picking another
 * theme edits that one instead and previews it in this window until Settings
 * closes, and a waiting edit of the first theme still saves. A failed save is
 * reported and the controls return to the saved theme; deleting a theme drops
 * its unsaved edits, and an edit already queued saves before the delete
 * rather than bringing the theme back. Saved themes reorder from the keyboard with the default theme last,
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

/** Theme updates the app sent, in order: each theme's id and only the fields it changed. */
const sentUpdates = () =>
  app.backend.calls('UpdateTheme').map(([{ id, changes }]) => ({
    id,
    changes: Object.fromEntries((changes ?? []).map(({ key, value }) => [key, value])),
  }));
/** Themes the app created, in order. */
const createdThemes = () => app.backend.calls('CreateTheme').map(([created]) => created);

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

/** The buttons of a labeled choice group (tint colors, presets, appearance mode). */
const choices = (group: string) =>
  Array.from(
    view.container.querySelectorAll<HTMLButtonElement>(`fieldset[aria-label="${group}"] button`)
  );
const choiceName = (button: HTMLButtonElement) => controlName(button) || button.textContent;
const choice = (group: string, name: string) =>
  requireValue(
    choices(group).find((button) => choiceName(button) === name),
    `expected ${name} in ${group}`
  );
/** The names of a group's pressed choices. */
const pressed = (group: string) =>
  choices(group)
    .filter((button) => button.getAttribute('aria-pressed') === 'true')
    .map(choiceName);

const fineTuneSwitch = () =>
  requireValue(
    view.container.querySelector<HTMLButtonElement>(
      'button[role="switch"][aria-label="Fine-tune colors"]'
    ),
    'expected the Fine-tune colors switch'
  );
/** Turns on Fine-tune colors, which shows the tint sliders. */
const showSliders = () => click(fineTuneSwitch());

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
    await showSliders();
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
    await showSliders();
    vi.useFakeTimers();
    expect(themeRow('Paper').getAttribute('aria-current')).toBe('true');
    expect(slider('hue').value).toBe('20');

    // Paper's light tint has no saturation yet, so nothing is tinted.
    expect(rootStyle('--color-base-500')).toBe('');

    await slide('saturation', '30');
    expect(rootStyle('--color-base-500')).toMatch(/^hsl\(20, /);
    await flushDebouncedSaves();

    expect(sentUpdates()).toEqual([{ id: 'paper', changes: { paletteSaturationLight: 30 } }]);
    expect(app.backend.calls('UpdateAppPreferences')).toEqual([]);
  });

  it('previews another theme while editing it, and returns to this window’s theme when Settings closes', async () => {
    await showSection();
    await showSliders();
    vi.useFakeTimers();
    expect(link()).toBe('#654321');

    await editTheme('Dev');

    expect(themeRow('Dev').getAttribute('aria-current')).toBe('true');
    expect(slider('hue').value).toBe('200');
    expect(link()).toBe('#222222');

    await slide('hue', '210');
    await flushDebouncedSaves();
    expect(sentUpdates()).toEqual([
      { id: 'dev', changes: { paletteHueLight: 210, paletteSaturationLight: 65 } },
    ]);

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

    expect(sentUpdates()).toEqual([
      { id: 'paper', changes: { palettePreserveBackgroundDark: false } },
    ]);
    expect(preserveBackgroundSwitch().getAttribute('aria-checked')).toBe('false');
    expect(rootStyle('--color-base-900')).toMatch(/^hsl\(210, /);
  });

  it('resets the tint, accent, and link fields of the edited theme to their defaults', async () => {
    await showSection();
    await showSliders();
    for (const reset of ['Reset Tint', 'Reset Accent color', 'Reset Link color']) {
      await click(
        requireValue(
          view.container.querySelector<HTMLButtonElement>(`button[title="${reset}"]`),
          `expected the ${reset} button`
        )
      );
    }

    expect(sentUpdates()).toEqual([
      { id: 'paper', changes: { paletteHueLight: 0 } },
      { id: 'paper', changes: { accentColorLight: '' } },
      { id: 'paper', changes: { linkColorLight: '' } },
    ]);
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

      expect(sentUpdates()).toEqual([{ id: 'paper', changes: { [key]: '#aabbcc' } }]);
      expect(field.querySelector('.palette-hex-input')).toBeNull();
      expect(field.querySelector<HTMLInputElement>('input[type="color"]')?.value).toBe('#aabbcc');
    }
  );

  it('keeps the other tint fields when one is edited or reset', async () => {
    await showSection();
    await showSliders();
    vi.useFakeTimers();
    /** The saved light tint the controls show once saves finish, as [hue, saturation, brightness]. */
    const savedTint = () =>
      ['hue', 'saturation', 'brightness'].map((field) => Number(slider(field).value));
    await slide('hue', '120');
    await slide('saturation', '35');
    await slide('brightness', '-10');
    await flushDebouncedSaves();
    expect(sentUpdates()).toEqual([
      {
        id: 'paper',
        changes: { paletteHueLight: 120, paletteSaturationLight: 35, paletteBrightnessLight: -10 },
      },
    ]);
    expect(savedTint()).toEqual([120, 35, -10]);

    for (const [field, expected] of [
      ['Strength', [120, 0, -10]],
      ['Brightness', [120, 0, 0]],
      ['Tint', [0, 0, 0]],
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

  it('picks a tint color in one click, giving an untinted theme medium strength', async () => {
    await showSection();
    // Paper's light tint has no saturation: nothing to strengthen yet.
    expect(pressed('Tint color')).toEqual(['No tint']);
    expect(choices('Tint strength').every((button) => button.matches(':disabled'))).toBe(true);

    await click(choice('Tint color', 'Blue'));

    expect(sentUpdates()).toEqual([
      { id: 'paper', changes: { paletteHueLight: 215, paletteSaturationLight: 65 } },
    ]);
    expect(pressed('Tint color')).toEqual(['Blue']);
    expect(pressed('Tint strength')).toEqual(['Medium']);
    expect(rootStyle('--color-base-500')).toMatch(/^hsl\(215, /);

    // A tinted theme keeps its strength when its color changes.
    await click(choice('Tint strength', 'Strong'));
    await click(choice('Tint color', 'Red'));
    await click(choice('Tint color', 'No tint'));

    expect(sentUpdates().slice(1)).toEqual([
      { id: 'paper', changes: { paletteSaturationLight: 100 } },
      { id: 'paper', changes: { paletteHueLight: 0 } },
      { id: 'paper', changes: { paletteSaturationLight: 0 } },
    ]);
    expect(rootStyle('--color-base-500')).toBe('');
  });

  it('lights a preset only on its exact value and saves a picked brightness', async () => {
    app.preferences({ appearanceMode: 'dark' });
    await showSection();
    // Paper's dark tint (210°, 12, -3) sits between the swatches and presets.
    expect(pressed('Tint color')).toEqual([]);
    expect(pressed('Tint strength')).toEqual([]);
    expect(pressed('Brightness')).toEqual([]);
    // So Fine-tune colors starts on, with the sliders showing the saved tint.
    expect(fineTuneSwitch().getAttribute('aria-checked')).toBe('true');
    expect(slider('hue').value).toBe('210');

    await click(choice('Brightness', 'Lighter'));

    expect(sentUpdates()).toEqual([{ id: 'paper', changes: { paletteBrightnessDark: 25 } }]);
    expect(pressed('Brightness')).toEqual(['Lighter']);
  });

  it('turns Fine-tune colors on by itself for a tint between the presets, and never off', async () => {
    app.backend.answer('UpdateAppPreferences', (request) => ({
      settings: null,
      changedKeys: (request.changes ?? []).map(({ key }) => key),
    }));
    // Dim's dark tint is a swatch and a strength preset, darker than any brightness preset.
    const dim = theme({
      id: 'dim',
      name: 'Dim',
      clusterPattern: 'dim-*',
      paletteHueDark: 215,
      paletteSaturationDark: 65,
      paletteBrightnessDark: -3,
    });
    app.themes([paper, dim, defaultTheme]);
    await showSection();
    const fineTune = () => fineTuneSwitch().getAttribute('aria-checked');
    const hueSlider = () => view.container.querySelector('[id$="-palette-hue"]');
    // Paper's light tint is untinted at normal brightness: the presets show it.
    expect(fineTune()).toBe('false');
    expect(hueSlider()).toBeNull();

    // Its dark tint sits between the presets.
    await click(choice('Appearance mode', 'Dark'));
    expect(fineTune()).toBe('true');
    expect(slider('hue').value).toBe('210');

    // Turned off, the sliders stay hidden while this theme's tint is edited.
    await click(fineTuneSwitch());
    await click(choice('Brightness', 'Lighter'));
    expect(fineTune()).toBe('false');
    expect(hueSlider()).toBeNull();

    await editTheme('Dim');
    expect(pressed('Tint color')).toEqual(['Blue']);
    expect(fineTune()).toBe('true');

    // A tint the presets fit leaves the sliders on.
    await click(choice('Appearance mode', 'Light'));
    expect(pressed('Tint color')).toEqual(['No tint']);
    expect(fineTune()).toBe('true');
    expect(slider('hue').value).toBe('20');
  });

  it('gives an untinted theme medium strength when its Tint slider moves', async () => {
    await showSection();
    await showSliders();
    vi.useFakeTimers();

    await slide('hue', '120');
    await flushDebouncedSaves();

    expect(sentUpdates()).toEqual([
      { id: 'paper', changes: { paletteHueLight: 120, paletteSaturationLight: 65 } },
    ]);
  });

  it('saves bounded inline tint values while canceled and invalid edits change nothing', async () => {
    await showSection();
    await showSliders();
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

    expect(sentUpdates()).toEqual([
      { id: 'paper', changes: { paletteHueLight: 360, paletteSaturationLight: 65 } },
      { id: 'paper', changes: { paletteSaturationLight: 34 } },
    ]);
    expect(view.container.querySelector('.palette-tint-controls .palette-hex-input')).toBeNull();
  });

  it('reports a failed save and returns the controls to the saved theme', async () => {
    app.backend.answer('UpdateTheme', () => {
      throw new Error('settings.json is read-only');
    });
    await showSection();

    await click(preserveBackgroundSwitch());

    expect(app.errors.take((record) => record.context?.action === 'saveTheme')).toHaveLength(1);
    expect(preserveBackgroundSwitch().getAttribute('aria-checked')).toBe('false');
  });

  it('saves a waiting edit of one theme when another theme is edited before it saves', async () => {
    await showSection();
    await showSliders();
    vi.useFakeTimers();
    await editTheme('Dev');
    await slide('hue', '90');

    await editTheme('Paper');
    await slide('hue', '40');
    await flushDebouncedSaves();

    expect(sentUpdates()).toEqual([
      { id: 'dev', changes: { paletteHueLight: 90, paletteSaturationLight: 65 } },
      { id: 'paper', changes: { paletteHueLight: 40, paletteSaturationLight: 65 } },
    ]);
  });

  it('drops a deleted theme’s unsaved edits instead of saving them back', async () => {
    await showSection();
    await showSliders();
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
    expect(sentUpdates()).toEqual([]);
    expect(themeRow('Paper').getAttribute('aria-current')).toBe('true');
  });

  // The saved theme list reloads after each write; until it does, the section
  // still holds the theme as it was before the rename.
  it('keeps a rename when a color is edited before the saved themes reload', async () => {
    await showSection();
    await showSliders();
    vi.useFakeTimers();
    await editTheme('Dev');
    const nameInput = requireValue(
      view.container.querySelector<HTMLInputElement>('.theme-name-input'),
      'expected the name input'
    );
    const patternInput = requireValue(
      view.container.querySelector<HTMLInputElement>('.theme-pattern-input'),
      'expected the pattern input'
    );
    await act(async () => {
      setInputValue(nameInput, 'Production');
      setInputValue(patternInput, 'prod-*');
    });
    const releaseReload = app.backend.hold('GetThemes');

    await press(patternInput, 'Enter');
    await slide('hue', '90');
    await flushDebouncedSaves();
    releaseReload();
    await flushDebouncedSaves();

    expect(themeRow('Production').querySelector('.theme-pattern')?.textContent).toBe('prod-*');
    expect(slider('hue').value).toBe('90');
    expect(
      Array.from(view.container.querySelectorAll('.theme-name')).map((name) => name.textContent)
    ).toEqual(['Paper', 'Production', 'default']);
  });

  it('does not bring back a deleted theme whose edit was still waiting to save', async () => {
    await showSection();
    await showSliders();
    vi.useFakeTimers();
    await editTheme('Dev');
    await click(
      requireValue(
        themeRow('Dev').querySelector<HTMLButtonElement>('button[aria-label="Cancel"]'),
        'expected the Dev name editor Cancel button'
      )
    );
    const releaseReload = app.backend.hold('GetThemes');
    // The first save waits on its reload, so the second one queues behind it.
    await click(preserveBackgroundSwitch());
    await slide('hue', '90');
    await flushDebouncedSaves();

    await click(
      requireValue(
        themeRow('Dev').querySelector<HTMLButtonElement>('button[aria-label="Delete theme"]'),
        'expected the Dev delete button'
      )
    );
    await click(buttonWithText('Confirm'));
    releaseReload();
    await flushDebouncedSaves();

    expect(app.backend.calls('DeleteTheme')).toEqual([['dev']]);
    expect(
      Array.from(view.container.querySelectorAll('.theme-name')).map((name) => name.textContent)
    ).toEqual(['Paper', 'default']);
    expect(app.errors.records()).toEqual([]);
  });

  it('renames without writing back a pattern another window changed while the editor was open', async () => {
    await showSection();
    await editTheme('Dev');
    // Another window changes Dev's pattern; every window hears about it.
    app.themes([paper, { ...dev, clusterPattern: 'dev-east-*' }, defaultTheme]);
    await act(async () => {
      app.events.emit('settings:preferences-changed');
    });
    await app.settle();
    const nameInput = requireValue(
      view.container.querySelector<HTMLInputElement>('.theme-name-input'),
      'expected the name input'
    );

    await act(async () => setInputValue(nameInput, 'Development'));
    await press(nameInput, 'Enter');

    expect(sentUpdates()).toEqual([{ id: 'dev', changes: { name: 'Development' } }]);
    expect(themeRow('Development').querySelector('.theme-pattern')?.textContent).toBe('dev-east-*');
  });

  it('lets a confirmed delete run once, with the dialog blocked until it finishes', async () => {
    await showSection();
    const releaseDelete = app.backend.hold('DeleteTheme');
    await click(
      requireValue(
        themeRow('Dev').querySelector<HTMLButtonElement>('button[aria-label="Delete theme"]'),
        'expected the Dev delete button'
      )
    );
    const confirm = buttonWithText('Confirm');

    await click(confirm);
    expect(confirm.disabled).toBe(true);
    await click(confirm);
    releaseDelete();
    await app.settle();

    expect(app.backend.calls('DeleteTheme')).toEqual([['dev']]);
    expect(app.errors.records()).toEqual([]);
    expect(themeRow('Paper')).toBeTruthy();
    expect(view.container.querySelectorAll('.theme-name')).toHaveLength(2);
  });

  it('treats deleting a theme another window already deleted as done', async () => {
    await showSection();
    await click(
      requireValue(
        themeRow('Dev').querySelector<HTMLButtonElement>('button[aria-label="Delete theme"]'),
        'expected the Dev delete button'
      )
    );
    // Another window deletes Dev while this window's confirmation is open.
    app.themes([paper, defaultTheme]);

    await click(buttonWithText('Confirm'));

    expect(app.backend.calls('DeleteTheme')).toEqual([['dev']]);
    expect(app.errors.records()).toEqual([]);
    expect(
      Array.from(view.container.querySelectorAll('.theme-name')).map((name) => name.textContent)
    ).toEqual(['Paper', 'default']);
  });

  it('quietly drops an edit of a theme another window deleted before it saved', async () => {
    await showSection();
    await showSliders();
    vi.useFakeTimers();
    await editTheme('Dev');
    await slide('hue', '90');
    // Another window deletes Dev before the edit saves; every window hears about it.
    app.themes([paper, defaultTheme]);
    await act(async () => {
      app.events.emit('settings:preferences-changed');
    });
    await app.settle();

    await flushDebouncedSaves();

    expect(sentUpdates()).toEqual([
      { id: 'dev', changes: { paletteHueLight: 90, paletteSaturationLight: 65 } },
    ]);
    expect(app.errors.records()).toEqual([]);
    expect(themeRow('Paper').getAttribute('aria-current')).toBe('true');
    expect(slider('hue').value).toBe('20');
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
      if (kind === 'new') {
        // A new theme copies the colors of the theme being edited (this window's).
        expect(createdThemes()).toEqual([
          { ...paper, id: expect.any(String), name: 'Production', clusterPattern: 'prod-*' },
        ]);
      } else {
        // A rename sends only the name and pattern.
        expect(sentUpdates()).toEqual([
          { id: 'dev', changes: { name: 'Production', clusterPattern: 'prod-*' } },
        ]);
      }

      await openEditor('Production');
      const cancelled = inputs();
      await act(async () => setInputValue(cancelled.name, 'Do not save'));
      await press(cancelled.name, 'Escape');

      expect([...createdThemes(), ...sentUpdates()]).toHaveLength(1);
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
    expect(createdThemes()).toEqual([]);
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
