/**
 * frontend/src/modules/object-map/objectMapG6Behaviors.test.ts
 *
 * Tests G6 behavior configuration for object-map canvas interactions.
 */

import { Graph } from '@antv/g6';
import { describe, expect, it, onTestFinished, vi } from 'vitest';
import { zoomApp } from '@/test-utils/appZoom';
import {
  ensureObjectMapG6DragCanvasRegistered,
  objectMapG6Behaviors,
} from './objectMapG6Behaviors';

describe('objectMapG6Behaviors', () => {
  it('disables auto-fit after a canvas drag finishes', () => {
    const onCanvasDragFinish = vi.fn();
    const [dragCanvas] = objectMapG6Behaviors(onCanvasDragFinish);

    expect(dragCanvas).toMatchObject({ range: Infinity });
    expect(typeof dragCanvas).toBe('object');
    if (typeof dragCanvas === 'object' && dragCanvas && 'onFinish' in dragCanvas) {
      dragCanvas.onFinish();
    }

    expect(onCanvasDragFinish).toHaveBeenCalledTimes(1);
  });

  it.each([0.5, 1, 2])(
    'pans as far as the pointer moves with the app zoomed to %s',
    async (zoom) => {
      zoomApp(zoom);
      // jsdom draws nothing; the graph only needs something to draw on.
      const drawing = new Proxy({}, { get: () => () => ({ width: 0 }), set: () => true });
      vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(drawing as never);
      ensureObjectMapG6DragCanvasRegistered();
      const container = document.createElement('div');
      document.body.append(container);
      const graph = new Graph({
        container,
        width: 600,
        height: 400,
        animation: false,
        behaviors: objectMapG6Behaviors(),
      });
      onTestFinished(() => {
        graph.destroy();
        container.remove();
        vi.restoreAllMocks();
      });
      await graph.render();
      const [startX, startY] = graph.getViewportByCanvas([100, 100]);

      // The map library reports movement in screen pixels.
      graph.emit('dragstart', { targetType: 'canvas' });
      graph.emit('drag', { targetType: 'canvas', movement: { x: 90, y: -30 } });
      graph.emit('dragend', { targetType: 'canvas' });

      const [x, y] = graph.getViewportByCanvas([100, 100]);
      expect((x - startX) * zoom).toBeCloseTo(90);
      expect((y - startY) * zoom).toBeCloseTo(-30);
    }
  );

  it('leaves every wheel gesture to the zoom handler so a wheel never also pans', () => {
    const wheelBehaviorTypes = objectMapG6Behaviors()
      .map((behavior) => {
        if (typeof behavior === 'string') {
          return behavior;
        }
        return typeof behavior === 'function' ? undefined : behavior.type;
      })
      .filter((type) => type === 'scroll-canvas' || type === 'zoom-canvas');

    expect(wheelBehaviorTypes).toEqual([]);
  });
});
