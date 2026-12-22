/**
 * Docked-panel resize interactions.
 *
 * Native floating windows are resized and moved by the operating system. This
 * hook deliberately owns only the right and bottom dock separators.
 */

import type { KeyboardEvent as ReactKeyboardEvent, MouseEvent as ReactMouseEvent } from 'react';
import { useCallback, useEffect, useRef, useState } from 'react';
import { getAppZoomFactor } from '@/shared/utils/appZoom';
import { getContentBounds } from './dockablePanelLayout';
import type { DockPosition } from './useDockablePanelState';

interface DockablePanelState {
  position: DockPosition;
  size: { width: number; height: number };
  isOpen: boolean;
  setSize: (size: { width: number; height: number }) => void;
}

interface DockablePanelDragResizeOptions {
  panelState: DockablePanelState;
  safeMinWidth: number;
  safeMinHeight: number;
  isMaximized: boolean;
}

const KEYBOARD_RESIZE_STEP = 16;
const RANGE_RESIZE_KEYS = new Set([
  'ArrowLeft',
  'ArrowRight',
  'ArrowUp',
  'ArrowDown',
  'Home',
  'End',
  'PageUp',
  'PageDown',
]);
type DockedPosition = 'right' | 'bottom';
type DockedResizeAction = number | 'minimum' | 'maximum';

const DOCKED_RESIZE_ACTIONS: Record<DockedPosition, Partial<Record<string, DockedResizeAction>>> = {
  right: {
    ArrowLeft: KEYBOARD_RESIZE_STEP,
    ArrowRight: -KEYBOARD_RESIZE_STEP,
    Home: 'minimum',
    End: 'maximum',
  },
  bottom: {
    ArrowUp: KEYBOARD_RESIZE_STEP,
    ArrowDown: -KEYBOARD_RESIZE_STEP,
    Home: 'minimum',
    End: 'maximum',
  },
};

const calculateDockedKeyboardSize = (
  key: string,
  position: DockedPosition,
  current: number,
  minimum: number,
  maximum: number
): number | null => {
  const action = DOCKED_RESIZE_ACTIONS[position][key];
  if (action === undefined) {
    return null;
  }
  if (action === 'minimum') {
    return minimum;
  }
  if (action === 'maximum') {
    return maximum;
  }
  return Math.min(Math.max(current + action, minimum), maximum);
};

export function useDockablePanelDragResize(options: DockablePanelDragResizeOptions) {
  const { panelState, safeMinWidth, safeMinHeight, isMaximized } = options;
  const panelStateRef = useRef(panelState);
  const [resizeDirection, setResizeDirection] = useState<'n' | 'w' | ''>('');
  const isResizing = resizeDirection !== '';
  const resizeStartRef = useRef({ width: 0, height: 0, pointer: 0 });

  useEffect(() => {
    panelStateRef.current = panelState;
  }, [panelState]);

  const handleMouseDownResize = useCallback(
    (event: ReactMouseEvent, direction: string) => {
      if (isMaximized || (direction !== 'n' && direction !== 'w')) {
        return;
      }
      event.stopPropagation();
      event.preventDefault();
      setResizeDirection(direction);
      resizeStartRef.current = {
        width: panelState.size.width,
        height: panelState.size.height,
        pointer: direction === 'w' ? event.clientX : event.clientY,
      };
    },
    [isMaximized, panelState.size.height, panelState.size.width]
  );

  const handleDockedKeyboardResize = useCallback(
    (event: ReactKeyboardEvent<HTMLElement>, position: DockedPosition) => {
      if (!RANGE_RESIZE_KEYS.has(event.key)) {
        return;
      }
      // Own native range keys even when this dock assigns them no resize action.
      event.preventDefault();
      event.stopPropagation();
      const content = getContentBounds();
      const dimension = position === 'right' ? 'width' : 'height';
      const minimum = position === 'right' ? safeMinWidth : safeMinHeight;
      const maximum = Math.max(minimum, content[dimension]);
      const current = panelState.size[dimension];
      const next = calculateDockedKeyboardSize(event.key, position, current, minimum, maximum);
      if (next === null) {
        return;
      }
      panelState.setSize({ ...panelState.size, [dimension]: next });
    },
    [panelState, safeMinHeight, safeMinWidth]
  );

  useEffect(() => {
    if (!resizeDirection) {
      return;
    }

    const handleMouseMove = (event: MouseEvent) => {
      const current = panelStateRef.current;
      const content = getContentBounds();
      const start = resizeStartRef.current;
      const pointer = resizeDirection === 'w' ? event.clientX : event.clientY;
      const moved = (pointer - start.pointer) / getAppZoomFactor();
      if (resizeDirection === 'w') {
        current.setSize({
          width: Math.max(safeMinWidth, Math.min(content.width, start.width - moved)),
          height: current.size.height,
        });
        return;
      }
      current.setSize({
        width: current.size.width,
        height: Math.max(safeMinHeight, Math.min(content.height, start.height - moved)),
      });
    };

    const stopResize = () => {
      setResizeDirection('');
    };

    document.body.classList.add(
      'dockable-panel-resizing',
      `dockable-panel-resizing-${resizeDirection}`
    );
    window.addEventListener('mousemove', handleMouseMove);
    window.addEventListener('mouseup', stopResize, { once: true });
    return () => {
      document.body.classList.remove(
        'dockable-panel-resizing',
        'dockable-panel-resizing-n',
        'dockable-panel-resizing-w'
      );
      window.removeEventListener('mousemove', handleMouseMove);
      window.removeEventListener('mouseup', stopResize);
    };
  }, [resizeDirection, safeMinHeight, safeMinWidth]);

  useEffect(() => {
    if (!panelState.isOpen && isResizing) {
      setResizeDirection('');
    }
  }, [isResizing, panelState.isOpen]);

  return {
    isResizing,
    handleMouseDownResize,
    handleDockedKeyboardResize,
  };
}
