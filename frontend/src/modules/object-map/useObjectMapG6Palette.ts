/**
 * frontend/src/modules/object-map/useObjectMapG6Palette.ts
 *
 * React hook that exposes the G6 palette read from CSS variables and re-reads
 * it after each page appearance change.
 */

import { useAppearanceChange } from '@shared/hooks/useAppearanceChange';
import type { RefObject } from 'react';
import { useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react';
import type { ObjectMapG6Palette } from './objectMapG6Data';
import { readObjectMapG6Palette, sameObjectMapG6Palette } from './objectMapG6Palette';

export const useObjectMapG6Palette = (containerRef: RefObject<HTMLElement | null>) => {
  const [palette, setPalette] = useState<ObjectMapG6Palette | null>(null);
  const [styleVersion, setStyleVersion] = useState(0);
  const paletteRef = useRef<ObjectMapG6Palette | null>(null);
  paletteRef.current = palette;

  const refreshPalette = useCallback(() => {
    const container = containerRef.current;
    if (!container) {
      return;
    }
    const nextPalette = readObjectMapG6Palette(container);
    setPalette((previousPalette) =>
      sameObjectMapG6Palette(previousPalette, nextPalette) ? previousPalette : nextPalette
    );
    setStyleVersion((previous) => previous + 1);
  }, [containerRef]);

  useLayoutEffect(() => {
    refreshPalette();
  }, [refreshPalette]);

  // The palette is read again on the frame after mount, and a burst of style
  // writes (a slider drag) refreshes it at most once per frame.
  const frameRef = useRef(0);
  const schedulePaletteRefresh = useCallback(() => {
    cancelAnimationFrame(frameRef.current);
    frameRef.current = requestAnimationFrame(refreshPalette);
  }, [refreshPalette]);

  useEffect(() => {
    schedulePaletteRefresh();
    return () => cancelAnimationFrame(frameRef.current);
  }, [schedulePaletteRefresh]);
  useAppearanceChange(schedulePaletteRefresh);

  return {
    palette,
    paletteReady: palette !== null,
    paletteRef,
    styleVersion,
  };
};
