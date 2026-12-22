import { onTestFinished } from 'vitest';

/** Zooms the app for the rest of the test, as ZoomContext does. */
export const zoomApp = (factor: number): void => {
  document.documentElement.style.setProperty('--app-zoom-factor', String(factor));
  onTestFinished(() => {
    document.documentElement.style.removeProperty('--app-zoom-factor');
  });
};
