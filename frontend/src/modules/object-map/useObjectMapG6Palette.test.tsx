/**
 * frontend/src/modules/object-map/useObjectMapG6Palette.test.tsx
 *
 * The object map draws on a canvas with colors read out of CSS, so a theme
 * change on the page root has to reach the palette it draws with.
 */

import { act, useRef } from 'react';
import * as ReactDOM from 'react-dom/client';
import { afterEach, describe, expect, it } from 'vitest';
import type { ObjectMapG6Palette } from './objectMapG6Data';
import { useObjectMapG6Palette } from './useObjectMapG6Palette';

let latest: ObjectMapG6Palette | null = null;

function PaletteReader() {
  const containerRef = useRef<HTMLDivElement>(null);
  latest = useObjectMapG6Palette(containerRef).palette;
  return <div ref={containerRef} />;
}

const nextFrame = () =>
  act(() => new Promise<void>((resolve) => requestAnimationFrame(() => resolve())));

const host = document.createElement('div');
let root: ReactDOM.Root | null = null;

afterEach(() => {
  act(() => root?.unmount());
  root = null;
  host.remove();
  latest = null;
  document.documentElement.style.removeProperty('--color-accent');
});

describe('useObjectMapG6Palette', () => {
  it('re-reads the palette after a theme change', async () => {
    const page = document.documentElement;
    page.style.setProperty('--color-accent', 'rgb(1, 2, 3)');
    document.body.appendChild(host);
    root = ReactDOM.createRoot(host);
    act(() => root?.render(<PaletteReader />));
    await nextFrame();
    expect(latest?.accent).toBe('rgb(1, 2, 3)');

    act(() => page.style.setProperty('--color-accent', 'rgb(4, 5, 6)'));
    await nextFrame();

    expect(latest?.accent).toBe('rgb(4, 5, 6)');
  });
});
