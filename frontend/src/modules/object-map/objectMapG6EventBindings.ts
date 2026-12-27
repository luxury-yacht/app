/**
 * frontend/src/modules/object-map/objectMapG6EventBindings.ts
 *
 * Registers G6 canvas, node, and edge events for the object-map renderer.
 */

import type { Graph } from '@antv/g6';
import { CanvasEvent, CommonEvent, EdgeEvent, GraphEvent, NodeEvent } from '@antv/g6';
import { pointInAppElement } from '@shared/utils/appZoom';
import type { MutableRefObject } from 'react';
import { reportOperationalError } from '@/utils/errorHandler';
import type { ObjectMapG6Palette } from './objectMapG6Data';
import { objectMapG6EdgeState, objectMapG6NodeState } from './objectMapG6Data';
import {
  handleObjectMapG6CanvasContextMenu,
  handleObjectMapG6Drag,
  handleObjectMapG6NodeClick,
  handleObjectMapG6NodeContextMenu,
  handleObjectMapG6NodeGestureEnd,
  handleObjectMapG6NodePointerDown,
  type ObjectMapG6ElementPointerEvent,
  type ObjectMapG6NodeInteractionHandlers,
  objectMapG6TooltipPoint,
} from './objectMapG6Interactions';
import {
  findObjectMapG6Edge,
  findObjectMapG6Node,
  objectMapG6EndpointGroup,
  objectMapG6EndpointKind,
  objectMapG6EndpointLabel,
} from './objectMapG6RendererOptions';
import { objectMapWheelZoomRatio } from './objectMapG6Viewport';
import type { ObjectMapLayout, PositionedEdge } from './objectMapLayout';
import type { ObjectMapNodeGestureState } from './objectMapNodeGesture';
import type { ObjectMapHoverEdge, ObjectMapSelectionState } from './objectMapRendererTypes';
import { isObjectMapEdgeDimmedBySelection } from './objectMapSelection';

export interface ObjectMapG6EventHandlers extends ObjectMapG6NodeInteractionHandlers {
  onClearHoverEdge: () => void;
  onClearSelection: () => void;
  onHoverEdge: (edge: ObjectMapHoverEdge) => void;
}

export interface ObjectMapG6EventBindingOptions {
  container: HTMLElement;
  graph: Graph;
  handlersRef: MutableRefObject<ObjectMapG6EventHandlers>;
  hoveredEdgeIdRef: MutableRefObject<string | null>;
  ignoreNextCanvasClickRef: MutableRefObject<boolean>;
  layoutRef: MutableRefObject<ObjectMapLayout>;
  nodeGestureState: ObjectMapNodeGestureState;
  onUserViewportChangeRef: MutableRefObject<(() => void) | undefined>;
  paletteRef: MutableRefObject<ObjectMapG6Palette | null>;
  selectionStateRef: MutableRefObject<ObjectMapSelectionState>;
  updateTooltipPosition: () => void;
}

const setConnectionHoverState = (
  graph: Graph,
  layout: ObjectMapLayout,
  selectionState: ObjectMapSelectionState,
  edge: PositionedEdge,
  hovered: boolean
) => {
  if (graph.destroyed) {
    return;
  }
  const hoveredEdge = hovered ? edge : null;
  const states: Record<string, string[]> = {
    [edge.id]: objectMapG6EdgeState(edge, selectionState, hoveredEdge?.id),
  };
  [edge.sourceId, edge.targetId].forEach((nodeId) => {
    const node = findObjectMapG6Node(layout, nodeId);
    if (node) {
      states[nodeId] = objectMapG6NodeState(node, selectionState, hoveredEdge);
    }
  });
  void graph.setElementState(states, false).catch((error: unknown) => {
    if (!graph.destroyed) {
      reportOperationalError(error, {
        source: 'ObjectMapG6Renderer',
        action: 'applyConnectionHoverState',
      });
    }
  });
};

const emitConnectionHover = (
  edge: PositionedEdge,
  event: ObjectMapG6ElementPointerEvent,
  options: ObjectMapG6EventBindingOptions
) => {
  const currentPalette = options.paletteRef.current;
  const point = objectMapG6TooltipPoint(
    event,
    options.container,
    currentPalette?.tooltipOffsetY ?? 0
  );
  const sourceNode = findObjectMapG6Node(options.layoutRef.current, edge.sourceId);
  const targetNode = findObjectMapG6Node(options.layoutRef.current, edge.targetId);
  options.handlersRef.current.onHoverEdge({
    tooltipX: point.x,
    tooltipY: point.y,
    sourceLabel: objectMapG6EndpointLabel(sourceNode),
    sourceGroup: objectMapG6EndpointGroup(sourceNode),
    sourceKind: objectMapG6EndpointKind(sourceNode),
    label: edge.label,
    targetLabel: objectMapG6EndpointLabel(targetNode),
    targetGroup: objectMapG6EndpointGroup(targetNode),
    targetKind: objectMapG6EndpointKind(targetNode),
    type: edge.type,
    tracedBy: edge.tracedBy,
    filteredPath: edge.filteredPath,
  });
};

export const bindObjectMapG6Events = (options: ObjectMapG6EventBindingOptions): (() => void) => {
  const {
    container,
    graph,
    handlersRef,
    hoveredEdgeIdRef,
    ignoreNextCanvasClickRef,
    layoutRef,
    nodeGestureState,
    onUserViewportChangeRef,
    selectionStateRef,
    updateTooltipPosition,
  } = options;

  const nodeInteractionContext = () => ({
    getLayout: () => layoutRef.current,
    gestureState: nodeGestureState,
    graph,
    handlers: handlersRef.current,
    markNodeClickHandled: () => {
      ignoreNextCanvasClickRef.current = true;
      requestAnimationFrame(() => {
        ignoreNextCanvasClickRef.current = false;
      });
    },
  });

  graph.on(NodeEvent.CLICK, (rawEvent) => {
    handleObjectMapG6NodeClick(
      nodeInteractionContext(),
      rawEvent as ObjectMapG6ElementPointerEvent
    );
  });

  graph.on(NodeEvent.CONTEXT_MENU, (rawEvent) => {
    handleObjectMapG6NodeContextMenu(
      nodeInteractionContext(),
      rawEvent as ObjectMapG6ElementPointerEvent
    );
  });

  graph.on(CanvasEvent.CONTEXT_MENU, (rawEvent) => {
    handleObjectMapG6CanvasContextMenu(
      nodeInteractionContext(),
      rawEvent as ObjectMapG6ElementPointerEvent
    );
  });

  graph.on(NodeEvent.POINTER_DOWN, (rawEvent) => {
    handleObjectMapG6NodePointerDown(
      nodeInteractionContext(),
      rawEvent as ObjectMapG6ElementPointerEvent
    );
  });

  graph.on(CommonEvent.DRAG, (rawEvent) => {
    handleObjectMapG6Drag(nodeInteractionContext(), rawEvent as ObjectMapG6ElementPointerEvent);
  });

  graph.on(CommonEvent.DRAG_END, (rawEvent) => {
    handleObjectMapG6NodeGestureEnd(
      nodeInteractionContext(),
      rawEvent as ObjectMapG6ElementPointerEvent
    );
  });

  graph.on(CommonEvent.POINTER_UP, (rawEvent) => {
    handleObjectMapG6NodeGestureEnd(
      nodeInteractionContext(),
      rawEvent as ObjectMapG6ElementPointerEvent
    );
  });

  graph.on(EdgeEvent.POINTER_ENTER, (rawEvent) => {
    const event = rawEvent as ObjectMapG6ElementPointerEvent;
    const edge = findObjectMapG6Edge(layoutRef.current, event.target.id);
    if (!edge) {
      return;
    }
    const previousHoverEdgeId = hoveredEdgeIdRef.current;
    hoveredEdgeIdRef.current = edge.id;
    if (previousHoverEdgeId && previousHoverEdgeId !== edge.id) {
      const previousEdge = findObjectMapG6Edge(layoutRef.current, previousHoverEdgeId);
      if (previousEdge) {
        setConnectionHoverState(
          graph,
          layoutRef.current,
          selectionStateRef.current,
          previousEdge,
          false
        );
      }
    }
    setConnectionHoverState(graph, layoutRef.current, selectionStateRef.current, edge, true);
    if (!isObjectMapEdgeDimmedBySelection(selectionStateRef.current, edge.id)) {
      emitConnectionHover(edge, event, options);
    }
  });

  graph.on(EdgeEvent.POINTER_MOVE, (rawEvent) => {
    const event = rawEvent as ObjectMapG6ElementPointerEvent;
    const edge = findObjectMapG6Edge(layoutRef.current, event.target.id);
    if (!edge || hoveredEdgeIdRef.current !== edge.id) {
      return;
    }
    // Clearing (not just skipping) also removes a tooltip that was already
    // visible when a selection activated mid-hover and made this edge dimmed.
    if (isObjectMapEdgeDimmedBySelection(selectionStateRef.current, edge.id)) {
      handlersRef.current.onClearHoverEdge();
      return;
    }
    emitConnectionHover(edge, event, options);
  });

  graph.on(EdgeEvent.POINTER_LEAVE, (rawEvent) => {
    const event = rawEvent as ObjectMapG6ElementPointerEvent;
    const edge = findObjectMapG6Edge(layoutRef.current, event.target.id);
    if (edge && hoveredEdgeIdRef.current === edge.id) {
      hoveredEdgeIdRef.current = null;
      setConnectionHoverState(graph, layoutRef.current, selectionStateRef.current, edge, false);
    }
    handlersRef.current.onClearHoverEdge();
  });

  graph.on(CanvasEvent.CLICK, (rawEvent) => {
    const event = rawEvent as ObjectMapG6ElementPointerEvent;
    if (event.targetType && event.targetType !== 'canvas') {
      return;
    }
    if (ignoreNextCanvasClickRef.current) {
      ignoreNextCanvasClickRef.current = false;
      return;
    }
    handlersRef.current.onClearSelection();
  });

  graph.on(GraphEvent.AFTER_TRANSFORM, updateTooltipPosition);
  graph.on(GraphEvent.AFTER_SIZE_CHANGE, updateTooltipPosition);

  const handleWheelZoom = (event: WheelEvent) => {
    if (graph.destroyed) {
      return;
    }
    onUserViewportChangeRef.current?.();
    event.preventDefault();
    const pointer = pointInAppElement(event.clientX, event.clientY, container);
    const origin: [number, number] = [pointer.x, pointer.y];
    void graph.zoomBy(objectMapWheelZoomRatio(event), false, origin).catch((error: unknown) => {
      if (!graph.destroyed) {
        reportOperationalError(error, { source: 'ObjectMapG6Renderer', action: 'zoomGraph' });
      }
    });
  };
  container.addEventListener('wheel', handleWheelZoom, { passive: false });

  return () => {
    container.removeEventListener('wheel', handleWheelZoom);
  };
};
