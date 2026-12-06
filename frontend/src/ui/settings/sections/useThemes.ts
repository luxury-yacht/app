import type { types } from '@core/backend-api/models';
import { errorHandler } from '@utils/errorHandler';
import { useCallback, useEffect, useState } from 'react';
import {
  createTheme,
  deleteTheme as deleteThemeApi,
  getThemes,
  reorderThemes,
  type ThemeChanges,
  updateTheme,
  validateThemeClusterPattern,
} from '@/core/settings/appPreferences';
import { subscribeThemeLibrary } from '@/core/settings/windowTheme';

export function useThemes() {
  const [themes, setThemes] = useState<types.Theme[]>([]);
  const [themesLoading, setThemesLoading] = useState(false);

  const reloadThemes = useCallback(async () => {
    try {
      const result = await getThemes();
      setThemes(result);
    } catch (error) {
      errorHandler.handle(error, { action: 'loadThemes' });
    }
  }, []);

  useEffect(() => {
    let mounted = true;
    const loadThemes = async () => {
      setThemesLoading(true);
      try {
        const result = await getThemes();
        if (mounted) {
          setThemes(result);
        }
      } catch (error) {
        errorHandler.handle(error, { action: 'loadThemes' });
      } finally {
        if (mounted) {
          setThemesLoading(false);
        }
      }
    };
    void loadThemes();
    return () => {
      mounted = false;
    };
  }, []);

  // Another window's change, or an import, replaced the saved themes.
  useEffect(() => subscribeThemeLibrary(() => void reloadThemes()), [reloadThemes]);

  const validateThemePattern = useCallback(async (pattern: string) => {
    try {
      return await validateThemeClusterPattern(pattern);
    } catch (error) {
      errorHandler.handle(error, { action: 'validateThemeClusterPattern' });
      return {
        valid: false,
        message: 'Unable to validate cluster pattern.',
      } satisfies types.ThemeClusterPatternValidationResult;
    }
  }, []);

  const createThemeEntry = useCallback(
    async (theme: types.Theme) => {
      await createTheme(theme);
      await reloadThemes();
    },
    [reloadThemes]
  );

  const updateThemeEntry = useCallback(
    async (id: string, changes: ThemeChanges) => {
      await updateTheme(id, changes);
      await reloadThemes();
    },
    [reloadThemes]
  );

  const deleteThemeEntry = useCallback(
    async (id: string) => {
      await deleteThemeApi(id);
      await reloadThemes();
    },
    [reloadThemes]
  );

  const reorderThemeEntries = useCallback(
    async (ids: string[]) => {
      await reorderThemes(ids);
      await reloadThemes();
    },
    [reloadThemes]
  );

  return {
    themes,
    themesLoading,
    validateThemePattern,
    createThemeEntry,
    updateThemeEntry,
    deleteThemeEntry,
    reorderThemeEntries,
  };
}
