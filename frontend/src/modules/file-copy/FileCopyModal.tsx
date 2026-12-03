/**
 * frontend/src/modules/file-copy/FileCopyModal.tsx
 *
 * Copies files between this computer and a container of a Pod. Two panes show
 * a folder on each side; selecting an entry on one side offers to copy it to
 * the folder open on the other. Closing the dialog cancels a running copy.
 */

import type { backend } from '@core/backend-api/models';
import { useClusterNameResolver } from '@core/cluster-workspace/useClusterWorkspace';
import { Dropdown } from '@shared/components/dropdowns/Dropdown';
import { ErrorSurface } from '@shared/components/errors/ErrorSurface';
import {
  CheckIcon,
  ChevronLeftIcon,
  ChevronRightIcon,
  CopyFilesIcon,
} from '@shared/components/icons/SharedIcons';
import ModalHeader from '@shared/components/modals/ModalHeader';
import ModalSurface from '@shared/components/modals/ModalSurface';
import { useModalFocusTrap } from '@shared/components/modals/useModalFocusTrap';
import { getKindBadgeClassName } from '@shared/utils/kindBadgeColors';
import { isInputElement } from '@ui/shortcuts/utils';
import { useCallback, useEffect, useId, useMemo, useRef, useState } from 'react';
import {
  type ObjectReadTarget,
  readContainerDirectory,
  readLocalDirectory,
  readPodContainers,
  requestData,
} from '@/core/data-access';
import { FileCopyPane } from './FileCopyPane';
import {
  abbreviateHome,
  type BrowserEntry,
  type CopyDirection,
  type CopyPlan,
  type FileCopySelection,
  type FileCopyTarget,
  formatFileSize,
  joinLocalPath,
  joinRemotePath,
  type KnownExisting,
  listedEntries,
  localParent,
  type PaneSide,
  planCopy,
  remoteParent,
  replaceQuestion,
  withKnownExisting,
} from './fileCopyModel';
import {
  clearLastLocalFolder,
  getLastLocalFolder,
  getShowHiddenFiles,
  setLastLocalFolder,
  setShowHiddenFiles,
} from './fileCopyRemembered';
import { type DirectoryPane, type PaneListing, useDirectoryPane } from './useDirectoryPane';
import { type TransferState, type TransferSubject, useFileTransfer } from './useFileTransfer';
import './FileCopyModal.css';

interface FileCopyModalProps {
  /** The Pod to copy to and from, or null to hide the dialog. */
  target: FileCopyTarget | null;
  onClose: () => void;
}

/** A selection, with the visit of its pane it was made in so it ends when the pane moves on. */
interface PaneSelection extends FileCopySelection {
  visit: number;
}

const toLocalListing = (listing: backend.LocalDirectoryListing): PaneListing => ({
  path: listing.path,
  parent: listing.parent === '' ? null : listing.parent,
  entries: listing.entries ?? [],
  truncated: false,
  detailsAvailable: true,
  missingTool: null,
  home: listing.home,
});

const toRemoteListing = (listing: backend.ContainerDirectoryListing | null): PaneListing => {
  if (!listing) {
    throw new Error('The container returned no listing.');
  }
  return {
    path: listing.path,
    parent: listing.parent === '' ? null : listing.parent,
    entries: listing.entries ?? [],
    truncated: listing.truncated,
    detailsAvailable: listing.detailsAvailable,
    missingTool: listing.missingTool || null,
    home: '',
  };
};

const readLocalListing = (path: string) => readLocalDirectory(path).then(toLocalListing);

/**
 * Lists local folders for a dialog that opened on `remembered`. That folder
 * may be gone since it was last shown (deleted, unmounted, access withdrawn);
 * then the default folder opens instead and the stale one is forgotten.
 */
const localReaderFrom = (remembered: string) => (path: string) =>
  readLocalListing(path).catch((failure: unknown) => {
    if (remembered === '' || path !== remembered) {
      throw failure;
    }
    clearLastLocalFolder();
    return readLocalListing('');
  });

// Typed text loses only what comes before the path, which no path starts
// with. The rest is kept as typed: a space is part of a name, so "/logs " is
// not "/logs", and the field must open the folder it shows.
const typedLocalPath = (typed: string): string => typed.trimStart();

// A typed container path is always absolute.
const absoluteRemotePath = (typed: string): string => {
  const path = typed.trimStart();
  return path.startsWith('/') ? path : `/${path}`;
};

const BLOCKED_SENTENCES = {
  brokenLink: 'is a link that points at nothing, so there is nothing to copy.',
  special: 'is a special file, which can’t be copied.',
} as const;

type ReadyPlan = Extract<CopyPlan, { status: 'ready' }>;

/** What a copy moves: the one entry by name, or how many there are. */
const CopiedEntries = ({ names }: { names: readonly string[] }) =>
  names.length === 1 ? <code>{names[0]}</code> : <>{names.length} items</>;

const leftOutNote = (leftOut: number): string => {
  if (leftOut === 0) {
    return '';
  }
  return leftOut === 1
    ? ' · 1 broken link or special file is left out'
    : ` · ${leftOut} broken links or special files are left out`;
};

const overwriteAction = (plan: CopyPlan): string => {
  if (plan.status !== 'ready') {
    return 'Replace';
  }
  if (plan.unverified.length > 0) {
    return 'Allow Overwrites';
  }
  const merges = plan.replaces.filter((name) => plan.folders.includes(name)).length;
  if (merges === 0) {
    return 'Replace';
  }
  return merges === plan.replaces.length ? 'Merge' : 'Merge and Replace';
};

/** The question a copy asks before it overwrites entries of the same name. */
const ReplaceQuestion = ({ plan, destination }: { plan: ReadyPlan; destination: string }) => {
  if (plan.unverified.length > 0) {
    return (
      <>
        This container could not verify overwrite protection for{' '}
        <CopiedEntries names={plan.unverified} /> in <code>{destination}</code>. Allow overwrites?
      </>
    );
  }
  const action = overwriteAction(plan);
  return (
    <>
      <CopiedEntries names={plan.replaces} /> already{' '}
      {plan.replaces.length === 1 ? 'exists' : 'exist'} in <code>{destination}</code>. {action}?
      {action === 'Replace'
        ? ''
        : ' Matching folders are merged. Matching files are overwritten and other files stay.'}
    </>
  );
};

interface CopySentenceProps {
  plan: CopyPlan;
  /** The destination folder as shown to the user. */
  destination: string;
  confirmingReplace: boolean;
  /** Why a ready selection cannot be copied yet, when it cannot. */
  waitingFor: string | null;
}

/** The footer line that says, in words, what the copy button will do. */
const CopySentence = ({ plan, destination, confirmingReplace, waitingFor }: CopySentenceProps) => {
  if (plan.status === 'idle') {
    return <>Select a file or folder on either side.</>;
  }
  if (plan.status === 'blocked') {
    return plan.reason === 'nothingCopyable' ? (
      <>
        None of the {plan.count} selected items can be copied: broken links and special files are
        left out.
      </>
    ) : (
      <>
        <code>{plan.name}</code> {BLOCKED_SENTENCES[plan.reason]}
      </>
    );
  }
  if (waitingFor !== null) {
    return <>{waitingFor}</>;
  }
  if (confirmingReplace) {
    return <ReplaceQuestion plan={plan} destination={destination} />;
  }
  return (
    <>
      {plan.direction === 'download' ? 'Download' : 'Upload'} <CopiedEntries names={plan.names} />
      {plan.knownBytes === null ? '' : ` (${formatFileSize(plan.knownBytes)})`} to{' '}
      <code>{destination}</code>
      {leftOutNote(plan.leftOut)}
    </>
  );
};

const transferStats = (bytesCopied: number, totalBytes: number): string =>
  totalBytes > 0
    ? `${formatFileSize(bytesCopied)} of ${formatFileSize(totalBytes)}`
    : `${formatFileSize(bytesCopied)} copied`;

interface TransferStripProps {
  state: TransferState;
  onCancel: () => void;
}

const PARTIAL_COPY_MESSAGE = 'The copy may have left partial files or changed existing files.';

/** Progress of the running copy, or how the last one ended. */
const TransferStrip = ({ state, onCancel }: TransferStripProps) => {
  if (state.phase === 'idle') {
    return null;
  }
  const { subject } = state;
  if (state.phase === 'failed') {
    return (
      <div className="file-copy-transfer" role="alert">
        <ErrorSurface kind="reported" message={state.message} />
        {state.mayHaveWritten ? <span>{PARTIAL_COPY_MESSAGE}</span> : null}
      </div>
    );
  }
  if (state.phase === 'canceled') {
    return (
      <div className="file-copy-transfer" role="status">
        Copy canceled. {PARTIAL_COPY_MESSAGE}
      </div>
    );
  }
  if (state.phase === 'completed') {
    return (
      <div className="file-copy-transfer file-copy-transfer--done" role="status">
        <CheckIcon width={16} height={16} />
        <span className="file-copy-transfer-text">
          Copied <CopiedEntries names={subject.names} /> ({formatFileSize(state.bytesCopied)}) to{' '}
          <code>{subject.destination}</code>
          {state.skipped > 0 ? ` · ${state.skipped} links or special files skipped` : ''}
        </span>
      </div>
    );
  }
  const known = state.totalBytes > 0;
  return (
    <div className="file-copy-transfer">
      <div className="file-copy-transfer-line">
        <span className="file-copy-transfer-text">
          {subject.direction === 'download' ? 'Downloading' : 'Uploading'}{' '}
          <CopiedEntries names={subject.names} /> to <code>{subject.destination}</code>
        </span>
        <span className="file-copy-transfer-stats">
          {transferStats(state.bytesCopied, state.totalBytes)}
        </span>
        <button type="button" className="button cancel" onClick={onCancel}>
          Cancel Copy
        </button>
      </div>
      {/* Without a value the bar is indeterminate: a download's size may be unknown. */}
      <progress
        className="file-copy-progress"
        aria-label="Copy progress"
        max={known ? state.totalBytes : undefined}
        value={known ? Math.min(state.bytesCopied, state.totalBytes) : undefined}
      />
    </div>
  );
};

const NO_NAMES: ReadonlySet<string> = new Set();

const namesOn = (
  side: PaneSide,
  onSide: PaneSide | undefined,
  names: readonly string[] | undefined
): ReadonlySet<string> => (names && onSide === side ? new Set(names) : NO_NAMES);

// A selection lasts only for the visit of the folder it was made in: leaving
// the folder ends it, and so coming back shows no row selected. Within the
// visit it holds the rows the folder still lists, as it lists them now, so a
// row that a refresh no longer finds is no longer selected.
const liveSelection = (
  selection: PaneSelection | null,
  listing: PaneListing | null | undefined,
  visit: number | undefined
): PaneSelection | null => {
  if (!selection || !listing || visit !== selection.visit) {
    return null;
  }
  const listed = new Map(listing.entries.map((entry) => [entry.name, entry]));
  const entries = selection.entries.flatMap((entry) => listed.get(entry.name) ?? []);
  if (entries.length === 0) {
    return null;
  }
  const unchanged =
    entries.length === selection.entries.length &&
    entries.every((entry, index) => entry === selection.entries[index]);
  return unchanged ? selection : { ...selection, entries };
};

// A selection without its hidden entries, or none when nothing else was selected.
const withoutHidden = (selection: PaneSelection | null): PaneSelection | null => {
  if (!selection) {
    return null;
  }
  const entries = selection.entries.filter((entry) => !entry.hidden);
  if (entries.length === selection.entries.length) {
    return selection;
  }
  return entries.length === 0 ? null : { ...selection, entries };
};

const usePodContainers = (objectTarget: ObjectReadTarget, preferred: string | undefined) => {
  const [containers, setContainers] = useState<string[]>(preferred ? [preferred] : []);
  const [container, setContainer] = useState<string | null>(preferred ?? null);
  const [error, setError] = useState<unknown>(null);
  // False until the pod's containers are known.
  const [loaded, setLoaded] = useState(false);

  useEffect(() => {
    let cancelled = false;
    requestData({
      resource: 'pod-containers',
      reason: 'user',
      read: () => readPodContainers(objectTarget),
    })
      .then((result) => {
        if (cancelled || result.status !== 'executed') {
          return;
        }
        // Init containers have exited; nothing can be copied to or from them.
        const names = (result.data ?? [])
          .filter((podContainer) => !podContainer.isInit)
          .map((podContainer) => podContainer.name);
        setContainers((known) => Array.from(new Set([...known, ...names])));
        // A pod's only container opens by itself. With several, running
        // anything in one waits for the user to pick it.
        setContainer((current) => current ?? (names.length === 1 ? names[0] : null));
        setLoaded(true);
      })
      .catch((failure: unknown) => {
        if (!cancelled) {
          setError(failure);
        }
      });
    return () => {
      cancelled = true;
    };
  }, [objectTarget]);

  return { containers, container, setContainer, error, loaded };
};

/** What the container pane says while no container is chosen. */
const containerPrompt = (loaded: boolean, count: number): string | undefined => {
  if (!loaded) {
    return undefined;
  }
  return count === 0
    ? 'This pod has no containers to browse.'
    : 'Select a container to browse its files.';
};

/** Both folders, and the container the remote one belongs to. */
const useBrowserPanes = (
  objectTarget: ObjectReadTarget,
  preferredContainer: string | undefined
) => {
  const podContainers = usePodContainers(objectTarget, preferredContainer);
  const { container } = podContainers;
  const readRemoteListing = useMemo(
    () =>
      container
        ? (path: string) =>
            readContainerDirectory(objectTarget, container, path).then(toRemoteListing)
        : null,
    [objectTarget, container]
  );
  // The folder this computer's pane showed last time; read once per open.
  const [remembered] = useState(getLastLocalFolder);
  const readLocal = useMemo(() => localReaderFrom(remembered), [remembered]);
  const local = useDirectoryPane({
    resource: 'local-directory',
    read: readLocal,
    initialPath: remembered,
    parentOf: localParent,
  });
  const listedLocalPath = local.listing?.path;
  useEffect(() => {
    if (listedLocalPath) {
      setLastLocalFolder(listedLocalPath);
    }
  }, [listedLocalPath]);
  const remoteListing = useDirectoryPane({
    resource: 'container-directory',
    read: readRemoteListing,
    // No path: the backend opens the container's working directory.
    initialPath: '',
    parentOf: remoteParent,
  });
  // With no container known the Pod cannot be browsed at all. One the dialog
  // was opened on is browsed whatever became of the list, which then only
  // lacks the Pod's other containers.
  const discoveryFailure = container ? null : podContainers.error;
  const remote = useMemo<DirectoryPane>(
    () =>
      discoveryFailure
        ? {
            ...remoteListing,
            status: 'error',
            error: discoveryFailure,
            listing: null,
            parent: null,
            failedOpen: null,
          }
        : remoteListing,
    [remoteListing, discoveryFailure]
  );
  return { podContainers, local, remote };
};

// What the last copy brought. Like a selection it belongs to one visit of the
// folder it landed in: another folder's entry of the same name was not brought.
interface ArrivedEntries {
  side: PaneSide;
  visit: number;
  names: string[];
}

/** The selected rows, and what the browser shows about the last copy. */
const useCopySelection = (panes: Record<PaneSide, DirectoryPane>) => {
  const [stored, setStored] = useState<PaneSelection | null>(null);
  const [arrived, setArrived] = useState<ArrivedEntries | null>(null);

  const select = useCallback((side: PaneSide, visit: number, entries: readonly BrowserEntry[]) => {
    // Taking the last row out of a selection leaves none.
    setStored(entries.length === 0 ? null : { side, visit, entries });
    setArrived(null);
  }, []);
  const localVisit = panes.local.visit;
  const remoteVisit = panes.remote.visit;
  const selectLocal = useCallback(
    (entries: readonly BrowserEntry[]) => select('local', localVisit, entries),
    [select, localVisit]
  );
  const selectRemote = useCallback(
    (entries: readonly BrowserEntry[]) => select('remote', remoteVisit, entries),
    [select, remoteVisit]
  );
  const clearArrived = useCallback(() => setArrived(null), []);
  const markArrived = useCallback(
    (side: PaneSide, names: string[]) =>
      setArrived({ side, names, visit: side === 'local' ? localVisit : remoteVisit }),
    [localVisit, remoteVisit]
  );
  const clear = useCallback(() => setStored(null), []);
  // Another container may list the same folder, so a row picked in the old one
  // must not carry over. A local pick still stands.
  const clearRemote = useCallback(
    () => setStored((current) => (current?.side === 'remote' ? null : current)),
    []
  );

  // Hidden rows that stop being listed stop being selected, for good: listing
  // them again later selects nothing.
  const dropHidden = useCallback(() => setStored(withoutHidden), []);

  const selectedPane = stored ? panes[stored.side] : null;
  const shown = selectedPane?.listing;
  const shownVisit = selectedPane?.visit;
  const selection = useMemo(
    () => liveSelection(stored, shown, shownVisit),
    [stored, shown, shownVisit]
  );
  // What the folder no longer lists, or a folder that was left, is out of the
  // selection for good: listing the row again later selects nothing.
  useEffect(() => {
    setStored((current) => (current === stored ? selection : current));
  }, [stored, selection]);
  const selectedNames = useMemo(() => selection?.entries.map((entry) => entry.name), [selection]);
  const selectedSide = selection?.side;
  const selected = useMemo<Record<PaneSide, ReadonlySet<string>>>(
    () => ({
      local: namesOn('local', selectedSide, selectedNames),
      remote: namesOn('remote', selectedSide, selectedNames),
    }),
    [selectedSide, selectedNames]
  );
  const arrivedShown =
    arrived && arrived.visit === (arrived.side === 'local' ? localVisit : remoteVisit)
      ? arrived
      : null;
  const arrivedNames = useMemo<Record<PaneSide, ReadonlySet<string>>>(
    () => ({
      local: namesOn('local', arrivedShown?.side, arrivedShown?.names),
      remote: namesOn('remote', arrivedShown?.side, arrivedShown?.names),
    }),
    [arrivedShown]
  );

  return {
    selection,
    selected,
    arrivedNames,
    markArrived,
    clearArrived,
    selectLocal,
    selectRemote,
    clear,
    clearRemote,
    dropHidden,
  };
};

// Command on macOS, Ctrl elsewhere, with Shift only when the key asks for it.
const hasCommandModifier = (event: KeyboardEvent, shift = false): boolean =>
  (event.metaKey || event.ctrlKey) && !event.altKey && event.shiftKey === shift;

const isSelectAllKey = (event: KeyboardEvent): boolean =>
  hasCommandModifier(event) && event.key.toLowerCase() === 'a';

// Backspace, as in a two-pane file manager, or Command/Ctrl+Up, as in Finder.
const isParentFolderKey = (event: KeyboardEvent): boolean => {
  if (hasCommandModifier(event)) {
    return event.key === 'ArrowUp';
  }
  const modified = event.metaKey || event.ctrlKey || event.altKey || event.shiftKey;
  return !modified && event.key === 'Backspace';
};

const isRefreshKey = (event: KeyboardEvent): boolean =>
  hasCommandModifier(event) && event.key.toLowerCase() === 'r';

// Command/Ctrl+Shift+period, Finder's key for hidden files. Shift changes the
// character the key reports, so the key's position decides.
const isHiddenFilesKey = (event: KeyboardEvent): boolean =>
  hasCommandModifier(event, true) && event.code === 'Period';

interface PaneKeyActions {
  selectAllListed: () => void;
  openParentFolder: () => void;
  refresh: () => void;
  toggleHidden: () => void;
}

// Each key the dialog handles for its panes, and what it runs.
const PANE_KEYS: ReadonlyArray<[(event: KeyboardEvent) => boolean, keyof PaneKeyActions]> = [
  [isSelectAllKey, 'selectAllListed'],
  [isParentFolderKey, 'openParentFolder'],
  [isRefreshKey, 'refresh'],
  [isHiddenFilesKey, 'toggleHidden'],
];

const PANE_SIDES: readonly PaneSide[] = ['local', 'remote'];

interface PaneKeysInput {
  dialogRef: React.RefObject<HTMLElement | null>;
  panes: Record<PaneSide, DirectoryPane>;
  showHidden: boolean;
  /** Set while a copy runs, when neither the selection nor a folder may change. */
  locked: boolean;
  select: Record<PaneSide, (entries: readonly BrowserEntry[]) => void>;
  /** Turns Show hidden files on or off, as its checkbox does. */
  onToggleHidden: () => void;
}

/**
 * The dialog's keys for its panes: select all (Command/Ctrl+A), parent folder
 * (Backspace or Command/Ctrl+Up), refresh (Command/Ctrl+R) and Show hidden
 * files (Command/Ctrl+Shift+period). The dialog handles them rather than a
 * table so they work wherever the keyboard is inside it: a press on a pane's
 * empty space leaves focus on the dialog itself. The first three act on the
 * pane last pressed or focused. A text field keeps them; anywhere else the
 * dialog claims them and they go no further, so the webview never selects or
 * scrolls the dialog's text and the app's own shortcut for the key (refresh
 * the view behind the dialog) does not run as well.
 */
const usePaneKeys = ({
  dialogRef,
  panes,
  showHidden,
  locked,
  select,
  onToggleHidden,
}: PaneKeysInput) => {
  const sideRef = useRef<PaneSide | null>(null);
  const activateLocal = useCallback(() => {
    sideRef.current = 'local';
  }, []);
  const activateRemote = useCallback(() => {
    sideRef.current = 'remote';
  }, []);
  // The pane a key acts on, when its rows can take it: not during a copy, and
  // not while it loads a folder, when the rows on screen are the last folder's.
  const settledSide = (): PaneSide | null => {
    const side = sideRef.current;
    return side === null || locked || panes[side].status === 'loading' ? null : side;
  };
  const selectAllListed = () => {
    const side = settledSide();
    const entries =
      side === null ? [] : listedEntries(panes[side].listing?.entries ?? [], showHidden);
    // With nothing to select there is no selection to make, and none to take
    // from the other pane.
    if (side !== null && entries.length > 0) {
      select[side](entries);
    }
  };
  // The same move as the pane's parent-folder row: nowhere from a root.
  const openParentFolder = () => {
    const side = settledSide();
    const parent = side === null ? null : panes[side].parent;
    if (side !== null && parent !== null) {
      panes[side].navigate(parent);
    }
  };
  // As the Refresh button does; both panes before either has been used.
  const refresh = () => {
    if (locked) {
      return;
    }
    const side = sideRef.current;
    for (const each of side === null ? PANE_SIDES : [side]) {
      panes[each].refresh();
    }
  };
  // The listener stays put; it reads the latest folders and selection through this.
  const actions: PaneKeyActions = {
    selectAllListed,
    openParentFolder,
    refresh,
    toggleHidden: onToggleHidden,
  };
  const actionsRef = useRef(actions);
  useEffect(() => {
    actionsRef.current = actions;
  });
  useEffect(() => {
    const dialog = dialogRef.current;
    if (!dialog) {
      return;
    }
    const onKeyDown = (event: KeyboardEvent) => {
      if (isInputElement(event.target)) {
        return;
      }
      const action = PANE_KEYS.find(([matches]) => matches(event))?.[1];
      if (action) {
        event.preventDefault();
        event.stopPropagation();
        actionsRef.current[action]();
      }
    };
    dialog.addEventListener('keydown', onKeyDown);
    return () => dialog.removeEventListener('keydown', onKeyDown);
  }, [dialogRef]);
  return { activateLocal, activateRemote };
};

/** The destination folder as the user reads it. */
const displayDestination = (plan: CopyPlan, home: string): string => {
  if (plan.status !== 'ready') {
    return '';
  }
  return plan.direction === 'download' ? abbreviateHome(plan.destination, home) : plan.destination;
};

/** Which way the selection would be copied; a download until a local row is selected. */
const copyDirection = (plan: CopyPlan): CopyDirection =>
  plan.status === 'ready' && plan.direction === 'upload' ? 'upload' : 'download';

interface CopyDirectionButtonProps {
  plan: CopyPlan;
  disabled: boolean;
  onCopy: () => void;
}

/**
 * The button between the panes that starts the copy. Its arrow points the way
 * the copy goes: right for an upload into the container, left for a download
 * onto this computer.
 */
const CopyDirectionButton = ({ plan, disabled, onCopy }: CopyDirectionButtonProps) => {
  const upload = copyDirection(plan) === 'upload';
  const Arrow = upload ? ChevronRightIcon : ChevronLeftIcon;
  const label = upload ? 'Upload' : 'Download';
  return (
    <div className="file-copy-direction">
      <button
        type="button"
        className="button save file-copy-direction-button"
        aria-label={label}
        title={label}
        disabled={disabled}
        onClick={onCopy}
      >
        <Arrow width={20} height={20} />
      </button>
    </div>
  );
};

// Both folders must be listed: one holds the source, the other is where it lands.
const bothFoldersListed = (local: DirectoryPane, remote: DirectoryPane): boolean =>
  local.status === 'ready' && remote.status === 'ready' && remote.listing?.missingTool === null;

/** What a selection is still waiting for before it can be copied; null when nothing. */
const copyWaitingFor = (
  container: string | null,
  local: DirectoryPane,
  remote: DirectoryPane
): string | null => {
  if (container === null) {
    return 'Select a container to copy to or from.';
  }
  return bothFoldersListed(local, remote) ? null : 'Both folders must be listed before copying.';
};

interface CopyFooterProps {
  plan: CopyPlan;
  destination: string;
  confirmingReplace: boolean;
  running: boolean;
  canCopy: boolean;
  waitingFor: string | null;
  onClose: () => void;
  onCopy: () => void;
  onKeepExisting: () => void;
}

const CopyFooter = ({
  plan,
  destination,
  confirmingReplace,
  running,
  canCopy,
  waitingFor,
  onClose,
  onCopy,
  onKeepExisting,
}: CopyFooterProps) => (
  <div className="file-copy-footer">
    <span
      className={['file-copy-sentence', canCopy ? '' : 'file-copy-sentence--idle']
        .filter(Boolean)
        .join(' ')}
      role="status"
    >
      {running ? null : (
        <CopySentence
          plan={plan}
          destination={destination}
          confirmingReplace={confirmingReplace}
          waitingFor={waitingFor}
        />
      )}
    </span>
    <button type="button" className="button cancel" onClick={onClose}>
      Close
    </button>
    {confirmingReplace && !running && (
      <>
        <button type="button" className="button generic" onClick={onKeepExisting}>
          Keep Existing
        </button>
        <button type="button" className="button warning" disabled={!canCopy} onClick={onCopy}>
          {overwriteAction(plan)}
        </button>
      </>
    )}
  </div>
);

const FileCopyModalContent = ({
  target,
  onClose,
}: Omit<FileCopyModalProps, 'target'> & { target: FileCopyTarget }) => {
  const titleId = useId();
  const modalRef = useRef<HTMLDivElement>(null);
  const resolveClusterName = useClusterNameResolver();
  // The dialog belongs to the Pod it opened for, not to later prop updates.
  const [pod] = useState(target);
  const objectTarget = useMemo<ObjectReadTarget>(
    () => ({
      clusterId: pod.clusterId,
      group: pod.group,
      version: pod.version,
      kind: pod.kind,
      namespace: pod.namespace,
      name: pod.name,
    }),
    [pod]
  );

  const { podContainers, local, remote } = useBrowserPanes(objectTarget, pod.container);
  const { container } = podContainers;
  const panes = useMemo(() => ({ local, remote }), [local, remote]);
  // Hidden entries are left out until asked for; the choice is remembered.
  const [showHidden, setShowHidden] = useState(getShowHiddenFiles);
  const picked = useCopySelection(panes);
  const { selection, markArrived, clearArrived, dropHidden } = picked;
  const changeShowHidden = (show: boolean) => {
    setShowHidden(show);
    setShowHiddenFiles(show);
    if (!show) {
      dropHidden();
    }
  };

  const home = local.listing?.home ?? '';
  // Names the backend said the destination folder has, which its listing may not show.
  const [knownExisting, setKnownExisting] = useState<KnownExisting | null>(null);
  const plan = useMemo(
    () =>
      withKnownExisting(
        planCopy(selection, {
          local: { path: local.listing?.path ?? '', entries: local.listing?.entries ?? [] },
          remote: { path: remote.listing?.path ?? '', entries: remote.listing?.entries ?? [] },
        }),
        knownExisting
      ),
    [selection, local.listing, remote.listing, knownExisting]
  );
  const destination = displayDestination(plan, home);
  // The Replace question on screen is the one that was asked for this exact
  // copy. A change of selection, folder or container makes it another copy,
  // which has not been asked about.
  const [askedAbout, setAskedAbout] = useState<string | null>(null);
  const question = replaceQuestion(plan, container);
  const confirmingReplace = question !== null && askedAbout === question;

  const { refresh: refreshLocal } = local;
  const { refresh: refreshRemote } = remote;
  const refreshDestination = useCallback(
    (subject: TransferSubject) =>
      (subject.direction === 'download' ? refreshLocal : refreshRemote)(),
    [refreshLocal, refreshRemote]
  );
  const handleCompleted = useCallback(
    (subject: TransferSubject) => {
      // The copy landed on the other side; show it there.
      markArrived(subject.direction === 'download' ? 'local' : 'remote', subject.names);
      refreshDestination(subject);
    },
    [refreshDestination, markArrived]
  );
  const transfer = useFileTransfer({
    clusterId: pod.clusterId,
    onCompleted: handleCompleted,
    // A copy that failed may have been refused because the destination holds
    // a name it did not when it was listed, and one that failed or was
    // cancelled part-way may have left files there. Either way the listing is
    // out of date: show what is there now, so the next copy asks before
    // replacing.
    onInterrupted: refreshDestination,
  });
  const running = transfer.state.phase === 'running';

  const { cancel: cancelTransfer, start: startTransfer } = transfer;
  const requestClose = useCallback(() => {
    cancelTransfer();
    onClose();
  }, [cancelTransfer, onClose]);

  const paneKeys = usePaneKeys({
    dialogRef: modalRef,
    panes,
    showHidden,
    locked: running,
    select: { local: picked.selectLocal, remote: picked.selectRemote },
    onToggleHidden: () => changeShowHidden(!showHidden),
  });
  useModalFocusTrap({
    ref: modalRef,
    onEscape: () => {
      requestClose();
      return true;
    },
  });

  const waitingFor = copyWaitingFor(container, local, remote);
  const canCopy = plan.status === 'ready' && waitingFor === null;

  // Counts the copies asked for, so an answer can tell whether it is still
  // about the latest one.
  const lastCopyRef = useRef(0);
  // Sends the copy with exactly the names that were agreed. The backend asks
  // the destination itself; if it has other names of the selection, nothing is
  // copied and the dialog asks about those too.
  const startCopy = async (ready: ReadyPlan, into: string) => {
    const asked = ++lastCopyRef.current;
    const { existing, unverified } = await startTransfer({
      request: {
        target: { ...objectTarget, namespace: pod.namespace },
        container: into,
        direction: ready.direction as backend.FileTransferDirection,
        remotePath: ready.remotePath,
        localPath: ready.localPath,
        names: ready.names,
        replace: ready.replaces,
      },
      subject: {
        direction: ready.direction,
        names: ready.names,
        destination,
        knownBytes: ready.knownBytes,
      },
    });
    if (asked !== lastCopyRef.current) {
      // Another copy has been asked for since. What the dialog knows and asks
      // now is about that one.
      return;
    }
    if (existing.length === 0 && unverified.length === 0) {
      setKnownExisting(null);
      return;
    }
    const known: KnownExisting = {
      direction: ready.direction,
      destination: ready.destination,
      names: [...ready.replaces, ...existing],
      unverified: [...ready.unverified, ...unverified],
    };
    setKnownExisting(known);
    setAskedAbout(replaceQuestion(withKnownExisting(ready, known), into));
  };

  const handleCopy = () => {
    if (plan.status !== 'ready' || !canCopy || container === null) {
      return;
    }
    if (question !== null && !confirmingReplace) {
      setAskedAbout(question);
      return;
    }
    setAskedAbout(null);
    clearArrived();
    void startCopy(plan, container);
  };

  const { setContainer } = podContainers;
  const { clear: clearSelection } = picked;
  const handleContainerChange = (value: string | string[]) => {
    const next = Array.isArray(value) ? value[0] : value;
    if (next) {
      setContainer(next);
      picked.clearRemote();
      // What one container's folder holds says nothing about another's.
      setKnownExisting(null);
    }
  };

  const localChildPath = useCallback(
    (name: string) => joinLocalPath(local.listing?.path ?? '', name),
    [local.listing?.path]
  );
  const remoteChildPath = useCallback(
    (name: string) => joinRemotePath(remote.listing?.path ?? '/', name),
    [remote.listing?.path]
  );
  const clusterName = pod.clusterName ?? resolveClusterName(pod.clusterId) ?? pod.clusterId;
  const activeSide = running ? null : (selection?.side ?? null);

  return (
    <ModalSurface
      modalRef={modalRef}
      labelledBy={titleId}
      onClose={requestClose}
      containerClassName="file-copy-modal"
    >
      <ModalHeader
        title="Copy Files"
        titleId={titleId}
        icon={CopyFilesIcon}
        onClose={requestClose}
        closeLabel="Close dialog"
      />
      <div className="file-copy-target">
        <span className={getKindBadgeClassName(pod.kind)}>{pod.kind}</span>
        <span className="file-copy-target-name">{pod.name}</span>
        <span className="file-copy-target-meta">
          Namespace {pod.namespace} · Cluster {clusterName}
        </span>
        <label className="modal-checkbox-label file-copy-hidden-toggle">
          <input
            type="checkbox"
            checked={showHidden}
            onChange={(event) => changeShowHidden(event.target.checked)}
          />
          Show hidden files
        </label>
      </div>
      <div className="file-copy-panes">
        <FileCopyPane
          title="This Computer"
          pathLabel="Local folder"
          rowScope="local"
          pane={local}
          displayPath={abbreviateHome(local.path, home)}
          resolveTypedPath={typedLocalPath}
          childPath={localChildPath}
          selectedNames={picked.selected.local}
          arrivedNames={picked.arrivedNames.local}
          showHidden={showHidden}
          active={activeSide === 'local'}
          disabled={running}
          onSelect={picked.selectLocal}
          onClearSelection={clearSelection}
          onActivate={paneKeys.activateLocal}
        />
        <CopyDirectionButton
          plan={plan}
          disabled={!canCopy || running || confirmingReplace}
          onCopy={handleCopy}
        />
        <FileCopyPane
          title="Container"
          pathLabel="Container folder"
          rowScope={`${pod.clusterId}|${pod.namespace}/${pod.name}/${container ?? ''}`}
          pane={remote}
          displayPath={remote.path}
          resolveTypedPath={absoluteRemotePath}
          childPath={remoteChildPath}
          selectedNames={picked.selected.remote}
          arrivedNames={picked.arrivedNames.remote}
          showHidden={showHidden}
          active={activeSide === 'remote'}
          disabled={running}
          onSelect={picked.selectRemote}
          onClearSelection={clearSelection}
          onActivate={paneKeys.activateRemote}
          idleMessage={containerPrompt(podContainers.loaded, podContainers.containers.length)}
          headerControl={
            <Dropdown
              options={podContainers.containers.map((name) => ({ value: name, label: name }))}
              value={container ?? ''}
              onChange={handleContainerChange}
              disabled={running}
              placeholder="Select container"
              ariaLabel="Container"
            />
          }
        />
      </div>
      <TransferStrip state={transfer.state} onCancel={cancelTransfer} />
      <CopyFooter
        plan={plan}
        destination={destination}
        confirmingReplace={confirmingReplace}
        running={running}
        canCopy={canCopy}
        waitingFor={waitingFor}
        onClose={requestClose}
        onCopy={handleCopy}
        onKeepExisting={() => setAskedAbout(null)}
      />
    </ModalSurface>
  );
};

function FileCopyModal({ target, onClose }: Readonly<FileCopyModalProps>) {
  if (!target) {
    return null;
  }
  // A different Pod is a different dialog, with its own folders and selection.
  const key = [
    target.clusterId,
    target.group,
    target.version,
    target.kind,
    target.namespace,
    target.name,
  ].join('|');
  return <FileCopyModalContent key={key} target={target} onClose={onClose} />;
}

export default FileCopyModal;
