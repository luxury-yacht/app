/**
 * frontend/src/components/dockable/dockablePanelLayout.ts
 *
 * UI component for dockablePanelLayout.
 * Handles rendering and interactions for the shared components.
 */

/*
 * dockablePanelLayout.ts
 *
 * Shared layout constants and helpers for dockable panel sizing/positioning.
 */

import { getAppZoomFactor, readAppContentRect } from '@shared/utils/appZoom';
import type { PanelRegistration } from './tabGroupTypes';

/** Utility tabs supply first-use sizes; object tabs use the destination's settings. */
export function getPanelGroupInitialSize(panel?: PanelRegistration) {
  if (panel?.panelId.startsWith('obj:')) {
    return undefined;
  }
  return {
    width: panel?.defaultSize?.width ?? PANEL_DEFAULTS.DEFAULT_WIDTH,
    height: panel?.defaultSize?.height ?? PANEL_DEFAULTS.DEFAULT_HEIGHT,
  };
}

/** Shared by the actual dock and its drag placement preview. */
export function getDockedPanelExtent(
  position: 'right' | 'bottom' | 'floating',
  size: { width: number; height: number },
  constraints: PanelSizeConstraints,
  content: ContentBounds
): number {
  return position === 'bottom'
    ? Math.min(size.height, Math.max(constraints.bottom.minHeight, content.height))
    : Math.min(size.width, Math.max(constraints.right.minWidth, content.width));
}

export const LAYOUT = {
  /** Debounce delay for resize handling */
  RESIZE_DEBOUNCE_MS: 100,
} as const;

/** Default panel size and per-dock-mode min constraints. */
const PANEL_DEFAULTS = {
  DEFAULT_WIDTH: 700,
  DEFAULT_HEIGHT: 600,
  RIGHT_MIN_WIDTH: 450,
  BOTTOM_MIN_HEIGHT: 200,
} as const;

/** Per-dock-mode minimum size constraints. */
export interface PanelSizeConstraints {
  right: { minWidth: number };
  bottom: { minHeight: number };
}

/**
 * Read per-dock-mode size-constraint CSS custom properties from a panel element.
 * Falls back to PANEL_DEFAULTS when the element is unavailable (JSDOM / SSR).
 */
export function getPanelSizeConstraints(panel?: HTMLElement | null): PanelSizeConstraints {
  if (typeof document === 'undefined' || !panel) {
    return {
      right: { minWidth: PANEL_DEFAULTS.RIGHT_MIN_WIDTH },
      bottom: { minHeight: PANEL_DEFAULTS.BOTTOM_MIN_HEIGHT },
    };
  }
  const style = getComputedStyle(panel);
  const readOpt = (prop: string): number | undefined => {
    const raw = style.getPropertyValue(prop).trim();
    if (!raw) {
      return undefined;
    }
    const parsed = Number.parseInt(raw, 10);
    return Number.isFinite(parsed) ? parsed : undefined;
  };
  return {
    right: {
      minWidth: readOpt('--dockable-panel-right-min-width') ?? PANEL_DEFAULTS.RIGHT_MIN_WIDTH,
    },
    bottom: {
      minHeight: readOpt('--dockable-panel-bottom-min-height') ?? PANEL_DEFAULTS.BOTTOM_MIN_HEIGHT,
    },
  };
}

/**
 * Return the bounding rect of the `.content` element in the zoomed app's CSS
 * pixels, the space panel sizes and positions are set in.
 *
 * Falls back to the full viewport if `.content` is not found (e.g. tests / SSR).
 */
export interface ContentBounds {
  left: number;
  top: number;
  width: number;
  height: number;
}

export function getContentBounds(zoomFactor = getAppZoomFactor()): ContentBounds {
  if (typeof document === 'undefined') {
    return { left: 0, top: 0, width: 800, height: 600 };
  }
  const el = document.querySelector('.content');
  if (el) {
    const { left, top, width, height } = readAppContentRect(el, zoomFactor);
    return { left, top, width, height };
  }
  // Fallback: window dimensions are unzoomed, convert to CSS space.
  return {
    left: 0,
    top: 0,
    width: window.innerWidth / zoomFactor,
    height: window.innerHeight / zoomFactor,
  };
}
