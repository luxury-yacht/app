/**
 * frontend/src/ui/modals/SettingsModal.inlineEditors.test.tsx
 *
 * Escape cancels an open inline Settings editor and leaves Settings open; the
 * next Escape closes Settings. Focus moves into the editor and back to the
 * control that opened it. Runs the full app over a faked backend
 * (test-utils/appState).
 */

import { act } from 'react';
import { expect, it } from 'vitest';
import { backend } from '@/core/backend-api/models';
import { installAppStateHarness, type MountedApp } from '@/test-utils/appState/harness';
import { requireValue } from '@/test-utils/requireValue';
import { themeFixture } from '@/test-utils/themeFixture';

const AWS = backend.CostCloud.CostCloudAWS;
const PROFILE = backend.CostProviderMethod.CostProviderMethodAWSProfile;

const app = installAppStateHarness();
let view: MountedApp;

const inSettings = <T extends HTMLElement>(selector: string, text?: string): T =>
  requireValue(
    Array.from(document.querySelectorAll<T>(`.settings-modal ${selector}`)).find(
      (element) =>
        text === undefined ||
        element.textContent?.trim() === text ||
        element.getAttribute('aria-label') === text
    ),
    `${selector} ${text ?? ''} in Settings`
  );

const click = async (element: HTMLElement) => {
  await act(async () => {
    element.focus();
    element.click();
  });
  await app.settle();
};

const pressEscape = async () => {
  await act(async () => {
    (document.activeElement ?? document.body).dispatchEvent(
      new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true })
    );
  });
  await app.settle();
};

const settingsOpen = () => view.owners().viewState?.isSettingsOpen;

type Control = readonly [selector: string, text?: string];

const openSettings = async (section: string, open: readonly Control[]) => {
  const cluster = app.cluster({ name: 'dev', context: 'alpha' });
  app.namespaces(cluster, ['default']);
  app.startScreen(cluster);
  app.themes([
    themeFixture({ id: 'paper', name: 'Paper', clusterPattern: 'a-*' }),
    themeFixture({ id: 'default', name: 'Default' }),
  ]);
  app.backend.answer('GetCostProviders', () => ({
    providers: [
      { id: 'one', name: 'one', cloud: AWS, method: PROFILE, profile: 'one', clusterIds: [] },
    ],
    clouds: [{ cloud: AWS, methods: [PROFILE] }],
  }));
  view = await app.mountApp();
  await act(async () => {
    app.events.emit('open-settings');
  });
  await app.settle();
  await click(inSettings('button', section));
  for (const [selector, text] of open) {
    await click(inSettings(selector, text));
  }
};

// Each editor, the button that opens it, and a field of its own.
const ROW_EDITORS = [
  {
    editor: 'a new theme',
    section: 'Appearance',
    open: [['button', 'Save new theme']],
    field: '.theme-name-input',
  },
  {
    editor: 'a theme rename',
    section: 'Appearance',
    open: [['button', 'Edit theme']],
    field: '.theme-name-input',
  },
  {
    editor: 'a new cost provider',
    section: 'Cost Data',
    open: [['button', 'Add provider']],
    field: '.cost-provider-fields input',
  },
  {
    editor: 'a cost provider edit',
    section: 'Cost Data',
    open: [['button', 'Edit provider']],
    field: '.cost-provider-fields input',
  },
] as const;
const EDITORS = [
  {
    editor: 'a tint value',
    section: 'Appearance',
    open: [['button[title="Click to edit value"]']],
    field: 'input[aria-label="Tint value"]',
  },
  {
    editor: 'a color',
    section: 'Appearance',
    open: [['button[title="Click to edit hex value"]']],
    field: '.palette-hex-input',
  },
  ...ROW_EDITORS,
] as const;

it.each(EDITORS)('cancels $editor on Escape and keeps Settings open', async (editor) => {
  await openSettings(editor.section, editor.open);
  await act(async () => inSettings(editor.field).focus());

  await pressEscape();
  expect(document.querySelector(`.settings-modal ${editor.field}`)).toBeNull();
  expect(settingsOpen()).toBe(true);
  // The control that opened the editor is where Tab goes on from.
  const [opener]: readonly Control[] = editor.open;
  expect(document.activeElement).toBe(inSettings(...opener));

  await pressEscape();
  expect(settingsOpen()).toBe(false);
});

it.each(ROW_EDITORS)('starts $editor in its name field', async (editor) => {
  await openSettings(editor.section, editor.open);

  expect(document.activeElement).toBe(inSettings(editor.field));
});

// A browser ends the edit with a blur before it focuses what was clicked.
it.each(EDITORS.slice(0, 2))('leaves focus to a click that ends $editor', async (editor) => {
  await openSettings(editor.section, editor.open);
  await act(async () => inSettings(editor.field).focus());

  await act(async () => inSettings(editor.field).blur());

  expect(document.querySelector(`.settings-modal ${editor.field}`)).toBeNull();
  expect(document.activeElement).toBe(document.body);
});

it('does not leave focus on Delete after a rename is cancelled', async () => {
  await openSettings('Appearance', [
    ['button', 'Edit theme'],
    ['button', 'Cancel'],
  ]);

  expect(document.activeElement).toBe(inSettings('button', 'Edit theme'));
});

it.each([
  ['blank space was clicked', () => document.body],
  ['another setting has focus', () => inSettings('[aria-label="Appearance mode"] button')],
])('cancels an open rename on Escape when %s', async (_case, focused) => {
  await openSettings('Appearance', [['button', 'Edit theme']]);
  const target = focused();
  await act(async () => {
    (document.activeElement as HTMLElement).blur();
    target.focus();
  });

  await pressEscape();

  expect(document.querySelector('.settings-modal .theme-name-input')).toBeNull();
  expect(settingsOpen()).toBe(true);
});

it('closes an open list in a cost provider before the provider itself', async () => {
  await openSettings('Cost Data', [['button', 'Add provider'], ['[aria-label="Cloud"]']]);
  expect(document.querySelector('.dropdown-option')).not.toBeNull();

  await pressEscape();
  expect(document.querySelector('.dropdown-option')).toBeNull();
  expect(document.querySelector('.settings-modal .cost-provider-fields')).not.toBeNull();

  await pressEscape();
  expect(document.querySelector('.settings-modal .cost-provider-fields')).toBeNull();
  expect(settingsOpen()).toBe(true);
});
