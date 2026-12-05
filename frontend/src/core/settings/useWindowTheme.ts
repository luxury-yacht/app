/**
 * frontend/src/core/settings/useWindowTheme.ts
 *
 * Keeps this window's theme matched to its cluster: the saved theme the
 * backend matches for the cluster's context name (MatchThemeForCluster),
 * matched again when the cluster changes or the saved themes change.
 */

import { useEffect, useSyncExternalStore } from 'react';
import { reportOperationalError } from '@/utils/errorHandler';
import { matchThemeForCluster } from './appPreferences';
import {
  getMatchedWindowTheme,
  setMatchedWindowTheme,
  subscribeThemeLibrary,
  subscribeWindowTheme,
} from './windowTheme';

/**
 * `clusterName` is the window's cluster context name, `''` when it has no
 * cluster, or null while that is not known yet (the window keeps painting
 * what it has). Only the latest match applies; a failed match keeps the
 * current theme.
 */
export const useWindowTheme = (clusterName: string | null): void => {
  useEffect(() => {
    if (clusterName === null) {
      return;
    }
    let active = true;
    let latest = 0;
    const isLatest = (request: number) => active && request === latest;
    const match = () => {
      const request = ++latest;
      matchThemeForCluster(clusterName).then(
        (theme) => {
          if (isLatest(request) && theme) {
            setMatchedWindowTheme(theme);
          }
        },
        (error: unknown) => {
          if (isLatest(request)) {
            reportOperationalError(error, { source: 'WindowTheme', action: 'match-window-theme' });
          }
        }
      );
    };
    match();
    const unsubscribe = subscribeThemeLibrary(match);
    return () => {
      active = false;
      unsubscribe();
    };
  }, [clusterName]);
};

/** The theme matched for this window's cluster; null until the first match. */
export const useMatchedWindowTheme = () =>
  useSyncExternalStore(subscribeWindowTheme, getMatchedWindowTheme);
