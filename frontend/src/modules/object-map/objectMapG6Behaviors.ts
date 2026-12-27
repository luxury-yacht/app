/**
 * frontend/src/modules/object-map/objectMapG6Behaviors.ts
 *
 * Builds the G6 behavior list for object-map canvas panning. Wheel gestures
 * zoom through the renderer's own wheel handler, so no G6 wheel behavior is
 * registered here.
 */

import {
  type BehaviorOptions,
  DragCanvas,
  ExtensionCategory,
  register,
  type Vector2,
  type ViewportAnimationEffectTiming,
} from '@antv/g6';
import { getAppZoomFactor } from '@shared/utils/appZoom';

const OBJECT_MAP_G6_DRAG_CANVAS = 'object-map-drag-canvas';

/** G6 pans by the pointer's movement on screen; the map is laid out in zoomed app pixels. */
class ObjectMapG6DragCanvas extends DragCanvas {
  protected translate([x, y]: Vector2, animation?: ViewportAnimationEffectTiming): Promise<void> {
    const zoom = getAppZoomFactor();
    return super.translate([x / zoom, y / zoom], animation);
  }
}

let isRegistered = false;

export const ensureObjectMapG6DragCanvasRegistered = (): void => {
  if (isRegistered) {
    return;
  }
  register(ExtensionCategory.BEHAVIOR, OBJECT_MAP_G6_DRAG_CANVAS, ObjectMapG6DragCanvas);
  isRegistered = true;
};

export const objectMapG6Behaviors = (onCanvasDragFinish?: () => void): BehaviorOptions => [
  {
    type: OBJECT_MAP_G6_DRAG_CANVAS,
    range: Infinity,
    onFinish: onCanvasDragFinish,
  },
];
