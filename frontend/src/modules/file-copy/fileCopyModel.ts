/**
 * frontend/src/modules/file-copy/fileCopyModel.ts
 *
 * Pure rules of the Copy Files browser: which way a selection would be copied,
 * where it lands, whether it replaces something, and how paths and sizes read.
 */

import { filetransfer } from '@core/backend-api/models';

/** One row of either pane, as the backend lists it. */
export type BrowserEntry = filetransfer.Entry;

export type PaneSide = 'local' | 'remote';

/** The Pod whose containers the browser copies to and from. */
export interface FileCopyTarget {
  clusterId: string;
  clusterName?: string;
  group: string;
  version: string;
  kind: string;
  namespace: string;
  name: string;
  /** The container to open on; the Pod's first container when absent. */
  container?: string;
}

/** The single selected row; selecting on one side clears the other. */
export interface FileCopySelection {
  side: PaneSide;
  entry: BrowserEntry;
}

export interface PaneContents {
  path: string;
  entries: readonly BrowserEntry[];
}

export type CopyDirection = 'download' | 'upload';

export type CopyPlan =
  | { status: 'idle' }
  | { status: 'blocked'; reason: 'symlink' | 'special'; name: string }
  | {
      status: 'ready';
      direction: CopyDirection;
      name: string;
      /** The entry to download, or the folder an upload lands in. */
      remotePath: string;
      /** The folder a download lands in, or the entry to upload. */
      localPath: string;
      /** The folder the copy lands in, on whichever side that is. */
      destination: string;
      /** An entry of the same name is already in the destination folder. */
      replaces: boolean;
      /** File-content bytes to copy, when the listing knows them. */
      knownBytes: number | null;
    };

export const joinRemotePath = (dir: string, name: string): string =>
  dir === '/' ? `/${name}` : `${dir}/${name}`;

/** The container folder above `dir`, or null at the root. */
export const remoteParent = (dir: string): string | null => {
  if (dir === '/' || dir === '') {
    return null;
  }
  const cut = dir.lastIndexOf('/');
  return cut <= 0 ? '/' : dir.slice(0, cut);
};

// A local folder keeps whichever separator the backend reported it with.
const localSeparator = (dir: string): string => (dir.includes('\\') ? '\\' : '/');

export const joinLocalPath = (dir: string, name: string): string => {
  const separator = localSeparator(dir);
  return dir.endsWith(separator) ? `${dir}${name}` : `${dir}${separator}${name}`;
};

/** Shows a path under the home folder as `~/…`. */
export const abbreviateHome = (path: string, home: string): string => {
  if (!home || !path.startsWith(home)) {
    return path;
  }
  const rest = path.slice(home.length);
  if (rest === '') {
    return '~';
  }
  return rest.startsWith('/') || rest.startsWith('\\') ? `~${rest}` : path;
};

const { KindDirectory, KindFile, KindSymlink } = filetransfer.EntryKind;

const copiedBytes = (entry: BrowserEntry): number | null =>
  entry.kind === KindFile && entry.hasDetails ? entry.size : null;

/** What pressing the copy button would do for the current selection. */
export const planCopy = (
  selection: FileCopySelection | null,
  panes: Record<PaneSide, PaneContents>
): CopyPlan => {
  if (!selection) {
    return { status: 'idle' };
  }
  const { entry, side } = selection;
  if (entry.kind === KindSymlink) {
    return { status: 'blocked', reason: 'symlink', name: entry.name };
  }
  if (entry.kind !== KindFile && entry.kind !== KindDirectory) {
    return { status: 'blocked', reason: 'special', name: entry.name };
  }
  const download = side === 'remote';
  const destinationPane = download ? panes.local : panes.remote;
  return {
    status: 'ready',
    direction: download ? 'download' : 'upload',
    name: entry.name,
    remotePath: download ? joinRemotePath(panes.remote.path, entry.name) : panes.remote.path,
    localPath: download ? panes.local.path : joinLocalPath(panes.local.path, entry.name),
    destination: destinationPane.path,
    replaces: destinationPane.entries.some((existing) => existing.name === entry.name),
    knownBytes: copiedBytes(entry),
  };
};

const SIZE_UNITS = ['KB', 'MB', 'GB', 'TB'] as const;

/** A byte count in 1024-based units, as file listings usually show it. */
export const formatFileSize = (bytes: number): string => {
  if (bytes < 1024) {
    return `${bytes} B`;
  }
  let value = bytes / 1024;
  let unit = 0;
  while (value >= 1024 && unit < SIZE_UNITS.length - 1) {
    value /= 1024;
    unit += 1;
  }
  return `${value.toFixed(1)} ${SIZE_UNITS[unit]}`;
};

const RECENT_MODIFIED_FORMAT = new Intl.DateTimeFormat(undefined, {
  month: 'short',
  day: 'numeric',
  hour: '2-digit',
  minute: '2-digit',
});

const OLDER_MODIFIED_FORMAT = new Intl.DateTimeFormat(undefined, {
  year: 'numeric',
  month: 'short',
  day: 'numeric',
});

/**
 * A modification time (seconds since the epoch) in the user's locale and zone.
 * Like `ls -l`, this year's times show the time of day and older ones the year.
 */
export const formatModified = (unixSeconds: number, now: Date = new Date()): string => {
  const modified = new Date(unixSeconds * 1000);
  return modified.getFullYear() === now.getFullYear()
    ? RECENT_MODIFIED_FORMAT.format(modified)
    : OLDER_MODIFIED_FORMAT.format(modified);
};

/** How far along a copy is, or null when its size is not known. */
export const progressFraction = (bytesCopied: number, totalBytes: number): number | null =>
  totalBytes > 0 ? Math.min(1, bytesCopied / totalBytes) : null;
