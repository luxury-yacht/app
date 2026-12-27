/**
 * frontend/src/ui/settings/sections/SettingsReorderList.tsx
 *
 * The ordered lists in Settings (saved themes, cost providers): rows reorder
 * by dragging their handle or with the Up and Down Arrow keys on it, and an
 * optional pinned row always stays last.
 */

import { useKeyboardSurface } from '@ui/shortcuts';
import {
  type Dispatch,
  type KeyboardEvent as ReactKeyboardEvent,
  type ReactNode,
  type SetStateAction,
  useCallback,
  useEffect,
  useRef,
  useState,
} from 'react';

const moved = (ids: readonly string[], fromIndex: number, toIndex: number): string[] => {
  const reordered = [...ids];
  const [id] = reordered.splice(fromIndex, 1);
  reordered.splice(toIndex, 0, id);
  return reordered;
};

/** The order after moving `id` one place; null when it cannot move. */
export function moveByOffset(
  ids: readonly string[],
  id: string,
  offset: -1 | 1,
  pinnedId?: string
): string[] | null {
  const fromIndex = ids.indexOf(id);
  const pinnedIndex = pinnedId === undefined ? -1 : ids.indexOf(pinnedId);
  const lastMovableIndex = pinnedIndex === -1 ? ids.length - 1 : pinnedIndex - 1;
  const toIndex = fromIndex + offset;
  if (id === pinnedId || fromIndex < 0 || toIndex < 0 || toIndex > lastMovableIndex) {
    return null;
  }
  return moved(ids, fromIndex, toIndex);
}

/** The order after dropping `id` on `targetId`; null when nothing moves or the pinned row would. */
export function moveOnto(
  ids: readonly string[],
  id: string,
  targetId: string,
  pinnedId?: string
): string[] | null {
  const fromIndex = ids.indexOf(id);
  const toIndex = ids.indexOf(targetId);
  if (id === targetId || id === pinnedId || targetId === pinnedId || fromIndex < 0 || toIndex < 0) {
    return null;
  }
  return moved(ids, fromIndex, toIndex);
}

export interface ListReorder {
  draggingId: string | null;
  dropTargetId: string | null;
  pinnedId?: string;
  setDraggingId: (id: string | null) => void;
  setDropTargetId: Dispatch<SetStateAction<string | null>>;
  drop: (targetId: string) => void;
  keyboardReorder: (id: string, offset: -1 | 1) => void;
}

/** Drag-and-drop and arrow-key reordering; `onReorder` receives each new order. */
export function useListReorder(
  ids: readonly string[],
  onReorder: (ids: string[]) => void,
  pinnedId?: string
): ListReorder {
  const [draggingId, setDraggingId] = useState<string | null>(null);
  const [dropTargetId, setDropTargetId] = useState<string | null>(null);
  const reorder = (reordered: string[] | null) => {
    if (reordered) {
      onReorder(reordered);
    }
  };
  return {
    draggingId,
    dropTargetId,
    pinnedId,
    setDraggingId,
    setDropTargetId,
    drop: (targetId) => {
      setDraggingId(null);
      setDropTargetId(null);
      reorder(draggingId ? moveOnto(ids, draggingId, targetId, pinnedId) : null);
    },
    keyboardReorder: (id, offset) => reorder(moveByOffset(ids, id, offset, pinnedId)),
  };
}

/** A row's drag handle, also moved with the Up and Down Arrow keys; a pinned row gets a placeholder. */
export function ReorderHandle({
  id,
  name,
  reorder,
}: Readonly<{
  id: string;
  name: string;
  reorder: ListReorder;
}>) {
  if (id === reorder.pinnedId) {
    return <span className="settings-list-drag-handle settings-list-drag-handle--placeholder" />;
  }
  return (
    <button
      type="button"
      className="settings-list-drag-handle"
      draggable
      onDragStart={(event) => {
        event.dataTransfer.effectAllowed = 'move';
        reorder.setDraggingId(id);
      }}
      onDragEnd={() => {
        reorder.setDraggingId(null);
        reorder.setDropTargetId(null);
      }}
      onDragOver={(event) => {
        if (!reorder.draggingId) {
          return;
        }
        event.preventDefault();
        reorder.setDropTargetId(id);
      }}
      onDragLeave={() => {
        reorder.setDropTargetId((current) => (current === id ? null : current));
      }}
      onDrop={(event) => {
        event.preventDefault();
        reorder.drop(id);
      }}
      onKeyDown={(event) => {
        if (event.key !== 'ArrowUp' && event.key !== 'ArrowDown') {
          return;
        }
        event.preventDefault();
        reorder.keyboardReorder(id, event.key === 'ArrowUp' ? -1 : 1);
      }}
      aria-label={`Reorder ${name}. Use Up and Down Arrow keys.`}
      title="Drag or use Up and Down Arrow keys to reorder"
    >
      &#x283F;
    </button>
  );
}

/** A row's classes: selected, dimmed while another row is edited, dragged, or under a drop. */
export function listRowClassName(
  id: string,
  reorder: ListReorder,
  { selected = false, dimmed = false }: { selected?: boolean; dimmed?: boolean } = {}
): string {
  return [
    'setting-item setting-item-surface settings-list-row',
    selected && 'settings-list-row--selected',
    id === reorder.draggingId && 'settings-list-row--dragging',
    id === reorder.dropTargetId &&
      id !== reorder.draggingId &&
      id !== reorder.pinnedId &&
      'settings-list-row--drop-target',
    dimmed && 'settings-list-row--dimmed',
  ]
    .filter(Boolean)
    .join(' ');
}

export function SettingsList({
  loading,
  loadingText,
  children,
}: Readonly<{
  loading: boolean;
  loadingText: string;
  children: ReactNode;
}>) {
  if (loading) {
    return <div className="settings-list-loading">{loadingText}</div>;
  }
  return <div className="settings-list">{children}</div>;
}

/** In a row editor's text field, Enter saves; keys other than Escape stay in the field. */
export function handleRowEditorKeyDown(
  event: ReactKeyboardEvent<HTMLInputElement>,
  onSave: () => void
) {
  if (event.key === 'Enter') {
    onSave();
  } else if (event.key !== 'Escape') {
    event.stopPropagation();
  }
}

/** Closing an editor removes the focused field; focus goes on from `target` then. */
function restoreLostFocus(target: HTMLElement | null | undefined) {
  if (document.activeElement === null || document.activeElement === document.body) {
    target?.focus();
  }
}

/**
 * For a value shown as a button that turns into a field. A key that ends the
 * edit returns focus to the button. A blur also ends it, but then focus is
 * moving to what was clicked, and taking it back would stop that.
 */
export function useValueEditorFocus(editing: boolean) {
  const valueButtonRef = useRef<HTMLButtonElement>(null);
  const endedByBlurRef = useRef(false);
  useEffect(() => {
    if (!editing) {
      return;
    }
    endedByBlurRef.current = false;
    return () => {
      if (!endedByBlurRef.current) {
        restoreLostFocus(valueButtonRef.current);
      }
    };
  }, [editing]);
  const markEndedByBlur = () => {
    endedByBlurRef.current = true;
  };
  return { valueButtonRef, markEndedByBlur };
}

// What a row editor was opened with: its row's edit button, or the list's add button.
const editorOpener = (row: HTMLElement | null, list: HTMLElement | null) =>
  row?.isConnected
    ? row.querySelector<HTMLElement>('[data-row-editor-opener]')
    : list?.querySelector<HTMLElement>(':scope > [data-row-editor-opener]');

/**
 * While a row is being edited, Escape in the Settings content cancels the edit
 * instead of closing Settings. Closing the editor returns focus to the button
 * marked data-row-editor-opener. Returns the ref for the editor's fields.
 */
export function useRowEditor(onCancel: () => void) {
  const contentRef = useRef<HTMLElement | null>(null);
  const rowRef = useRef<HTMLElement | null>(null);
  useKeyboardSurface({
    kind: 'editor',
    rootRef: contentRef,
    active: true,
    // With focus nowhere, Escape goes to the newest blocking surface.
    blocking: true,
    onEscape: () => {
      onCancel();
      return true;
    },
  });
  useEffect(() => {
    const row = rowRef.current;
    const list = row?.parentElement ?? null;
    return () => restoreLostFocus(editorOpener(row, list));
  }, []);
  return useCallback((fields: HTMLElement | null) => {
    rowRef.current = fields?.closest<HTMLElement>('.settings-list-row') ?? null;
    contentRef.current = fields?.closest<HTMLElement>('.settings-modal-content') ?? rowRef.current;
  }, []);
}
