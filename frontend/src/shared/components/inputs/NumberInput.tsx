/**
 * frontend/src/shared/components/inputs/NumberInput.tsx
 *
 * A field for a whole number. It is a text input because a native number input
 * hides its selection from the page, which leaves the app's Cut and Paste unable
 * to edit it. What people expect from a native one is kept: it holds only digits,
 * and the up and down arrow keys step the value.
 */

import type React from 'react';
import { useState } from 'react';

type NumberInputProps = Omit<
  React.ComponentPropsWithoutRef<'input'>,
  'type' | 'inputMode' | 'role' | 'value' | 'defaultValue' | 'min' | 'max' | 'step'
> & {
  value: string | number;
  min: number;
  max?: number;
  step?: number;
};

// The whole number in a text: 9.8 is 9, not 98.
const digitsOf = (text: string): string => text.split('.', 1)[0].replace(/\D/g, '');

// Drops everything else from what was just typed or pasted, which ends at the caret.
const keepDigits = (field: HTMLInputElement): void => {
  const caret = field.selectionEnd ?? field.value.length;
  const before = digitsOf(field.value.slice(0, caret));
  const digits = before + digitsOf(field.value.slice(caret));
  if (digits !== field.value) {
    field.value = digits;
    field.setSelectionRange(before.length, before.length);
  }
};

const STEP_DIRECTIONS: Readonly<Record<string, 1 | -1 | undefined>> = {
  ArrowUp: 1,
  ArrowDown: -1,
};

export default function NumberInput({
  value,
  min,
  max = Number.POSITIVE_INFINITY,
  step = 1,
  onChange,
  onKeyDown,
  ...props
}: Readonly<NumberInputProps>) {
  const [text, setText] = useState(String(value));
  // An owner that stores a number turns 080 into 80. The field keeps what was typed,
  // as a native one does, so the next digit lands where the caret is.
  const isSameNumber = typeof value === 'number' && text !== '' && Number(text) === value;
  const shown = isSameNumber ? text : String(value);

  const handleChange = (event: React.ChangeEvent<HTMLInputElement>) => {
    keepDigits(event.currentTarget);
    // Typing a letter changes nothing.
    if (event.currentTarget.value !== shown) {
      setText(event.currentTarget.value);
      onChange?.(event);
    }
  };

  // Steps count from min, as in a native field: from 250, steps of 100 go to 300.
  const stepField = (field: HTMLInputElement, direction: 1 | -1) => {
    const position = (Number(field.value) - min) / step;
    const next = direction === 1 ? Math.floor(position) + 1 : Math.ceil(position) - 1;
    const last = Math.floor((max - min) / step);
    const stepped = String(min + Math.min(Math.max(next, 0), last) * step);
    if (stepped !== field.value) {
      field.setRangeText(stepped, 0, field.value.length, 'end');
      field.dispatchEvent(new Event('input', { bubbles: true }));
    }
  };

  const handleKeyDown = (event: React.KeyboardEvent<HTMLInputElement>) => {
    onKeyDown?.(event);
    const direction = STEP_DIRECTIONS[event.key];
    const hasModifier = event.shiftKey || event.altKey || event.ctrlKey || event.metaKey;
    if (!direction || hasModifier || event.defaultPrevented || event.currentTarget.readOnly) {
      return;
    }
    event.preventDefault();
    stepField(event.currentTarget, direction);
  };

  return (
    <input
      {...props}
      type="text"
      inputMode="numeric"
      role="spinbutton"
      value={shown}
      aria-valuemin={min}
      aria-valuemax={Number.isFinite(max) ? max : undefined}
      aria-valuenow={shown === '' ? undefined : Number(shown)}
      onChange={handleChange}
      onKeyDown={handleKeyDown}
    />
  );
}
