/**
 * frontend/src/modules/file-copy/useDirectoryPane.ts
 *
 * One pane of the Copy Files browser: the folder it shows, its listing, and
 * moving between folders. The same hook drives this computer's pane and the
 * container's; only the reader differs.
 */

import { useCallback, useEffect, useRef, useState } from 'react';
import { requestData } from '@/core/data-access';
import type { BrowserEntry } from './fileCopyModel';

/** A folder's contents, in the shape both panes share. */
export interface PaneListing {
  path: string;
  /** The folder above, or null at a root. */
  parent: string | null;
  entries: BrowserEntry[];
  truncated: boolean;
  /** False when the container could report names only. */
  detailsAvailable: boolean;
  /** The program a container lacks when it cannot be browsed at all. */
  missingTool: string | null;
  /** This computer's home folder; empty for a container. */
  home: string;
}

/**
 * `idle` is a pane with nothing to read from yet, such as no container chosen.
 * `error` is a pane with no folder to show: its first folder, or the folder it
 * was showing, could not be listed.
 */
export type PaneStatus = 'idle' | 'loading' | 'ready' | 'error';

/** A folder the pane tried to open and could not, while it stayed where it was. */
export interface FailedOpen {
  path: string;
  error: unknown;
}

export interface DirectoryPane {
  /** The folder on screen, or the one being opened while it loads. */
  path: string;
  /** The last folder that listed; kept on screen while another loads or fails to open. */
  listing: PaneListing | null;
  /**
   * Counts the folders the pane has shown. It goes up each time a listing
   * arrives for a folder other than the one on screen, so coming back to a
   * folder is a new visit. Listing the folder on screen again leaves it.
   */
  visit: number;
  status: PaneStatus;
  error: unknown;
  /** The folder above the one on screen; in `error`, above the folder that failed. Null at a root. */
  parent: string | null;
  /** Set when another folder could not be opened and the pane stayed in this one. */
  failedOpen: FailedOpen | null;
  dismissFailedOpen: () => void;
  navigate: (path: string) => void;
  refresh: () => void;
}

interface UseDirectoryPaneOptions {
  /** Names the read for the data-access broker. */
  resource: string;
  /** Lists a folder; null when the pane has nothing to read from yet. */
  read: ((path: string) => Promise<PaneListing>) | null;
  /** The folder to open on, and to return to when the reader changes. */
  initialPath: string;
  /** The folder above `path`, worked out from the path alone; null at a root. */
  parentOf: (path: string) => string | null;
}

export const useDirectoryPane = ({
  resource,
  read,
  initialPath,
  parentOf,
}: UseDirectoryPaneOptions): DirectoryPane => {
  const [path, setPath] = useState(initialPath);
  const [listing, setListing] = useState<PaneListing | null>(null);
  const [visit, setVisit] = useState(0);
  const [status, setStatus] = useState<PaneStatus>(read ? 'loading' : 'idle');
  const [error, setError] = useState<unknown>(null);
  const [failedOpen, setFailedOpen] = useState<FailedOpen | null>(null);
  // Only the most recent request may publish its answer.
  const requestRef = useRef(0);
  // The folder on screen, for a request to read when it ends.
  const shownRef = useRef<PaneListing | null>(null);
  const show = useCallback((next: PaneListing | null) => {
    shownRef.current = next;
    setListing(next);
  }, []);

  const publish = useCallback(
    (shown: PaneListing) => {
      if (shownRef.current?.path !== shown.path) {
        setVisit((count) => count + 1);
      }
      show(shown);
      setPath(shown.path);
      setError(null);
      setFailedOpen(null);
      setStatus('ready');
    },
    [show]
  );

  const publishFailure = useCallback(
    (target: string, failure: unknown) => {
      const shown = shownRef.current;
      if (shown !== null && shown.path !== target) {
        // Another folder would not open: the pane stays in the one it shows.
        setPath(shown.path);
        setFailedOpen({ path: target, error: failure });
        setStatus('ready');
        return;
      }
      // Nothing truthful is left to show: no folder yet, or the one on screen
      // no longer lists.
      show(null);
      setError(failure);
      setFailedOpen(null);
      setStatus('error');
    },
    [show]
  );

  const load = useCallback(
    async (target: string) => {
      if (!read) {
        return;
      }
      const request = ++requestRef.current;
      const isLatest = () => request === requestRef.current;
      setPath(target);
      setStatus('loading');
      try {
        const result = await requestData({
          resource,
          reason: 'user',
          read: () => read(target),
        });
        if (isLatest() && result.status === 'executed' && result.data) {
          publish(result.data);
        }
      } catch (failure) {
        if (isLatest()) {
          publishFailure(target, failure);
        }
      }
    },
    [read, resource, publish, publishFailure]
  );

  // A new reader is a new place to browse (another container): start over.
  useEffect(() => {
    show(null);
    setFailedOpen(null);
    if (read) {
      void load(initialPath);
    } else {
      setPath(initialPath);
      setStatus('idle');
    }
    return () => {
      requestRef.current += 1;
    };
  }, [read, load, initialPath, show]);

  const navigate = useCallback((target: string) => void load(target), [load]);
  const refresh = useCallback(() => void load(path), [load, path]);
  const dismissFailedOpen = useCallback(() => setFailedOpen(null), []);
  const parent = listing?.parent ?? (status === 'error' ? parentOf(path) : null);

  return {
    path,
    listing,
    visit,
    status,
    error,
    parent,
    failedOpen,
    dismissFailedOpen,
    navigate,
    refresh,
  };
};
