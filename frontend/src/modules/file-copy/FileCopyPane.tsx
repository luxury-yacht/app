/**
 * frontend/src/modules/file-copy/FileCopyPane.tsx
 *
 * One side of the Copy Files browser: a path bar over a table of the folder's
 * entries. A pointer click selects a row; a folder's name opens it.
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
import { useCallback, useEffect, useMemo, useState } from 'react';
import { useTableSort } from '@/hooks/useTableSort';
import { type BrowserEntry, formatFileSize, formatModified } from './fileCopyModel';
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
  selectedName: string | null;
  /** The entry a copy just put here, marked until the next selection. */
  arrivedName: string | null;
  /** Lists hidden entries too; otherwise they are left out and only counted. */
  showHidden: boolean;
  /** Outlines the pane whose selection the copy button acts on. */
  active: boolean;
  /** Set while a copy runs, when nothing here may change. */
  disabled: boolean;
  onSelect: (entry: BrowserEntry) => void;
  onClearSelection: () => void;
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

// A file shows its size; anything else says what it is instead.
const sizeLabel = (entry: BrowserEntry): string | undefined => {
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

// A link may point at a folder, so its name opens it like one.
const opensAsFolder = (entry: BrowserEntry): boolean =>
  entry.kind === KindDirectory || entry.kind === KindSymlink;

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
  selectedName: string | null;
}

const statusLine = ({ pane, shown, hidden, selectedName }: StatusLineInput): string => {
  const listing = pane.listing;
  if (!listing) {
    return pane.status === 'loading' ? 'Loading…' : '';
  }
  const count = `${shown} ${shown === 1 ? 'item' : 'items'}`;
  const parts = [listing.truncated ? `First ${count}` : count];
  if (hidden > 0) {
    parts.push(`${hidden} hidden`);
  }
  if (selectedName) {
    parts.push('1 selected');
  }
  if (!listing.detailsAvailable) {
    parts.push('sizes and dates unavailable');
  }
  return parts.join(' · ');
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
  selectedName,
  arrivedName,
  showHidden,
  active,
  disabled,
  onSelect,
  onClearSelection,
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
  const entries = useMemo(
    () => (showHidden ? allEntries : allEntries.filter((entry) => !entry.hidden)),
    [allEntries, showHidden]
  );
  const { sortedData, sortConfig, handleSort } = useTableSort(entries, 'name', 'asc', { columns });

  const rowKey = useCallback(
    (entry: BrowserEntry) => `${rowScope}:${pane.listing?.path ?? ''}/${entry.name}`,
    [rowScope, pane.listing?.path]
  );
  // Enter opens a folder and selects anything else; a pointer click only selects.
  const activateRow = useCallback(
    (entry: BrowserEntry) => (entry.kind === KindDirectory ? openEntry(entry) : onSelect(entry)),
    [openEntry, onSelect]
  );
  const isSelected = useCallback(
    (entry: BrowserEntry) => entry.name === selectedName,
    [selectedName]
  );
  const rowClassName = useCallback(
    (entry: BrowserEntry) => (entry.name === arrivedName ? 'file-copy-row--arrived' : undefined),
    [arrivedName]
  );

  const submitPath = (event: React.KeyboardEvent<HTMLInputElement>) => {
    if (event.key === 'Enter' && draftPath.trim() !== '') {
      event.preventDefault();
      navigate(resolveTypedPath(draftPath));
    }
  };

  const idle = pane.status === 'idle';
  // Nothing may change while a copy runs, and an idle pane has no folder to move around in.
  const locked = disabled || idle;
  const parent = pane.listing?.parent ?? null;
  const missingTool = pane.listing?.missingTool ?? null;

  return (
    <section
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
            onRowPointerClick={disabled ? undefined : onSelect}
            onRowClick={disabled ? undefined : activateRow}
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
          selectedName,
        })}
      </div>
    </section>
  );
}
