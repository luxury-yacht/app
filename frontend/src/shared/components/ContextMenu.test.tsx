import { ZoomProvider } from '@core/contexts/ZoomContext';
import { KeyboardProvider } from '@ui/shortcuts';
import { act, StrictMode, useRef } from 'react';
import * as ReactDOM from 'react-dom/client';
import { afterEach, beforeEach, describe, expect, it, onTestFinished, vi } from 'vitest';
import ContextMenu from './ContextMenu';
import Dropdown from './dropdowns/Dropdown/Dropdown';
import { useModalFocusTrap } from './modals/useModalFocusTrap';

const runtimeMocks = vi.hoisted(() => ({
  eventsOn: vi.fn(() => () => undefined),
}));

vi.mock('@core/desktop-runtime', () => ({
  desktopRuntimeAvailable: () => false,
  onEvent: runtimeMocks.eventsOn,
}));

vi.mock('@core/backend-api', () => ({
  GetZoomLevel: vi.fn().mockResolvedValue(100),
  SetZoomLevel: vi.fn().mockResolvedValue(undefined),
}));

describe('ContextMenu', () => {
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
    runtimeMocks.eventsOn.mockReset().mockReturnValue(() => undefined);
  });

  const renderMenu = async (overrides: Partial<React.ComponentProps<typeof ContextMenu>> = {}) => {
    const onClose = overrides.onClose ?? vi.fn();
    const items =
      overrides.items ??
      ([{ label: 'Delete', onClick: vi.fn() }] satisfies React.ComponentProps<
        typeof ContextMenu
      >['items']);

    await act(async () => {
      root.render(
        <StrictMode>
          <ZoomProvider>
            <KeyboardProvider>
              <ContextMenu
                items={items}
                position={{ x: 100, y: 120 }}
                onClose={onClose}
                {...overrides}
              />
            </KeyboardProvider>
          </ZoomProvider>
        </StrictMode>
      );
      await Promise.resolve();
    });

    const menu = document.body.querySelector('.context-menu') as HTMLDivElement | null;
    if (!menu) {
      throw new Error('Context menu failed to render');
    }
    return { menu, items, onClose };
  };

  it.each([{ key: 'Tab' }, { key: 'Tab', shiftKey: true }, { key: 'Escape' }])(
    'returns focus to the invoking control on %o',
    async (init) => {
      const trigger = document.createElement('button');
      document.body.append(trigger);
      trigger.focus();
      const { menu, onClose } = await renderMenu();
      expect(document.activeElement).toBe(menu);
      const event = new KeyboardEvent('keydown', { ...init, bubbles: true, cancelable: true });
      await act(async () => {
        menu.dispatchEvent(event);
      });
      expect(event.defaultPrevented).toBe(true);
      expect(onClose).toHaveBeenCalledOnce();
      expect(document.activeElement).toBe(trigger);
      trigger.remove();
    }
  );

  it('reveals the positioned menu before focusing it, as required by browsers', async () => {
    const focus = HTMLElement.prototype.focus;
    const focusSpy = vi.spyOn(HTMLElement.prototype, 'focus').mockImplementation(function (
      this: HTMLElement,
      options
    ) {
      if (getComputedStyle(this).visibility !== 'hidden') {
        focus.call(this, options);
      }
    });
    try {
      const { menu } = await renderMenu();
      expect(document.activeElement).toBe(menu);
    } finally {
      focusSpy.mockRestore();
    }
  });

  it('invokes item handler and closes when a menu item is clicked', async () => {
    const onClose = vi.fn();
    const onClick = vi.fn();
    const item = { label: 'Edit', onClick };

    const { menu } = await renderMenu({ items: [item], onClose });

    const target = menu.querySelector('.context-menu-item') as HTMLDivElement;
    target.dispatchEvent(new MouseEvent('click', { bubbles: true }));

    expect(onClick).toHaveBeenCalledTimes(1);
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it('restores the invoker before an action runs so the action can move focus', async () => {
    const trigger = document.createElement('button');
    const destination = document.createElement('input');
    document.body.append(trigger, destination);
    trigger.focus();
    const action = vi.fn(() => {
      expect(document.activeElement).toBe(trigger);
      destination.focus();
    });
    const { menu } = await renderMenu({ items: [{ label: 'Open', onClick: action }] });
    await act(async () =>
      menu.dispatchEvent(
        new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true })
      )
    );
    expect(action).toHaveBeenCalledOnce();
    expect(document.activeElement).toBe(destination);
    trigger.remove();
    destination.remove();
  });

  it('exposes which of a set of choices is selected', async () => {
    const { menu } = await renderMenu({
      items: [
        { label: 'UTC', checked: true, onClick: vi.fn() },
        { label: 'Local', checked: false, onClick: vi.fn() },
        { label: 'Settings', onClick: vi.fn() },
      ],
    });

    const roles = Array.from(menu.querySelectorAll('.context-menu-item')).map((item) => [
      item.textContent,
      item.getAttribute('role'),
      item.getAttribute('aria-checked'),
    ]);
    expect(roles).toEqual([
      ['UTC', 'menuitemradio', 'true'],
      ['Local', 'menuitemradio', 'false'],
      ['Settings', 'menuitem', null],
    ]);
  });

  it('ignores clicks on disabled items', async () => {
    const onClose = vi.fn();
    const onClick = vi.fn();

    const { menu } = await renderMenu({
      onClose,
      items: [{ label: 'Edit', onClick, disabled: true, disabledReason: 'Not allowed' }],
    });

    const target = menu.querySelector('.context-menu-item') as HTMLDivElement;
    target.dispatchEvent(new MouseEvent('click', { bubbles: true }));

    expect(onClick).not.toHaveBeenCalled();
    expect(onClose).not.toHaveBeenCalled();
    expect(target.getAttribute('title')).toBe('Not allowed');
  });

  it('closes when clicking outside the menu', async () => {
    const onClose = vi.fn();
    await renderMenu({ onClose });

    document.body.dispatchEvent(new MouseEvent('mousedown', { bubbles: true }));

    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it('closes when Escape is pressed', async () => {
    const onClose = vi.fn();
    const { menu } = await renderMenu({ onClose });

    menu.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));

    expect(onClose).toHaveBeenCalledTimes(1);
  });

  describe('that keeps focus in the field it acts on', () => {
    const openOverField = async () => {
      const field = document.createElement('input');
      document.body.append(field);
      onTestFinished(() => field.remove());
      field.focus();
      const blurred = vi.fn();
      const keyed = vi.fn();
      field.addEventListener('blur', blurred);
      field.addEventListener('keydown', keyed);
      const cut = vi.fn();
      const paste = vi.fn();
      const { menu, onClose } = await renderMenu({
        keepFocus: true,
        items: [
          { label: 'Cut', onClick: cut },
          { label: 'Paste', onClick: paste },
        ],
      });
      const press = async (init: KeyboardEventInit) => {
        const event = new KeyboardEvent('keydown', { ...init, bubbles: true, cancelable: true });
        await act(async () => {
          field.dispatchEvent(event);
        });
        return event;
      };
      return { field, menu, onClose, press, blurred, keyed, cut, paste };
    };

    it('takes the keys typed there, so the field neither acts on them nor changes', async () => {
      const { field, menu, onClose, press, blurred, keyed, cut, paste } = await openOverField();
      expect(document.activeElement).toBe(field);

      expect((await press({ key: '7' })).defaultPrevented).toBe(true);
      await press({ key: 'ArrowDown' });
      expect(menu.querySelector('.is-focused')?.textContent).toBe('Paste');
      await press({ key: 'Enter' });

      expect(paste).toHaveBeenCalledOnce();
      expect(cut).not.toHaveBeenCalled();
      expect(onClose).toHaveBeenCalledOnce();
      expect(keyed).not.toHaveBeenCalled();
      expect(blurred).not.toHaveBeenCalled();
    });

    it('does not take focus when an item is clicked', async () => {
      const { field, menu, blurred, cut } = await openOverField();
      const item = menu.querySelector<HTMLButtonElement>('.context-menu-item');
      const press = new MouseEvent('mousedown', { bubbles: true, cancelable: true });
      await act(async () => {
        item?.dispatchEvent(press);
        item?.click();
      });
      // Preventing the press is what stops a browser from moving focus.
      expect(press.defaultPrevented).toBe(true);
      expect(cut).toHaveBeenCalledOnce();
      expect(blurred).not.toHaveBeenCalled();
      expect(document.activeElement).toBe(field);
    });

    it('closes when something else takes focus, such as the palette opened over it', async () => {
      const { onClose, cut } = await openOverField();
      const palette = document.createElement('input');
      document.body.append(palette);
      onTestFinished(() => palette.remove());
      await act(async () => palette.focus());
      expect(onClose).toHaveBeenCalledOnce();
      expect(cut).not.toHaveBeenCalled();
      expect(document.activeElement).toBe(palette);
    });

    it('does not close the dropdown whose search field it acts on', async () => {
      const show = async (menuOpen: boolean) => {
        await act(async () => {
          root.render(
            <ZoomProvider>
              <KeyboardProvider>
                <Dropdown
                  options={[{ value: 'a', label: 'Alpha' }]}
                  value=""
                  onChange={vi.fn()}
                  searchable
                />
                {menuOpen ? (
                  <ContextMenu
                    items={[{ label: 'Paste', onClick: vi.fn() }]}
                    position={{ x: 0, y: 0 }}
                    onClose={vi.fn()}
                    keepFocus
                  />
                ) : null}
              </KeyboardProvider>
            </ZoomProvider>
          );
        });
      };
      await show(false);
      await act(async () => {
        container.querySelector<HTMLElement>('[role="combobox"], .dropdown-trigger')?.click();
      });
      const search = document.querySelector<HTMLInputElement>('.search-input');
      expect(search).not.toBeNull();
      search?.focus();
      await show(true);

      await act(async () => {
        document
          .querySelector('.context-menu-item')
          ?.dispatchEvent(new MouseEvent('mousedown', { bubbles: true, cancelable: true }));
      });

      expect(document.activeElement).toBe(search);
      expect(document.querySelector('.search-input')).toBe(search);
    });

    it('leaves Option+Tab alone', async () => {
      const { press, onClose } = await openOverField();
      expect((await press({ key: 'Tab', altKey: true })).defaultPrevented).toBe(false);
      expect(onClose).not.toHaveBeenCalled();
    });

    // A browser sends no press from a natively disabled button, so the menu could
    // not stop one from taking focus out of the field.
    it('keeps greyed items pressable, though they do nothing', async () => {
      const onClick = vi.fn();
      const { menu, onClose } = await renderMenu({
        keepFocus: true,
        items: [{ label: 'Copy', disabled: true, onClick }],
      });
      const item = menu.querySelector<HTMLButtonElement>('.context-menu-item');
      expect(item?.matches(':disabled')).toBe(false);
      expect(item?.getAttribute('aria-disabled')).toBe('true');
      await act(async () => item?.click());
      expect(onClick).not.toHaveBeenCalled();
      expect(onClose).not.toHaveBeenCalled();
    });

    it('leaves Command and Control combinations to the field', async () => {
      const { press, keyed } = await openOverField();
      expect((await press({ key: 'c', metaKey: true })).defaultPrevented).toBe(false);
      expect((await press({ key: 'v', ctrlKey: true })).defaultPrevented).toBe(false);
      expect(keyed).toHaveBeenCalledTimes(2);
    });
  });

  it.each([
    { key: 'Escape', keepFocus: true },
    { key: 'Escape', keepFocus: false },
    { key: 'Tab', keepFocus: true },
    { key: 'Tab', keepFocus: false },
  ])('closes on $key inside a dialog, not the dialog (keepFocus $keepFocus)', async (scenario) => {
    const closeDialog = vi.fn(() => true);
    const closeMenu = vi.fn();
    const Dialog = ({ menuOpen }: { menuOpen: boolean }) => {
      const ref = useRef<HTMLDivElement>(null);
      useModalFocusTrap({ ref, onEscape: closeDialog });
      return (
        <div ref={ref} role="dialog" tabIndex={-1}>
          <button type="button">Close</button>
          <input aria-label="width" />
          {menuOpen ? (
            <ContextMenu
              items={[{ label: 'Paste', onClick: vi.fn() }]}
              position={{ x: 0, y: 0 }}
              onClose={closeMenu}
              keepFocus={scenario.keepFocus}
            />
          ) : null}
        </div>
      );
    };
    const show = async (menuOpen: boolean) => {
      await act(async () => {
        root.render(
          <ZoomProvider>
            <KeyboardProvider>
              <Dialog menuOpen={menuOpen} />
            </KeyboardProvider>
          </ZoomProvider>
        );
      });
    };
    await show(false);
    const field = container.querySelector<HTMLInputElement>('input');
    field?.focus();
    await show(true);

    await act(async () => {
      document.activeElement?.dispatchEvent(
        new KeyboardEvent('keydown', { key: scenario.key, bubbles: true, cancelable: true })
      );
    });

    expect(closeMenu).toHaveBeenCalledOnce();
    expect(closeDialog).not.toHaveBeenCalled();
    expect(document.activeElement).toBe(field);
  });

  it('positions the menu within viewport bounds', async () => {
    const { menu } = await renderMenu();

    expect(menu.style.left).toBe('100px');
    expect(menu.style.top).toBe('120px');
    expect(menu.getAttribute('tabindex')).toBe('-1');
  });

  it('supports keyboard navigation and activation', async () => {
    const onClose = vi.fn();
    const openHandler = vi.fn();
    const deleteHandler = vi.fn();

    const { menu } = await renderMenu({
      onClose,
      items: [
        { label: 'Open', onClick: openHandler },
        { divider: true },
        { label: 'Delete', onClick: deleteHandler },
      ],
    });

    const dispatchKey = async (key: string, shiftKey = false) => {
      await act(async () => {
        menu.dispatchEvent(new KeyboardEvent('keydown', { key, shiftKey, bubbles: true }));
        await Promise.resolve();
      });
    };

    const itemNodes = () =>
      Array.from(menu.querySelectorAll<HTMLButtonElement>('.context-menu-item')).filter(
        (node) => !node.classList.contains('context-menu-divider')
      );

    expect(itemNodes()[0]?.classList.contains('is-focused')).toBe(true);
    expect(itemNodes()[0]?.tagName).toBe('BUTTON');
    expect(itemNodes()[0]?.getAttribute('role')).toBe('menuitem');
    expect(menu.getAttribute('aria-activedescendant')).toBe(itemNodes()[0]?.id);

    await dispatchKey('ArrowDown');
    expect(itemNodes()[1]?.classList.contains('is-focused')).toBe(true);
    expect(menu.getAttribute('aria-activedescendant')).toBe(itemNodes()[1]?.id);

    await dispatchKey('ArrowUp');
    expect(itemNodes()[0]?.classList.contains('is-focused')).toBe(true);

    await dispatchKey('Enter');
    expect(openHandler).toHaveBeenCalledTimes(1);
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it('keeps the highlighted item visible while navigating a long menu', async () => {
    const scrollIntoView = vi.fn();
    const original = HTMLElement.prototype.scrollIntoView;
    HTMLElement.prototype.scrollIntoView = scrollIntoView;
    try {
      const { menu } = await renderMenu({
        items: Array.from({ length: 80 }, (_, i) => ({ label: `Connection ${i}` })),
      });
      scrollIntoView.mockClear();
      await act(async () => {
        menu.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowUp', bubbles: true }));
      });
      const last = menu.querySelector('[data-context-index="79"]');
      expect(menu.getAttribute('aria-activedescendant')).toBe(last?.id);
      expect(scrollIntoView).toHaveBeenCalledWith({ block: 'nearest' });
      expect(scrollIntoView.mock.contexts[scrollIntoView.mock.contexts.length - 1]).toBe(last);
    } finally {
      HTMLElement.prototype.scrollIntoView = original;
    }
  });

  it('leaves the keys that scroll a long menu, and keys pressed elsewhere, to the browser', async () => {
    const { menu, onClose } = await renderMenu();
    const press = async (target: Element, key: string) => {
      const event = new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true });
      await act(async () => {
        target.dispatchEvent(event);
      });
      return event.defaultPrevented;
    };
    expect(await press(menu, 'PageDown')).toBe(false);
    expect(await press(menu, 'End')).toBe(false);

    const palette = document.createElement('input');
    document.body.append(palette);
    onTestFinished(() => palette.remove());
    palette.focus();
    expect(await press(palette, 'p')).toBe(false);
    expect(await press(palette, 'Enter')).toBe(false);
    expect(onClose).not.toHaveBeenCalled();
  });

  it('stops propagation on navigation keys to prevent parent handlers from firing', async () => {
    // This test verifies that ArrowDown, ArrowUp, Enter, and Space events
    // call stopPropagation() to prevent bubbling to parent elements
    // (which would affect table row selection when the context menu is open)
    const onClose = vi.fn();
    const itemHandler = vi.fn();

    const { menu } = await renderMenu({
      onClose,
      items: [
        { label: 'Action 1', onClick: itemHandler },
        { label: 'Action 2', onClick: itemHandler },
      ],
    });

    // Test each navigation key - all should have stopPropagation called
    const keysToTest = ['ArrowDown', 'ArrowUp', 'Enter', ' '];

    for (const key of keysToTest) {
      const event = new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true });
      const stopPropagationSpy = vi.spyOn(event, 'stopPropagation');

      await act(async () => {
        menu.dispatchEvent(event);
        await Promise.resolve();
      });

      expect(stopPropagationSpy).toHaveBeenCalled();
    }
  });

  it('adjusts position for CSS zoom level', async () => {
    // When CSS zoom is applied to <html>, clientX/clientY are in viewport coordinates,
    // but left/top CSS values get scaled by the zoom. The ContextMenu must divide
    // positions by the zoom factor to appear at the correct location.
    //
    // At zoom 100%, position (100, 120) should result in left: 100px, top: 120px
    // This test verifies the default behavior at 100% zoom (mocked in test setup).

    const { menu } = await renderMenu({
      position: { x: 100, y: 120 },
    });

    // At 100% zoom, positions should be unchanged
    expect(menu.style.left).toBe('100px');
    expect(menu.style.top).toBe('120px');
  });
});
