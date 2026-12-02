/**
 * frontend/src/modules/file-copy/FileCopyPane.tsx
 *
 * One side of the Copy Files browser: a path bar over a table of the folder's
 * entries. A pointer click selects a row, with Command/Ctrl and Shift adding
 * to the selection as in a file browser; a folder's name opens it.
 */

import { filetransfer } from '@core/backend-api/models';
import { ErrorSurface } from '@shared/components/errors/ErrorSurface';
import {
  ChevronUpIcon,
  FileIcon,
  FolderIcon,
  RefreshIcon,
  SymlinkIcon,
} from '@shared/components/icons/SharedIcons';
import * as cf from '@shared/components/tables/columnFactories';
import GridTable, { type GridColumnDefinition } from '@shared/components/tables/GridTable';
import type React from 'react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useTableSort } from '@/hooks/useTableSort';
import {
  type BrowserEntry,
  copiedKind,
  formatFileSize,
  formatModified,
  listedEntries,
  nextSelection,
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

// Folders sort ahead of everything else, then by name.
const nameSortValue = (entry: BrowserEntry): string =>
  `${entry.kind === KindDirectory ? 0 : 1}${entry.name.toLowerCase()}`;

// A folder opens, and so does a link that points to one.
const opensAsFolder = (entry: BrowserEntry): boolean => copiedKind(entry) === KindDirectory;

// Long names are cut at this width so size and date stay in view; the full
// name is the cell's tooltip, and the column can still be dragged wider.
const NAME_COLUMN_MAX_WIDTH = 200;

const entryName = (entry: BrowserEntry): string => entry.name;

const ENTRY_ICON_SIZE = 14;

// What each row's leading icon shows; anything else reads as a file.
const ENTRY_ICONS: Partial<Record<BrowserEntry['kind'], typeof FileIcon>> = {
  [KindDirectory]: FolderIcon,
  [KindSymlink]: SymlinkIcon,
};

// The name column: the shared text column (sort, tooltip, folder link) behind
// an icon for the entry's kind.
const buildNameColumn = (
  onOpen: (entry: BrowserEntry) => void
): GridColumnDefinition<BrowserEntry> => {
  const base = cf.createTextColumn<BrowserEntry>('name', 'Name', entryName, {
    onClick: onOpen,
    isInteractive: opensAsFolder,
    // Opening a folder is not selecting it.
    allowRowClick: false,
    sortValue: nameSortValue,
    getTitle: entryName,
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
  onOpen: (entry: BrowserEntry) => void
): GridColumnDefinition<BrowserEntry>[] =>
  cf.withColumnSizing(
    [
      buildNameColumn(onOpen),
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
  /** How many entries the pane lists. */
  shown: number;
  /** How many entries it leaves out because they are hidden. */
  hidden: number;
  selected: number;
}

const statusLine = ({ pane, shown, hidden, selected }: StatusLineInput): string => {
  const listing = pane.listing;
  if (!listing) {
    return pane.status === 'loading' ? 'Loading…' : '';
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
  /** The rows in the order the pane shows them. */
  rows: BrowserEntry[];
  selectedNames: ReadonlySet<string>;
  onSelect: (entries: readonly BrowserEntry[]) => void;
  openEntry: (entry: BrowserEntry) => void;
  /** Set while a copy runs, when the selection may not change. */
  locked: boolean;
}

/** How clicks and keys change a pane's selection; nothing does while it is locked. */
const usePaneSelection = ({
  rows,
  selectedNames,
  onSelect,
  openEntry,
  locked,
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
    [onSelect, selectedNames, rows]
  );
  // Enter opens a folder and selects anything else; a pointer click only selects.
  const activateRow = useCallback(
    (entry: BrowserEntry) => (opensAsFolder(entry) ? openEntry(entry) : selectOne(entry)),
    [openEntry, selectOne]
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
  const openEntry = useCallback(
    (entry: BrowserEntry) => navigate(childPath(entry.name)),
    [navigate, childPath]
  );
  const columns = useMemo(() => buildColumns(openEntry), [openEntry]);
  const allEntries = pane.listing?.entries ?? NO_ENTRIES;
  const entries = useMemo(() => listedEntries(allEntries, showHidden), [allEntries, showHidden]);
  const { sortedData, sortConfig, handleSort } = useTableSort(entries, 'name', 'asc', { columns });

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
  const idle = pane.status === 'idle';
  // Nothing may change while a copy runs, and an idle pane has no folder to move around in.
  const locked = disabled || idle;
  const parent = pane.listing?.parent ?? null;
  const missingTool = pane.listing?.missingTool ?? null;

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
        <button
          type="button"
          className="file-copy-icon-button"
          aria-label="Parent folder"
          title="Parent folder"
          disabled={locked || parent === null}
          onClick={() => parent !== null && navigate(parent)}
        >
          <ChevronUpIcon width={14} height={14} />
        </button>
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
          disabled={locked}
          onClick={pane.refresh}
        >
          <RefreshIcon width={14} height={14} />
        </button>
      </div>
      <div className="file-copy-pane-body">
        {idle && !!idleMessage && (
          <div className="file-copy-pane-message" role="status">
            {idleMessage}
          </div>
        )}
        {pane.status === 'error' && (
          <div className="file-copy-pane-message" role="alert">
            <ErrorSurface
              kind="operational"
              error={pane.error}
              context={{ action: 'listFolder', source: 'FileCopyModal', path: pane.path }}
            />
          </div>
        )}
        {pane.status !== 'error' && missingTool !== null && (
          <div className="file-copy-pane-message" role="status">
            This container can’t be browsed: it has no <code>{missingTool}</code>. Choose another
            container.
          </div>
        )}
        {pane.status !== 'error' && missingTool === null && pane.listing !== null && (
          <GridTable<BrowserEntry>
            embedded
            className="file-copy-table"
            data={sortedData}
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
          shown: entries.length,
          hidden: allEntries.length - entries.length,
          selected: selectedNames.size,
        })}
      </div>
    </section>
  );
}
