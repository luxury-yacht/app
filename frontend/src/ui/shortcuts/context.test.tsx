/**
 * frontend/src/ui/shortcuts/context.test.tsx
 *
 * Test suite for context.
 * Covers key behaviors and edge cases for context.
 */

import { act, useEffect, useEffectEvent, useRef } from 'react';
import * as ReactDOM from 'react-dom/client';
import { afterEach, beforeEach, describe, expect, it, onTestFinished, vi } from 'vitest';

import { requireValue } from '@/test-utils/requireValue';
import {
  applySelectAll,
  cutContentEditableSelection,
  deriveCopyText,
  KeyboardProvider,
  pasteIntoContentEditable,
  useKeyboardContext,
} from './context';
import { useShortcut, useShortcuts } from './hooks';
import { useKeyboardSurface } from './surfaces';

const runtimeMocks = vi.hoisted(() => ({
  eventsOn: vi.fn<(event: string, handler: (...args: unknown[]) => void) => () => void>(
    () => () => undefined
  ),
  writeClipboardText: vi.fn<(text: string) => Promise<void>>(() => Promise.resolve()),
}));

vi.mock('@core/desktop-runtime', () => ({
  desktopRuntimeAvailable: () => false,
  onEvent: runtimeMocks.eventsOn,
  writeClipboardText: runtimeMocks.writeClipboardText,
}));

type KeyboardContextApi = ReturnType<typeof useKeyboardContext>;

describe('KeyboardProvider', () => {
  let container: HTMLDivElement;
  let root: ReactDOM.Root;

  beforeEach(() => {
    container = document.createElement('div');
    document.body.appendChild(container);
    root = ReactDOM.createRoot(container);
  });

  afterEach(() => {
    act(() => {
      root.unmount();
    });
    container.remove();
    vi.restoreAllMocks();
    runtimeMocks.eventsOn.mockReset().mockReturnValue(() => undefined);
  });

  it('reports availability for registered shortcuts', async () => {
    const apiRef: { current: KeyboardContextApi | null } = { current: null };
    const listHandler = vi.fn();

    const Harness = () => {
      const ctx = useKeyboardContext();

      useEffect(() => {
        apiRef.current = ctx;
      }, [ctx]);

      const registerListShortcut = useEffectEvent(() => {
        const listId = ctx.registerShortcut({
          key: 'l',
          priority: 1,
          handler: listHandler,
          description: 'List scope action',
          category: 'Navigation',
        });
        const disabledId = ctx.registerShortcut({
          key: 'x',
          enabled: false,
          handler: vi.fn(),
          description: 'Disabled action',
          category: 'Navigation',
        });
        return () => {
          ctx.unregisterShortcut(listId);
          ctx.unregisterShortcut(disabledId);
        };
      });
      useEffect(() => registerListShortcut(), []);

      return null;
    };

    await act(async () => {
      root.render(
        <KeyboardProvider>
          <Harness />
        </KeyboardProvider>
      );
      await Promise.resolve();
    });

    expect(apiRef.current).not.toBeNull();
    expect(apiRef.current?.isShortcutAvailable('l')).toBe(true);
    expect(apiRef.current?.isShortcutAvailable('x')).toBe(false);
    expect(apiRef.current?.getAvailableShortcuts()).toEqual(
      expect.arrayContaining([
        {
          category: 'Search',
          shortcuts: [expect.objectContaining({ description: 'Focus active search' })],
        },
        {
          category: 'Navigation',
          shortcuts: [expect.objectContaining({ description: 'List scope action' })],
        },
      ])
    );
  });

  it('orders help by task and action without changing dispatch priority or availability', async () => {
    const apiRef: { current: KeyboardContextApi | null } = { current: null };
    const lowerPriority = vi.fn();
    const higherPriority = vi.fn();
    const categories = [
      'Navigation',
      'Search',
      'Windows & Panels',
      'Zoom',
      'Resource Data',
      'Tables',
      'YAML',
      'Logs',
      'Settings & Tools',
    ];
    const Harness = () => {
      apiRef.current = useKeyboardContext();
      useShortcuts(
        [...categories].reverse().map((category, index) => ({
          key: String(index),
          category,
          description: `${category} action`,
          handler: vi.fn(),
        }))
      );
      useShortcut({
        key: 'k',
        description: 'Earlier in help',
        category: 'Navigation',
        helpOrder: 10,
        priority: 1,
        handler: lowerPriority,
      });
      useShortcut({
        key: 'k',
        description: 'Later in help',
        category: 'Navigation',
        helpOrder: 20,
        priority: 100,
        handler: higherPriority,
      });
      useShortcut({
        key: 'a',
        description: 'Native zoom',
        category: 'Zoom',
        helpOrder: 10,
        enabled: false,
        discoverable: true,
        handler: vi.fn(),
      });
      useShortcut({
        key: 'x',
        description: 'Unavailable action',
        category: 'Inactive',
        enabled: false,
        handler: vi.fn(),
      });
      return null;
    };

    await act(async () => {
      root.render(
        <KeyboardProvider>
          <Harness />
        </KeyboardProvider>
      );
    });

    const groups = apiRef.current?.getAvailableShortcuts();
    expect(groups?.map(({ category }) => category)).toEqual(categories);
    expect(groups?.[0].shortcuts.map(({ description }) => description)).toEqual([
      'Earlier in help',
      'Later in help',
      'Navigation action',
    ]);
    expect(groups?.[3].shortcuts[0].description).toBe('Native zoom');
    act(() => {
      document.dispatchEvent(new KeyboardEvent('keydown', { key: 'k', bubbles: true }));
    });
    expect(higherPriority).toHaveBeenCalledOnce();
    expect(lowerPriority).not.toHaveBeenCalled();
  });

  it('executes the highest priority shortcut for matching key events', async () => {
    const apiRef: { current: KeyboardContextApi | null } = { current: null };
    const lowPriorityHandler = vi.fn();
    const highPriorityHandler = vi.fn();

    const Harness = () => {
      const ctx = useKeyboardContext();

      useEffect(() => {
        apiRef.current = ctx;
      }, [ctx]);

      const registerPriorityShortcuts = useEffectEvent(() => {
        const lowId = ctx.registerShortcut({
          key: 'k',
          priority: 1,
          handler: lowPriorityHandler,
          description: 'Lower priority action',
        });
        const highId = ctx.registerShortcut({
          key: 'k',
          priority: 5,
          handler: highPriorityHandler,
          description: 'Higher priority action',
        });
        return () => {
          ctx.unregisterShortcut(lowId);
          ctx.unregisterShortcut(highId);
        };
      });
      useEffect(() => registerPriorityShortcuts(), []);

      return null;
    };

    await act(async () => {
      root.render(
        <KeyboardProvider>
          <Harness />
        </KeyboardProvider>
      );
      await Promise.resolve();
    });

    expect(apiRef.current).not.toBeNull();
    const event = new KeyboardEvent('keydown', { key: 'k', bubbles: true, cancelable: true });

    act(() => {
      document.dispatchEvent(event);
    });

    expect(highPriorityHandler).toHaveBeenCalledTimes(1);
    expect(lowPriorityHandler).not.toHaveBeenCalled();
    expect(event.defaultPrevented).toBe(true);

    const repeatedEvent = new KeyboardEvent('keydown', {
      key: 'k',
      repeat: true,
      bubbles: true,
      cancelable: true,
    });
    act(() => {
      document.dispatchEvent(repeatedEvent);
    });

    expect(highPriorityHandler).toHaveBeenCalledTimes(2);
    expect(repeatedEvent.defaultPrevented).toBe(true);
  });

  describe('helper functions', () => {
    it('removes YAML line numbers when deriving copy text', () => {
      const yamlNode = document.createElement('pre');
      yamlNode.className = 'yaml-content';
      document.body.appendChild(yamlNode);
      const selection = {
        isCollapsed: false,
        toString: () => '  1 apiVersion: v1\n  2 kind: Pod',
        anchorNode: yamlNode,
      } as unknown as Selection;

      expect(deriveCopyText(selection)).toBe('apiVersion: v1\nkind: Pod');
      expect(deriveCopyText(null)).toBeNull();
      document.body.removeChild(yamlNode);
    });

    it('selects all contents of active element when provided', () => {
      const removeAllRanges = vi.fn();
      const addRange = vi.fn();
      const selection = {
        removeAllRanges,
        addRange,
      } as unknown as Selection;
      const element = document.createElement('div');

      applySelectAll(selection, element);
      expect(removeAllRanges).toHaveBeenCalled();
      expect(addRange).toHaveBeenCalled();

      const execSpy = vi.fn();
      const originalExecDescriptor = Object.getOwnPropertyDescriptor(document, 'execCommand');
      Object.defineProperty(document, 'execCommand', {
        configurable: true,
        writable: true,
        value: execSpy,
      });
      applySelectAll(selection, null);
      expect(execSpy).toHaveBeenCalledWith('selectAll');
      if (originalExecDescriptor) {
        Object.defineProperty(document, 'execCommand', originalExecDescriptor);
      } else {
        Reflect.deleteProperty(document, 'execCommand');
      }
    });

    it('cuts a contenteditable selection through the Selection API', () => {
      const writeText = runtimeMocks.writeClipboardText;
      writeText.mockClear();
      const deleteFromDocument = vi.fn();
      const selectedNode = document.createTextNode('selected text');
      const selection = {
        isCollapsed: false,
        toString: () => 'selected text',
        anchorNode: selectedNode,
        deleteFromDocument,
      } as unknown as Selection;

      expect(cutContentEditableSelection(selection)).toBe(true);
      expect(writeText).toHaveBeenCalledWith('selected text');
      expect(deleteFromDocument).toHaveBeenCalledTimes(1);
    });

    it('pastes text at a contenteditable range and leaves the caret after it', () => {
      const insertNode = vi.fn();
      const setStartAfter = vi.fn();
      const collapse = vi.fn();
      const range = {
        deleteContents: vi.fn(),
        insertNode,
        setStartAfter,
        collapse,
      } as unknown as Range;
      const removeAllRanges = vi.fn();
      const addRange = vi.fn();
      const selection = {
        rangeCount: 1,
        getRangeAt: vi.fn(() => range),
        removeAllRanges,
        addRange,
      } as unknown as Selection;

      expect(pasteIntoContentEditable('pasted text', selection)).toBe(true);
      const insertedNode = insertNode.mock.calls[0]?.[0] as Text;
      expect(insertedNode.data).toBe('pasted text');
      expect(range.deleteContents).toHaveBeenCalledTimes(1);
      expect(setStartAfter).toHaveBeenCalledWith(insertedNode);
      expect(collapse).toHaveBeenCalledWith(true);
      expect(removeAllRanges).toHaveBeenCalledTimes(1);
      expect(addRange).toHaveBeenCalledWith(range);
    });
  });
});

describe('keyboard handling edge cases', () => {
  let container: HTMLDivElement;
  let root: ReactDOM.Root;

  beforeEach(() => {
    container = document.createElement('div');
    document.body.appendChild(container);
    root = ReactDOM.createRoot(container);
  });

  afterEach(() => {
    act(() => {
      root.unmount();
    });
    container.remove();
    vi.restoreAllMocks();
  });

  it.each(['input', 'textarea'])(
    'leaves shifted punctuation in a %s while help still works outside it',
    async (tag) => {
      const openHelp = vi.fn();
      const Harness = () => {
        useShortcut({ key: '?', modifiers: { shift: true }, handler: openHelp });
        return <button type="button">Outside editor</button>;
      };
      await act(async () =>
        root.render(
          <KeyboardProvider>
            <Harness />
          </KeyboardProvider>
        )
      );
      const input = document.createElement(tag);
      container.appendChild(input);
      input.focus();
      const typing = new KeyboardEvent('keydown', {
        key: '?',
        shiftKey: true,
        bubbles: true,
        cancelable: true,
      });
      act(() => {
        input.dispatchEvent(typing);
      });
      expect(typing.defaultPrevented).toBe(false);
      expect(openHelp).not.toHaveBeenCalled();

      const help = new KeyboardEvent('keydown', {
        key: '?',
        shiftKey: true,
        bubbles: true,
        cancelable: true,
      });
      const button = container.querySelector('button');
      button?.focus();
      act(() => {
        button?.dispatchEvent(help);
      });
      expect(help.defaultPrevented).toBe(true);
      expect(openHelp).toHaveBeenCalledTimes(1);
    }
  );

  it('allows extended modifier shortcuts in inputs while protecting native copy/paste', async () => {
    const plainCopyHandler = vi.fn();
    const extendedHandler = vi.fn();
    const apiRef: { current: KeyboardContextApi | null } = { current: null };

    const Harness = () => {
      const ctx = useKeyboardContext();

      useEffect(() => {
        apiRef.current = ctx;
      }, [ctx]);

      const registerCopyShortcuts = useEffectEvent(() => {
        const plainId = ctx.registerShortcut({
          key: 'c',
          modifiers: { meta: true },
          handler: plainCopyHandler,
          description: 'Plain copy override',
        });
        const extendedId = ctx.registerShortcut({
          key: 'c',
          modifiers: { meta: true, shift: true },
          handler: extendedHandler,
          description: 'Extended copy',
        });
        return () => {
          ctx.unregisterShortcut(plainId);
          ctx.unregisterShortcut(extendedId);
        };
      });
      useEffect(() => registerCopyShortcuts(), []);

      return null;
    };

    await act(async () => {
      root.render(
        <KeyboardProvider>
          <Harness />
        </KeyboardProvider>
      );
      await Promise.resolve();
    });

    const input = document.createElement('input');
    document.body.appendChild(input);
    input.focus();

    const plainEvent = new KeyboardEvent('keydown', {
      key: 'c',
      metaKey: true,
      bubbles: true,
      cancelable: true,
    });

    act(() => {
      input.dispatchEvent(plainEvent);
    });

    expect(plainCopyHandler).not.toHaveBeenCalled();
    expect(plainEvent.defaultPrevented).toBe(false);

    const extendedEvent = new KeyboardEvent('keydown', {
      key: 'c',
      metaKey: true,
      shiftKey: true,
      bubbles: true,
      cancelable: true,
    });

    act(() => {
      input.dispatchEvent(extendedEvent);
    });

    expect(extendedHandler).toHaveBeenCalledTimes(1);
    expect(extendedEvent.defaultPrevented).toBe(true);

    input.remove();
  });

  it('registers Wails menu bridge events for cut/copy/paste/selectAll', async () => {
    const disposedEvents: string[] = [];
    runtimeMocks.eventsOn.mockImplementation((event) => () => {
      disposedEvents.push(event);
    });

    await act(async () => {
      root.render(
        <KeyboardProvider>
          <div />
        </KeyboardProvider>
      );
      await Promise.resolve();
    });

    const registeredEvents = runtimeMocks.eventsOn.mock.calls.map(([event]) => event);
    expect(registeredEvents).toEqual(
      expect.arrayContaining(['menu:cut', 'menu:copy', 'menu:paste', 'menu:selectAll'])
    );

    act(() => {
      root.unmount();
    });

    expect(disposedEvents).toEqual(
      expect.arrayContaining(['menu:cut', 'menu:copy', 'menu:paste', 'menu:selectAll'])
    );
  });

  it('routes menu cut to the surface containing the focused element', async () => {
    const onNativeAction = vi.fn(() => true);
    const surfaceRoot = document.createElement('div');
    const focusable = document.createElement('button');
    surfaceRoot.appendChild(focusable);
    document.body.appendChild(surfaceRoot);
    const rootRef = { current: surfaceRoot };

    const Harness = () => {
      const ctx = useKeyboardContext();
      const registerEditorSurface = useEffectEvent(() => {
        const id = ctx.registerSurface({ kind: 'editor', rootRef, onNativeAction });
        return () => ctx.unregisterSurface(id);
      });
      useEffect(() => registerEditorSurface(), []);
      return null;
    };

    await act(async () => {
      root.render(
        <KeyboardProvider>
          <Harness />
        </KeyboardProvider>
      );
      await Promise.resolve();
    });

    focusable.focus();

    // Mock calls accumulate across this describe block; take the handler from
    // the provider rendered by this test.
    const cutRegistrations = runtimeMocks.eventsOn.mock.calls.filter(
      ([event]) => event === 'menu:cut'
    );
    const cutHandler = cutRegistrations[cutRegistrations.length - 1]?.[1] as
      | (() => void)
      | undefined;
    expect(typeof cutHandler).toBe('function');

    act(() => {
      cutHandler?.();
    });

    expect(onNativeAction).toHaveBeenCalledWith(
      expect.objectContaining({ action: 'cut', activeElement: focusable })
    );

    surfaceRoot.remove();
  });

  it('cuts the focused input selection through the menu bridge fallback', async () => {
    const writeText = runtimeMocks.writeClipboardText;
    writeText.mockClear();

    await act(async () => {
      root.render(
        <KeyboardProvider>
          <div />
        </KeyboardProvider>
      );
      await Promise.resolve();
    });

    const input = document.createElement('input');
    input.value = 'kind: ConfigMap';
    document.body.appendChild(input);
    input.focus();
    input.setSelectionRange(0, 4);

    const inputEvents = vi.fn();
    input.addEventListener('input', inputEvents);

    const cutRegistrations = runtimeMocks.eventsOn.mock.calls.filter(
      ([event]) => event === 'menu:cut'
    );
    const cutHandler = cutRegistrations[cutRegistrations.length - 1]?.[1] as
      | (() => void)
      | undefined;
    expect(typeof cutHandler).toBe('function');

    act(() => {
      cutHandler?.();
    });

    expect(writeText).toHaveBeenCalledWith('kind');
    expect(input.value).toBe(': ConfigMap');
    expect(inputEvents).toHaveBeenCalled();

    input.remove();
  });

  // Cmd/Ctrl+C is a menu accelerator, so the browser's own copy never runs. Text
  // selected inside a field is not part of the document selection.
  it('copies the text selected in the focused field through the menu bridge', async () => {
    await act(async () => {
      root.render(
        <KeyboardProvider>
          <input aria-label="name" defaultValue="hello world" />
          <textarea aria-label="notes" defaultValue="line one" />
          <input aria-label="secret" type="password" defaultValue="hunter2" />
        </KeyboardProvider>
      );
      await Promise.resolve();
    });
    const copyRegistrations = runtimeMocks.eventsOn.mock.calls.filter(
      ([event]) => event === 'menu:copy'
    );
    const copy = copyRegistrations[copyRegistrations.length - 1]?.[1];
    const copyFrom = (label: string, start: number, end: number) => {
      runtimeMocks.writeClipboardText.mockClear();
      const field = requireValue(
        container.querySelector<HTMLInputElement | HTMLTextAreaElement>(`[aria-label="${label}"]`),
        `expected the ${label} field`
      );
      field.focus();
      field.setSelectionRange(start, end);
      act(() => copy?.());
      return runtimeMocks.writeClipboardText.mock.calls;
    };

    expect(copyFrom('name', 6, 11)).toEqual([['world']]);
    expect(copyFrom('notes', 0, 4)).toEqual([['line']]);
    expect(copyFrom('name', 3, 3)).toEqual([]);
    expect(copyFrom('secret', 0, 7)).toEqual([]);
  });

  // A number field reports no selection range and rejects setRangeText, so the
  // text comes from the document selection, which calls itself collapsed while it
  // sits inside a field, and edits go through the browser's own commands.
  describe('in a number field', () => {
    const renderPortField = async (props: { readOnly?: boolean } = {}) => {
      await act(async () => {
        root.render(
          <KeyboardProvider>
            <input aria-label="port" type="number" defaultValue="18080" {...props} />
          </KeyboardProvider>
        );
        await Promise.resolve();
      });
      const field = requireValue(
        container.querySelector<HTMLInputElement>('[aria-label="port"]'),
        'expected the port field'
      );
      field.focus();
      runtimeMocks.writeClipboardText.mockClear();
      // jsdom has no editing commands; record what the browser is asked to do.
      const execCommand = vi.fn(() => true);
      Object.defineProperty(document, 'execCommand', { configurable: true, value: execCommand });
      onTestFinished(() => {
        Reflect.deleteProperty(document, 'execCommand');
      });
      return execCommand;
    };
    const select = (text: string, isCollapsed: boolean) => {
      const spy = vi.spyOn(window, 'getSelection').mockReturnValue({
        toString: () => text,
        isCollapsed,
        anchorNode: document.body,
      } as unknown as Selection);
      onTestFinished(() => spy.mockRestore());
    };
    const sendFromMenu = (event: string, text?: string) => {
      const registrations = runtimeMocks.eventsOn.mock.calls.filter(([name]) => name === event);
      const handler = registrations[registrations.length - 1]?.[1] as (text?: string) => void;
      act(() => handler(text));
    };

    it('copies and cuts the selected digits', async () => {
      const execCommand = await renderPortField();
      select('8080', true);

      sendFromMenu('menu:copy');
      expect(runtimeMocks.writeClipboardText.mock.calls).toEqual([['8080']]);
      expect(execCommand).not.toHaveBeenCalled();

      sendFromMenu('menu:cut');
      expect(runtimeMocks.writeClipboardText.mock.calls).toEqual([['8080'], ['8080']]);
      expect(execCommand.mock.calls).toEqual([['delete']]);
    });

    it('pastes over the selection', async () => {
      const execCommand = await renderPortField();
      sendFromMenu('menu:paste', '9090');
      expect(execCommand.mock.calls).toEqual([['insertText', false, '9090']]);
    });

    it('is left alone by Cut when the selected text is elsewhere on the page', async () => {
      const execCommand = await renderPortField();
      select('text on the page', false);
      sendFromMenu('menu:cut');
      expect(execCommand).not.toHaveBeenCalled();
      expect(runtimeMocks.writeClipboardText).not.toHaveBeenCalled();
    });

    // Chromium keeps the last text field's selection while a checkbox has focus, so
    // an editing command would change that field.
    it('does not lend its handling to a focused checkbox', async () => {
      const execCommand = await renderPortField();
      const checkbox = document.createElement('input');
      checkbox.type = 'checkbox';
      document.body.append(checkbox);
      onTestFinished(() => checkbox.remove());
      checkbox.focus();
      select('8080', true);
      sendFromMenu('menu:copy');
      sendFromMenu('menu:cut');
      sendFromMenu('menu:paste', '9090');
      expect(execCommand).not.toHaveBeenCalled();
      expect(runtimeMocks.writeClipboardText).not.toHaveBeenCalled();
    });

    it('can be copied from but not changed when read-only', async () => {
      const execCommand = await renderPortField({ readOnly: true });
      select('8080', true);
      sendFromMenu('menu:copy');
      sendFromMenu('menu:cut');
      sendFromMenu('menu:paste', '9090');
      expect(runtimeMocks.writeClipboardText.mock.calls).toEqual([['8080']]);
      expect(execCommand).not.toHaveBeenCalled();
    });
  });

  // The menu's Select All arrives as an event, not the browser's own command, so
  // a focused text box must select its own text. The log viewer is the case that
  // broke: its search box sits in a region surface beside a log view whose
  // surface selects the logs.
  it('selects the focused text box through the menu bridge', async () => {
    const selectLogs = vi.fn(() => true);
    const LogViewerLike = () => {
      const viewerRef = useRef<HTMLDivElement>(null);
      const logsRef = useRef<HTMLPreElement>(null);
      useKeyboardSurface({ kind: 'region', rootRef: viewerRef, onEscape: () => true });
      useKeyboardSurface({
        kind: 'editor',
        rootRef: logsRef,
        captureWhenActive: true,
        onNativeAction: ({ action }) => (action === 'selectAll' ? selectLogs() : false),
      });
      return (
        <div ref={viewerRef}>
          <input data-testid="search" defaultValue="error in worker" />
          <pre ref={logsRef}>line one</pre>
        </div>
      );
    };
    await act(async () => {
      root.render(
        <KeyboardProvider>
          <LogViewerLike />
        </KeyboardProvider>
      );
      await Promise.resolve();
    });

    const input = container.querySelector<HTMLInputElement>('[data-testid="search"]');
    input?.focus();
    input?.setSelectionRange(3, 3);
    const selectAllRegistrations = runtimeMocks.eventsOn.mock.calls.filter(
      ([event]) => event === 'menu:selectAll'
    );
    const selectAllHandler = selectAllRegistrations[selectAllRegistrations.length - 1]?.[1] as
      | (() => void)
      | undefined;

    act(() => {
      selectAllHandler?.();
    });

    expect(input?.selectionStart).toBe(0);
    expect(input?.selectionEnd).toBe('error in worker'.length);
    expect(selectLogs).not.toHaveBeenCalled();
  });

  it('pastes into the focused input through the menu bridge fallback', async () => {
    await act(async () => {
      root.render(
        <KeyboardProvider>
          <div />
        </KeyboardProvider>
      );
      await Promise.resolve();
    });

    const input = document.createElement('input');
    input.value = 'kind: Pod';
    document.body.appendChild(input);
    input.focus();
    input.setSelectionRange(6, 9);
    const inputEvents = vi.fn();
    input.addEventListener('input', inputEvents);

    const pasteRegistrations = runtimeMocks.eventsOn.mock.calls.filter(
      ([event]) => event === 'menu:paste'
    );
    const pasteHandler = pasteRegistrations[pasteRegistrations.length - 1]?.[1] as
      | ((text: string) => void)
      | undefined;

    act(() => {
      pasteHandler?.('Service');
    });

    expect(input.value).toBe('kind: Service');
    expect(inputEvents).toHaveBeenCalledTimes(1);
    input.remove();
  });
});
