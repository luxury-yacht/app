/**
 * frontend/src/ui/settings/sections/numberFieldTextMenu.test.tsx
 *
 * A Settings number field settles its value when it is left. The right-click
 * text menu acts on the field, so opening it and choosing an item must not count
 * as leaving: an emptied field took its old value back before the paste arrived,
 * and pasting 700 over 600 saved 600700 as the maximum. Cut and Paste from the
 * Edit menu act on the selected digits only. Runs the real section and menu inside
 * the production shell.
 */

import { act } from 'react';
import { beforeEach, expect, it, onTestFinished, vi } from 'vitest';
import { installAppStateHarness, type MountedApp } from '@/test-utils/appState/harness';
import { requireValue } from '@/test-utils/requireValue';
import ObjectPanelSection from './ObjectPanelSection';

const clipboard = vi.hoisted(() => ({
  read: vi.fn(() => Promise.resolve('700')),
  write: vi.fn(() => Promise.resolve()),
}));
vi.mock('@core/desktop-runtime', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@core/desktop-runtime')>()),
  readClipboardText: clipboard.read,
  writeClipboardText: clipboard.write,
}));

const app = installAppStateHarness();
let view: MountedApp;

const widthField = () =>
  requireValue(
    view.container.querySelector<HTMLInputElement>('input[aria-label="Docked right width"]'),
    'docked right width field'
  );

const enter = (value: string) => {
  const field = requireValue(document.activeElement as HTMLInputElement | null, 'focused field');
  Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(field, value);
  field.dispatchEvent(new Event('input', { bubbles: true }));
  return true;
};

const choose = async (label: string) => {
  await act(async () => {
    widthField().dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true }));
  });
  const item = requireValue(
    Array.from(document.querySelectorAll<HTMLElement>('[role="menuitem"]')).find(
      (candidate) => candidate.textContent === label
    ),
    `${label} menu item`
  );
  await act(async () => item.click());
  await app.settle();
};

beforeEach(async () => {
  app.preferences({ objectPanelDockedRightWidth: 600 });
  app.backend.answer('UpdateAppPreferences', () => ({ settings: null, changedKeys: [] }));
  view = await app.render(null);
  // The shell mounts the text menu.
  await view.show(<ObjectPanelSection />);
  // jsdom has no editing commands: this one types at the end of the focused field.
  Object.defineProperty(document, 'execCommand', {
    configurable: true,
    value: (_command: string, _ui: boolean, text: string) =>
      enter(`${(document.activeElement as HTMLInputElement).value}${text}`),
  });
  onTestFinished(() => {
    Reflect.deleteProperty(document, 'execCommand');
  });
});

it.each([
  { name: 'emptied', typed: '', pasted: '700' },
  { name: 'below its minimum', typed: '9', pasted: '9700' },
])('pastes into a field that is $name without its value changing first', async (scenario) => {
  const field = widthField();
  act(() => field.focus());
  await act(async () => {
    enter(scenario.typed);
  });

  await choose('Paste');

  expect(field.value).toBe(scenario.pasted);
  expect(document.activeElement).toBe(field);
});

it('cuts and pastes the selected digit from the Edit menu, and saves the result', async () => {
  const field = widthField();
  act(() => {
    field.focus();
    field.setSelectionRange(0, 1);
  });

  await act(async () => app.events.emit('menu:cut'));
  expect(clipboard.write).toHaveBeenCalledWith('6');
  expect(field.value).toBe('00');

  await act(async () => app.events.emit('menu:paste', '7'));
  await app.settle();
  expect(field.value).toBe('700');
  expect(
    app.backend.calls('UpdateAppPreferences').flatMap(([request]) => request.changes ?? [])
  ).toContainEqual(expect.objectContaining({ key: 'objectPanelDockedRightWidth', value: 700 }));
});
