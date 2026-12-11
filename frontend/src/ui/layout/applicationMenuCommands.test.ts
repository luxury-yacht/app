import { describe, expect, it } from 'vitest';
import {
  applicationMenuAccelerators,
  applicationMenuBackupAccelerators,
  buildApplicationMenuSections,
} from './applicationMenuCommands';

describe('application menu command catalog', () => {
  it('owns the complete Windows and Linux accelerator set without key collisions', () => {
    const keyOf = ({
      key,
      modifiers,
    }: {
      key: string;
      modifiers: { ctrl?: boolean; shift?: boolean };
    }) => `${modifiers.ctrl ? 'ctrl+' : ''}${modifiers.shift ? 'shift+' : ''}${key.toLowerCase()}`;
    const keys = applicationMenuAccelerators(true).map(keyOf);
    const backups = applicationMenuBackupAccelerators(true).map(keyOf);

    expect(backups).toEqual(['ctrl+shift+p']);
    expect(keys).toEqual([
      'ctrl+n',
      'ctrl+o',
      'ctrl+shift+o',
      'ctrl+w',
      'ctrl+,',
      'ctrl+q',
      'ctrl+k',
      'ctrl+=',
      'ctrl+-',
      'ctrl+0',
      'ctrl+b',
      'ctrl+d',
      'ctrl+shift+l',
      'ctrl+shift+d',
      'ctrl+m',
      'ctrl+shift+f12',
    ]);
    const allKeys = [...keys, ...backups];
    expect(new Set(allKeys).size).toBe(allKeys.length);
  });

  it('uses the same catalog for menu labels while leaving native edit keys to the webview', () => {
    const edit = buildApplicationMenuSections(true, false).find(({ id }) => id === 'edit');

    expect(
      edit?.items.flatMap((entry) =>
        'command' in entry
          ? [
              {
                label: entry.label,
                frontendDispatch: entry.accelerator?.dispatchFromFrontend !== false,
              },
            ]
          : []
      )
    ).toEqual([
      { label: 'Cut', frontendDispatch: false },
      { label: 'Copy', frontendDispatch: false },
      { label: 'Paste', frontendDispatch: false },
      { label: 'Select All', frontendDispatch: false },
    ]);
  });
});
