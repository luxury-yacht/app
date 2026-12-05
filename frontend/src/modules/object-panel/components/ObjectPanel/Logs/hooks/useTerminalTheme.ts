import { useAppearanceChange } from '@shared/hooks/useAppearanceChange';
import {
  DEFAULT_TERMINAL_THEME,
  resolveTerminalTheme,
  type TerminalThemeColors,
} from '@shared/terminal/terminalTheme';
import { type RefObject, useCallback, useEffect, useState } from 'react';

export const useTerminalTheme = (rootRef: RefObject<HTMLElement | null>): TerminalThemeColors => {
  const [terminalTheme, setTerminalTheme] = useState<TerminalThemeColors>(DEFAULT_TERMINAL_THEME);

  const updateTheme = useCallback(() => {
    setTerminalTheme(
      resolveTerminalTheme(rootRef.current ? getComputedStyle(rootRef.current) : null)
    );
  }, [rootRef]);

  useEffect(updateTheme, [updateTheme]);
  useAppearanceChange(updateTheme);

  return terminalTheme;
};
