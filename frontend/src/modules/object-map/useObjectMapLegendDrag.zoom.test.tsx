/**
 * frontend/src/modules/object-map/useObjectMapLegendDrag.zoom.test.tsx
 *
 * Dragging the map legend while the app is zoomed: the browser reports the
 * pointer and element positions in screen pixels, and the legend is placed in
 * the app's zoomed pixels.
 */

import { act, useRef } from 'react';
import { createRoot } from 'react-dom/client';
import { expect, it, onTestFinished } from 'vitest';
import { zoomApp } from '@/test-utils/appZoom';
import { requireValue } from '@/test-utils/requireValue';
import { useObjectMapLegendDrag } from './useObjectMapLegendDrag';

function MapWithLegend() {
  const canvasRef = useRef<HTMLDivElement | null>(null);
  const { legendPosition, legendPointerHandlers } = useObjectMapLegendDrag(canvasRef);
  return (
    <div
      ref={(canvas) => {
        canvasRef.current = canvas;
        if (canvas) {
          canvas.getBoundingClientRect = () => new DOMRect(100, 100, 1_000, 800);
        }
      }}
    >
      <div
        data-testid="legend"
        ref={(legend) => {
          if (legend) {
            legend.getBoundingClientRect = () => new DOMRect(300, 200, 200, 100);
          }
        }}
        style={legendPosition ?? undefined}
        {...legendPointerHandlers}
      />
    </div>
  );
}

it('moves the legend with the pointer when the app is zoomed', () => {
  zoomApp(2);
  const container = document.createElement('div');
  document.body.append(container);
  const root = createRoot(container);
  onTestFinished(() => {
    act(() => root.unmount());
    container.remove();
  });
  act(() => root.render(<MapWithLegend />));
  const legend = requireValue(
    container.querySelector<HTMLElement>('[data-testid="legend"]'),
    'legend'
  );
  const pointer = (type: string, clientX: number, clientY: number) =>
    act(() => {
      legend.dispatchEvent(
        new PointerEvent(type, { bubbles: true, button: 0, pointerId: 1, clientX, clientY })
      );
    });

  pointer('pointerdown', 320, 220);
  expect([legend.style.left, legend.style.top]).toEqual(['100px', '50px']);

  pointer('pointermove', 400, 260);
  expect([legend.style.left, legend.style.top]).toEqual(['140px', '70px']);
});
