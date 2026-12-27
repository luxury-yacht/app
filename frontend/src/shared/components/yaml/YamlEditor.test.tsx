/**
 * frontend/src/shared/components/yaml/YamlEditor.test.tsx
 *
 * The shared YAML editor with its real CodeMirror view: it reports edits only
 * while editable and enabled; a read-only editor can take focus so the Edit
 * menu reaches it; the Edit menu's copy, cut, select-all, and paste and the
 * editor's own context menu act on its selection through the Wails clipboard
 * (cut and paste only while editable); the search shortcut focuses its search
 * with the selected text only while the editor is active; and protected
 * ranges are marked on their visible text and refuse every edit that touches
 * them, while document syncs from the caller pass. Runs inside the production
 * shell (keyboard surfaces, Edit-menu routing, zoom) over a faked backend
 * (test-utils/appState); the clipboard is the Wails runtime's.
 */

import { EditorView } from '@codemirror/view';
import { Clipboard } from '@wailsio/runtime';
import { act, type ComponentProps, useLayoutEffect, useState } from 'react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { MAX_COUNTED_SEARCH_MATCHES } from '@/core/codemirror/search';
import { installAppStateHarness, type MountedApp } from '@/test-utils/appState/harness';
import { requireValue } from '@/test-utils/requireValue';
import { changeAppearanceMode } from '@/utils/appearanceMode';
import { isMacPlatform } from '@/utils/platform';
import YamlEditor from './YamlEditor';

const app = installAppStateHarness();
const YAML = 'kind: ConfigMap\nmetadata:\n  name: demo\n';

let view: MountedApp;
let editor: EditorView | null = null;
let currentProps: Partial<ComponentProps<typeof YamlEditor>> = {};

const show = async (props: Partial<ComponentProps<typeof YamlEditor>> = {}) => {
  currentProps = props;
  await view.show(
    <YamlEditor
      value={YAML}
      ariaLabel="YAML editor"
      onCreateEditor={(created) => {
        editor = created;
      }}
      {...props}
    />
  );
};

const mountApp = async () => {
  const dev = app.cluster({ name: 'dev', context: 'alpha' });
  app.namespaces(dev, ['default']);
  view = await app.render(null);
};

const start = async (props: Partial<ComponentProps<typeof YamlEditor>> = {}) => {
  await mountApp();
  await show(props);
};

/** An editable editor whose caller feeds every edit back as its value, as the YAML tab does. */
function EditedYamlEditor({ initialValue }: Readonly<{ initialValue: string }>) {
  const [value, setValue] = useState(initialValue);
  return (
    <YamlEditor
      value={value}
      onChange={setValue}
      editable
      ariaLabel="YAML editor"
      onCreateEditor={(created) => {
        editor = created;
      }}
    />
  );
}

/** An edited editor that gets a second keystroke before React has finished with the first. */
function EditorTypedIntoMidUpdate() {
  const [value, setValue] = useState('');
  useLayoutEffect(() => {
    if (value === 'a') {
      cm().dispatch({ changes: { from: 1, insert: 'b' }, userEvent: 'input.type' });
    }
  }, [value]);
  return (
    <YamlEditor
      value={value}
      onChange={setValue}
      editable
      ariaLabel="YAML editor"
      onCreateEditor={(created) => {
        editor = created;
      }}
    />
  );
}

/** Past the moment after a keystroke in which the CodeMirror wrapper holds updates back. */
const waitOutTyping = async () => {
  await act(async () => {
    vi.advanceTimersByTime(1000);
  });
};

const startEditing = async (initialValue: string) => {
  await mountApp();
  await view.show(<EditedYamlEditor initialValue={initialValue} />);
};

const cm = () => requireValue(editor, 'expected the CodeMirror view');
const doc = () => cm().state.doc.toString();
const content = () =>
  requireValue(view.container.querySelector<HTMLElement>('.cm-content'), 'expected the editor');

/** Selects document text, as the user would by dragging over it. */
const select = async (from: number, to: number) => {
  await act(async () => {
    cm().dispatch({ selection: { anchor: from, head: to }, userEvent: 'select.pointer' });
  });
};

/** A change the user makes in the editor. */
const userEdit = async (from: number, to: number, insert: string) => {
  await act(async () => {
    cm().dispatch({ changes: { from, to, insert }, userEvent: 'input.type' });
  });
};

const focusEditor = async () => {
  await act(async () => content().focus());
};

/** A key pressed while the editor has focus. */
const pressInEditor = async (key: string) => {
  await act(async () => {
    content().dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true }));
  });
};

/** An Edit-menu command, as the native menu sends it. */
const menu = async (name: string, data?: unknown) => {
  await act(async () => {
    app.events.emit(name, data);
  });
  await app.settle();
};

const openContextMenu = async () => {
  await act(async () => {
    content().dispatchEvent(
      new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: 5, clientY: 5 })
    );
  });
  return Array.from(
    document.querySelectorAll<HTMLElement>('[role="menu"] .context-menu-item .context-menu-label')
  ).map((label) => label.textContent?.trim());
};

const clickContextItem = async (label: string) => {
  const item = requireValue(
    Array.from(document.querySelectorAll<HTMLElement>('[role="menu"] .context-menu-item')).find(
      (candidate) => candidate.querySelector('.context-menu-label')?.textContent === label
    ),
    `expected the ${label} item`
  );
  await act(async () => item.click());
  await app.settle();
};

const protectedText = () =>
  Array.from(view.container.querySelectorAll('.cm-yaml-protected-range')).map(
    (mark) => mark.textContent
  );

beforeEach(() => {
  editor = null;
  vi.mocked(Clipboard.SetText).mockReset().mockResolvedValue(undefined);
  vi.mocked(Clipboard.Text).mockReset().mockResolvedValue('');
});

describe('editing', () => {
  it.each([
    ['editable', { editable: true }, true],
    ['read-only', { editable: false }, false],
    ['editable but disabled', { editable: true, disabled: true }, false],
  ] as const)('reports a change only when %s', async (_case, props, reports) => {
    const onChange = vi.fn();
    await start({ ...props, onChange });

    await userEdit(0, 0, '# note\n');

    expect(content().getAttribute('contenteditable')).toBe(String(reports));
    expect(onChange).toHaveBeenCalledTimes(reports ? 1 : 0);
    if (reports) {
      expect(onChange).toHaveBeenCalledWith(`# note\n${YAML}`);
    }
  });

  it.each([
    ['editable', { editable: true }, true],
    ['read-only', { editable: false }, false],
    ['editable but disabled', { editable: true, disabled: true }, false],
  ] as const)('changes the text from editing keys only when %s', async (_case, props, changes) => {
    await start(props);
    await focusEditor();
    await select(0, 'kind'.length);

    // A read-only editor takes focus for the Edit menu, so its keys reach
    // CodeMirror's editing commands.
    await pressInEditor('Backspace');
    await pressInEditor('Enter');

    expect(doc()).toBe(changes ? `\n${YAML.slice('kind'.length)}` : YAML);
  });
});

describe('the Edit menu', () => {
  it('copies the selection of a read-only editor, which can take focus', async () => {
    await start({ editable: false });
    await focusEditor();
    expect(document.activeElement).toBe(content());
    await select(0, 'kind'.length);

    await menu('menu:copy');

    expect(Clipboard.SetText).toHaveBeenCalledWith('kind');
  });

  it('selects the whole document', async () => {
    await start({ editable: false });
    await focusEditor();

    await menu('menu:selectAll');

    expect(cm().state.selection.main).toMatchObject({ from: 0, to: YAML.length });
  });

  it.each([
    ['editable', { editable: true }, true],
    ['read-only', { editable: false }, false],
    ['editable but disabled', { editable: true, disabled: true }, false],
  ] as const)('cuts and pastes only when %s', async (_case, props, changes) => {
    await start(props);
    await focusEditor();
    await select(0, 'kind'.length);

    await menu('menu:cut');
    await menu('menu:paste', 'type');

    expect(doc()).toBe(changes ? YAML.replace('kind', 'type') : YAML);
    expect(vi.mocked(Clipboard.SetText).mock.calls).toEqual(changes ? [['kind']] : []);
  });
});

describe('its context menu', () => {
  it('offers Cut and Paste only while editable', async () => {
    await start({ editable: false });
    expect(await openContextMenu()).toEqual(['Copy', 'Select All']);

    await show({ editable: true });

    expect(await openContextMenu()).toEqual(['Cut', 'Copy', 'Paste', 'Select All']);
  });

  it('copies the selection of a read-only editor to the Wails clipboard', async () => {
    await start({ editable: false });
    await select(0, 'kind'.length);
    await openContextMenu();

    // The WebView refuses browser clipboard writes that a click starts.
    await clickContextItem('Copy');

    expect(Clipboard.SetText).toHaveBeenCalledWith('kind');
  });

  it('cuts to and pastes from the Wails clipboard while editable', async () => {
    // The browser clipboard read is permission-gated inside the Wails WebView.
    vi.mocked(Clipboard.Text).mockResolvedValue('type');
    await start({ editable: true });
    await select(0, 'kind'.length);
    await openContextMenu();

    await clickContextItem('Cut');
    expect(Clipboard.SetText).toHaveBeenCalledWith('kind');
    expect(doc()).toBe(YAML.replace('kind', ''));

    await openContextMenu();
    await clickContextItem('Paste');
    expect(doc()).toBe(YAML.replace('kind', 'type'));
  });
});

describe('the search shortcut', () => {
  const press = async () => {
    const modifiers = isMacPlatform() ? { metaKey: true } : { ctrlKey: true };
    await act(async () => {
      (document.activeElement ?? document.body).dispatchEvent(
        new KeyboardEvent('keydown', { key: 'f', bubbles: true, cancelable: true, ...modifiers })
      );
    });
    await app.settle();
  };

  it('focuses its search with the selected text only while the editor is active', async () => {
    await start({ active: false });
    const search = requireValue(
      view.container.querySelector<HTMLInputElement>('.find-input'),
      'expected the find input'
    );
    await select(0, 'kind'.length);

    await press();
    expect(document.activeElement).not.toBe(search);
    expect(search.value).toBe('');

    await show({ active: true });
    await select(0, 'kind'.length);
    await press();

    expect(document.activeElement).toBe(search);
    expect(search.value).toBe('kind');
  });
});

describe('search', () => {
  // "Demo" once and "demo" twice: the default search ignores case.
  const SEARCH_YAML = 'metadata:\n  name: Demo\n  labels:\n    app: demo\n    tier: demo\n';

  const findInput = () =>
    requireValue(
      view.container.querySelector<HTMLInputElement>('.find-input'),
      'expected the find input'
    );

  const typeSearch = async (value: string) => {
    const setValue = requireValue(
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set,
      'expected the input value setter'
    );
    await act(async () => {
      setValue.call(findInput(), value);
      findInput().dispatchEvent(new Event('input', { bubbles: true }));
    });
  };

  const pressInSearch = async (init: KeyboardEventInit) => {
    await act(async () => {
      findInput().dispatchEvent(
        new KeyboardEvent('keydown', { bubbles: true, cancelable: true, ...init })
      );
    });
  };

  /** A key pressed wherever keyboard focus is, as the user's next key lands. */
  const pressFocused = async (init: KeyboardEventInit) => {
    await act(async () => {
      document.activeElement?.dispatchEvent(
        new KeyboardEvent('keydown', { bubbles: true, cancelable: true, ...init })
      );
    });
  };

  const matchCount = () => view.container.querySelector('.yaml-search-count')?.textContent ?? null;

  /** Each highlighted match's position, and which one is marked current. */
  const highlighted = () =>
    Array.from(view.container.querySelectorAll<HTMLElement>('.cm-searchMatch')).map((mark) => ({
      at: cm().posAtDOM(mark),
      current: mark.classList.contains('cm-searchMatch-selected'),
    }));

  const DEMO_POSITIONS = [...SEARCH_YAML.toLowerCase().matchAll(/demo/g)].map(
    (match) => match.index
  );

  /** The three "demo" matches, with the one at `index` marked current. */
  const demoMatchesWithCurrent = (index: number) =>
    DEMO_POSITIONS.map((position, i) => ({ at: position, current: i === index }));

  it('counts every match and shows which one is current while stepping through them', async () => {
    await start({ value: SEARCH_YAML });
    expect(matchCount()).toBeNull();

    await typeSearch('demo');
    expect(matchCount()).toBe('1/3');
    expect(highlighted()).toEqual(demoMatchesWithCurrent(0));

    await pressInSearch({ key: 'Enter' });
    expect(matchCount()).toBe('2/3');
    expect(highlighted()).toEqual(demoMatchesWithCurrent(1));

    await pressInSearch({ key: 'ArrowDown' });
    expect(matchCount()).toBe('3/3');
    expect(highlighted()).toEqual(demoMatchesWithCurrent(2));

    await pressInSearch({ key: 'Enter' });
    expect(matchCount()).toBe('1/3');
    expect(highlighted()).toEqual(demoMatchesWithCurrent(0));

    await pressInSearch({ key: 'Enter', shiftKey: true });
    expect(matchCount()).toBe('3/3');
    expect(highlighted()).toEqual(demoMatchesWithCurrent(2));

    await typeSearch('missing');
    expect(matchCount()).toBe('0/0');
    expect(highlighted()).toEqual([]);

    await typeSearch('');
    expect(matchCount()).toBeNull();
    expect(highlighted()).toEqual([]);
  });

  // Each key lands where focus is, so a step that left the field would strand
  // every key after it.
  it('keeps the find field focused while Enter and the arrow keys cycle through matches', async () => {
    await start({ value: SEARCH_YAML });
    await act(async () => findInput().focus());
    await typeSearch('demo');
    expect(matchCount()).toBe('1/3');

    await pressFocused({ key: 'Enter' });
    expect(matchCount()).toBe('2/3');
    await pressFocused({ key: 'Enter' });
    expect(matchCount()).toBe('3/3');
    await pressFocused({ key: 'ArrowDown' });
    expect(matchCount()).toBe('1/3');
    await pressFocused({ key: 'ArrowRight' });
    expect(matchCount()).toBe('2/3');
    await pressFocused({ key: 'ArrowUp' });
    expect(matchCount()).toBe('1/3');
    await pressFocused({ key: 'ArrowLeft' });
    expect(matchCount()).toBe('3/3');
    await pressFocused({ key: 'Enter', shiftKey: true });
    expect(matchCount()).toBe('2/3');
    expect(document.activeElement).toBe(findInput());
  });

  it("puts the match count in the find field's label so a click on the count focuses the field", async () => {
    await start({ value: SEARCH_YAML });
    await typeSearch('demo');

    // jsdom only forwards a label click to its control; the app's WebKit view
    // also focuses it.
    const count = requireValue(
      view.container.querySelector<HTMLElement>('.yaml-search-count'),
      'expected the match count'
    );
    expect(count.closest('label')?.control).toBe(findInput());
  });

  it('keeps the match last stepped to current while the selection moves elsewhere', async () => {
    await start({ value: SEARCH_YAML });
    await typeSearch('demo');
    await pressInSearch({ key: 'Enter' });
    expect(matchCount()).toBe('2/3');

    // A click elsewhere in the text moves the selection, not the current match.
    await select(0, 0);
    expect(matchCount()).toBe('2/3');
    expect(highlighted()).toEqual(demoMatchesWithCurrent(1));

    // The next step goes on from the current match, not from the click.
    await pressInSearch({ key: 'Enter' });
    expect(matchCount()).toBe('3/3');

    // Selecting a match makes it current.
    await select(DEMO_POSITIONS[0], DEMO_POSITIONS[0] + 'demo'.length);
    expect(matchCount()).toBe('1/3');
    expect(highlighted()).toEqual(demoMatchesWithCurrent(0));
  });

  it('follows the current match through edits until an edit removes it', async () => {
    await startEditing(SEARCH_YAML);
    await typeSearch('demo');
    await select(0, 0);
    expect(matchCount()).toBe('1/3');

    // A new match ahead of the current one moves it to second place.
    await userEdit(0, 0, '# demo\n');
    expect(matchCount()).toBe('2/4');
    expect(highlighted()).toHaveLength(4);

    // With the current match deleted none is current, and the next step goes
    // on from where it was.
    const current = DEMO_POSITIONS[0] + '# demo\n'.length;
    await userEdit(current, current + 'demo'.length, '');
    expect(matchCount()).toBe('–/3');
    expect(highlighted().some((match) => match.current)).toBe(false);
    await pressInSearch({ key: 'Enter' });
    expect(matchCount()).toBe('2/3');
  });

  it('keeps the search through a new document from the caller and counts it again', async () => {
    await start({ value: SEARCH_YAML });
    await typeSearch('demo');
    expect(matchCount()).toMatch(/\/3$/);

    // A refresh or a switched view replaces the whole document.
    await show({ ...currentProps, value: `${SEARCH_YAML}    zone: demo\n` });

    expect(findInput().value).toBe('demo');
    expect(matchCount()).toMatch(/\/4$/);
    expect(highlighted()).toHaveLength(4);
  });

  it('stops counting a very broad search at the cap and says there are more', async () => {
    await start({ value: 'a\n'.repeat(MAX_COUNTED_SEARCH_MATCHES + 1) });

    await typeSearch('a');

    expect(matchCount()).toBe(`1/${MAX_COUNTED_SEARCH_MATCHES}+`);
  });

  it('counts regular-expression matches and treats an invalid expression as no matches', async () => {
    await start({ value: SEARCH_YAML, showSearchOptions: true });
    const regex = requireValue(
      view.container.querySelector<HTMLButtonElement>(
        'button[aria-label="Enable regular expression search"]'
      ),
      'expected the regex toggle'
    );
    await act(async () => regex.click());

    await typeSearch('app|tier');
    expect(matchCount()).toBe('1/2');

    await typeSearch('[');
    expect(matchCount()).toBe('0/0');
    expect(highlighted()).toEqual([]);
    // CodeMirror's own search panel stays closed; the editor's header owns search.
    expect(view.container.querySelector('.cm-search')).toBeNull();
  });
});

describe('protected ranges', () => {
  it('marks the protected text and refuses every edit that touches it', async () => {
    const onProtectedEditBlocked = vi.fn();
    await start({
      editable: true,
      protectedRanges: [{ from: 0, to: 4, blockedMessage: 'kind is read-only' }],
      onProtectedEditBlocked,
    });
    expect(protectedText()).toEqual(['kind']);

    await userEdit(1, 2, 'X');
    await userEdit(0, YAML.length, 'replaced: true\n');
    await userEdit(0, 0, 'X');
    await userEdit(4, 4, 'X');

    expect(doc()).toBe(YAML);
    expect(onProtectedEditBlocked.mock.calls).toEqual(Array(4).fill(['kind is read-only']));

    await userEdit(12, 12, 'X');
    expect(doc()).toBe(`${YAML.slice(0, 12)}X${YAML.slice(12)}`);
  });

  it('takes a new document from the caller even where it changes protected text', async () => {
    const onProtectedEditBlocked = vi.fn();
    await start({
      editable: true,
      protectedRanges: [{ from: 0, to: 4 }],
      onProtectedEditBlocked,
    });

    await show({ ...currentProps, value: YAML.replace('kind', 'type') });

    expect(doc()).toBe(YAML.replace('kind', 'type'));
    expect(onProtectedEditBlocked).not.toHaveBeenCalled();
  });

  it('shows a new document from the caller at once, even right after typing', async () => {
    await start({ editable: true });
    await userEdit(YAML.length, YAML.length, 'typed: true\n');
    await show({ editable: true, value: 'kind: Theirs\n' });

    expect(doc()).toBe('kind: Theirs\n');
  });

  it('shows a new document that has Windows line endings', async () => {
    await start();
    await show({ value: 'kind: Theirs\r\nname: demo\r\n' });

    expect(doc()).toBe('kind: Theirs\nname: demo\n');
  });

  it('never goes back to a document the caller has since replaced', async () => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] });
    try {
      await start({ editable: true });
      const typed = `${YAML}typed: true\n`;
      await userEdit(YAML.length, YAML.length, 'typed: true\n');
      await show({ editable: true, value: 'kind: Theirs\n' });
      await show({ editable: true, value: typed });
      await waitOutTyping();

      expect(doc()).toBe(typed);
    } finally {
      vi.useRealTimers();
    }
  });

  it('keeps a keystroke that lands while the one before it is being fed back', async () => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] });
    try {
      await mountApp();
      await view.show(<EditorTypedIntoMidUpdate />);
      await userEdit(0, 0, 'a');
      await waitOutTyping();

      expect(doc()).toBe('ab');
    } finally {
      vi.useRealTimers();
    }
  });

  it('marks and protects ranges given out of document order', async () => {
    const onProtectedEditBlocked = vi.fn();
    await start({
      editable: true,
      protectedRanges: [
        { from: 16, to: 25, blockedMessage: 'metadata is read-only' },
        { from: 0, to: 4, blockedMessage: 'kind is read-only' },
      ],
      onProtectedEditBlocked,
    });

    expect(protectedText()).toEqual(['kind', 'metadata:']);
    await userEdit(17, 18, 'X');
    expect(doc()).toBe(YAML);
    expect(onProtectedEditBlocked).toHaveBeenCalledWith('metadata is read-only');
  });

  it('marks only a protected line’s visible text, yet refuses edits to its indentation', async () => {
    const value = 'metadata:\n  generation: 5\n  labels:\n    app: demo\n';
    const onProtectedEditBlocked = vi.fn();
    const from = value.indexOf('  generation:');
    await start({
      value,
      editable: true,
      protectedRanges: [
        { from, to: value.indexOf('\n  labels:'), blockedMessage: 'generation is read-only' },
      ],
      onProtectedEditBlocked,
    });

    expect(protectedText()).toEqual(['generation: 5']);
    await userEdit(from, from + 1, '');
    expect(doc()).toBe(value);
    expect(onProtectedEditBlocked).toHaveBeenCalledWith('generation is read-only');
  });

  it('marks the ranges its resolver finds in the current document', async () => {
    const managed = 'metadata:\n  managedFields:\n    - manager: controller\n  uid: abc\n';
    const current = 'metadata:\n  uid: abc\n';
    const resolver = vi.fn((text: string) =>
      text.includes('managedFields')
        ? [{ from: text.indexOf('  managedFields:'), to: text.indexOf('\n  uid:') }]
        : []
    );
    await start({ value: managed, editable: true, protectedRangeResolver: resolver });
    expect(protectedText()).toEqual(['managedFields:', '- manager: controller']);

    await show({ ...currentProps, value: current });

    expect(resolver).toHaveBeenLastCalledWith(current);
    expect(protectedText()).toEqual([]);
  });
});

describe('appearance', () => {
  // CodeMirror picks its own dark-background defaults (selection, cursor) from
  // the editor's theme type, so the app's light/dark switch has to reach it.
  it('follows the app between light and dark', async () => {
    app.preferences({ appearanceMode: 'light' });
    app.backend.answer('UpdateAppPreferences', (request) => ({
      settings: null,
      changedKeys: (request.changes ?? []).map(({ key }) => key),
    }));
    await start();
    const isDark = () =>
      requireValue(editor, 'expected the editor').state.facet(EditorView.darkTheme);
    expect(isDark()).toBe(false);

    await act(async () => changeAppearanceMode('dark'));
    await app.settle();

    expect(isDark()).toBe(true);
  });
});
