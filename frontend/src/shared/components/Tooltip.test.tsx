/**
 * frontend/src/shared/components/Tooltip.test.tsx
 *
 * Test suite for the Tooltip component.
 * Covers trigger modes, placement, delay, variants, disabled state, and portal rendering.
 */

import React, { act } from 'react';
import * as ReactDOM from 'react-dom';
import * as ReactDOMClient from 'react-dom/client';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

// Mock createPortal so tooltip content renders inline for assertions
vi.mock('react-dom', async () => {
  const actual = await vi.importActual<typeof import('react-dom')>('react-dom');
  return {
    ...actual,
    createPortal: vi.fn((element: unknown) => element),
  };
});

const zoom = vi.hoisted(() => ({ level: 100 }));
// The app's zoom, 100% unless a test changes it
vi.mock('@core/contexts/ZoomContext', () => ({
  useZoom: () => ({ zoomLevel: zoom.level }),
}));

import Tooltip from './Tooltip';

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

const renderTooltip = async (props: React.ComponentProps<typeof Tooltip>) => {
  const container = document.createElement('div');
  document.body.appendChild(container);
  const root = ReactDOMClient.createRoot(container);

  await act(async () => {
    root.render(<Tooltip {...props} />);
    await Promise.resolve();
  });

  return {
    container,
    root,
    cleanup: () => {
      act(() => root.unmount());
      container.remove();
    },
  };
};

const renderTooltipInside = async (
  wrapper: React.ReactElement,
  props: React.ComponentProps<typeof Tooltip>
) => {
  const container = document.createElement('div');
  document.body.appendChild(container);
  const root = ReactDOMClient.createRoot(container);

  await act(async () => {
    root.render(React.cloneElement(wrapper, undefined, <Tooltip {...props} />));
    await Promise.resolve();
  });

  return {
    container,
    root,
    cleanup: () => {
      act(() => root.unmount());
      container.remove();
    },
  };
};

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

beforeEach(() => {
  vi.mocked(ReactDOM.createPortal).mockImplementation(
    ((element: React.ReactNode) => element) as unknown as typeof ReactDOM.createPortal
  );
  vi.useRealTimers();
});

afterEach(() => {
  vi.clearAllMocks();
});

describe('Tooltip', () => {
  it('leaves Tab on an ordinary hover tooltip child to the surrounding navigation owner', async () => {
    vi.useFakeTimers();
    const { container, cleanup } = await renderTooltip({
      content: 'A hint',
      children: <button type="button">Action</button>,
    });
    const trigger = container.querySelector<HTMLElement>('.tooltip-trigger');
    await act(async () => {
      trigger?.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }));
      vi.advanceTimersByTime(250);
    });
    const child = container.querySelector('button');
    await act(async () => child?.focus());
    const event = new KeyboardEvent('keydown', { key: 'Tab', bubbles: true, cancelable: true });
    await act(async () => child?.dispatchEvent(event));
    expect(event.defaultPrevented).toBe(false);
    cleanup();
    vi.useRealTimers();
  });
  it('restores focus when an open keyboard tooltip becomes unavailable', async () => {
    const props = {
      content: <button type="button">Action</button>,
      triggerLabel: 'Status',
      interactive: true,
    };
    const { container, root, cleanup } = await renderTooltip(props);
    const trigger = container.querySelector<HTMLElement>('[role="button"]');
    await act(async () => {
      trigger?.focus();
      trigger?.dispatchEvent(
        new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true })
      );
    });
    await act(async () =>
      trigger?.dispatchEvent(
        new KeyboardEvent('keydown', { key: 'Tab', bubbles: true, cancelable: true })
      )
    );
    expect(document.activeElement?.textContent).toBe('Action');
    await act(async () => root.render(<Tooltip {...props} disabled />));
    expect(container.querySelector('[role="dialog"]')).toBeNull();
    expect(document.activeElement).toBe(trigger);
    expect(trigger?.getAttribute('aria-expanded')).toBe('false');
    cleanup();
  });
  // -----------------------------------------------------------------------
  // Default icon
  // -----------------------------------------------------------------------
  // -----------------------------------------------------------------------
  // Custom children as trigger
  // -----------------------------------------------------------------------

  // -----------------------------------------------------------------------
  // Hover trigger — show after delay
  // -----------------------------------------------------------------------
  it('shows tooltip on hover after delay', async () => {
    vi.useFakeTimers();

    const { container, cleanup } = await renderTooltip({ content: 'Delayed tip' });

    const trigger = container.querySelector('.tooltip-trigger') as HTMLElement;

    // Mouse over — tooltip not yet visible (delay hasn't elapsed)
    // Note: use mouseover (not mouseenter) because React event delegation
    // requires bubbling events.
    await act(async () => {
      trigger.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }));
    });
    expect(container.querySelector('.tooltip')).toBeFalsy();

    // Advance past default 250ms delay
    await act(async () => {
      vi.advanceTimersByTime(250);
    });
    expect(container.querySelector('.tooltip')).toBeTruthy();
    expect(container.querySelector('.tooltip')?.textContent).toBe('Delayed tip');
    const tooltip = container.querySelector('.tooltip');
    expect(tooltip?.getAttribute('role')).toBe('tooltip');
    expect(tooltip?.id).toBeTruthy();
    expect(trigger.getAttribute('aria-describedby')).toBe(tooltip?.id);

    cleanup();
    vi.useRealTimers();
  });

  // -----------------------------------------------------------------------
  // Hover trigger — hide on mouse leave
  // -----------------------------------------------------------------------
  it('hides tooltip on mouse leave', async () => {
    vi.useFakeTimers();

    const { container, cleanup } = await renderTooltip({ content: 'Tip' });

    const trigger = container.querySelector('.tooltip-trigger') as HTMLElement;

    // Show tooltip
    await act(async () => {
      trigger.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }));
    });
    await act(async () => {
      vi.advanceTimersByTime(250);
    });
    expect(container.querySelector('.tooltip')).toBeTruthy();

    // Mouse out — tooltip should hide
    await act(async () => {
      trigger.dispatchEvent(new MouseEvent('mouseout', { bubbles: true }));
    });
    expect(container.querySelector('.tooltip')).toBeFalsy();

    cleanup();
    vi.useRealTimers();
  });

  it('hides a hover tooltip when the trigger is clicked', async () => {
    vi.useFakeTimers();

    const { container, cleanup } = await renderTooltip({ content: 'Tip' });

    const trigger = container.querySelector('.tooltip-trigger') as HTMLElement;

    await act(async () => {
      trigger.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }));
      vi.advanceTimersByTime(250);
    });
    expect(container.querySelector('.tooltip')).toBeTruthy();

    await act(async () => {
      trigger.dispatchEvent(new MouseEvent('mousedown', { bubbles: true }));
    });
    expect(container.querySelector('.tooltip')).toBeFalsy();

    cleanup();
    vi.useRealTimers();
  });

  it('hides a hover tooltip on scroll', async () => {
    vi.useFakeTimers();

    const { container, cleanup } = await renderTooltip({ content: 'Tip' });

    const trigger = container.querySelector('.tooltip-trigger') as HTMLElement;

    await act(async () => {
      trigger.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }));
      vi.advanceTimersByTime(250);
    });
    expect(container.querySelector('.tooltip')).toBeTruthy();

    await act(async () => {
      document.dispatchEvent(new Event('scroll', { bubbles: true }));
    });
    expect(container.querySelector('.tooltip')).toBeFalsy();

    cleanup();
    vi.useRealTimers();
  });

  // Only a scroll that can move the trigger detaches the fixed-position
  // tooltip. A neighbouring region that scrolls on its own (a log view
  // following new lines) must not close it.
  it('keeps a hover tooltip open while an unrelated region scrolls', async () => {
    vi.useFakeTimers();

    const { container, cleanup } = await renderTooltip({ content: 'Tip' });
    const neighbour = document.createElement('div');
    document.body.appendChild(neighbour);

    const trigger = container.querySelector('.tooltip-trigger') as HTMLElement;
    await act(async () => {
      trigger.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }));
      vi.advanceTimersByTime(250);
    });
    expect(container.querySelector('.tooltip')).toBeTruthy();

    await act(async () => {
      neighbour.dispatchEvent(new Event('scroll'));
    });
    expect(container.querySelector('.tooltip')).toBeTruthy();

    // A container holding the trigger scrolls: the trigger moves, so it closes.
    await act(async () => {
      container.dispatchEvent(new Event('scroll'));
    });
    expect(container.querySelector('.tooltip')).toBeFalsy();

    neighbour.remove();
    cleanup();
    vi.useRealTimers();
  });

  it('keeps an interactive tooltip open while its own content scrolls', async () => {
    // The document-level scroll dismisser exists because the tooltip is
    // fixed-positioned and would detach from its trigger when the page
    // scrolls. A scroll INSIDE the tooltip (e.g. the update chip's capped
    // release-notes region) must not dismiss it — otherwise scrollable
    // tooltip content is unreachable.
    vi.useFakeTimers();

    const { container, cleanup } = await renderTooltip({
      content: <div data-testid="tooltip-scrollable">long scrollable notes</div>,
      interactive: true,
    });

    const trigger = container.querySelector('.tooltip-trigger') as HTMLElement;

    await act(async () => {
      trigger.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }));
      vi.advanceTimersByTime(250);
    });
    expect(container.querySelector('.tooltip')).toBeTruthy();

    // Scroll originating inside the tooltip content: stays open.
    const scrollable = container.querySelector('[data-testid="tooltip-scrollable"]') as HTMLElement;
    await act(async () => {
      scrollable.dispatchEvent(new Event('scroll'));
    });
    expect(container.querySelector('.tooltip')).toBeTruthy();

    // Page-level scroll: still dismisses.
    await act(async () => {
      document.dispatchEvent(new Event('scroll'));
    });
    expect(container.querySelector('.tooltip')).toBeFalsy();

    cleanup();
    vi.useRealTimers();
  });

  // -----------------------------------------------------------------------
  // Custom hoverDelay
  // -----------------------------------------------------------------------
  it('respects a custom hoverDelay', async () => {
    vi.useFakeTimers();

    const { container, cleanup } = await renderTooltip({
      content: 'Custom delay',
      hoverDelay: 500,
    });

    const trigger = container.querySelector('.tooltip-trigger') as HTMLElement;

    await act(async () => {
      trigger.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }));
    });

    // 250ms — should not be visible yet
    await act(async () => {
      vi.advanceTimersByTime(250);
    });
    expect(container.querySelector('.tooltip')).toBeFalsy();

    // 500ms total — now visible
    await act(async () => {
      vi.advanceTimersByTime(250);
    });
    expect(container.querySelector('.tooltip')).toBeTruthy();

    cleanup();
    vi.useRealTimers();
  });

  it('keeps an interactive tooltip open while moving from the trigger into the tooltip', async () => {
    vi.useFakeTimers();

    const { container, cleanup } = await renderTooltip({
      content: 'Interactive tip',
      interactive: true,
    });

    const trigger = container.querySelector('.tooltip-trigger') as HTMLElement;

    await act(async () => {
      trigger.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }));
      vi.advanceTimersByTime(250);
    });

    const tooltip = container.querySelector('.tooltip') as HTMLElement;
    expect(tooltip).toBeTruthy();

    await act(async () => {
      trigger.dispatchEvent(new MouseEvent('mouseout', { bubbles: true, relatedTarget: tooltip }));
      vi.advanceTimersByTime(300);
    });

    expect(container.querySelector('.tooltip')).toBeTruthy();

    await act(async () => {
      tooltip.dispatchEvent(new MouseEvent('mouseout', { bubbles: true }));
      vi.advanceTimersByTime(250);
    });

    expect(container.querySelector('.tooltip')).toBeFalsy();

    cleanup();
    vi.useRealTimers();
  });

  // -----------------------------------------------------------------------
  // Click trigger toggles visibility
  // -----------------------------------------------------------------------
  it('toggles tooltip on click when trigger is "click"', async () => {
    const { container, cleanup } = await renderTooltip({
      content: 'Click tip',
      trigger: 'click',
    });

    const trigger = container.querySelector('.tooltip-trigger') as HTMLElement;

    // First click — show
    await act(async () => {
      trigger.dispatchEvent(new MouseEvent('click', { bubbles: true }));
    });
    expect(container.querySelector('.tooltip')).toBeTruthy();

    // Second click — hide
    await act(async () => {
      trigger.dispatchEvent(new MouseEvent('click', { bubbles: true }));
    });
    expect(container.querySelector('.tooltip')).toBeFalsy();

    cleanup();
  });

  // -----------------------------------------------------------------------
  // Outside click closes click-triggered tooltip
  // -----------------------------------------------------------------------
  it('closes click-triggered tooltip on outside click', async () => {
    const { container, cleanup } = await renderTooltip({
      content: 'Click tip',
      trigger: 'click',
    });

    const trigger = container.querySelector('.tooltip-trigger') as HTMLElement;

    // Open tooltip
    await act(async () => {
      trigger.dispatchEvent(new MouseEvent('click', { bubbles: true }));
    });
    expect(container.querySelector('.tooltip')).toBeTruthy();

    // Click outside
    await act(async () => {
      document.body.dispatchEvent(new MouseEvent('mousedown', { bubbles: true }));
    });
    expect(container.querySelector('.tooltip')).toBeFalsy();

    cleanup();
  });

  // -----------------------------------------------------------------------
  // Placement attribute
  // -----------------------------------------------------------------------

  // -----------------------------------------------------------------------
  // disabled prop
  // -----------------------------------------------------------------------
  it('suppresses tooltip when disabled', async () => {
    vi.useFakeTimers();

    const { container, cleanup } = await renderTooltip({
      content: 'Should not show',
      disabled: true,
    });

    const trigger = container.querySelector('.tooltip-trigger') as HTMLElement;

    await act(async () => {
      trigger.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }));
    });
    await act(async () => {
      vi.advanceTimersByTime(500);
    });

    expect(container.querySelector('.tooltip')).toBeFalsy();

    cleanup();
    vi.useRealTimers();
  });

  // -----------------------------------------------------------------------
  // Rich content (ReactNode)
  // -----------------------------------------------------------------------

  it('keeps page-level hover tooltips below dockable panels', async () => {
    vi.useFakeTimers();

    const { container, cleanup } = await renderTooltip({ content: 'Page tip' });

    const trigger = container.querySelector('.tooltip-trigger') as HTMLElement;

    await act(async () => {
      trigger.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }));
      vi.advanceTimersByTime(250);
    });

    const tooltip = container.querySelector('.tooltip') as HTMLElement;
    expect(tooltip.style.zIndex).toBe('calc(var(--z-index-panel, 500) - 1)');

    cleanup();
    vi.useRealTimers();
  });

  it('layers tooltips opened inside dockable panels above their panel', async () => {
    vi.useFakeTimers();

    const { container, cleanup } = await renderTooltipInside(
      <div className="dockable-panel" style={{ zIndex: 1234 }} />,
      {
        content: 'Panel tip',
        children: <button type="button">Inside panel</button>,
      }
    );

    const trigger = container.querySelector('.tooltip-trigger') as HTMLElement;

    await act(async () => {
      trigger.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }));
      vi.advanceTimersByTime(250);
    });

    const tooltip = container.querySelector('.tooltip') as HTMLElement;
    expect(tooltip.style.zIndex).toBe('1235');

    cleanup();
    vi.useRealTimers();
  });

  it('closes an open tooltip when closeSignal changes', async () => {
    vi.useFakeTimers();

    const { container, root, cleanup } = await renderTooltip({
      content: 'Closable tip',
      closeSignal: 0,
    });
    const trigger = container.querySelector('.tooltip-trigger') as HTMLElement;

    await act(async () => {
      trigger.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }));
      vi.advanceTimersByTime(250);
    });

    expect(container.querySelector('.tooltip')).toBeTruthy();

    await act(async () => {
      root.render(<Tooltip content="Closable tip" closeSignal={1} />);
      await Promise.resolve();
    });

    expect(container.querySelector('.tooltip')).toBeFalsy();

    cleanup();
    vi.useRealTimers();
  });

  // -----------------------------------------------------------------------
  // Variant class
  // -----------------------------------------------------------------------
  // -----------------------------------------------------------------------
  // showArrow false hides data-placement
  // -----------------------------------------------------------------------

  // -----------------------------------------------------------------------
  // Hover does not fire on click trigger mode
  // -----------------------------------------------------------------------
  it('does not show tooltip on hover when trigger is click', async () => {
    vi.useFakeTimers();

    const { container, cleanup } = await renderTooltip({
      content: 'Click only',
      trigger: 'click',
    });

    const trigger = container.querySelector('.tooltip-trigger') as HTMLElement;

    await act(async () => {
      trigger.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }));
    });
    await act(async () => {
      vi.advanceTimersByTime(500);
    });

    expect(container.querySelector('.tooltip')).toBeFalsy();

    cleanup();
    vi.useRealTimers();
  });

  it('sits on its trigger when the app is zoomed', async () => {
    vi.useFakeTimers();
    zoom.level = 200;
    const { container, cleanup } = await renderTooltip({ content: 'Tip', placement: 'bottom' });
    const trigger = container.querySelector('.tooltip-trigger') as HTMLElement;
    trigger.getBoundingClientRect = () => new DOMRect(400, 200, 80, 40);

    await act(async () => {
      trigger.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }));
    });
    await act(async () => {
      vi.advanceTimersByTime(250);
    });

    // Centred on x = 440 screen pixels and 6 below y = 240, in the app's pixels.
    const { left, top } = (container.querySelector('.tooltip') as HTMLElement).style;
    expect({ left, top }).toEqual({ left: '220px', top: '126px' });
    zoom.level = 100;
    cleanup();
  });
});
