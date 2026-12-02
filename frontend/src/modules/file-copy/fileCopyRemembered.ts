/**
 * frontend/src/modules/file-copy/fileCopyRemembered.ts
 *
 * What the Copy Files dialog remembers between opens: the folder on this
 * computer it last listed, and whether hidden files are shown. Stored in
 * localStorage rather than backend AppSettings, like the last Settings tab:
 * these are UI affordances, not settings.
 */

const LAST_LOCAL_FOLDER_KEY = 'file-copy-last-local-folder';
const SHOW_HIDDEN_FILES_KEY = 'file-copy-show-hidden-files';

const read = (key: string): string | null => {
  try {
    return localStorage.getItem(key);
  } catch {
    // localStorage unavailable: behave as if nothing was remembered.
    return null;
  }
};

const write = (key: string, value: string | null): void => {
  try {
    if (value === null) {
      localStorage.removeItem(key);
    } else {
      localStorage.setItem(key, value);
    }
  } catch {
    // Nothing to remember with; the next open uses the defaults.
  }
};

/** The remembered folder, or an empty string when there is none. */
export const getLastLocalFolder = (): string => read(LAST_LOCAL_FOLDER_KEY) ?? '';

export const setLastLocalFolder = (path: string): void => write(LAST_LOCAL_FOLDER_KEY, path);

export const clearLastLocalFolder = (): void => write(LAST_LOCAL_FOLDER_KEY, null);

/** Whether hidden files were shown last time; off until the user turns it on. */
export const getShowHiddenFiles = (): boolean => read(SHOW_HIDDEN_FILES_KEY) === 'true';

export const setShowHiddenFiles = (show: boolean): void =>
  write(SHOW_HIDDEN_FILES_KEY, show ? 'true' : null);
