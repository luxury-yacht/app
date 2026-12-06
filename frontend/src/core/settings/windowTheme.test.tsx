/**
 * frontend/src/core/settings/windowTheme.test.tsx
 *
 * Each app window paints the saved theme matched for its own selected cluster:
 * selecting or switching clusters repaints without saving anything, a window
 * keeps its theme when another window saves a different theme and the
 * light/dark mode then changes, a change to the theme in use repaints the
 * window, and the painted theme becomes the next window's first paint. Runs
 * the production workspace shell over the faked backend, whose theme library
 * mirrors the backend's matching (test-utils/appState).
 */

import { act } from 'react';
import { beforeEach, describe, expect, it } from 'vitest';
import {
  installAppStateHarness,
  type MountedApp,
  type TestCluster,
} from '@/test-utils/appState/harness';
import { themeFixture } from '@/test-utils/themeFixture';
import { APPEARANCE_BOOTSTRAP_STORAGE_KEY } from '@/utils/appearanceBootstrap';

const app = installAppStateHarness();

const prodTheme = themeFixture({
  id: 'prod',
  name: 'Prod',
  clusterPattern: 'prod-*',
  paletteHueLight: 0,
  paletteSaturationLight: 60,
  paletteHueDark: 10,
  paletteSaturationDark: 60,
  linkColorLight: '#aa0000',
  linkColorDark: '#ff4444',
});
const defaultTheme = themeFixture({
  id: 'default',
  name: 'default',
  paletteHueLight: 120,
  paletteSaturationLight: 40,
  linkColorLight: '#00aa00',
  linkColorDark: '#44ff44',
});

const rootStyle = (property: string) => document.documentElement.style.getPropertyValue(property);
const link = () => rootStyle('--color-object-panel-link');

/** What the app saved: theme writes and preference changes. */
const saves = () => [
  ...app.backend.calls('CreateTheme'),
  ...app.backend.calls('UpdateTheme'),
  ...app.backend.calls('UpdateAppPreferences'),
];

let prod: TestCluster;
let dev: TestCluster;
let view: MountedApp;

const openCluster = (name: string, context: string) => {
  const cluster = app.cluster({ name, context });
  app.namespaces(cluster, ['default']);
  return cluster;
};

/** Another app window saved the theme library; every window hears about it. */
const anotherWindowSavedThemes = async (themes: ReturnType<typeof themeFixture>[]) => {
  app.themes(themes);
  await act(async () => {
    app.events.emit('settings:preferences-changed');
  });
  await app.settle();
};

beforeEach(async () => {
  document.documentElement.removeAttribute('style');
  app.preferences({ appearanceMode: 'light' });
  app.themes([prodTheme, defaultTheme]);
  prod = openCluster('prod', 'prod-east');
  dev = openCluster('dev', 'dev-1');
  view = await app.render(null);
});

describe('window theme', () => {
  it('paints the theme matched for the selected cluster and saves nothing', () => {
    expect(link()).toBe('#aa0000');
    expect(rootStyle('--color-base-500')).toMatch(/^hsl\(0, /);
    expect(saves()).toEqual([]);
  });

  it('repaints with the next cluster’s theme on a cluster switch, still saving nothing', async () => {
    await view.selectCluster(dev);

    expect(link()).toBe('#00aa00');
    expect(rootStyle('--color-base-500')).toMatch(/^hsl\(120, /);

    await view.selectCluster(prod);

    expect(link()).toBe('#aa0000');
    expect(saves()).toEqual([]);
  });

  it('keeps its own theme when another window saves a different theme and the mode changes', async () => {
    await anotherWindowSavedThemes([
      prodTheme,
      { ...defaultTheme, linkColorLight: '#0000aa', linkColorDark: '#4444ff' },
    ]);
    await act(async () => {
      app.events.emit('settings:appearance-mode-changed', { mode: 'dark' });
    });
    await app.settle();

    expect(document.documentElement.dataset.appearanceMode).toBe('dark');
    expect(link()).toBe('#ff4444');
    expect(rootStyle('--color-base-500')).toMatch(/^hsl\(10, /);
  });

  it('repaints when another window changes the theme it uses', async () => {
    await anotherWindowSavedThemes([{ ...prodTheme, linkColorLight: '#bb0000' }, defaultTheme]);

    expect(link()).toBe('#bb0000');
  });

  it('becomes the next window’s first paint', async () => {
    const firstPaint = () =>
      JSON.parse(localStorage.getItem(APPEARANCE_BOOTSTRAP_STORAGE_KEY) ?? 'null') as {
        light: Record<string, string>;
        dark: Record<string, string>;
      } | null;
    expect(firstPaint()?.light['--color-object-panel-link']).toBe('#aa0000');
    expect(firstPaint()?.dark['--color-object-panel-link']).toBe('#ff4444');

    await view.selectCluster(dev);

    expect(firstPaint()?.light['--color-object-panel-link']).toBe('#00aa00');
  });
});
