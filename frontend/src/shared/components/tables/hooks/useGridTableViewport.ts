import type { RefObject } from 'react';
import { useCallback, useEffect, useRef, useState } from 'react';

interface UseGridTableViewportOptions {
  wrapperRef: RefObject<HTMLDivElement | null>;
  dataLength: number;
  hideHeader: boolean;
  shouldVirtualize: boolean;
  scheduleHeaderSync: () => void;
  updateHoverForElement: (element: HTMLDivElement | null, options?: { force?: boolean }) => void;
  hoverRowRef: RefObject<HTMLDivElement | null>;
  updateColumnWindowRange: () => void;
  startFrameSampler: () => void;
  stopFrameSampler: (reason: 'timeout' | 'manual' | 'unmount') => void;
}

interface GridTableViewportState {
  width: number;
  /** The width with no docked panel narrowing the table; open row details keep it. */
  undockedWidth: number;
  height: number;
  scrollbarWidth: number;
}

export interface GridTableViewport extends GridTableViewportState {
  scrollTop: number;
  resetScrollTop: () => void;
}

const INITIAL_VIEWPORT: GridTableViewportState = {
  width: 0,
  undockedWidth: 0,
  height: 0,
  scrollbarWidth: 0,
};

// Keeps the previous value unless the measurement moved by at least `threshold`.
const settle = (previous: number, next: number, threshold: number) =>
  Math.abs(previous - next) >= threshold ? next : previous;

// A right-docked panel narrows a table in the main content by giving its
// wrapper a right margin as wide as the panel (gridtables.css); adding it back
// gives the view's width with no panel docked.
const dockedPanelMargin = (wrapper: HTMLElement): number => {
  const view = wrapper.ownerDocument.defaultView;
  const margin = view ? Number.parseFloat(view.getComputedStyle(wrapper).marginRight) : 0;
  return Number.isFinite(margin) ? margin : 0;
};

// Widths only take real (non-zero) measurements, so a hidden table keeps its last layout.
const nextViewportState = (
  previous: GridTableViewportState,
  measured: GridTableViewportState
): GridTableViewportState => {
  const measuredWidth = measured.width > 0;
  const next = {
    width: measuredWidth ? settle(previous.width, measured.width, 1) : previous.width,
    undockedWidth: measuredWidth
      ? settle(previous.undockedWidth, measured.undockedWidth, 1)
      : previous.undockedWidth,
    height: settle(previous.height, measured.height, 0.5),
    scrollbarWidth: settle(previous.scrollbarWidth, measured.scrollbarWidth, 0.5),
  };
  const unchanged =
    next.width === previous.width &&
    next.undockedWidth === previous.undockedWidth &&
    next.height === previous.height &&
    next.scrollbarWidth === previous.scrollbarWidth;
  return unchanged ? previous : next;
};

/** Owns all wrapper and browser viewport subscriptions for GridTable. */
export function useGridTableViewport({
  wrapperRef,
  dataLength,
  hideHeader,
  shouldVirtualize,
  scheduleHeaderSync,
  updateHoverForElement,
  hoverRowRef,
  updateColumnWindowRange,
  startFrameSampler,
  stopFrameSampler,
}: UseGridTableViewportOptions): GridTableViewport {
  const [viewport, setViewport] = useState(INITIAL_VIEWPORT);
  const [scrollTop, setScrollTop] = useState(0);
  const scrollFrameRef = useRef<number | null>(null);
  const pendingScrollTopRef = useRef<number | null>(null);

  const updateViewport = useCallback(() => {
    const wrapper = wrapperRef.current;
    if (!wrapper) {
      return;
    }
    const measured: GridTableViewportState = {
      width: wrapper.clientWidth,
      undockedWidth: wrapper.clientWidth + dockedPanelMargin(wrapper),
      height: wrapper.clientHeight,
      scrollbarWidth: Math.max(wrapper.offsetWidth - wrapper.clientWidth, 0),
    };
    setViewport((previous) => nextViewportState(previous, measured));
    if (hoverRowRef.current) {
      updateHoverForElement(hoverRowRef.current);
    }
  }, [hoverRowRef, updateHoverForElement, wrapperRef]);

  useEffect(() => {
    void dataLength;
    void hideHeader;
    const wrapper = wrapperRef.current;
    if (!wrapper) {
      return;
    }

    updateViewport();
    const targetWindow = typeof window === 'undefined' ? null : window;
    targetWindow?.addEventListener('resize', updateViewport);

    const observer =
      typeof ResizeObserver === 'undefined' ? null : new ResizeObserver(updateViewport);
    observer?.observe(wrapper);

    return () => {
      targetWindow?.removeEventListener('resize', updateViewport);
      observer?.disconnect();
    };
  }, [dataLength, hideHeader, updateViewport, wrapperRef]);

  useEffect(() => {
    void dataLength;
    const wrapper = wrapperRef.current;
    if (!wrapper) {
      return;
    }

    if (!shouldVirtualize) {
      setScrollTop(0);
      if (hideHeader) {
        return;
      }
      const handleScroll = () => {
        scheduleHeaderSync();
        if (hoverRowRef.current) {
          updateHoverForElement(hoverRowRef.current);
        }
        updateColumnWindowRange();
      };
      wrapper.addEventListener('scroll', handleScroll, { passive: true });
      scheduleHeaderSync();
      return () => wrapper.removeEventListener('scroll', handleScroll);
    }

    const flushScrollUpdates = () => {
      scrollFrameRef.current = null;
      const pendingScrollTop = pendingScrollTopRef.current;
      if (pendingScrollTop === null) {
        return;
      }
      pendingScrollTopRef.current = null;
      setScrollTop(pendingScrollTop);
      scheduleHeaderSync();
      if (hoverRowRef.current) {
        updateHoverForElement(hoverRowRef.current);
      }
      updateColumnWindowRange();
    };

    const handleScroll = () => {
      pendingScrollTopRef.current = wrapper.scrollTop;
      startFrameSampler();
      if (scrollFrameRef.current === null) {
        scrollFrameRef.current = requestAnimationFrame(flushScrollUpdates);
      }
    };

    wrapper.addEventListener('scroll', handleScroll, { passive: true });
    setScrollTop(wrapper.scrollTop);
    scheduleHeaderSync();
    updateColumnWindowRange();

    return () => {
      wrapper.removeEventListener('scroll', handleScroll);
      if (scrollFrameRef.current !== null) {
        cancelAnimationFrame(scrollFrameRef.current);
        scrollFrameRef.current = null;
      }
      pendingScrollTopRef.current = null;
      stopFrameSampler('manual');
    };
  }, [
    dataLength,
    hideHeader,
    hoverRowRef,
    scheduleHeaderSync,
    shouldVirtualize,
    startFrameSampler,
    stopFrameSampler,
    updateColumnWindowRange,
    updateHoverForElement,
    wrapperRef,
  ]);

  useEffect(() => {
    if (hideHeader || typeof window === 'undefined') {
      return;
    }
    const handleViewportChange = () => {
      scheduleHeaderSync();
      updateColumnWindowRange();
    };
    const visualViewport = window.visualViewport;
    if (visualViewport) {
      visualViewport.addEventListener('resize', handleViewportChange);
      visualViewport.addEventListener('scroll', handleViewportChange);
      return () => {
        visualViewport.removeEventListener('resize', handleViewportChange);
        visualViewport.removeEventListener('scroll', handleViewportChange);
      };
    }
    window.addEventListener('resize', handleViewportChange);
    return () => window.removeEventListener('resize', handleViewportChange);
  }, [hideHeader, scheduleHeaderSync, updateColumnWindowRange]);

  const resetScrollTop = useCallback(() => setScrollTop(0), []);

  return { ...viewport, scrollTop, resetScrollTop };
}
