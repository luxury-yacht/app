import { useSyncExternalStore } from 'react';
import {
  getContentBounds,
  getDockedPanelExtent,
  type PanelSizeConstraints,
} from './dockablePanelLayout';

function subscribeToContentBounds(onChange: () => void): () => void {
  window.addEventListener('resize', onChange);
  const content = document.querySelector('.content');
  const observer =
    content && typeof ResizeObserver !== 'undefined' ? new ResizeObserver(onChange) : null;
  if (content) {
    observer?.observe(content);
  }
  return () => {
    window.removeEventListener('resize', onChange);
    observer?.disconnect();
  };
}

/**
 * The size a dock is drawn at: its saved size, or the content area when that is
 * smaller. Only the drawing is fitted. The saved size stays as the user set it, so
 * the dock gets it back when the window grows, as a restored maximized window does.
 */
export function useFittedDockSize(
  saved: { width: number; height: number },
  constraints: PanelSizeConstraints
): { width: number; height: number } {
  const fitted = (position: 'right' | 'bottom') => () =>
    getDockedPanelExtent(position, saved, constraints, getContentBounds());
  return {
    width: useSyncExternalStore(subscribeToContentBounds, fitted('right')),
    height: useSyncExternalStore(subscribeToContentBounds, fitted('bottom')),
  };
}
