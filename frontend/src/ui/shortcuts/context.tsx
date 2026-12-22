/**
 * frontend/src/ui/shortcuts/context.tsx
 *
 * Module source for context.
 * Implements context logic for the UI layer.
 */

import { onEvent, writeClipboardText } from '@core/desktop-runtime';
import type React from 'react';
import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
} from 'react';
import type {
  RegisteredShortcut,
  ShortcutDefinition,
  ShortcutGroup,
  ShortcutMap,
  ShortcutModifiers,
} from '@/types/shortcuts';
import { isMacPlatform } from '@/utils/platform';
import { focusRegisteredSearchShortcutTarget } from './searchShortcutRegistry';
import { buildShortcutHelpGroups } from './shortcutHelp';
import { useKeyboardFocusIndicator } from './useKeyboardFocusIndicator';
import { getShortcutKey, isInputElement, modifiersMatch, resolveEventElement } from './utils';

interface KeyboardProviderValue {
  // Registration
  registerShortcut: (shortcut: ShortcutDefinition) => string; // Returns shortcut ID
  unregisterShortcut: (id: string) => void;

  // Help and discovery
  getAvailableShortcuts: () => ShortcutGroup[];
  isShortcutAvailable: (key: string, modifiers?: ShortcutModifiers) => boolean;

  // Control
  setEnabled: (enabled: boolean) => void; // Global enable/disable
  isEnabled: boolean;

  // Surface registration
  registerSurface: (surface: KeyboardSurfaceOptions) => string;
  unregisterSurface: (id: string) => void;
  hasActiveBlockingSurface: () => boolean;

  // Native action bridge
  dispatchNativeAction: (action: KeyboardNativeAction, text?: string) => boolean;
}

export type KeyboardNativeAction = 'copy' | 'cut' | 'selectAll' | 'paste';

export interface KeyboardSurfaceNativeActionContext {
  action: KeyboardNativeAction;
  activeElement: Element | null;
  selection: Selection | null;
  text?: string;
}

export type KeyboardSurfaceKeyResult = boolean | 'handled-no-prevent' | undefined;

export interface KeyboardSurfaceOptions {
  kind: 'modal' | 'palette' | 'menu' | 'dropdown' | 'panel' | 'region' | 'editor';
  rootRef: React.RefObject<HTMLElement | null>;
  active?: boolean;
  priority?: number;
  blocking?: boolean;
  captureWhenActive?: boolean;
  suppressShortcuts?: boolean;
  /** While active, takes keys ahead of whatever has focus, inside this surface or not. */
  ownsAllKeys?: boolean;
  onApplicationMenuShortcut?: (event: KeyboardEvent, command?: string) => void;
  onKeyDown?: (event: KeyboardEvent) => KeyboardSurfaceKeyResult;
  onEscape?: (event: KeyboardEvent) => KeyboardSurfaceKeyResult;
  onNativeAction?: (context: KeyboardSurfaceNativeActionContext) => boolean | undefined;
}

interface RegisteredKeyboardSurface extends KeyboardSurfaceOptions {
  id: string;
  active: boolean;
  priority: number;
  blocking: boolean;
  captureWhenActive: boolean;
  suppressShortcuts: boolean;
  ownsAllKeys: boolean;
  registeredAt: number;
}

const KeyboardContext = createContext<KeyboardProviderValue | null>(null);

const getSurfaceContainmentDepth = (target: Element, root: HTMLElement | null): number => {
  if (!root) {
    return Number.POSITIVE_INFINITY;
  }

  let depth = 0;
  let current: Element | null = target;
  while (current) {
    if (current === root) {
      return depth;
    }
    current = current.parentElement;
    depth += 1;
  }

  return Number.POSITIVE_INFINITY;
};

export function useKeyboardContext() {
  const context = useContext(KeyboardContext);
  if (!context) {
    throw new Error('useKeyboardContext must be used within KeyboardProvider');
  }
  return context;
}

export function useOptionalKeyboardContext() {
  return useContext(KeyboardContext);
}

interface KeyboardProviderProps {
  children: React.ReactNode;
  disabled?: boolean; // Disable all shortcuts (e.g., when modal is open)
}

const YAML_COPY_CLASSES = ['yaml-pre', 'yaml-content'] as const;
const LOG_COPY_CLASSES = ['logs-viewer-text', 'logs-viewer-content'] as const;

const hasAnyClass = (element: Element, classNames: readonly string[]) =>
  classNames.some((className) => element.classList.contains(className));

const findCopySurface = (anchorNode: Node | null): 'yaml' | 'logs' | null => {
  let currentNode = anchorNode;
  while (currentNode && currentNode !== document.body) {
    if (currentNode instanceof Element) {
      if (hasAnyClass(currentNode, YAML_COPY_CLASSES)) {
        return 'yaml';
      }
      if (hasAnyClass(currentNode, LOG_COPY_CLASSES)) {
        return 'logs';
      }
    }
    currentNode = currentNode.parentNode;
  }
  return null;
};

export const deriveCopyText = (selection: Selection | null): string | null => {
  if (!selection || selection.isCollapsed) {
    return null;
  }

  const selectedText = selection.toString();
  if (!selectedText) {
    return null;
  }
  return findCopySurface(selection.anchorNode) === 'yaml'
    ? selectedText.replace(/^[ \t]*\d+[ \t]*/gm, '')
    : selectedText;
};

type TextEntryElement = HTMLInputElement | HTMLTextAreaElement;

const isTextEntryElement = (element: Element | null): element is TextEntryElement =>
  element instanceof HTMLInputElement || element instanceof HTMLTextAreaElement;

/** A number field reports no selection range, and refuses edits made by range. */
const isNumberField = (element: TextEntryElement): boolean =>
  element instanceof HTMLInputElement && element.type === 'number';

/**
 * The digits selected in a number field. They are in the document selection while
 * the field has focus, but it calls itself collapsed. One that doesn't is holding
 * text from elsewhere on the page.
 */
const numberFieldSelection = (element: TextEntryElement): string | null => {
  const selection = window.getSelection();
  return document.activeElement === element && selection?.isCollapsed
    ? selection.toString() || null
    : null;
};

/** The text selected inside a field, or null. A password is never copied. */
const textEntrySelection = (element: TextEntryElement): string | null => {
  if (element instanceof HTMLInputElement && element.type === 'password') {
    return null;
  }
  if (isNumberField(element)) {
    return numberFieldSelection(element);
  }
  return element.value.slice(element.selectionStart ?? 0, element.selectionEnd ?? 0) || null;
};

/** The text Copy takes when element is the one acted on. */
export const selectedTextFor = (element: Element | null): string | null =>
  (isTextEntryElement(element) ? textEntrySelection(element) : null) ??
  deriveCopyText(window.getSelection());

export const applySelectAll = (selection: Selection | null, activeElement: Element | null) => {
  // A text box's text is not part of the document selection, so it selects its own.
  if (isTextEntryElement(activeElement)) {
    activeElement.select();
    return;
  }
  if (!selection) {
    return;
  }

  if (activeElement && activeElement !== document.body) {
    selection.removeAllRanges();
    const range = document.createRange();
    range.selectNodeContents(activeElement);
    selection.addRange(range);
  } else if (typeof document.execCommand === 'function') {
    document.execCommand('selectAll');
  }
};

const cutTextEntrySelection = (element: TextEntryElement): boolean => {
  if (element.readOnly || element.disabled) {
    return false;
  }
  const text = textEntrySelection(element);
  if (!text) {
    return false;
  }
  void writeClipboardText(text);
  if (isNumberField(element)) {
    // The browser's own edit fires the input event itself.
    return document.execCommand('delete');
  }
  element.setRangeText('');
  element.dispatchEvent(new Event('input', { bubbles: true }));
  return true;
};

const resolveContentEditableRoot = (selection: Selection): HTMLElement | null => {
  const anchorElement =
    selection.anchorNode instanceof HTMLElement
      ? selection.anchorNode
      : selection.anchorNode?.parentElement;
  return (
    anchorElement?.closest<HTMLElement>('[contenteditable]:not([contenteditable="false"])') ?? null
  );
};

type ContentEditableInputType = 'deleteByCut' | 'insertText';

const dispatchContentEditableInput = (
  root: HTMLElement | null,
  inputType: ContentEditableInputType,
  data: string | null
) => {
  root?.dispatchEvent(
    new InputEvent('input', {
      bubbles: true,
      inputType,
      data,
    })
  );
};

export const cutContentEditableSelection = (
  selection: Selection | null = window.getSelection()
): boolean => {
  const text = deriveCopyText(selection);
  if (!text) {
    return false;
  }
  const root = selection ? resolveContentEditableRoot(selection) : null;
  void writeClipboardText(text);
  selection?.deleteFromDocument();
  dispatchContentEditableInput(root, 'deleteByCut', null);
  return true;
};

const pasteIntoTextEntry = (element: TextEntryElement, text: string): boolean => {
  if (element.readOnly || element.disabled) {
    return false;
  }
  if (isNumberField(element)) {
    // Drops characters the field can't hold, such as a trailing newline.
    return document.execCommand('insertText', false, text);
  }
  if (element.selectionStart === null) {
    // A checkbox, slider or similar holds no text.
    return false;
  }
  const start = element.selectionStart;
  const end = element.selectionEnd ?? start;
  element.setRangeText(text, start, end, 'end');
  element.dispatchEvent(new Event('input', { bubbles: true }));
  return true;
};

export const pasteIntoContentEditable = (
  text: string,
  selection: Selection | null = window.getSelection()
): boolean => {
  if (!selection || selection.rangeCount === 0) {
    return false;
  }
  const root = resolveContentEditableRoot(selection);
  const range = selection.getRangeAt(0);
  range.deleteContents();
  const insertedNode = document.createTextNode(text);
  range.insertNode(insertedNode);
  range.setStartAfter(insertedNode);
  range.collapse(true);
  selection.removeAllRanges();
  selection.addRange(range);
  dispatchContentEditableInput(root, 'insertText', text);
  return true;
};

const isHandledSurfaceResult = (result: KeyboardSurfaceKeyResult) =>
  result === true || result === 'handled-no-prevent';

const claimKeyboardEvent = (event: KeyboardEvent, result: KeyboardSurfaceKeyResult): boolean => {
  if (!isHandledSurfaceResult(result)) {
    return false;
  }
  if (result !== 'handled-no-prevent') {
    event.preventDefault();
  }
  event.stopPropagation();
  return true;
};

const dispatchSurfaceHandler = (
  event: KeyboardEvent,
  handler: ((event: KeyboardEvent) => KeyboardSurfaceKeyResult) | undefined
) => claimKeyboardEvent(event, handler?.(event));

const dispatchKeyThroughSurfaces = (
  event: KeyboardEvent,
  surfaces: RegisteredKeyboardSurface[]
): boolean => {
  for (const surface of surfaces) {
    if (dispatchSurfaceHandler(event, surface.onKeyDown)) {
      return true;
    }
  }
  return false;
};

const dispatchEscapeThroughSurfaces = (
  event: KeyboardEvent,
  surfaces: RegisteredKeyboardSurface[]
): boolean => {
  for (const surface of surfaces) {
    if (dispatchSurfaceHandler(event, surface.onEscape)) {
      return true;
    }
    if (dispatchSurfaceHandler(event, surface.onKeyDown)) {
      return true;
    }
  }
  // Shortcut suppression must not prevent an enclosing modal from owning Escape.
  return surfaces.some((surface) => surface.suppressShortcuts);
};

const STANDARD_EDIT_KEYS = new Set(['a', 'c', 'v', 'x']);

const isUnmodifiedStandardEditKey = (event: KeyboardEvent): boolean =>
  (event.metaKey || event.ctrlKey) &&
  !event.shiftKey &&
  !event.altKey &&
  STANDARD_EDIT_KEYS.has(event.key.toLowerCase());

const hasAnyShortcutModifier = (event: KeyboardEvent) =>
  event.metaKey || event.ctrlKey || event.shiftKey || event.altKey;

const shouldDeferToNativeEditing = (event: KeyboardEvent): boolean => {
  if (isUnmodifiedStandardEditKey(event)) {
    return true;
  }
  const isTypedCharacter = event.key.length === 1 && !event.ctrlKey && !event.metaKey;
  return isInputElement(event.target) && (isTypedCharacter || !hasAnyShortcutModifier(event));
};

const findHighestPriorityShortcut = (
  event: KeyboardEvent,
  shortcuts: ShortcutMap
): RegisteredShortcut | null => {
  const shortcutKey = getShortcutKey(event.key, {
    ctrl: event.ctrlKey,
    shift: event.shiftKey,
    alt: event.altKey,
    meta: event.metaKey,
  });
  const candidates = shortcuts.get(shortcutKey);
  if (!candidates) {
    return null;
  }
  return (
    candidates
      .filter((shortcut) => shortcut.enabled !== false && modifiersMatch(event, shortcut.modifiers))
      .sort((a, b) => (b.priority ?? 0) - (a.priority ?? 0))[0] ?? null
  );
};

const dispatchShortcut = (event: KeyboardEvent, shortcut: RegisteredShortcut) => {
  const result = shortcut.handler(event);
  if (result !== false) {
    event.preventDefault();
    event.stopPropagation();
  }
};

interface KeyboardEventRoutingContext {
  getSurfaceCandidates: (target: EventTarget | null) => RegisteredKeyboardSurface[];
  shortcuts: ShortcutMap;
}

const routeEscapeKey = (event: KeyboardEvent, surfaces: RegisteredKeyboardSurface[]): boolean => {
  if (event.key !== 'Escape') {
    return false;
  }
  return dispatchEscapeThroughSurfaces(event, surfaces);
};

const routeTargetSurfaceKey = (
  event: KeyboardEvent,
  targetSurface: RegisteredKeyboardSurface | null
): boolean => {
  if (event.key === 'Escape') {
    return false;
  }
  return dispatchSurfaceHandler(event, targetSurface?.onKeyDown);
};

// Control+Tab belongs to app regions even inside editors. Plain Tab first
// belongs to local surfaces, then falls back to the containing app region.
const routeTabKey = (
  event: KeyboardEvent,
  context: KeyboardEventRoutingContext,
  blocked: boolean
) => {
  if (event.key !== 'Tab' || event.defaultPrevented || event.altKey || event.metaKey) {
    return;
  }
  if (event.ctrlKey) {
    if (blocked) {
      claimKeyboardEvent(event, true);
      return;
    }
  } else if (dispatchKeyThroughSurfaces(event, context.getSurfaceCandidates(event.target))) {
    return;
  }
  if (blocked) {
    return;
  }
  const shortcut = findHighestPriorityShortcut(event, context.shortcuts);
  if (shortcut) {
    dispatchShortcut(event, shortcut);
  }
};

const routeKeyboardEvent = (event: KeyboardEvent, context: KeyboardEventRoutingContext) => {
  if (event.key === 'Tab') {
    return;
  }
  const surfaces = context.getSurfaceCandidates(event.target);
  const targetSurface = surfaces[0] ?? null;
  if (routeEscapeKey(event, surfaces)) {
    return;
  }
  if (routeTargetSurfaceKey(event, targetSurface)) {
    return;
  }
  const shortcut = findHighestPriorityShortcut(event, context.shortcuts);
  if (!shortcut) {
    return;
  }
  const isApplicationMenuShortcut = shortcut.scope === 'application-menu';
  if (targetSurface?.suppressShortcuts && !isApplicationMenuShortcut) {
    return;
  }
  if (isApplicationMenuShortcut) {
    if (targetSurface?.suppressShortcuts) {
      targetSurface.onApplicationMenuShortcut?.(event, shortcut.applicationMenuCommand);
    }
    dispatchShortcut(event, shortcut);
    return;
  }
  if (shouldDeferToNativeEditing(event)) {
    return;
  }
  dispatchShortcut(event, shortcut);
};

/**
 * Offers a key to a menu that left focus in the field it acts on, before the field
 * sees it. A key the menu has no use for goes no further, so it can't type there.
 * Command and Control combinations go on to their usual owners.
 */
const routeKeyToOwner = (event: KeyboardEvent, context: KeyboardEventRoutingContext) => {
  if (event.key === 'Tab') {
    if (!event.ctrlKey && !event.altKey && !event.metaKey) {
      dispatchKeyThroughSurfaces(event, context.getSurfaceCandidates(event.target));
    }
    return;
  }
  routeKeyboardEvent(event, context);
  if (!event.defaultPrevented && !event.ctrlKey && !event.metaKey) {
    claimKeyboardEvent(event, true);
  }
};

export function KeyboardProvider({ children, disabled = false }: Readonly<KeyboardProviderProps>) {
  useKeyboardFocusIndicator();
  const [shortcuts, setShortcuts] = useState<ShortcutMap>(new Map());
  const [isEnabled, setIsEnabled] = useState(!disabled);
  const shortcutIdCounter = useRef(0);
  const surfaceIdCounter = useRef(0);
  const surfacesRef = useRef<Map<string, RegisteredKeyboardSurface>>(new Map());

  // Register a shortcut
  const registerShortcut = useCallback((shortcut: ShortcutDefinition): string => {
    const id = `shortcut-${++shortcutIdCounter.current}`;
    const registered: RegisteredShortcut = { ...shortcut, id };

    setShortcuts((prev) => {
      const next = new Map(prev);
      const key = getShortcutKey(shortcut.key, shortcut.modifiers);
      const existing = next.get(key) || [];
      next.set(key, [...existing, registered]);
      return next;
    });

    return id;
  }, []);

  // Unregister a shortcut
  const unregisterShortcut = useCallback((id: string) => {
    setShortcuts((prev) => {
      const next = new Map(prev);
      for (const [key, registeredShortcuts] of next.entries()) {
        const filtered = registeredShortcuts.filter((s) => s.id !== id);
        if (filtered.length === 0) {
          next.delete(key);
        } else {
          next.set(key, filtered);
        }
      }
      return next;
    });
  }, []);

  useEffect(() => {
    const id = registerShortcut({
      key: 'f',
      modifiers: isMacPlatform() ? { meta: true } : { ctrl: true },
      handler: () => Boolean(focusRegisteredSearchShortcutTarget()),
      description: 'Focus active search',
      category: 'Search',
      helpOrder: 20,
      priority: 1000,
    });
    return () => unregisterShortcut(id);
  }, [registerShortcut, unregisterShortcut]);

  const getOrderedSurfaces = useCallback((): RegisteredKeyboardSurface[] => {
    return Array.from(surfacesRef.current.values())
      .filter((surface) => surface.active && surface.rootRef.current)
      .sort((a, b) => {
        if (a.blocking !== b.blocking) {
          return Number(b.blocking) - Number(a.blocking);
        }
        if (a.captureWhenActive !== b.captureWhenActive) {
          return Number(b.captureWhenActive) - Number(a.captureWhenActive);
        }
        if (a.priority !== b.priority) {
          return b.priority - a.priority;
        }
        return b.registeredAt - a.registeredAt;
      });
  }, []);

  const getSurfaceCandidates = useCallback(
    (target: EventTarget | null): RegisteredKeyboardSurface[] => {
      const targetElement = resolveEventElement(target);
      const orderedSurfaces = getOrderedSurfaces();
      const keyOwner = orderedSurfaces.find((surface) => surface.ownsAllKeys);
      if (keyOwner) {
        return [keyOwner];
      }

      if (targetElement) {
        const containingSurfaces = orderedSurfaces.filter((surface) =>
          surface.rootRef.current?.contains(targetElement)
        );
        if (containingSurfaces.length > 0) {
          return containingSurfaces.sort((a, b) => {
            const depthDiff =
              getSurfaceContainmentDepth(targetElement, a.rootRef.current) -
              getSurfaceContainmentDepth(targetElement, b.rootRef.current);
            if (depthDiff !== 0) {
              return depthDiff;
            }
            return orderedSurfaces.indexOf(a) - orderedSurfaces.indexOf(b);
          });
        }
      }

      const blockingSurfaces = orderedSurfaces.filter((surface) => surface.blocking);
      if (blockingSurfaces.length > 0) {
        return blockingSurfaces;
      }

      return orderedSurfaces.filter((surface) => surface.captureWhenActive);
    },
    [getOrderedSurfaces]
  );

  const registerSurface = useCallback((surface: KeyboardSurfaceOptions): string => {
    const id = `surface-${++surfaceIdCounter.current}`;
    surfacesRef.current.set(id, {
      ...surface,
      id,
      active: surface.active ?? true,
      priority: surface.priority ?? 0,
      blocking: surface.blocking ?? false,
      captureWhenActive: surface.captureWhenActive ?? false,
      suppressShortcuts: surface.suppressShortcuts ?? false,
      ownsAllKeys: surface.ownsAllKeys ?? false,
      registeredAt: surfaceIdCounter.current,
    });
    return id;
  }, []);

  const unregisterSurface = useCallback((id: string) => {
    surfacesRef.current.delete(id);
  }, []);

  const hasActiveBlockingSurface = useCallback(
    () => getOrderedSurfaces().some((surface) => surface.blocking),
    [getOrderedSurfaces]
  );

  const dispatchNativeAction = useCallback(
    (action: KeyboardNativeAction, text?: string): boolean => {
      const targetSurface = getSurfaceCandidates(document.activeElement)[0];
      if (!targetSurface?.onNativeAction) {
        return false;
      }

      return (
        targetSurface.onNativeAction({
          action,
          activeElement: document.activeElement,
          selection: window.getSelection(),
          text,
        }) === true
      );
    },
    [getSurfaceCandidates]
  );

  const applyNativeCutFallback = useCallback((): boolean => {
    const activeElement = document.activeElement;
    if (isTextEntryElement(activeElement)) {
      return cutTextEntrySelection(activeElement);
    }
    if (activeElement instanceof HTMLElement && activeElement.isContentEditable) {
      return cutContentEditableSelection();
    }
    return false;
  }, []);

  const applyNativePasteFallback = useCallback((text: string): boolean => {
    const activeElement = document.activeElement;
    if (isTextEntryElement(activeElement)) {
      return pasteIntoTextEntry(activeElement, text);
    }
    if (activeElement instanceof HTMLElement && activeElement.isContentEditable) {
      return pasteIntoContentEditable(text);
    }
    return false;
  }, []);

  // Handle keyboard events
  useEffect(() => {
    if (!isEnabled || disabled) {
      return;
    }

    const isOwned = (event: KeyboardEvent) =>
      getSurfaceCandidates(event.target)[0]?.ownsAllKeys === true;

    const handleOwnedKeyDown = (event: KeyboardEvent) => {
      if (isOwned(event)) {
        routeKeyToOwner(event, { getSurfaceCandidates, shortcuts });
      }
    };

    const handleCapturedTabKeyDown = (event: KeyboardEvent) => {
      routeTabKey(event, { getSurfaceCandidates, shortcuts }, hasActiveBlockingSurface());
    };

    const handleKeyDown = (event: KeyboardEvent) => {
      if (!isOwned(event)) {
        routeKeyboardEvent(event, { getSurfaceCandidates, shortcuts });
      }
    };

    // On window, so it runs before a dialog's focus trap on document.
    window.addEventListener('keydown', handleOwnedKeyDown, true);
    document.addEventListener('keydown', handleCapturedTabKeyDown, true);
    document.addEventListener('keydown', handleKeyDown);
    return () => {
      window.removeEventListener('keydown', handleOwnedKeyDown, true);
      document.removeEventListener('keydown', handleCapturedTabKeyDown, true);
      document.removeEventListener('keydown', handleKeyDown);
    };
  }, [disabled, getSurfaceCandidates, hasActiveBlockingSurface, isEnabled, shortcuts]);

  // Handle menu events from Wails
  useEffect(() => {
    const handleMenuCopy = () => {
      if (dispatchNativeAction('copy')) {
        return;
      }
      const text = selectedTextFor(document.activeElement);
      if (text) {
        void writeClipboardText(text);
      }
    };

    const handleMenuCut = () => {
      if (dispatchNativeAction('cut')) {
        return;
      }
      applyNativeCutFallback();
    };

    const handleMenuSelectAll = () => {
      if (dispatchNativeAction('selectAll')) {
        return;
      }
      applySelectAll(window.getSelection(), document.activeElement as Element | null);
    };

    const handleMenuPaste = (text?: string) => {
      const content = typeof text === 'string' ? text : '';
      if (dispatchNativeAction('paste', content)) {
        return;
      }
      applyNativePasteFallback(content);
    };

    // Register event listeners
    const disposeCut = onEvent('menu:cut', handleMenuCut);
    const disposeCopy = onEvent('menu:copy', handleMenuCopy);
    const disposePaste = onEvent('menu:paste', handleMenuPaste);
    const disposeSelectAll = onEvent('menu:selectAll', handleMenuSelectAll);

    // Cleanup
    return () => {
      disposeCut();
      disposeCopy();
      disposePaste();
      disposeSelectAll();
    };
  }, [applyNativeCutFallback, applyNativePasteFallback, dispatchNativeAction]);

  // Get available shortcuts for current context
  const getAvailableShortcuts = useCallback(() => buildShortcutHelpGroups(shortcuts), [shortcuts]);

  // Check if a shortcut is available
  const isShortcutAvailable = useCallback(
    (key: string, modifiers?: ShortcutModifiers): boolean => {
      const shortcutKey = getShortcutKey(key, modifiers);
      const shortcutList = shortcuts.get(shortcutKey);
      return shortcutList
        ? shortcutList.some((shortcut) => shortcut.enabled || shortcut.enabled === undefined)
        : false;
    },
    [shortcuts]
  );

  const value = useMemo<KeyboardProviderValue>(
    () => ({
      registerShortcut,
      unregisterShortcut,
      getAvailableShortcuts,
      isShortcutAvailable,
      setEnabled: setIsEnabled,
      isEnabled: isEnabled && !disabled,
      registerSurface,
      unregisterSurface,
      hasActiveBlockingSurface,
      dispatchNativeAction,
    }),
    [
      registerShortcut,
      unregisterShortcut,
      getAvailableShortcuts,
      isShortcutAvailable,
      isEnabled,
      disabled,
      registerSurface,
      unregisterSurface,
      hasActiveBlockingSurface,
      dispatchNativeAction,
    ]
  );

  return <KeyboardContext.Provider value={value}>{children}</KeyboardContext.Provider>;
}
