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

/** `idle` is a pane with nothing to read from yet, such as no container chosen. */
export type PaneStatus = 'idle' | 'loading' | 'ready' | 'error';

export interface DirectoryPane {
  /** The folder last asked for, shown even while it loads or after it failed. */
  path: string;
  /** The last folder that listed; kept on screen while another loads. */
  listing: PaneListing | null;
  status: PaneStatus;
  error: unknown;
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
}

export const useDirectoryPane = ({
  resource,
  read,
  initialPath,
}: UseDirectoryPaneOptions): DirectoryPane => {
  const [path, setPath] = useState(initialPath);
  const [listing, setListing] = useState<PaneListing | null>(null);
  const [status, setStatus] = useState<PaneStatus>(read ? 'loading' : 'idle');
  const [error, setError] = useState<unknown>(null);
  // Only the most recent request may publish its answer.
  const requestRef = useRef(0);

  const load = useCallback(
    async (target: string) => {
      if (!read) {
        return;
      }
      const request = ++requestRef.current;
      setPath(target);
      setStatus('loading');
      try {
        const result = await requestData({
          resource,
          reason: 'user',
          read: () => read(target),
        });
        if (request !== requestRef.current || result.status !== 'executed' || !result.data) {
          return;
        }
        setListing(result.data);
        setPath(result.data.path);
        setError(null);
        setStatus('ready');
      } catch (failure) {
        if (request !== requestRef.current) {
          return;
        }
        setListing(null);
        setError(failure);
        setStatus('error');
      }
    },
    [read, resource]
  );

  // A new reader is a new place to browse (another container): start over.
  useEffect(() => {
    setListing(null);
    if (read) {
      void load(initialPath);
    } else {
      setPath(initialPath);
      setStatus('idle');
    }
    return () => {
      requestRef.current += 1;
    };
  }, [read, load, initialPath]);

  const navigate = useCallback((target: string) => void load(target), [load]);
  const refresh = useCallback(() => void load(path), [load, path]);

  return { path, listing, status, error, navigate, refresh };
};
