/**
 * frontend/src/ui/settings/sections/SettingsReorderList.tsx
 *
 * The ordered lists in Settings (saved themes, cost providers): rows reorder
 * by dragging their handle or with the Up and Down Arrow keys on it, and an
 * optional pinned row always stays last.
 */

import {
  type Dispatch,
  type KeyboardEvent as ReactKeyboardEvent,
  type ReactNode,
  type SetStateAction,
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

/** In a row editor's text field, Enter saves and Escape cancels; other keys stay in the field. */
export function handleRowEditorKeyDown(
  event: ReactKeyboardEvent<HTMLInputElement>,
  onSave: () => void,
  onCancel: () => void
) {
  if (event.key === 'Enter') {
    onSave();
    return;
  }
  if (event.key === 'Escape') {
    onCancel();
    return;
  }
  event.stopPropagation();
}
