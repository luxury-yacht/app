/**
 * frontend/src/modules/file-copy/fileCopyModel.ts
 *
 * Pure rules of the Copy Files browser: which way a selection would be copied,
 * where it lands, whether it replaces something, and how paths and sizes read.
 */

import { filetransfer } from '@core/backend-api/models';
import dayjs from 'dayjs';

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
  /**
   * The container to open on. When absent, a Pod's only container opens by
   * itself, and a Pod with several waits for the user to pick one.
   */
  container?: string;
}

/** The selected rows, all on one side; selecting on one side clears the other. */
export interface FileCopySelection {
  side: PaneSide;
  entries: readonly BrowserEntry[];
}

const PARENT_ENTRY_NAME = '..';

/**
 * The row a pane puts ahead of a folder's entries to go up one folder. It is
 * not an entry of the folder: it is never selected, counted or copied. No
 * listed entry can carry its name, since neither listing reports ".".
 */
export const PARENT_ENTRY: BrowserEntry = {
  name: PARENT_ENTRY_NAME,
  kind: filetransfer.EntryKind.KindDirectory,
  size: 0,
  modifiedUnix: 0,
  hasDetails: false,
  hidden: false,
};

export const isParentEntry = (entry: BrowserEntry): boolean => entry.name === PARENT_ENTRY_NAME;

/** The entries a pane lists: all of them, or all but the hidden ones. */
export const listedEntries = (entries: BrowserEntry[], showHidden: boolean): BrowserEntry[] =>
  showHidden ? entries : entries.filter((entry) => !entry.hidden);

export interface PaneContents {
  path: string;
  entries: readonly BrowserEntry[];
}

export type CopyDirection = 'download' | 'upload';

export type CopyPlan =
  | { status: 'idle' }
  /** The one selected entry is one a copy leaves out. */
  | { status: 'blocked'; reason: 'brokenLink' | 'special'; name: string }
  /** Several entries are selected and a copy leaves every one of them out. */
  | { status: 'blocked'; reason: 'nothingCopyable'; count: number }
  | {
      status: 'ready';
      direction: CopyDirection;
      /** The entries to copy, in the order their pane was given them. */
      names: string[];
      /** The container folder: a download's source, an upload's destination. */
      remotePath: string;
      /** The folder on this computer: a download's destination, an upload's source. */
      localPath: string;
      /** The folder the copy lands in, on whichever side that is. */
      destination: string;
      /** The names that already exist in the destination folder. */
      replaces: string[];
      /** Selected folders that can merge with a same-named destination folder. */
      folders: string[];
      /** Names for which the container could not verify overwrite protection. */
      unverified: string[];
      /** Selected special files and links that point at nothing, which the copy leaves out. */
      leftOut: number;
      /** File-content bytes to copy, when the listing knows them all. */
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

// What separates the parts of a path on this computer. The backend reports
// folders as absolute, cleaned paths: one that starts with a slash is from a
// system where a slash separates, and any other starts with a drive or share,
// where a backslash does. A backslash further in says nothing: where a slash
// separates, it is an ordinary character of a name.
const localSeparator = (dir: string): string => (dir.startsWith('/') ? '/' : '\\');

export const joinLocalPath = (dir: string, name: string): string => {
  const separator = localSeparator(dir);
  return dir.endsWith(separator) ? `${dir}${name}` : `${dir}${separator}${name}`;
};

// A path that starts with a slash, or with `~/` as it may be typed, is from a
// system where only a slash separates. Any other is a Windows path, and a
// typed one may use either separator.
const lastLocalSeparator = (dir: string): number =>
  dir.startsWith('/') || dir.startsWith('~/')
    ? dir.lastIndexOf('/')
    : Math.max(dir.lastIndexOf('\\'), dir.lastIndexOf('/'));

// `\\server` and `\\server\share`. A share is a root, and a server alone is
// not a folder.
const SHARE_ROOT = /^\\\\[^\\/]+([\\/][^\\/]+)?[\\/]?$/;

/**
 * The folder above `dir` on this computer, worked out from the path alone, or
 * null at a root (`/`, a drive such as `C:\`, a network share). A listing
 * reports its own parent; this is for a folder that could not be listed, whose
 * path may be the one the user typed.
 */
export const localParent = (dir: string): string | null => {
  if (SHARE_ROOT.test(dir)) {
    return null;
  }
  const trimmed = lastLocalSeparator(dir) === dir.length - 1 ? dir.slice(0, -1) : dir;
  const cut = lastLocalSeparator(trimmed);
  if (cut < 0) {
    return null;
  }
  const above = trimmed.slice(0, cut);
  // The folder above a top-level one is the root, which keeps its separator.
  return above === '' || /^[A-Za-z]:$/.test(above) ? `${above}${trimmed[cut]}` : above;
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
  return rest.startsWith(localSeparator(home)) ? `~${rest}` : path;
};

const { KindDirectory, KindFile, KindSymlink } = filetransfer.EntryKind;

/**
 * What a copy of the entry produces. A selected link is copied as the file or
 * folder it points to, so it counts as that; a link the backend could not
 * follow points at nothing a copy could take.
 */
export const copiedKind = (entry: BrowserEntry): BrowserEntry['kind'] | null =>
  entry.kind === KindSymlink ? entry.linkTo || null : entry.kind;

const isCopyable = (entry: BrowserEntry): boolean => {
  const kind = copiedKind(entry);
  return kind === KindFile || kind === KindDirectory;
};

// A folder's size is not listed, and neither is a file's without details.
const copiedBytes = (entries: readonly BrowserEntry[]): number | null => {
  let total = 0;
  for (const entry of entries) {
    if (copiedKind(entry) !== KindFile || !entry.hasDetails) {
      return null;
    }
    total += entry.size;
  }
  return total;
};

const blockedPlan = (entries: readonly BrowserEntry[]): CopyPlan => {
  if (entries.length > 1) {
    return { status: 'blocked', reason: 'nothingCopyable', count: entries.length };
  }
  const [entry] = entries;
  return {
    status: 'blocked',
    reason: copiedKind(entry) === null ? 'brokenLink' : 'special',
    name: entry.name,
  };
};

/** What pressing the copy button would do for the current selection. */
export const planCopy = (
  selection: FileCopySelection | null,
  panes: Record<PaneSide, PaneContents>
): CopyPlan => {
  if (!selection || selection.entries.length === 0) {
    return { status: 'idle' };
  }
  const copyable = selection.entries.filter(isCopyable);
  if (copyable.length === 0) {
    return blockedPlan(selection.entries);
  }
  const download = selection.side === 'remote';
  const destinationPane = download ? panes.local : panes.remote;
  const existing = new Map(destinationPane.entries.map((entry) => [entry.name, copiedKind(entry)]));
  const names = copyable.map((entry) => entry.name);
  return {
    status: 'ready',
    direction: download ? 'download' : 'upload',
    names,
    remotePath: panes.remote.path,
    localPath: panes.local.path,
    destination: destinationPane.path,
    replaces: names.filter((name) => existing.has(name)),
    folders: copyable
      .filter((entry) => copiedKind(entry) === KindDirectory)
      .map((entry) => entry.name)
      .filter((name) => !existing.has(name) || existing.get(name) === KindDirectory),
    unverified: [],
    leftOut: selection.entries.length - copyable.length,
    knownBytes: copiedBytes(copyable),
  };
};

/**
 * Names the backend reported a destination folder already has. The listing on
 * screen cannot show every such name: it may be out of date or cut short, and
 * a disk that ignores case takes a name spelled another way.
 */
export interface KnownExisting {
  direction: CopyDirection;
  /** The folder the names are in, on the side `direction` copies to. */
  destination: string;
  names: readonly string[];
  unverified?: readonly string[];
}

/** A plan that also replaces the names reported for the folder it lands in. */
export const withKnownExisting = (plan: CopyPlan, known: KnownExisting | null): CopyPlan => {
  if (
    plan.status !== 'ready' ||
    known?.direction !== plan.direction ||
    known.destination !== plan.destination
  ) {
    return plan;
  }
  const unverified = plan.names.filter((name) => known.unverified?.includes(name));
  const replaced = new Set([...plan.replaces, ...known.names, ...unverified]);
  return { ...plan, replaces: plan.names.filter((name) => replaced.has(name)), unverified };
};

/**
 * Identifies the question a plan asks before it replaces anything: the copy it
 * is about, in full. Null when the plan replaces nothing. An answer counts only
 * for the question that was asked, so any change to the copy asks again.
 */
export const replaceQuestion = (plan: CopyPlan, container: string | null): string | null =>
  plan.status === 'ready' && plan.replaces.length > 0
    ? JSON.stringify([
        container,
        plan.direction,
        plan.remotePath,
        plan.localPath,
        plan.names,
        plan.replaces,
        plan.folders,
        plan.unverified,
      ])
    : null;

/** The rows a pane has selected, and the row a range click measures from. */
export interface RowSelection {
  names: readonly string[];
  anchor: string | null;
}

/** The modifier keys of a selecting click. */
export interface SelectionClick {
  /** Command or Ctrl: add or remove without dropping the rest. */
  toggle: boolean;
  /** Shift: everything from the anchor to the clicked row. */
  range: boolean;
}

const rowsBetween = (rows: readonly string[], from: string, to: string): string[] => {
  const start = rows.indexOf(from);
  const end = rows.indexOf(to);
  return rows.slice(Math.min(start, end), Math.max(start, end) + 1);
};

/**
 * The selection after a click on `clicked`, as file browsers do it. `rows` are
 * the names in the order the pane shows them; the result keeps that order.
 */
export const nextSelection = (
  rows: readonly string[],
  current: RowSelection,
  clicked: string,
  click: SelectionClick
): { names: string[]; anchor: string } => {
  if (click.range) {
    // Without a row to measure from, the clicked row starts the range.
    const anchor =
      current.anchor !== null && rows.includes(current.anchor) ? current.anchor : clicked;
    const picked = new Set(rowsBetween(rows, anchor, clicked));
    if (click.toggle) {
      for (const name of current.names) {
        picked.add(name);
      }
    }
    return { names: rows.filter((name) => picked.has(name)), anchor };
  }
  if (!click.toggle) {
    return { names: [clicked], anchor: clicked };
  }
  const picked = new Set(current.names);
  if (!picked.delete(clicked)) {
    picked.add(clicked);
  }
  return { names: rows.filter((name) => picked.has(name)), anchor: clicked };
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

/** The Modified column's format: sortable by eye and the same on every platform. */
const MODIFIED_FORMAT = 'YYYY-MM-DD HH:mm:ss';

/** A modification time (seconds since the epoch) in this computer's time zone. */
export const formatModified = (unixSeconds: number): string =>
  dayjs.unix(unixSeconds).format(MODIFIED_FORMAT);

/** How far along a copy is, or null when its size is not known. */
export const progressFraction = (bytesCopied: number, totalBytes: number): number | null =>
  totalBytes > 0 ? Math.min(1, bytesCopied / totalBytes) : null;
