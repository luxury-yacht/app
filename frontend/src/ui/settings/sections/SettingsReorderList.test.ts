/**
 * frontend/src/ui/settings/sections/SettingsReorderList.test.ts
 *
 * The order a Settings list saves when a row moves by the arrow keys or is
 * dropped on another row: the pinned row (the default theme) never moves and
 * nothing moves below it.
 */

import { describe, expect, it } from 'vitest';
import { moveByOffset, moveOnto } from './SettingsReorderList';

const ids = ['one', 'two', 'default'];

describe('Settings list order', () => {
  it('moves a row one place by the arrow keys, keeping the pinned row last', () => {
    expect(moveByOffset(ids, 'one', 1, 'default')).toEqual(['two', 'one', 'default']);
    expect(moveByOffset(ids, 'two', -1, 'default')).toEqual(['two', 'one', 'default']);
    expect(moveByOffset(ids, 'one', -1, 'default')).toBeNull();
    expect(moveByOffset(ids, 'two', 1, 'default')).toBeNull();
    expect(moveByOffset(ids, 'default', -1, 'default')).toBeNull();
    // Without a pinned row, the last row is free to move up only.
    expect(moveByOffset(ids, 'default', -1)).toEqual(['one', 'default', 'two']);
  });

  it('moves a dropped row to the row it lands on, never onto or off the pinned row', () => {
    expect(moveOnto(ids, 'two', 'one', 'default')).toEqual(['two', 'one', 'default']);
    expect(moveOnto(ids, 'one', 'default', 'default')).toBeNull();
    expect(moveOnto(ids, 'default', 'one', 'default')).toBeNull();
    expect(moveOnto(ids, 'one', 'one', 'default')).toBeNull();
    expect(moveOnto(ids, 'one', 'default')).toEqual(['two', 'default', 'one']);
  });
});
