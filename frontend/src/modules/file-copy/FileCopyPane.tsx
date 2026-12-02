/**
 * frontend/src/modules/file-copy/FileCopyPane.tsx
 *
 * One side of the Copy Files browser: a path bar over a table of the folder's
 * entries. A pointer click selects a row, with Command/Ctrl and Shift adding
 * to the selection as in a file browser; a folder's name opens it, and so
 * does a double-click on its row. Below a root the first row is the parent
 * folder, which opens like any folder but is never selected.
 */

import { filetransfer } from '@core/backend-api/models';
import { ErrorSurface } from '@shared/components/errors/ErrorSurface';
import {
  CloseIcon,
  FileIcon,
  FolderIcon,
  RefreshIcon,
  SymlinkIcon,
} from '@shared/components/icons/SharedIcons';
import * as cf from '@shared/components/tables/columnFactories';
import GridTable, { type GridColumnDefinition } from '@shared/components/tables/GridTable';
import { isInputElement } from '@ui/shortcuts/utils';
import type React from 'react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useTableSort } from '@/hooks/useTableSort';
import {
  type BrowserEntry,
  copiedKind,
  formatFileSize,
  formatModified,
  isParentEntry,
  listedEntries,
  nextSelection,
  PARENT_ENTRY,
} from './fileCopyModel';
import type { DirectoryPane } from './useDirectoryPane';

interface FileCopyPaneProps {
  /** The pane's name, also its accessible name. */
  title: string;
  /** Accessible name of the path field. */
  pathLabel: string;
  /** Makes row keys unique to this pane's place (cluster, pod, container). */
  rowScope: string;
  pane: DirectoryPane;
  /** The folder as the path field shows it, such as `~/Downloads`. */
  displayPath: string;
  /** Turns what was typed into the path field into a folder to open. */
  resolveTypedPath: (typed: string) => string;
  /** The folder holding `name`, for opening a folder from its row. */
  childPath: (name: string) => string;
  /** The names of the selected rows; empty when the selection is on the other side. */
  selectedNames: ReadonlySet<string>;
  /** The entries a copy just put here, marked until the next selection. */
  arrivedNames: ReadonlySet<string>;
  /** Lists hidden entries too; otherwise they are left out and only counted. */
  showHidden: boolean;
  /** Outlines the pane whose selection the copy button acts on. */
  active: boolean;
  /** Set while a copy runs, when nothing here may change. */
  disabled: boolean;
  /** Replaces this pane's selection; none of the entries clears it. */
  onSelect: (entries: readonly BrowserEntry[]) => void;
  onClearSelection: () => void;
  /** Called when the pane is pressed or takes focus anywhere inside it. */
  onActivate: () => void;
  /** A control beside the title, such as the container picker. */
  headerControl?: React.ReactNode;
  /** What to say while the pane has nothing to list from, such as no container chosen. */
  idleMessage?: string;
}

const { KindDirectory, KindFile, KindSymlink, KindOther } = filetransfer.EntryKind;

// What the Size column shows for an entry that has no size worth showing.
const KIND_LABELS: Partial<Record<BrowserEntry['kind'], string>> = {
  [KindDirectory]: 'Folder',
  [KindSymlink]: 'Link',
  [KindOther]: 'Special',
};

// A file shows its size; anything else says what it is instead. A link that
// points at nothing says so, since that is why it cannot be copied.
const sizeLabel = (entry: BrowserEntry): string | undefined => {
  if (entry.kind === KindSymlink && copiedKind(entry) === null) {
    return 'Broken link';
  }
  if (entry.kind !== KindFile) {
    return KIND_LABELS[entry.kind];
  }
  return entry.hasDetails ? formatFileSize(entry.size) : undefined;
};

const modifiedLabel = (entry: BrowserEntry): string | undefined =>
  entry.hasDetails ? formatModified(entry.modifiedUnix) : undefined;

// A folder opens, and so does a link that points to one.
const opensAsFolder = (entry: BrowserEntry): boolean => copiedKind(entry) === KindDirectory;

// What opens as a folder sorts ahead of everything else, then by name.
const nameSortValue = (entry: BrowserEntry): string =>
  `${opensAsFolder(entry) ? 0 : 1}${entry.name.toLowerCase()}`;

// Long names are cut at this width so size and date stay in view; the full
// name is the cell's tooltip, and the column can still be dragged wider.
const NAME_COLUMN_MAX_WIDTH = 200;

const entryName = (entry: BrowserEntry): string => entry.name;

// The name cell's tooltip: the full name, or what the ".." row is.
const entryTitle = (entry: BrowserEntry): string =>
  isParentEntry(entry) ? 'Parent folder' : entry.name;

const ENTRY_ICON_SIZE = 14;

// What each row's leading icon shows; anything else reads as a file.
const ENTRY_ICONS: Partial<Record<BrowserEntry['kind'], typeof FileIcon>> = {
  [KindDirectory]: FolderIcon,
  [KindSymlink]: SymlinkIcon,
};

// The name column: the shared text column (sort, tooltip, folder link) behind
// an icon for the entry's kind.
const buildNameColumn = (
  onOpen: (entry: BrowserEntry) => void,
  canOpen: (entry: BrowserEntry) => boolean
): GridColumnDefinition<BrowserEntry> => {
  const base = cf.createTextColumn<BrowserEntry>('name', 'Name', entryName, {
    onClick: onOpen,
    isInteractive: canOpen,
    // Opening a folder is not selecting it.
    allowRowClick: false,
    sortValue: nameSortValue,
    getTitle: entryTitle,
  });
  return {
    ...base,
    autoSizeMaxWidth: NAME_COLUMN_MAX_WIDTH,
    render: (entry) => {
      const Icon = ENTRY_ICONS[entry.kind] ?? FileIcon;
      return (
        <span className="file-copy-entry">
          {/* A host element of fixed width, so column sizing counts the icon. */}
          <span className="file-copy-entry-icon" aria-hidden="true">
            <Icon width={ENTRY_ICON_SIZE} height={ENTRY_ICON_SIZE} />
          </span>
          {base.render(entry)}
        </span>
      );
    },
  };
};

const buildColumns = (
  onOpen: (entry: BrowserEntry) => void,
  canOpen: (entry: BrowserEntry) => boolean
): GridColumnDefinition<BrowserEntry>[] =>
  cf.withColumnSizing(
    [
      buildNameColumn(onOpen, canOpen),
      cf.createTextColumn<BrowserEntry>('size', 'Size', sizeLabel, {
        alignHeader: 'right',
        alignData: 'right',
        sortValue: (entry) => entry.size,
      }),
      cf.createTextColumn<BrowserEntry>('modified', 'Modified', modifiedLabel, {
        sortValue: (entry) => entry.modifiedUnix,
      }),
    ],
    {
      name: { autoWidth: true },
      size: { autoWidth: true },
      modified: { autoWidth: true },
    }
  );

interface StatusLineInput {
  pane: DirectoryPane;
  /** The folder the pane says it is loading, empty when not known yet; null when it says nothing. */
  loadingFolder: string | null;
  /** How many entries the pane lists. */
  shown: number;
  /** How many entries it leaves out because they are hidden. */
  hidden: number;
  selected: number;
}

const statusLine = ({ pane, loadingFolder, shown, hidden, selected }: StatusLineInput): string => {
  if (loadingFolder !== null) {
    return loadingFolder === '' ? 'Loading…' : `Loading ${loadingFolder}…`;
  }
  const listing = pane.listing;
  if (!listing) {
    return '';
  }
  const count = `${shown} ${shown === 1 ? 'item' : 'items'}`;
  const parts = [listing.truncated ? `First ${count}` : count];
  if (hidden > 0) {
    parts.push(`${hidden} hidden`);
  }
  if (selected > 0) {
    parts.push(`${selected} selected`);
  }
  if (!listing.detailsAvailable) {
    parts.push('sizes and dates unavailable');
  }
  return parts.join(' · ');
};

interface PaneSelectionInput {
  /** The folder's entries in the order the pane shows them, without the parent row. */
  rows: BrowserEntry[];
  selectedNames: ReadonlySet<string>;
  onSelect: (entries: readonly BrowserEntry[]) => void;
  openEntry: (entry: BrowserEntry) => void;
  /** Set while a copy runs, when the selection may not change. */
  locked: boolean;
  /** Set while the rows are the last folder's, when a click or key on one does nothing. */
  stale: boolean;
}

/** How clicks and keys change a pane's selection; nothing does while it is locked. */
const usePaneSelection = ({
  rows,
  selectedNames,
  onSelect,
  openEntry,
  locked,
  stale,
}: PaneSelectionInput) => {
  // The row a Shift-click measures its range from: the last one clicked alone
  // or with Command/Ctrl.
  const anchorRef = useRef<string | null>(null);
  const selectOne = useCallback(
    (entry: BrowserEntry) => {
      anchorRef.current = entry.name;
      onSelect([entry]);
    },
    [onSelect]
  );
  // A pointer click selects as a file browser does: alone it picks one row,
  // Command/Ctrl adds or removes a row, Shift takes the range from the anchor.
  const selectByClick = useCallback(
    (entry: BrowserEntry, event: React.MouseEvent) => {
      // The parent row is a way out of the folder, not something in it.
      if (stale || isParentEntry(entry)) {
        return;
      }
      const next = nextSelection(
        rows.map(entryName),
        // A selection made on the other side leaves no anchor here.
        { names: [...selectedNames], anchor: selectedNames.size === 0 ? null : anchorRef.current },
        entry.name,
        { toggle: event.metaKey || event.ctrlKey, range: event.shiftKey }
      );
      anchorRef.current = next.anchor;
      const picked = new Set(next.names);
      onSelect(rows.filter((candidate) => picked.has(candidate.name)));
    },
    [onSelect, selectedNames, rows, stale]
  );
  // Enter opens a folder and selects anything else; a pointer click only selects.
  const activateRow = useCallback(
    (entry: BrowserEntry) => {
      if (stale) {
        return;
      }
      if (opensAsFolder(entry)) {
        openEntry(entry);
      } else {
        selectOne(entry);
      }
    },
    [openEntry, selectOne, stale]
  );
  const isSelected = useCallback(
    (entry: BrowserEntry) => selectedNames.has(entry.name),
    [selectedNames]
  );
  return locked ? { isSelected } : { selectByClick, activateRow, isSelected };
};

// A press or focus anywhere in the pane, including the parts that take no
// focus themselves (empty table space, the title, the status line).
const usePaneActivation = (onActivate: () => void) => {
  const paneRef = useRef<HTMLElement>(null);
  useEffect(() => {
    const pane = paneRef.current;
    if (!pane) {
      return;
    }
    pane.addEventListener('pointerdown', onActivate, true);
    pane.addEventListener('focusin', onActivate);
    return () => {
      pane.removeEventListener('pointerdown', onActivate, true);
      pane.removeEventListener('focusin', onActivate);
    };
  }, [onActivate]);
  return paneRef;
};

// Command/Ctrl+Down, the key Finder opens a folder with.
const isOpenFolderKey = (event: KeyboardEvent): boolean =>
  (event.metaKey || event.ctrlKey) && !event.shiftKey && !event.altKey && event.key === 'ArrowDown';

// A double-click that is not part of building a selection, on a part of the
// row with no action of its own (a folder's name already opens it at one click).
const isOpenFolderDoubleClick = (event: MouseEvent): boolean => {
  const modified = event.metaKey || event.ctrlKey || event.shiftKey || event.altKey;
  const onControl = event.target instanceof Element && event.target.closest('button') !== null;
  return !modified && !onControl;
};

const rowElementAt = (target: EventTarget | null): HTMLElement | null =>
  target instanceof Element ? target.closest<HTMLElement>('[data-row-key]') : null;

interface OpenFolderGesturesInput {
  paneRef: React.RefObject<HTMLElement | null>;
  /** Every row the table shows. */
  rows: BrowserEntry[];
  rowKey: (entry: BrowserEntry) => string;
  openEntry: (entry: BrowserEntry) => void;
  /** Set while a copy runs, when no folder may open. */
  locked: boolean;
}

/**
 * Two more ways to open a folder besides its name and Enter: a double-click
 * on its row, and Command/Ctrl+Down with the keyboard on it. Neither does
 * anything for a file. The pane handles both because the shared table offers
 * neither; the table puts each row's key on the row and marks the one that has
 * the keyboard, and the pane matches that key to its own rows.
 */
const useOpenFolderGestures = ({
  paneRef,
  rows,
  rowKey,
  openEntry,
  locked,
}: OpenFolderGesturesInput) => {
  const openFolderAt = (rowElement: HTMLElement | null | undefined) => {
    const key = rowElement?.dataset.rowKey;
    const entry = rows.find((row) => rowKey(row) === key);
    if (entry && !locked && opensAsFolder(entry)) {
      openEntry(entry);
    }
  };
  // The listeners stay put; they read the latest rows through this.
  const openRef = useRef(openFolderAt);
  useEffect(() => {
    openRef.current = openFolderAt;
  });
  useEffect(() => {
    const pane = paneRef.current;
    if (!pane) {
      return;
    }
    const onKeyDown = (event: KeyboardEvent) => {
      if (isOpenFolderKey(event) && !isInputElement(event.target)) {
        event.preventDefault();
        event.stopPropagation();
        openRef.current(pane.querySelector<HTMLElement>('[data-row-focused="true"]'));
      }
    };
    const onDoubleClick = (event: MouseEvent) => {
      if (isOpenFolderDoubleClick(event)) {
        openRef.current(rowElementAt(event.target));
      }
    };
    pane.addEventListener('keydown', onKeyDown);
    pane.addEventListener('dblclick', onDoubleClick);
    return () => {
      pane.removeEventListener('keydown', onKeyDown);
      pane.removeEventListener('dblclick', onDoubleClick);
    };
  }, [paneRef]);
};

// How long a folder may take to open before the pane says it is loading. One
// that lists sooner, as this computer's do, shows nothing.
const LOADING_INDICATOR_DELAY_MS = 200;

/** True once `active` has stayed true for `delayMs`. */
const useLasting = (active: boolean, delayMs: number): boolean => {
  const [lasted, setLasted] = useState(false);
  useEffect(() => {
    if (!active) {
      setLasted(false);
      return;
    }
    const timer = window.setTimeout(() => setLasted(true), delayMs);
    return () => window.clearTimeout(timer);
  }, [active, delayMs]);
  return active && lasted;
};

/**
 * What a pane does while it loads a folder. The rows on screen, if any, are
 * the last folder's (`stale`), so a click or key on one does nothing until the
 * next folder arrives; they are left as they are rather than disabled, so the
 * table keeps its focus. The pane says it is loading at once when it has
 * nothing to show, and otherwise only once the load has taken a moment.
 */
const usePaneLoading = (pane: DirectoryPane, displayPath: string) => {
  const loading = pane.status === 'loading';
  const stale = loading && pane.listing !== null;
  const slow = useLasting(loading, LOADING_INDICATOR_DELAY_MS);
  const indicating = loading && (slow || !stale);
  return { stale, loadingFolder: indicating ? displayPath : null };
};

/** A folder the pane could not list. */
interface PaneFailure {
  path: string;
  error: unknown;
  /**
   * True when the pane has nothing else to show: no folder on screen and none
   * above the one that failed. Otherwise the report is a strip above the rows.
   */
  fillsPane: boolean;
  /** Puts the report away; absent when the pane has no folder to show without it. */
  onDismiss?: () => void;
}

// What a pane has to report: the folder it can no longer show, or the one it
// could not open while it stayed where it was.
const paneFailure = (pane: DirectoryPane): PaneFailure | null => {
  if (pane.status === 'error') {
    return { path: pane.path, error: pane.error, fillsPane: pane.parent === null };
  }
  return pane.failedOpen
    ? { ...pane.failedOpen, fillsPane: false, onDismiss: pane.dismissFailedOpen }
    : null;
};

const failureContext = (failure: PaneFailure) => ({
  action: 'listFolder',
  source: 'FileCopyModal',
  path: failure.path,
});

/** Why a folder could not be opened, between the path field and the rows. */
const PaneFailureStrip = ({ failure }: { failure: PaneFailure }) => (
  <div className="file-copy-pane-failure" role="alert">
    <span className="file-copy-pane-failure-text">
      <ErrorSurface kind="operational" error={failure.error} context={failureContext(failure)} />
    </span>
    {!!failure.onDismiss && (
      <button
        type="button"
        className="file-copy-pane-failure-dismiss"
        aria-label="Dismiss"
        title="Dismiss"
        onClick={failure.onDismiss}
      >
        <CloseIcon width={12} height={12} />
      </button>
    )}
  </div>
);

// The rows show for a folder that listed, and for one that did not when there
// is a folder above it: its parent row is then the way back.
const showsRows = (pane: DirectoryPane): boolean =>
  pane.listing ? pane.listing.missingTool === null : pane.parent !== null;

const NO_ENTRIES: BrowserEntry[] = [];

export function FileCopyPane({
  title,
  pathLabel,
  rowScope,
  pane,
  displayPath,
  resolveTypedPath,
  childPath,
  selectedNames,
  arrivedNames,
  showHidden,
  active,
  disabled,
  onSelect,
  onClearSelection,
  onActivate,
  headerControl,
  idleMessage,
}: Readonly<FileCopyPaneProps>) {
  const [draftPath, setDraftPath] = useState(displayPath);
  // The field follows the pane until the user types in it.
  useEffect(() => setDraftPath(displayPath), [displayPath]);

  const { navigate } = pane;
  const { parent } = pane;
  const { stale, loadingFolder } = usePaneLoading(pane, displayPath);
  const openEntry = useCallback(
    (entry: BrowserEntry) => {
      const target = isParentEntry(entry) ? parent : childPath(entry.name);
      if (target !== null && !stale) {
        navigate(target);
      }
    },
    [navigate, childPath, parent, stale]
  );
  // Nothing may change while a copy runs, so no name is a way into a folder then.
  const canOpen = useCallback(
    (entry: BrowserEntry) => !disabled && opensAsFolder(entry),
    [disabled]
  );
  const columns = useMemo(() => buildColumns(openEntry, canOpen), [openEntry, canOpen]);
  const allEntries = pane.listing?.entries ?? NO_ENTRIES;
  const entries = useMemo(() => listedEntries(allEntries, showHidden), [allEntries, showHidden]);
  const { sortedData, sortConfig, handleSort } = useTableSort(entries, 'name', 'asc', { columns });
  // The parent row goes ahead of the sorted entries, so no sort moves it.
  const rows = useMemo(
    () => (parent === null ? sortedData : [PARENT_ENTRY, ...sortedData]),
    [parent, sortedData]
  );

  const rowKey = useCallback(
    (entry: BrowserEntry) => `${rowScope}:${pane.listing?.path ?? ''}/${entry.name}`,
    [rowScope, pane.listing?.path]
  );
  const { selectByClick, activateRow, isSelected } = usePaneSelection({
    rows: sortedData,
    selectedNames,
    onSelect,
    openEntry,
    locked: disabled,
    stale,
  });
  const rowClassName = useCallback(
    (entry: BrowserEntry) => (arrivedNames.has(entry.name) ? 'file-copy-row--arrived' : undefined),
    [arrivedNames]
  );

  const submitPath = (event: React.KeyboardEvent<HTMLInputElement>) => {
    if (event.key === 'Enter' && draftPath.trim() !== '') {
      event.preventDefault();
      navigate(resolveTypedPath(draftPath));
    }
  };

  const paneRef = usePaneActivation(onActivate);
  useOpenFolderGestures({ paneRef, rows, rowKey, openEntry, locked: disabled });
  const idle = pane.status === 'idle';
  // Nothing may change while a copy runs, and an idle pane has no folder to move around in.
  const locked = disabled || idle;
  const missingTool = pane.listing?.missingTool ?? null;
  const failure = paneFailure(pane);

  return (
    <section
      ref={paneRef}
      className={['file-copy-pane', active ? 'file-copy-pane--active' : '']
        .filter(Boolean)
        .join(' ')}
      aria-label={title}
    >
      <div className="file-copy-pane-header">
        <span className="file-copy-pane-title">{title}</span>
        {headerControl}
      </div>
      <div className="file-copy-pathbar">
        <input
          className="modal-input file-copy-path-input"
          aria-label={pathLabel}
          value={draftPath}
          disabled={locked}
          spellCheck={false}
          onChange={(event) => setDraftPath(event.target.value)}
          onKeyDown={submitPath}
          onBlur={() => setDraftPath(displayPath)}
        />
        <button
          type="button"
          className="file-copy-icon-button"
          aria-label="Refresh"
          title="Refresh"
          aria-busy={loadingFolder !== null || undefined}
          disabled={locked}
          onClick={pane.refresh}
        >
          {loadingFolder === null ? (
            <RefreshIcon width={14} height={14} />
          ) : (
            <span className="file-copy-spinner" aria-hidden="true" />
          )}
        </button>
      </div>
      {failure?.fillsPane === false && <PaneFailureStrip failure={failure} />}
      <div className="file-copy-pane-body">
        {idle && !!idleMessage && (
          <div className="file-copy-pane-message" role="status">
            {idleMessage}
          </div>
        )}
        {failure?.fillsPane === true && (
          <div className="file-copy-pane-message" role="alert">
            <ErrorSurface
              kind="operational"
              error={failure.error}
              context={failureContext(failure)}
            />
          </div>
        )}
        {missingTool !== null && (
          <div className="file-copy-pane-message" role="status">
            This container is missing a command required for browsing: {missingTool}
          </div>
        )}
        {showsRows(pane) && (
          <GridTable<BrowserEntry>
            embedded
            className="file-copy-table"
            data={rows}
            columns={columns}
            keyExtractor={rowKey}
            sortConfig={sortConfig}
            onSort={handleSort}
            isRowSelected={isSelected}
            getRowClassName={rowClassName}
            onRowPointerClick={selectByClick}
            onRowClick={activateRow}
            onRowSelectionClear={onClearSelection}
            emptyMessage="This folder is empty."
          />
        )}
      </div>
      <div className="file-copy-pane-status">
        {statusLine({
          pane,
          loadingFolder,
          shown: entries.length,
          hidden: allEntries.length - entries.length,
          selected: selectedNames.size,
        })}
      </div>
    </section>
  );
}
