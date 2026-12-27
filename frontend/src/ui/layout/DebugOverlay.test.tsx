import { act } from 'react';
import * as ReactDOM from 'react-dom/client';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { zoomApp } from '@/test-utils/appZoom';
import { requireValue } from '@/test-utils/requireValue';
import { DebugOverlay } from './DebugOverlay';

describe('DebugOverlay', () => {
  let container: HTMLDivElement;
  let root: ReactDOM.Root;

  afterEach(() => {
    act(() => {
      root?.unmount();
    });
    container?.remove();
    document.body.innerHTML = '';
  });

  const renderOverlay = (props?: Partial<React.ComponentProps<typeof DebugOverlay>>) => {
    container = document.createElement('div');
    document.body.appendChild(container);
    root = ReactDOM.createRoot(container);

    act(() => {
      root.render(
        <DebugOverlay title="Keyboard Focus" testId="debug-overlay-under-test" {...props}>
          <div>Overlay content</div>
        </DebugOverlay>
      );
    });
  };

  it('renders into document.body without requiring the sidebar host', () => {
    renderOverlay();

    expect(container.querySelector('[data-testid="debug-overlay-under-test"]')).toBeNull();
    expect(document.body.querySelector('[data-testid="debug-overlay-under-test"]')).not.toBeNull();
  });

  it('calls onClose from the close button', () => {
    const onClose = vi.fn();
    renderOverlay({ onClose });

    const closeButton = document.body.querySelector<HTMLButtonElement>(
      '[aria-label="Close debug overlay"]'
    );

    expect(closeButton).not.toBeNull();

    act(() => {
      closeButton?.click();
    });

    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it('follows the pointer when the app is zoomed', () => {
    zoomApp(2);
    vi.stubGlobal('innerWidth', 4_000);
    renderOverlay();
    const overlay = requireValue(
      document.body.querySelector<HTMLElement>('[data-testid="debug-overlay-under-test"]'),
      'debug overlay'
    );
    const header = requireValue(
      overlay.querySelector<HTMLElement>('.debug-overlay__header'),
      'debug overlay header'
    );
    const left = () => Number.parseFloat(overlay.style.left);
    const initial = left();

    act(() => {
      header.dispatchEvent(
        new PointerEvent('pointerdown', { bubbles: true, button: 0, pointerId: 1, clientX: 100 })
      );
    });
    act(() => {
      window.dispatchEvent(new PointerEvent('pointermove', { pointerId: 1, clientX: 140 }));
    });

    expect(left()).toBe(initial + 20);
    vi.unstubAllGlobals();
  });
});
