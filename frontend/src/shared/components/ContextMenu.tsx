/**
 * frontend/src/shared/components/ContextMenu.tsx
 *
 * UI component for ContextMenu.
 * Handles rendering and interactions for the shared components.
 */

import { useZoom } from '@core/contexts/ZoomContext';
import { CheckIcon } from '@shared/components/icons/SharedIcons';
import { setFocusPortalOwner } from '@shared/utils/focusOwnership';
import { withStableListKeys } from '@shared/utils/stableListKeys';
import { useKeyboardSurface } from '@ui/shortcuts';
import type React from 'react';
import { useEffect, useId, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import './ContextMenu.css';

export interface ContextMenuItem {
  actionId?: string;
  label?: string;
  onClick?: () => void;
  icon?: string | React.ReactNode;
  divider?: boolean;
  header?: boolean;
  disabled?: boolean;
  danger?: boolean;
  tooltip?: string;
  disabledReason?: string;
  /** Marks the item as one of a set of exclusive choices, shown with a check when chosen. */
  checked?: boolean;
}

interface ContextMenuProps {
  items: ContextMenuItem[];
  position: { x: number; y: number };
  onClose: () => void;
  /** Additional CSS class applied to the menu. */
  className?: string;
  /**
   * Leaves focus in the field the menu acts on. A field that saves when it is left
   * would otherwise settle its value before the chosen action reaches it. The menu
   * closes when anything else takes focus.
   */
  keepFocus?: boolean;
}

// A choice keeps its icon slot when unchecked so the labels of a set stay aligned.
const renderItemIcon = (item: ContextMenuItem): React.ReactNode => {
  if (item.checked !== undefined) {
    return (
      <span className="context-menu-icon">
        {item.checked ? <CheckIcon width={12} height={12} /> : null}
      </span>
    );
  }
  return item.icon ? <span className="context-menu-icon">{item.icon}</span> : null;
};

// aria-checked is only valid with the choice role, so the two are set together.
const itemRoleProps = (item: ContextMenuItem) =>
  item.checked === undefined
    ? { role: 'menuitem' as const }
    : { role: 'menuitemradio' as const, 'aria-checked': item.checked };

const ContextMenuOption = ({
  item,
  index,
  menuId,
  isFocused,
  keepFocus,
  activateItem,
  onFocus,
}: {
  item: ContextMenuItem;
  index: number;
  menuId: string;
  isFocused: boolean;
  keepFocus: boolean;
  activateItem: (item: ContextMenuItem) => void;
  onFocus: () => void;
}) => {
  const tooltip = item.tooltip ?? item.disabledReason;

  return (
    <button
      type="button"
      id={`context-menu-${menuId}-item-${index}`}
      className={`context-menu-item ${item.disabled ? 'disabled' : ''} ${
        item.danger ? 'danger' : ''
      } ${isFocused ? 'is-focused' : ''}`}
      {...itemRoleProps(item)}
      aria-disabled={item.disabled ? 'true' : 'false'}
      // Browsers send no press from a disabled button, so the menu could not stop
      // one from taking focus out of the field.
      disabled={item.disabled && !keepFocus}
      tabIndex={-1}
      data-context-action-id={item.actionId}
      data-context-index={index}
      onClick={() => {
        if (!item.disabled && item.onClick) {
          activateItem(item);
        }
      }}
      onMouseEnter={() => {
        if (!item.disabled) {
          onFocus();
        }
      }}
      title={tooltip}
    >
      {renderItemIcon(item)}
      <span className="context-menu-label">{item.label}</span>
      {!!(item.disabled && item.disabledReason) && (
        <span className="context-menu-reason">{item.disabledReason}</span>
      )}
    </button>
  );
};

const ContextMenu: React.FC<ContextMenuProps> = ({
  items,
  position,
  onClose,
  className,
  keepFocus = false,
}) => {
  const menuRef = useRef<HTMLDivElement>(null);
  // Capture before focusing the menu. Effect replay must not replace the
  // invoker with this menu itself.
  const [previousFocus] = useState<HTMLElement | null>(() =>
    typeof document !== 'undefined' && document.activeElement instanceof HTMLElement
      ? document.activeElement
      : null
  );
  const { zoomLevel } = useZoom();
  const [isPositioned, setIsPositioned] = useState(false);
  const menuId = useId().replace(/:/g, '');
  const selectableIndexes = useMemo(
    () =>
      items
        .map((item, index) => (!item.divider && !item.disabled && !item.header ? index : null))
        .filter((idx): idx is number => idx !== null),
    [items]
  );
  const firstSelectableIndex = selectableIndexes.length > 0 ? selectableIndexes[0] : -1;
  const [focusedIndex, setFocusedIndex] = useState(firstSelectableIndex);

  useEffect(() => {
    setFocusedIndex(firstSelectableIndex);
  }, [firstSelectableIndex]);

  useEffect(() => {
    if (isPositioned) {
      menuRef.current
        ?.querySelector<HTMLElement>(`[data-context-index="${focusedIndex}"]`)
        ?.scrollIntoView?.({ block: 'nearest' });
    }
  }, [focusedIndex, isPositioned]);

  const moveFocus = (direction: 1 | -1) => {
    if (selectableIndexes.length === 0) {
      return;
    }
    const currentPosition = selectableIndexes.indexOf(focusedIndex);
    const fallbackPosition = currentPosition === -1 ? 0 : currentPosition;
    const nextPosition =
      (fallbackPosition + direction + selectableIndexes.length) % selectableIndexes.length;
    setFocusedIndex(selectableIndexes[nextPosition]);
  };

  const activateItem = (item: ContextMenuItem) => {
    // Restore before the action so a newly opened dialog inherits a usable
    // invoker, and an action that deliberately moves focus keeps that focus.
    if (previousFocus?.isConnected) {
      previousFocus.focus();
    }
    item.onClick?.();
    onClose();
  };

  const activateFocusedItem = () => {
    if (focusedIndex === null || focusedIndex === undefined || focusedIndex < 0) {
      return;
    }
    const item = items[focusedIndex];
    if (!item || item.disabled || item.divider) {
      return;
    }
    activateItem(item);
  };

  const dismissFromKeyboard = () => {
    onClose();
    if (previousFocus?.isConnected) {
      previousFocus.focus();
    }
    return true;
  };

  useKeyboardSurface({
    kind: 'menu',
    rootRef: menuRef,
    active: true,
    priority: 925,
    suppressShortcuts: true,
    ownsAllKeys: keepFocus,
    onEscape: dismissFromKeyboard,
    onKeyDown: (event) => {
      if (event.key === 'Tab') {
        return dismissFromKeyboard();
      }
      if (event.key === 'ArrowDown') {
        moveFocus(1);
        return true;
      }
      if (event.key === 'ArrowUp') {
        moveFocus(-1);
        return true;
      }
      if (event.key === 'Enter' || event.key === ' ') {
        activateFocusedItem();
        return true;
      }
      return false;
    },
  });

  useEffect(() => {
    if (typeof document === 'undefined') {
      return;
    }

    const handleClickOutside = (event: MouseEvent) => {
      if (menuRef.current && !menuRef.current.contains(event.target as Node)) {
        onClose();
      }
    };

    const handleFocusElsewhere = (event: FocusEvent) => {
      if (event.target !== previousFocus && !menuRef.current?.contains(event.target as Node)) {
        onClose();
      }
    };

    // On window, ahead of the palette, which swallows the press that closes it.
    window.addEventListener('mousedown', handleClickOutside, true);
    if (keepFocus) {
      document.addEventListener('focusin', handleFocusElsewhere);
    }

    return () => {
      window.removeEventListener('mousedown', handleClickOutside, true);
      document.removeEventListener('focusin', handleFocusElsewhere);
    };
  }, [keepFocus, onClose, previousFocus]);

  // Adjust position for CSS zoom and prevent menu from going off-screen.
  // Uses useLayoutEffect to position before browser paint.
  // All constraint calculations happen in visual/viewport coordinates (what the user sees),
  // then convert to CSS coordinates at the end (dividing by zoom factor).
  useLayoutEffect(() => {
    if (menuRef.current) {
      const zoomFactor = zoomLevel / 100;

      // position.x/y are from clientX/clientY - already in visual coordinates
      // window.innerWidth/Height are the visual viewport size
      // For menu dimensions, use offsetWidth/Height which give CSS dimensions,
      // then multiply by zoom to get visual dimensions
      const menuVisualWidth = menuRef.current.offsetWidth * zoomFactor;
      const menuVisualHeight = menuRef.current.offsetHeight * zoomFactor;

      // Constrain in visual coordinates to keep menu fully on screen
      const padding = 10;
      const maxVisualX = window.innerWidth - menuVisualWidth - padding;
      const maxVisualY = window.innerHeight - menuVisualHeight - padding;

      const constrainedVisualX = Math.max(padding, Math.min(position.x, maxVisualX));
      const constrainedVisualY = Math.max(padding, Math.min(position.y, maxVisualY));

      // Convert to CSS coordinates (CSS values are scaled by zoom)
      const cssX = constrainedVisualX / zoomFactor;
      const cssY = constrainedVisualY / zoomFactor;

      menuRef.current.style.left = `${cssX}px`;
      menuRef.current.style.top = `${cssY}px`;

      // Show the menu now that it's positioned
      menuRef.current.style.visibility = 'visible';
      setIsPositioned(true);

      // Browsers reject focus while visibility is hidden; reveal it before
      // the state update commits so the first key reaches this menu.
      if (previousFocus) {
        // Keeps a dialog, palette or dropdown from treating the menu as outside it.
        setFocusPortalOwner(menuRef.current, previousFocus);
      }
      if (!keepFocus) {
        menuRef.current.focus();
      }
    }
  }, [keepFocus, position, previousFocus, zoomLevel]);

  const portalTarget = typeof document !== 'undefined' ? document.body : null;

  if (!portalTarget) {
    return null;
  }

  // Initial position is just for layout calculation; actual position is set by useEffect
  const zoomFactor = zoomLevel / 100;
  const initialX = position.x / zoomFactor;
  const initialY = position.y / zoomFactor;

  return createPortal(
    <div
      ref={menuRef}
      className={className ? `context-menu ${className}` : 'context-menu'}
      style={{
        left: initialX,
        top: initialY,
        // Hide until useEffect has constrained the position
        visibility: isPositioned ? 'visible' : 'hidden',
      }}
      role="menu"
      tabIndex={-1}
      data-focus-portal-owner={menuId}
      data-keeps-focus={keepFocus || undefined}
      onMouseDown={keepFocus ? (event) => event.preventDefault() : undefined}
      aria-activedescendant={
        focusedIndex >= 0 ? `context-menu-${menuId}-item-${focusedIndex}` : undefined
      }
    >
      {withStableListKeys(items, (item) => {
        if (item.divider) {
          return 'divider';
        } else {
          return item.actionId || `${item.header ? 'header' : 'item'}:${item.label}`;
        }
      }).map(({ key, value: item }, index) => {
        if (item.divider) {
          return <hr key={key} className="context-menu-divider" />;
        }
        // Render non-interactive headers (e.g., permission pending state).
        if (item.header) {
          return (
            <div key={key} className="context-menu-header">
              {item.label}
            </div>
          );
        }

        return (
          <ContextMenuOption
            key={key}
            item={item}
            index={index}
            menuId={menuId}
            isFocused={index === focusedIndex}
            keepFocus={keepFocus}
            activateItem={activateItem}
            onFocus={() => setFocusedIndex(index)}
          />
        );
      })}
    </div>,
    portalTarget
  );
};

export default ContextMenu;
