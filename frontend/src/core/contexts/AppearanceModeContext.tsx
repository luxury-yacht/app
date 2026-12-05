/**
 * frontend/src/core/contexts/AppearanceModeContext.tsx
 *
 * Handles light, dark, and system appearance modes with persisted preferences.
 * Applies the resolved light/dark mode to the document and listens for system changes.
 * Also follows the appearance-mode preference, and paints the window's theme
 * (core/settings/windowTheme.ts) for the resolved mode whenever either changes.
 */
import type React from 'react';
import {
  createContext,
  type ReactNode,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useState,
} from 'react';
import { desktopRuntimeAvailable, onBroadcastEvent } from '@/core/desktop-runtime';
import {
  type AppearanceMode,
  applyBroadcastAppearanceModePreference,
  getPreference,
  subscribePreference,
} from '@/core/settings/appPreferences';
import { usePreference } from '@/core/settings/usePreference';
import { subscribeWindowTheme } from '@/core/settings/windowTheme';
import { applyAppearanceOverrides, resolveAppearanceMode } from '@/utils/appearanceMode';

type ResolvedAppearanceMode = 'light' | 'dark';

interface AppearanceModeContextType {
  mode: AppearanceMode;
  resolvedMode: ResolvedAppearanceMode;
}

const AppearanceModeContext = createContext<AppearanceModeContextType | undefined>(undefined);

const detectSystemAppearanceMode = (): ResolvedAppearanceMode => {
  if (typeof window !== 'undefined' && window.matchMedia) {
    const isDark = window.matchMedia('(prefers-color-scheme: dark)').matches;
    return isDark ? 'dark' : 'light';
  }
  return 'light';
};

const getInitialResolvedMode = (): ResolvedAppearanceMode => {
  const attr = document.documentElement.dataset.appearanceMode;
  return attr === 'dark' ? 'dark' : 'light';
};

export const useAppearanceMode = () => {
  const context = useContext(AppearanceModeContext);
  if (!context) {
    throw new Error('useAppearanceMode must be used within AppearanceModeProvider');
  }
  return context;
};

interface AppearanceModeProviderProps {
  children: ReactNode;
}

export const AppearanceModeProvider: React.FC<AppearanceModeProviderProps> = ({ children }) => {
  const mode = usePreference('appearanceMode');

  const [resolvedMode, setResolvedMode] = useState<ResolvedAppearanceMode>(getInitialResolvedMode);

  const applyResolvedMode = useCallback((next: ResolvedAppearanceMode) => {
    document.documentElement.dataset.appearanceMode = next;
    document.documentElement.className = next;
    applyAppearanceOverrides(next);
    setResolvedMode(next);
  }, []);

  useEffect(() => {
    const unsubscribeWindowTheme = subscribeWindowTheme(() =>
      applyAppearanceOverrides(resolveAppearanceMode())
    );
    const preference = getPreference('appearanceMode');
    const initialMode = preference === 'system' ? detectSystemAppearanceMode() : preference;

    applyResolvedMode(initialMode);

    const mediaQuery = window.matchMedia('(prefers-color-scheme: dark)');
    const handleSystemModeChange = (e: MediaQueryListEvent) => {
      const currentPreference = getPreference('appearanceMode');
      if (currentPreference === 'system') {
        const newMode = e.matches ? 'dark' : 'light';
        applyResolvedMode(newMode);
      }
    };

    mediaQuery.addEventListener('change', handleSystemModeChange);

    const applyModePreference = (nextMode: AppearanceMode) => {
      const resolved =
        nextMode === 'system' ? detectSystemAppearanceMode() : (nextMode as ResolvedAppearanceMode);
      applyResolvedMode(resolved);
    };

    const unsubscribeAppearanceMode = subscribePreference('appearanceMode', applyModePreference);
    const unsubscribeBroadcast = desktopRuntimeAvailable()
      ? onBroadcastEvent('settings:appearance-mode-changed', ({ mode: nextMode }) => {
          applyBroadcastAppearanceModePreference(nextMode);
        })
      : () => undefined;

    // Cleanup function
    return () => {
      mediaQuery.removeEventListener('change', handleSystemModeChange);
      unsubscribeWindowTheme();
      unsubscribeAppearanceMode();
      unsubscribeBroadcast();
    };
  }, [applyResolvedMode]);

  const value = useMemo(() => ({ mode, resolvedMode }), [mode, resolvedMode]);

  return <AppearanceModeContext.Provider value={value}>{children}</AppearanceModeContext.Provider>;
};
