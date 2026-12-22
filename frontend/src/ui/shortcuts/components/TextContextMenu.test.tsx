/**
 * frontend/src/ui/shortcuts/components/TextContextMenu.test.tsx
 *
 * Test suite for TextContextMenu.
 * Verifies that the global text context menu appears only on text-relevant
 * elements and provides the correct items based on editability.
 */

import { act } from 'react';
import * as ReactDOM from 'react-dom/client';
import { afterEach, beforeEach, describe, expect, it, onTestFinished, vi } from 'vitest';
import { requireValue } from '@/test-utils/requireValue';
import TextContextMenu from './TextContextMenu';

// --- Mocks ---

let capturedMenuProps: {
  items: Array<{ label?: string; onClick?: () => void; disabled?: boolean; divider?: boolean }>;
  position: { x: number; y: number };
  onClose: () => void;
} | null = null;

vi.mock('@shared/components/ContextMenu', () => ({
  default: (props: NonNullable<typeof capturedMenuProps>) => {
    capturedMenuProps = props;
    return null;
  },
}));

const clipboardMocks = vi.hoisted(() => ({
  readClipboardText: vi.fn<() => Promise<string>>(() => Promise.resolve('')),
  writeClipboardText: vi.fn<(text: string) => Promise<void>>(() => Promise.resolve()),
}));

vi.mock('@core/desktop-runtime', () => ({
  desktopRuntimeAvailable: () => false,
  onEvent: vi.fn(() => () => undefined),
  readClipboardText: clipboardMocks.readClipboardText,
  writeClipboardText: clipboardMocks.writeClipboardText,
}));

vi.mock('../context', async () => {
  const actual = await vi.importActual<typeof import('../context')>('../context');
  return {
    ...actual,
    useKeyboardContext: () => ({
      registerShortcut: vi.fn(() => 'id'),
      unregisterShortcut: vi.fn(),
      getAvailableShortcuts: vi.fn(() => []),
      isShortcutAvailable: vi.fn(() => false),
      setEnabled: vi.fn(),
      isEnabled: true,
      registerSurface: vi.fn(),
      unregisterSurface: vi.fn(),
      dispatchNativeAction: vi.fn(() => false),
      hasActiveBlockingSurface: vi.fn(() => false),
    }),
  };
});

vi.mock('@core/contexts/ZoomContext', () => ({
  useZoom: () => ({ zoomLevel: 100 }),
}));

// --- Helpers ---

function fireContextMenu(target: Element, x = 100, y = 200): void {
  const event = new MouseEvent('contextmenu', {
    bubbles: true,
    cancelable: true,
    clientX: x,
    clientY: y,
  });
  target.dispatchEvent(event);
}

function stubSelection(text: string, anchorNode: Node | null = document.body): void {
  vi.spyOn(window, 'getSelection').mockReturnValue({
    toString: () => text,
    isCollapsed: text.length === 0,
    anchorNode,
    focusNode: anchorNode,
    anchorOffset: 0,
    focusOffset: 0,
    rangeCount: text ? 1 : 0,
    removeAllRanges: vi.fn(),
    addRange: vi.fn(),
  } as unknown as Selection);
}

function clearSelection(): void {
  vi.spyOn(window, 'getSelection').mockReturnValue({
    toString: () => '',
    isCollapsed: true,
    anchorNode: null,
    focusNode: null,
    anchorOffset: 0,
    focusOffset: 0,
    rangeCount: 0,
    removeAllRanges: vi.fn(),
    addRange: vi.fn(),
  } as unknown as Selection);
}

/** Selects text inside a field, which the document selection does not report. */
function selectInField(field: HTMLInputElement | HTMLTextAreaElement, start: number, end: number) {
  document.body.appendChild(field);
  onTestFinished(() => field.remove());
  field.focus();
  field.setSelectionRange(start, end);
}

function menuItem(label: string) {
  return requireValue(
    capturedMenuProps?.items.find((item) => item.label === label),
    `expected a ${label} menu item`
  );
}

function itemLabels(): string[] {
  return requireValue(capturedMenuProps, 'expected test value in TextContextMenu.test.tsx')
    .items.filter((i) => !i.divider)
    .map((i) => requireValue(i.label, 'expected test value in TextContextMenu.test.tsx'));
}

// --- Tests ---

describe('TextContextMenu', () => {
  let container: HTMLDivElement;
  let root: ReactDOM.Root;

  beforeEach(() => {
    container = document.createElement('div');
    document.body.appendChild(container);
    capturedMenuProps = null;

    root = ReactDOM.createRoot(container);
    act(() => {
      root.render(<TextContextMenu />);
    });
  });

  afterEach(() => {
    act(() => {
      root.unmount();
    });
    container.remove();
    vi.restoreAllMocks();
  });

  it('does not render when nothing is right-clicked', () => {
    expect(capturedMenuProps).toBeNull();
  });

  it('does not show on a plain div with no selection', () => {
    clearSelection();
    const div = document.createElement('div');
    document.body.appendChild(div);
    act(() => fireContextMenu(div));
    expect(capturedMenuProps).toBeNull();
    div.remove();
  });

  it('shows Copy and Select All when text is selected on a plain element', () => {
    const span = document.createElement('span');
    span.textContent = 'hello';
    document.body.appendChild(span);

    stubSelection('hello', span);
    act(() => fireContextMenu(span));
    expect(itemLabels()).toEqual(['Copy', 'Select All']);
    span.remove();
  });

  it('shows Copy and Select All for selected log text', () => {
    const logs = document.createElement('div');
    logs.className = 'logs-viewer-content';
    logs.tabIndex = -1;
    const line = document.createElement('div');
    line.className = 'log-viewer-line';
    line.textContent = 'selected log text';
    logs.appendChild(line);
    document.body.appendChild(logs);

    stubSelection('selected log text', line);
    act(() => fireContextMenu(line));
    expect(itemLabels()).toEqual(['Copy', 'Select All']);
    logs.remove();
  });

  it.each(['input', 'textarea'] as const)('copies and cuts the text selected in a %s', (tag) => {
    const execCommand = vi.fn(() => true);
    Object.defineProperty(document, 'execCommand', { configurable: true, value: execCommand });
    onTestFinished(() => {
      Reflect.deleteProperty(document, 'execCommand');
    });
    const field = document.createElement(tag);
    field.value = 'hello world';
    selectInField(field, 6, 11);
    act(() => fireContextMenu(field));
    expect(itemLabels()).toEqual(['Cut', 'Copy', 'Paste', 'Select All']);
    expect([menuItem('Cut').disabled, menuItem('Copy').disabled]).toEqual([false, false]);

    clipboardMocks.writeClipboardText.mockClear();
    act(() => menuItem('Copy').onClick?.());
    expect(clipboardMocks.writeClipboardText.mock.calls).toEqual([['world']]);

    act(() => fireContextMenu(field));
    act(() => menuItem('Cut').onClick?.());
    expect(clipboardMocks.writeClipboardText.mock.calls).toEqual([['world'], ['world']]);
    expect(execCommand).toHaveBeenCalledWith('delete');
  });

  // The field keeps focus while the menu is open, so a shortcut can still edit it.
  it('acts on what is selected when an item is chosen, not when the menu opened', () => {
    const execCommand = vi.fn(() => true);
    Object.defineProperty(document, 'execCommand', { configurable: true, value: execCommand });
    onTestFinished(() => {
      Reflect.deleteProperty(document, 'execCommand');
    });
    const field = document.createElement('input');
    field.value = '12345';
    selectInField(field, 3, 5);
    act(() => fireContextMenu(field));
    clipboardMocks.writeClipboardText.mockClear();

    field.setRangeText('');
    act(() => menuItem('Cut').onClick?.());
    expect(clipboardMocks.writeClipboardText).not.toHaveBeenCalled();
    expect(execCommand).not.toHaveBeenCalled();

    field.setSelectionRange(0, 2);
    act(() => menuItem('Copy').onClick?.());
    expect(clipboardMocks.writeClipboardText.mock.calls).toEqual([['12']]);
  });

  // A log that keeps following drops the rows that scroll away, selection included.
  it('copies the page text that was selected when the menu opened', () => {
    const line = document.createElement('p');
    document.body.appendChild(line);
    onTestFinished(() => line.remove());
    stubSelection('line-296 hello', line);
    act(() => fireContextMenu(line));
    clipboardMocks.writeClipboardText.mockClear();

    clearSelection();
    act(() => menuItem('Copy').onClick?.());
    expect(clipboardMocks.writeClipboardText.mock.calls).toEqual([['line-296 hello']]);
  });

  it('offers Cut and Copy for digits selected in the focused number field only', () => {
    const [focused, other] = ['8080', '9090'].map((value) => {
      const field = document.createElement('input');
      field.type = 'number';
      field.value = value;
      document.body.appendChild(field);
      onTestFinished(() => field.remove());
      return field;
    });
    focused.focus();
    // The document selection holds the field's digits but calls itself collapsed.
    vi.spyOn(window, 'getSelection').mockReturnValue({
      toString: () => '80',
      isCollapsed: true,
      anchorNode: document.body,
    } as unknown as Selection);

    act(() => fireContextMenu(other));
    expect([menuItem('Cut').disabled, menuItem('Copy').disabled]).toEqual([true, true]);

    act(() => fireContextMenu(focused));
    expect([menuItem('Cut').disabled, menuItem('Copy').disabled]).toEqual([false, false]);
    clipboardMocks.writeClipboardText.mockClear();
    act(() => menuItem('Copy').onClick?.());
    expect(clipboardMocks.writeClipboardText.mock.calls).toEqual([['80']]);
  });

  it('offers no Cut or Copy for a field with nothing selected or a password', () => {
    const field = document.createElement('input');
    field.value = 'hello';
    selectInField(field, 2, 2);
    act(() => fireContextMenu(field));
    expect([menuItem('Cut').disabled, menuItem('Copy').disabled]).toEqual([true, true]);

    const password = document.createElement('input');
    password.type = 'password';
    password.value = 'secret';
    selectInField(password, 0, 6);
    act(() => fireContextMenu(password));
    expect([menuItem('Cut').disabled, menuItem('Copy').disabled]).toEqual([true, true]);
  });

  it('copies from a read-only field but cannot cut or paste there', () => {
    const field = document.createElement('textarea');
    field.readOnly = true;
    field.value = 'locked';
    selectInField(field, 0, 6);
    act(() => fireContextMenu(field));
    expect(itemLabels()).toEqual(['Copy', 'Select All']);
    expect(menuItem('Copy').disabled).toBe(false);
  });

  it('does not show on checkbox inputs', () => {
    clearSelection();
    const cb = document.createElement('input');
    cb.type = 'checkbox';
    document.body.appendChild(cb);

    act(() => fireContextMenu(cb));
    expect(capturedMenuProps).toBeNull();
    cb.remove();
  });

  it('skips elements inside .cm-editor', () => {
    const cmEditor = document.createElement('div');
    cmEditor.className = 'cm-editor';
    const cmContent = document.createElement('div');
    cmContent.className = 'cm-content';
    cmEditor.appendChild(cmContent);
    document.body.appendChild(cmEditor);

    stubSelection('yaml content');
    act(() => fireContextMenu(cmContent));
    expect(capturedMenuProps).toBeNull();
    cmEditor.remove();
  });

  it('skips events already handled by another context menu', () => {
    const div = document.createElement('div');
    document.body.appendChild(div);
    div.addEventListener('contextmenu', (e) => e.preventDefault());

    stubSelection('text');
    act(() => fireContextMenu(div));
    expect(capturedMenuProps).toBeNull();
    div.remove();
  });

  it('Copy writes selected text to clipboard', () => {
    const writeTextSpy = clipboardMocks.writeClipboardText;
    writeTextSpy.mockClear();

    const span = document.createElement('span');
    document.body.appendChild(span);

    stubSelection('copied');
    act(() => fireContextMenu(span));

    const copyItem = requireValue(
      capturedMenuProps,
      'expected test value in TextContextMenu.test.tsx'
    ).items.find((i) => i.label === 'Copy');
    act(() =>
      requireValue(
        requireValue(copyItem, 'expected test value in TextContextMenu.test.tsx').onClick,
        'expected test value in TextContextMenu.test.tsx'
      )()
    );
    expect(writeTextSpy).toHaveBeenCalledWith('copied');
    span.remove();
  });

  it('Paste inserts native clipboard text into the editable target', async () => {
    clipboardMocks.readClipboardText.mockResolvedValueOnce('pasted');
    const browserReadText = vi.fn(() => Promise.resolve('browser'));
    const originalClipboard = Object.getOwnPropertyDescriptor(navigator, 'clipboard');
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { readText: browserReadText },
    });
    // jsdom has no editing commands; record what the menu asks the editor to insert.
    const execCommand = vi.fn(() => true);
    Object.defineProperty(document, 'execCommand', { configurable: true, value: execCommand });
    onTestFinished(() => {
      Reflect.deleteProperty(document, 'execCommand');
      if (originalClipboard) {
        Object.defineProperty(navigator, 'clipboard', originalClipboard);
      } else {
        Reflect.deleteProperty(navigator, 'clipboard');
      }
    });

    const input = document.createElement('input');
    input.type = 'text';
    document.body.appendChild(input);

    clearSelection();
    act(() => fireContextMenu(input));

    const pasteItem = requireValue(
      capturedMenuProps,
      'expected test value in TextContextMenu.test.tsx'
    ).items.find((i) => i.label === 'Paste');
    await act(async () => {
      requireValue(
        requireValue(pasteItem, 'expected test value in TextContextMenu.test.tsx').onClick,
        'expected test value in TextContextMenu.test.tsx'
      )();
      await Promise.resolve();
    });

    // The WebView gates navigator.clipboard.readText behind a "Paste" callout the
    // user must click; menu paste must read through the native clipboard.
    expect(browserReadText).not.toHaveBeenCalled();
    expect(execCommand).toHaveBeenCalledWith('insertText', false, 'pasted');
    expect(document.activeElement).toBe(input);
    input.remove();
  });

  it('Select All calls input.select() for input elements', () => {
    const input = document.createElement('input');
    input.type = 'text';
    input.value = 'hello world';
    document.body.appendChild(input);
    const selectSpy = vi.spyOn(input, 'select');

    act(() => fireContextMenu(input));

    const selectAllItem = requireValue(
      capturedMenuProps,
      'expected test value in TextContextMenu.test.tsx'
    ).items.find((i) => i.label === 'Select All');
    act(() =>
      requireValue(
        requireValue(selectAllItem, 'expected test value in TextContextMenu.test.tsx').onClick,
        'expected test value in TextContextMenu.test.tsx'
      )()
    );
    expect(selectSpy).toHaveBeenCalled();
    input.remove();
  });

  it('Select All scopes to the log viewer when right-clicking selected log text', () => {
    const logs = document.createElement('div');
    logs.className = 'logs-viewer-content';
    logs.tabIndex = -1;
    const line = document.createElement('div');
    line.className = 'log-viewer-line';
    line.textContent = 'selected log text';
    logs.appendChild(line);
    document.body.appendChild(logs);

    const focusSpy = vi.spyOn(logs, 'focus');
    const removeAllRanges = vi.fn();
    const addRange = vi.fn();
    vi.spyOn(window, 'getSelection').mockReturnValue({
      toString: () => 'selected log text',
      isCollapsed: false,
      anchorNode: line,
      focusNode: line,
      anchorOffset: 0,
      focusOffset: 0,
      rangeCount: 1,
      removeAllRanges,
      addRange,
    } as unknown as Selection);

    act(() => fireContextMenu(line));

    const selectAllItem = requireValue(
      capturedMenuProps,
      'expected test value in TextContextMenu.test.tsx'
    ).items.find((item) => item.label === 'Select All');
    act(() =>
      requireValue(
        requireValue(selectAllItem, 'expected test value in TextContextMenu.test.tsx').onClick,
        'expected test value in TextContextMenu.test.tsx'
      )()
    );

    expect(focusSpy).toHaveBeenCalled();
    expect(removeAllRanges).toHaveBeenCalled();
    expect(addRange).toHaveBeenCalledTimes(1);
    logs.remove();
  });

  it('shows editable items for contenteditable elements', () => {
    const div = document.createElement('div');
    div.setAttribute('contenteditable', 'true');
    div.textContent = 'editable div';
    document.body.appendChild(div);

    stubSelection('editable div');
    act(() => fireContextMenu(div));
    expect(itemLabels()).toEqual(['Cut', 'Copy', 'Paste', 'Select All']);
    div.remove();
  });
});
