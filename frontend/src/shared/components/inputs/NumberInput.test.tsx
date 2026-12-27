/**
 * frontend/src/shared/components/inputs/NumberInput.test.tsx
 *
 * A number field must be editable through the app's Edit menu like any other text
 * field, never hold anything but a whole number, and step with the arrow keys.
 */

import { act, useState } from 'react';
import * as ReactDOM from 'react-dom/client';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { requireValue } from '@/test-utils/requireValue';
import { KeyboardProvider } from '@/ui/shortcuts/context';
import NumberInput from './NumberInput';

const runtime = vi.hoisted(() => ({
  handlers: new Map<string, (text?: string) => void>(),
  writeClipboardText: vi.fn(() => Promise.resolve()),
}));
vi.mock('@core/desktop-runtime', () => ({
  desktopRuntimeAvailable: () => false,
  onEvent: (event: string, handler: (text?: string) => void) => {
    runtime.handlers.set(event, handler);
    return () => undefined;
  },
  writeClipboardText: runtime.writeClipboardText,
}));

let container: HTMLDivElement;
let root: ReactDOM.Root;
const changes = vi.fn<(value: string) => void>();

const field = () => requireValue(container.querySelector('input'), 'number field');

const Port = ({ initial, storesNumber, ...props }: { initial: string } & Partial<PortProps>) => {
  const [value, setValue] = useState(initial);
  return (
    <NumberInput
      min={1}
      aria-label="port"
      {...props}
      value={storesNumber ? Number(value) || '' : value}
      onChange={(event) => {
        changes(event.target.value);
        setValue(event.target.value);
      }}
    />
  );
};
type PortProps = {
  min: number;
  max: number;
  step: number;
  readOnly: boolean;
  storesNumber: boolean;
};

const show = (initial: string, props: Partial<PortProps> = {}) => {
  act(() =>
    root.render(
      <KeyboardProvider>
        <Port initial={initial} {...props} />
      </KeyboardProvider>
    )
  );
  field().focus();
};
const chooseFromEditMenu = (item: string, text?: string) =>
  act(() => requireValue(runtime.handlers.get(`menu:${item}`), `${item} handler`)(text));
const press = (key: string) =>
  act(() => {
    field().dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true }));
  });

beforeEach(() => {
  container = document.createElement('div');
  document.body.append(container);
  root = ReactDOM.createRoot(container);
  changes.mockClear();
  runtime.writeClipboardText.mockClear();
});

afterEach(() => {
  act(() => root.unmount());
  container.remove();
});

it('cuts and pastes at the selected digits through the Edit menu', () => {
  show('8210');
  field().setSelectionRange(1, 3);

  chooseFromEditMenu('cut');
  expect(runtime.writeClipboardText.mock.calls).toEqual([['21']]);
  expect(field().value).toBe('80');

  chooseFromEditMenu('paste', '9\n');
  expect(field().value).toBe('890');
  expect(changes.mock.calls).toEqual([['80'], ['890']]);
});

it('keeps only the digits of what is pasted or typed, and the caret in place', () => {
  show('10');
  field().setSelectionRange(1, 1);

  chooseFromEditMenu('paste', ' 8,080/TCP\n');

  expect(field().value).toBe('180800');
  expect(field().selectionStart).toBe(5);
  expect(changes.mock.calls).toEqual([['180800']]);
});

it('drops a pasted fraction, but not the digits after it', () => {
  show('600');
  field().setSelectionRange(1, 1);

  chooseFromEditMenu('paste', '.');
  expect(field().value).toBe('600');
  chooseFromEditMenu('paste', '9.8');
  expect(field().value).toBe('6900');
  expect(changes.mock.calls).toEqual([['6900']]);
});

it('keeps a leading zero while the first digit is replaced, when its owner stores a number', () => {
  show('8080', { storesNumber: true });
  field().setSelectionRange(0, 1);

  chooseFromEditMenu('cut');
  expect(field().value).toBe('080');
  chooseFromEditMenu('paste', '9');
  expect(field().value).toBe('9080');
});

it('reports no change for a letter', () => {
  show('80');
  field().setSelectionRange(1, 1);
  chooseFromEditMenu('paste', 'a');
  expect(field().value).toBe('80');
  expect(field().selectionStart).toBe(1);
  expect(changes).not.toHaveBeenCalled();
});

it.each([
  { start: '4', key: 'ArrowUp', expected: '5' },
  { start: '5', key: 'ArrowUp', expected: '5' },
  { start: '1', key: 'ArrowDown', expected: '1' },
  { start: '9', key: 'ArrowDown', expected: '5' },
  { start: '', key: 'ArrowUp', expected: '1' },
  { start: '250', key: 'ArrowUp', min: 100, max: 1050, step: 100, expected: '300' },
  { start: '250', key: 'ArrowDown', min: 100, max: 1050, step: 100, expected: '200' },
  { start: '1000', key: 'ArrowUp', min: 100, max: 1050, step: 100, expected: '1000' },
])('steps from "$start" to $expected with $key', ({ start, key, expected, ...range }) => {
  show(start, { max: 5, ...range });
  press(key);
  expect(field().value).toBe(expected);
  expect(changes.mock.calls).toEqual(start === expected ? [] : [[expected]]);
});

it('cannot be changed while read-only, but can be copied from', () => {
  show('8080', { readOnly: true });
  field().setSelectionRange(0, 4);
  press('ArrowUp');
  chooseFromEditMenu('cut');
  chooseFromEditMenu('paste', '9090');
  chooseFromEditMenu('copy');
  expect(field().value).toBe('8080');
  expect(runtime.writeClipboardText.mock.calls).toEqual([['8080']]);
});
