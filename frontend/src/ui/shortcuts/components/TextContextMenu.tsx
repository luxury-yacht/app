/**
 * frontend/src/ui/shortcuts/components/TextContextMenu.tsx
 *
 * Provides a consistent custom right-click context menu with Copy, Cut,
 * Paste, and Select All on text-relevant elements (inputs, textareas,
 * contenteditable, and selected text). CodeMirror editors are skipped
 * here because YamlTab registers its own handler via domEventHandlers,
 * but both render the same ContextMenu component for visual consistency.
 */

import { readClipboardText, writeClipboardText } from '@core/desktop-runtime';
import ContextMenu, { type ContextMenuItem } from '@shared/components/ContextMenu';
import type React from 'react';
import { useCallback, useEffect, useState } from 'react';
import { selectedTextFor } from '../context';

interface TextContextMenuState {
  position: { x: number; y: number };
  items: ContextMenuItem[];
}

/** Input types that represent textual content (not buttons, checkboxes, etc.). */
const TEXTUAL_INPUT_TYPES = new Set([
  'text',
  'search',
  'url',
  'email',
  'password',
  'tel',
  'number',
]);

function isTextualInput(el: HTMLInputElement): boolean {
  return TEXTUAL_INPUT_TYPES.has(el.type);
}

/** Check whether the target is an editable text element. */
function isEditableTarget(target: Element): boolean {
  if (target instanceof HTMLInputElement) {
    return isTextualInput(target) && !target.readOnly && !target.disabled;
  }
  if (target instanceof HTMLTextAreaElement) {
    return !target.readOnly && !target.disabled;
  }
  if (target.closest('[contenteditable="true"]')) {
    return true;
  }
  return false;
}

function getLogSelectionRoot(target: Element | null): HTMLElement | null {
  return target?.closest('.logs-viewer-content') as HTMLElement | null;
}

function selectNodeContents(root: HTMLElement): void {
  const selection = window.getSelection();
  if (!selection) {
    return;
  }

  selection.removeAllRanges();
  const range = document.createRange();
  range.selectNodeContents(root);
  selection.addRange(range);
}

function focusTarget(target: Element | null): void {
  if (target instanceof HTMLElement) {
    target.focus();
  }
}

function selectAllIn(target: Element): void {
  const logs = getLogSelectionRoot(target);
  if (target instanceof HTMLInputElement || target instanceof HTMLTextAreaElement) {
    target.focus();
    target.select();
  } else if (logs) {
    logs.focus();
    selectNodeContents(logs);
  } else {
    document.execCommand('selectAll');
  }
}

/** Whether a right-click on the target opens this menu. */
function hasTextToActOn(target: Element, selectedText: string | null): boolean {
  return Boolean(
    selectedText ||
      (target instanceof HTMLInputElement && isTextualInput(target)) ||
      target instanceof HTMLTextAreaElement ||
      target.closest('[contenteditable="true"]') ||
      getLogSelectionRoot(target)
  );
}

function buildTextMenuItems(target: Element, selectedText: string | null): ContextMenuItem[] {
  const editable = isEditableTarget(target);
  // A field keeps focus, so a shortcut can change it while the menu is open: read
  // it again when chosen. A log can scroll the selected rows away meanwhile, so
  // other text is what was selected when the menu opened.
  const copy = (): boolean => {
    const text = editable ? selectedTextFor(target) : selectedText;
    if (text) {
      void writeClipboardText(text);
    }
    return Boolean(text);
  };
  const copyItem: ContextMenuItem = { label: 'Copy', disabled: !selectedText, onClick: copy };
  const selectAllItems: ContextMenuItem[] = [
    { divider: true },
    { label: 'Select All', onClick: () => selectAllIn(target) },
  ];
  if (!editable) {
    return [copyItem, ...selectAllItems];
  }
  return [
    {
      label: 'Cut',
      disabled: !selectedText,
      onClick: () => {
        focusTarget(target);
        if (copy()) {
          document.execCommand('delete');
        }
      },
    },
    copyItem,
    {
      label: 'Paste',
      onClick: () => {
        focusTarget(target);
        readClipboardText()
          .then((text) => {
            if (text) {
              document.execCommand('insertText', false, text);
            }
          })
          .catch(() => undefined);
      },
    },
    ...selectAllItems,
  ];
}

const TextContextMenu: React.FC = () => {
  const [menu, setMenu] = useState<TextContextMenuState | null>(null);
  const handleClose = useCallback(() => setMenu(null), []);

  useEffect(() => {
    const handleContextMenu = (event: MouseEvent) => {
      const { target } = event;
      // Skip if already handled (e.g., GridTable or CodeMirror context menus).
      // CodeMirror editors have their own handler in YamlTab.
      if (event.defaultPrevented || !(target instanceof Element) || target.closest('.cm-editor')) {
        return;
      }
      const selectedText = selectedTextFor(target);
      if (!hasTextToActOn(target, selectedText)) {
        return;
      }
      event.preventDefault();
      setMenu({
        position: { x: event.clientX, y: event.clientY },
        items: buildTextMenuItems(target, selectedText),
      });
    };

    document.addEventListener('contextmenu', handleContextMenu);
    return () => document.removeEventListener('contextmenu', handleContextMenu);
  }, []);

  if (!menu) {
    return null;
  }

  return (
    <ContextMenu items={menu.items} position={menu.position} onClose={handleClose} keepFocus />
  );
};

export default TextContextMenu;
