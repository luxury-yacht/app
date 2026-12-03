/**
 * frontend/src/modules/file-copy/FileCopyModal.test.tsx
 *
 * The Copy Files browser inside the real app shell. Only the backend boundary
 * is faked (test-utils/appState): the directory listings, the copy commands,
 * and the progress events the backend sends.
 */

import type { backend, filetransfer } from '@core/backend-api/models';
import { act } from 'react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { installAppStateHarness, type MountedApp } from '@/test-utils/appState/harness';
import { requireValue } from '@/test-utils/requireValue';
import FileCopyModal from './FileCopyModal';
import type { FileCopyTarget } from './fileCopyModel';

const app = installAppStateHarness();

const entry = (
  name: string,
  kind: 'directory' | 'file' | 'symlink',
  size = 0
): filetransfer.Entry =>
  ({
    name,
    kind,
    size,
    modifiedUnix: 1_700_000_000,
    hasDetails: true,
    hidden: false,
  }) as filetransfer.Entry;

// A link the backend followed to a file or a folder.
const linkTo = (name: string, target: 'directory' | 'file', size = 0): filetransfer.Entry =>
  ({ ...entry(name, 'symlink', size), linkTo: target }) as filetransfer.Entry;

// An entry the backend marks hidden: a dot-name, or one the OS flags.
const hiddenEntry = (name: string, kind: 'directory' | 'file' = 'file'): filetransfer.Entry => ({
  ...entry(name, kind, 1),
  hidden: true,
});

const LOCAL_DOWNLOADS = {
  path: '/Users/me/Downloads',
  parent: '/Users/me',
  home: '/Users/me',
  entries: [entry('incident', 'directory'), entry('notes.md', 'file', 5)],
};

// The default folder for an empty path or its own path; any other path is an
// empty folder inside it.
const localListing = (path: string) =>
  path === '' || path === LOCAL_DOWNLOADS.path
    ? LOCAL_DOWNLOADS
    : { ...LOCAL_DOWNLOADS, path, parent: LOCAL_DOWNLOADS.path, entries: [] };

const REMOTE: Record<string, filetransfer.Entry[]> = {
  '/': [entry('var', 'directory'), entry('heap.hprof', 'file', 2048), entry('current', 'symlink')],
  '/var': [entry('app.log', 'file', 10)],
};

// A container folder as the backend lists it. An empty path asks for the
// container's working directory, which for this pod is the root.
const remoteListing = (requested: string, listed?: filetransfer.Entry[]) => {
  const path = requested || '/';
  return {
    path,
    parent: path === '/' ? '' : '/',
    entries: listed ?? REMOTE[path] ?? [],
    truncated: false,
    detailsAvailable: true,
  };
};

const transferEvent = (
  status: string,
  overrides: Partial<backend.FileTransferProgressEvent> = {}
): backend.FileTransferProgressEvent =>
  ({
    // Filled in with the id of the copy the dialog last asked for.
    id: '',
    clusterId: 'unset',
    status,
    bytesCopied: 0,
    totalBytes: 0,
    ...overrides,
  }) as backend.FileTransferProgressEvent;

describe('FileCopyModal', () => {
  let view: MountedApp;
  let target: FileCopyTarget;
  const onClose = vi.fn();

  const dialog = () =>
    requireValue(document.querySelector<HTMLElement>('[role="dialog"]'), 'Copy Files dialog');
  const pane = (name: 'This Computer' | 'Container') =>
    requireValue(
      dialog().querySelector<HTMLElement>(`section[aria-label="${name}"]`),
      `${name} pane`
    );
  const entryName = (tableRow: HTMLElement) =>
    tableRow.querySelector('[data-column="name"]')?.textContent?.trim() ?? '';
  // Every row the pane shows, the parent-folder row ("..") included.
  const shownRows = (name: 'This Computer' | 'Container') => [
    ...pane(name).querySelectorAll<HTMLElement>('.gridtable-row[data-row-key]'),
  ];
  // The rows of the folder's own entries.
  const tableRows = (name: 'This Computer' | 'Container') =>
    shownRows(name).filter((candidate) => entryName(candidate) !== '..');
  const parentRow = (name: 'This Computer' | 'Container') =>
    requireValue(
      shownRows(name).find((candidate) => entryName(candidate) === '..'),
      `${name} parent-folder row`
    );
  // Entry names in the order the pane shows them.
  const rows = (name: 'This Computer' | 'Container') => tableRows(name).map(entryName);
  const row = (name: 'This Computer' | 'Container', wanted: string) =>
    requireValue(
      tableRows(name).find((candidate) => entryName(candidate) === wanted),
      `${wanted} row`
    );
  const button = (label: string, within: HTMLElement = dialog()) =>
    [...within.querySelectorAll<HTMLButtonElement>('button')].find(
      (candidate) =>
        candidate.textContent?.trim() === label || candidate.getAttribute('aria-label') === label
    );
  const click = async (element: Element, keys: MouseEventInit = {}) => {
    await act(async () => {
      element.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true, ...keys }));
    });
    await app.settle();
  };
  // Selecting is a pointer click on a cell that holds no control of its own;
  // `keys` holds the modifier keys held down for it.
  const select = (name: 'This Computer' | 'Container', wanted: string, keys: MouseEventInit = {}) =>
    click(
      requireValue(row(name, wanted).querySelector('[data-column="size"]'), `${wanted} size`),
      keys
    );
  // A double-click as the browser delivers it: two clicks, then the double-click.
  const doubleClick = async (element: Element, keys: MouseEventInit = {}) => {
    await click(element, keys);
    await click(element, keys);
    await act(async () => {
      element.dispatchEvent(
        new MouseEvent('dblclick', { bubbles: true, cancelable: true, ...keys })
      );
    });
    await app.settle();
  };
  const sizeCell = (tableRow: HTMLElement) =>
    requireValue(tableRow.querySelector('[data-column="size"]'), 'size cell');
  // The names of the selected rows, in the order the pane shows them.
  const selected = (name: 'This Computer' | 'Container') =>
    shownRows(name)
      .filter((candidate) => candidate.dataset.rowSelected === 'true')
      .map(entryName);
  // A key pressed with the keyboard on `element`.
  const pressKeyOn = async (element: HTMLElement, key: KeyboardEventInit) => {
    const event = new KeyboardEvent('keydown', { bubbles: true, cancelable: true, ...key });
    await act(async () => {
      element.dispatchEvent(event);
    });
    await app.settle();
    return event;
  };
  const pressSelectAllOn = (element: HTMLElement) =>
    pressKeyOn(element, { key: 'a', ctrlKey: true });
  const pressSelectAll = (name: 'This Computer' | 'Container') =>
    pressSelectAllOn(
      requireValue(pane(name).querySelector<HTMLElement>('table[tabindex="0"]'), `${name} table`)
    );
  // A press on a part of the pane that takes no focus, which leaves the
  // keyboard on the dialog itself.
  const pointInto = async (name: 'This Computer' | 'Container') => {
    await act(async () => {
      requireValue(
        pane(name).querySelector('.file-copy-pane-status'),
        `${name} status line`
      ).dispatchEvent(new MouseEvent('pointerdown', { bubbles: true }));
    });
  };
  // The id the dialog gave the copy it last asked for.
  const copyId = () => {
    const calls = app.backend.calls('StartFileTransfer');
    return requireValue(calls[calls.length - 1]?.[0].id, 'the id of the last copy');
  };
  const emit = async (event: backend.FileTransferProgressEvent) => {
    await act(async () => {
      app.events.emit('file-transfer:progress', {
        ...event,
        id: event.id || copyId(),
        clusterId: target.clusterId,
      });
    });
    await app.settle();
  };
  // Every container a listing was asked of, once each.
  const listedContainers = () => [
    ...new Set(app.backend.calls('ListContainerDirectory').map(([request]) => request.container)),
  ];
  // The request of the most recent container listing.
  const lastListing = () => {
    const calls = app.backend.calls('ListContainerDirectory');
    return calls[calls.length - 1]?.[0];
  };
  // The pod's containers: an init container, which never counts, plus these.
  const answerContainers = (...names: string[]) => {
    app.backend.answer('GetPodContainers', () => [
      { name: 'init-db', isInit: true, isEphemeral: false },
      ...names.map((name) => ({ name, isInit: false, isEphemeral: false })),
    ]);
  };
  const chooseContainer = async (name: string) => {
    await click(
      requireValue(pane('Container').querySelector('.dropdown-trigger'), 'container picker')
    );
    await click(
      requireValue(
        [...document.querySelectorAll('.dropdown-option')].find(
          (option) => option.textContent?.trim() === name
        ),
        `${name} option`
      )
    );
  };
  // The backend's answer for a copy that started.
  const started = (request: backend.FileTransferRequest): backend.FileTransferStart => ({
    transfer: {
      id: request.id,
      clusterId: request.target.clusterId,
      direction: request.direction,
      totalBytes: 0,
    },
    existing: [],
    canceled: false,
  });
  // The destination holds names the listing does not show. The backend's first
  // answer says so and copies nothing; after that it starts the copy.
  const answerExistingOnce = (...existing: string[]) => {
    let answered = false;
    app.backend.answer('StartFileTransfer', (request) => {
      if (answered) {
        return started(request);
      }
      answered = true;
      return { transfer: null, existing, canceled: false };
    });
  };
  const open = async (overrides: Partial<FileCopyTarget> = {}) => {
    await view.show(<FileCopyModal target={{ ...target, ...overrides }} onClose={onClose} />);
    await app.settle();
  };

  beforeEach(async () => {
    onClose.mockReset();
    const dev = app.cluster({ name: 'dev', context: 'alpha' });
    app.namespaces(dev, ['default']);
    target = {
      clusterId: dev.clusterId,
      clusterName: 'dev',
      group: '',
      version: 'v1',
      kind: 'Pod',
      namespace: 'default',
      name: 'checkout-api',
    };
    answerContainers('main');
    app.backend.answer('ListLocalDirectory', localListing);
    app.backend.answer('ListContainerDirectory', (request) => remoteListing(request.path));
    app.backend.answer('StartFileTransfer', started);
    app.backend.answer('CancelFileTransfer', () => undefined);
    view = await app.render(null);
  });

  it('lists the default local folder and the pod’s only container, scoped to the pod', async () => {
    await open();

    expect(rows('This Computer')).toEqual(['incident', 'notes.md']);
    expect(rows('Container')).toEqual(['var', 'current', 'heap.hprof']);
    // An empty path asks the backend for its default folder.
    expect(new Set(app.backend.calls('ListLocalDirectory').flat())).toEqual(new Set(['']));
    // An init container cannot be exec'd into, so this pod has one container to open.
    expect(lastListing()).toEqual({
      target: {
        clusterId: target.clusterId,
        group: '',
        version: 'v1',
        kind: 'Pod',
        namespace: 'default',
        name: 'checkout-api',
      },
      container: 'main',
      // An empty path asks the backend for the container's working directory.
      path: '',
    });
    expect(listedContainers()).toEqual(['main']);
    expect(button('Download')?.disabled).toBe(true);
  });

  it('opens the container pane in the container’s working directory', async () => {
    app.backend.answer('ListContainerDirectory', (request) =>
      request.path === ''
        ? { ...remoteListing('/srv/app', [entry('server.jar', 'file', 4096)]), parent: '/srv' }
        : remoteListing(request.path)
    );
    await open();

    expect(
      requireValue(
        pane('Container').querySelector<HTMLInputElement>('input[aria-label="Container folder"]'),
        'Container folder input'
      ).value
    ).toBe('/srv/app');
    expect(rows('Container')).toEqual(['server.jar']);

    // A copy reads from the folder that opened, not the root.
    await select('Container', 'server.jar');
    await click(requireValue(button('Download'), 'Download button'));
    expect(app.backend.calls('StartFileTransfer')[0]?.[0]).toMatchObject({
      remotePath: '/srv/app',
      names: ['server.jar'],
    });
  });

  it('downloads the selected container file into the local folder', async () => {
    await open();
    await select('Container', 'heap.hprof');
    expect(row('Container', 'heap.hprof').dataset.rowSelected).toBe('true');

    await click(requireValue(button('Download'), 'Download button'));

    expect(app.backend.calls('StartFileTransfer')).toEqual([
      [
        {
          id: expect.any(String),
          target: expect.objectContaining({ clusterId: target.clusterId, name: 'checkout-api' }),
          container: 'main',
          direction: 'download',
          remotePath: '/',
          localPath: '/Users/me/Downloads',
          names: ['heap.hprof'],
          replace: [],
        },
      ],
    ]);
  });

  it('uploads the selected local file, and a selection on one side replaces the other', async () => {
    await open();
    await select('Container', 'heap.hprof');
    await select('This Computer', 'notes.md');

    expect(row('Container', 'heap.hprof').dataset.rowSelected).not.toBe('true');
    expect(button('Download')).toBeUndefined();
    await click(requireValue(button('Upload'), 'Upload button'));

    expect(app.backend.calls('StartFileTransfer')).toEqual([
      [
        expect.objectContaining({
          container: 'main',
          direction: 'upload',
          remotePath: '/',
          localPath: '/Users/me/Downloads',
          names: ['notes.md'],
        }),
      ],
    ]);
  });

  it('opens a folder from its name without selecting or copying it', async () => {
    await open();
    await click(requireValue(button('var', pane('Container')), 'var folder link'));

    expect(rows('Container')).toEqual(['app.log']);
    expect(lastListing()).toMatchObject({ container: 'main', path: '/var' });
    expect(button('Download')?.disabled).toBe(true);
    expect(app.backend.calls('StartFileTransfer')).toEqual([]);
  });

  it('asks before replacing an entry of the same name', async () => {
    app.backend.answer('ListLocalDirectory', () => ({
      ...LOCAL_DOWNLOADS,
      entries: [entry('heap.hprof', 'file', 1)],
    }));
    await open();
    await select('Container', 'heap.hprof');
    await click(requireValue(button('Download'), 'Download button'));

    expect(app.backend.calls('StartFileTransfer')).toEqual([]);
    await click(requireValue(button('Replace'), 'Replace button'));

    expect(app.backend.calls('StartFileTransfer')).toEqual([
      [expect.objectContaining({ direction: 'download', replace: ['heap.hprof'] })],
    ]);
  });

  it('merges a matching folder only after the user approves that name', async () => {
    app.backend.answer('ListLocalDirectory', () => ({
      ...LOCAL_DOWNLOADS,
      entries: [entry('var', 'directory')],
    }));
    await open();
    await select('Container', 'var');
    await click(requireValue(button('Download'), 'Download button'));

    expect(app.backend.calls('StartFileTransfer')).toEqual([]);
    await click(requireValue(button('Merge'), 'Merge button'));
    expect(app.backend.calls('StartFileTransfer')).toEqual([
      [expect.objectContaining({ names: ['var'], replace: ['var'] })],
    ]);
  });

  it('requires explicit overwrite approval when an upload cannot be protected', async () => {
    app.backend.answer('StartFileTransfer', () => ({
      transfer: null,
      existing: [],
      unverified: ['notes.md'],
      canceled: false,
    }));
    await open();
    await select('This Computer', 'notes.md');
    await click(requireValue(button('Upload'), 'Upload button'));

    expect(app.backend.calls('StartFileTransfer')).toEqual([
      [expect.objectContaining({ names: ['notes.md'], replace: [] })],
    ]);
    await click(requireValue(button('Allow Overwrites'), 'Allow Overwrites button'));
    expect(app.backend.calls('StartFileTransfer')[1]?.[0]).toMatchObject({
      names: ['notes.md'],
      replace: ['notes.md'],
    });
  });

  it('adds rows with the toggle key and copies them in one transfer', async () => {
    await open();
    await select('Container', 'heap.hprof');
    await select('Container', 'var', { metaKey: true });

    expect(selected('Container')).toEqual(['var', 'heap.hprof']);
    await click(requireValue(button('Download'), 'Download button'));

    expect(app.backend.calls('StartFileTransfer')).toEqual([
      [
        expect.objectContaining({
          direction: 'download',
          remotePath: '/',
          localPath: '/Users/me/Downloads',
          names: ['var', 'heap.hprof'],
          replace: [],
        }),
      ],
    ]);
  });

  it('takes a row back out with the toggle key, and a plain click starts over', async () => {
    await open();
    await select('Container', 'heap.hprof');
    await select('Container', 'var', { ctrlKey: true });
    await select('Container', 'heap.hprof', { ctrlKey: true });
    expect(selected('Container')).toEqual(['var']);

    await select('Container', 'current', { ctrlKey: true });
    await select('Container', 'heap.hprof');
    expect(selected('Container')).toEqual(['heap.hprof']);
  });

  it('selects the rows between two clicks with Shift and copies all but a link', async () => {
    await open();
    await select('Container', 'var');
    await select('Container', 'heap.hprof', { shiftKey: true });

    expect(selected('Container')).toEqual(['var', 'current', 'heap.hprof']);
    await click(requireValue(button('Download'), 'Download button'));

    expect(app.backend.calls('StartFileTransfer')).toEqual([
      [expect.objectContaining({ direction: 'download', names: ['var', 'heap.hprof'] })],
    ]);
  });

  it('selects every listed row of the pane that has the keyboard with the select-all key', async () => {
    answerWithHiddenEntries();
    await open();
    await select('Container', 'heap.hprof');
    await select('This Computer', 'notes.md');

    await pressSelectAll('This Computer');

    expect(selected('This Computer')).toEqual(['incident', 'notes.md']);
    expect(selected('Container')).toEqual([]);
    await click(requireValue(button('Upload'), 'Upload button'));
    // A hidden entry that is not listed is not selected, so it is not copied.
    expect(app.backend.calls('StartFileTransfer')).toEqual([
      [
        expect.objectContaining({
          direction: 'upload',
          remotePath: '/',
          localPath: '/Users/me/Downloads',
          names: ['incident', 'notes.md'],
        }),
      ],
    ]);
  });

  it('selects every row of the pane last clicked into, with no row selected first', async () => {
    await open();
    await pointInto('Container');

    const event = await pressSelectAllOn(dialog());

    expect(selected('Container')).toEqual(['var', 'current', 'heap.hprof']);
    expect(selected('This Computer')).toEqual([]);
    expect(event.defaultPrevented).toBe(true);
  });

  it('keeps the select-all key from selecting the dialog’s text before a pane is used', async () => {
    await open();

    const event = await pressSelectAllOn(dialog());

    expect(event.defaultPrevented).toBe(true);
    expect(selected('This Computer')).toEqual([]);
    expect(selected('Container')).toEqual([]);
  });

  it('leaves the select-all key to a path field', async () => {
    await open();
    await pointInto('This Computer');

    const event = await pressSelectAllOn(localFolderInput());

    expect(event.defaultPrevented).toBe(false);
    expect(selected('This Computer')).toEqual([]);
  });

  it.each([
    ['Backspace', { key: 'Backspace' }],
    ['Command+Up', { key: 'ArrowUp', metaKey: true }],
  ])('opens the parent folder of the pane last clicked into with %s', async (_name, key) => {
    await open();
    await pointInto('This Computer');
    const containerListings = app.backend.calls('ListContainerDirectory').length;

    const event = await pressKeyOn(dialog(), key);

    expect(localFolderInput().value).toBe('~');
    const requests = localRequests();
    expect(requests[requests.length - 1]).toBe('/Users/me');
    expect(app.backend.calls('ListContainerDirectory')).toHaveLength(containerListings);
    expect(event.defaultPrevented).toBe(true);
  });

  it('goes up from a container folder with the keyboard in its table', async () => {
    await open();
    await click(requireValue(button('var', pane('Container')), 'var folder link'));
    expect(lastListing()).toMatchObject({ path: '/var' });

    await pressKeyOn(
      requireValue(
        pane('Container').querySelector<HTMLElement>('table[tabindex="0"]'),
        'Container table'
      ),
      { key: 'Backspace' }
    );

    expect(lastListing()).toMatchObject({ path: '/' });
    expect(rows('Container')).toEqual(['var', 'current', 'heap.hprof']);
  });

  it('leaves Backspace to a path field', async () => {
    await open();
    await pointInto('This Computer');
    const before = localRequests().length;

    const event = await pressKeyOn(localFolderInput(), { key: 'Backspace' });

    expect(event.defaultPrevented).toBe(false);
    expect(localRequests()).toHaveLength(before);
  });

  it('changes nothing in a pane from the keyboard while a copy runs', async () => {
    await open();
    await select('This Computer', 'notes.md');
    await click(requireValue(button('Upload'), 'Upload button'));
    expect(button('Cancel Copy')).toBeDefined();
    const before = localRequests().length;

    await pressKeyOn(dialog(), { key: 'Backspace' });
    await pressKeyOn(dialog(), { key: 'r', metaKey: true });
    // The focused row is the parent folder, which this key would open.
    const table = requireValue(
      pane('This Computer').querySelector<HTMLElement>('table[tabindex="0"]'),
      'This Computer table'
    );
    await act(async () => {
      table.focus();
    });
    await pressKeyOn(table, { key: 'Home' });
    expect(parentRow('This Computer').dataset.rowFocused).toBe('true');
    await pressKeyOn(table, { key: 'ArrowDown', metaKey: true });

    expect(localRequests()).toHaveLength(before);
    expect(localFolderInput().value).toBe('~/Downloads');
  });

  it('lists the parent folder first under any sort, and not at a root', async () => {
    await open();

    expect(shownRows('This Computer').map(entryName)).toEqual(['..', 'incident', 'notes.md']);
    // The container pane shows its root, which has no folder above it.
    expect(shownRows('Container').map(entryName)).toEqual(['var', 'current', 'heap.hprof']);

    // Name is sorted ascending; another click turns it around.
    await click(
      requireValue(
        pane('This Computer').querySelector('button[aria-label="Sort by Name"]'),
        'Name sort button'
      )
    );

    expect(shownRows('This Computer').map(entryName)).toEqual(['..', 'notes.md', 'incident']);
  });

  it('opens the parent folder from its row, by name or with Enter', async () => {
    await open();
    await click(requireValue(button('..', pane('This Computer')), 'parent folder link'));
    expect(localFolderInput().value).toBe('~');

    await click(requireValue(button('var', pane('Container')), 'var folder link'));
    const table = requireValue(
      pane('Container').querySelector<HTMLElement>('table[tabindex="0"]'),
      'Container table'
    );
    await act(async () => {
      table.focus();
    });
    // Focus starts on the first row, which in /var is the parent folder.
    await pressKeyOn(table, { key: 'Enter' });

    expect(lastListing()).toMatchObject({ path: '/' });
  });

  it('never selects or copies the parent-folder row', async () => {
    await open();
    const parentCell = () =>
      requireValue(
        parentRow('This Computer').querySelector('[data-column="size"]'),
        'parent row size'
      );

    await click(parentCell());
    expect(selected('This Computer')).toEqual([]);

    // A click on it is not a click on an entry: what is selected stays selected.
    await select('This Computer', 'notes.md');
    await click(parentCell());
    expect(selected('This Computer')).toEqual(['notes.md']);
    await click(parentCell(), { shiftKey: true });
    expect(selected('This Computer')).toEqual(['notes.md']);

    await pressSelectAll('This Computer');
    expect(selected('This Computer')).toEqual(['incident', 'notes.md']);
  });

  it('opens no folder from its name while a copy runs', async () => {
    await open();
    await select('This Computer', 'notes.md');
    await click(requireValue(button('Upload'), 'Upload button'));
    expect(button('Cancel Copy')).toBeDefined();

    // The names are still listed, but none of them is a way into a folder.
    expect(shownRows('This Computer').map(entryName)).toEqual(['..', 'incident', 'notes.md']);
    expect(button('..', pane('This Computer'))).toBeUndefined();
    expect(button('incident', pane('This Computer'))).toBeUndefined();
    expect(button('var', pane('Container'))).toBeUndefined();
  });

  it('opens the focused folder with Command+Down, and nothing for a file', async () => {
    await open();
    const table = requireValue(
      pane('Container').querySelector<HTMLElement>('table[tabindex="0"]'),
      'Container table'
    );
    await act(async () => {
      table.focus();
    });
    const listings = () => app.backend.calls('ListContainerDirectory').length;
    const before = listings();

    // Rows: var (a folder), then current (a link that points at nothing).
    await pressKeyOn(table, { key: 'ArrowDown' });
    await pressKeyOn(table, { key: 'ArrowDown', metaKey: true });
    expect(listings()).toBe(before);

    await pressKeyOn(table, { key: 'ArrowUp' });
    const event = await pressKeyOn(table, { key: 'ArrowDown', metaKey: true });

    expect(lastListing()).toMatchObject({ path: '/var' });
    expect(event.defaultPrevented).toBe(true);
  });

  it('opens a folder, or the parent folder, with a double-click on its row', async () => {
    await open();

    await doubleClick(sizeCell(row('Container', 'var')));

    expect(lastListing()).toMatchObject({ path: '/var' });
    expect(rows('Container')).toEqual(['app.log']);
    // The folder that was selected by the clicks is no longer on screen.
    expect(selected('Container')).toEqual([]);

    await doubleClick(sizeCell(parentRow('Container')));

    expect(lastListing()).toMatchObject({ path: '/' });
  });

  it('only selects a file that is double-clicked', async () => {
    await open();
    const before = app.backend.calls('ListContainerDirectory').length;

    await doubleClick(sizeCell(row('Container', 'heap.hprof')));

    expect(app.backend.calls('ListContainerDirectory')).toHaveLength(before);
    expect(selected('Container')).toEqual(['heap.hprof']);
  });

  it('opens nothing on a double-click with a selection key held, or while a copy runs', async () => {
    await open();
    const before = localRequests().length;

    // Command/Ctrl+click twice adds the row and takes it out again.
    await doubleClick(sizeCell(row('This Computer', 'incident')), { metaKey: true });
    expect(localRequests()).toHaveLength(before);

    await select('This Computer', 'notes.md');
    await click(requireValue(button('Upload'), 'Upload button'));
    expect(button('Cancel Copy')).toBeDefined();
    await doubleClick(sizeCell(row('This Computer', 'incident')));

    expect(localRequests()).toHaveLength(before);
  });

  const statusLine = (name: 'This Computer' | 'Container') =>
    pane(name).querySelector('.file-copy-pane-status')?.textContent ?? '';
  const refreshIsBusy = (name: 'This Computer' | 'Container') =>
    requireValue(button('Refresh', pane(name)), `${name} Refresh button`).getAttribute(
      'aria-busy'
    ) === 'true';
  // Longer than the pane waits before it says a folder is loading.
  const waitPastLoadingDelay = async () => {
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 260));
    });
  };

  it('says a folder is loading once it has taken a moment, until it arrives', async () => {
    await open();
    const release = app.backend.hold('ListContainerDirectory');
    await click(requireValue(button('var', pane('Container')), 'var folder link'));

    // A folder that lists at once never shows the indicator.
    expect(statusLine('Container')).not.toContain('Loading');
    expect(refreshIsBusy('Container')).toBe(false);

    await waitPastLoadingDelay();

    expect(statusLine('Container')).toBe('Loading /var…');
    expect(refreshIsBusy('Container')).toBe(true);
    expect(refreshIsBusy('This Computer')).toBe(false);

    await act(async () => {
      release();
    });
    await app.settle();

    expect(rows('Container')).toEqual(['app.log']);
    expect(statusLine('Container')).toBe('1 item');
    expect(refreshIsBusy('Container')).toBe(false);
  });

  it('takes no input on the rows of the folder being left while the next one loads', async () => {
    await open();
    const release = app.backend.hold('ListContainerDirectory');
    await click(requireValue(button('var', pane('Container')), 'var folder link'));
    const listings = app.backend.calls('ListContainerDirectory').length;

    // The rows on screen are still the root's.
    expect(rows('Container')).toEqual(['var', 'current', 'heap.hprof']);
    await select('Container', 'heap.hprof');
    expect(selected('Container')).toEqual([]);
    await pressSelectAll('Container');
    expect(selected('Container')).toEqual([]);
    await doubleClick(sizeCell(row('Container', 'var')));
    await click(requireValue(button('var', pane('Container')), 'var folder link'));
    await pressKeyOn(dialog(), { key: 'Backspace' });
    // Enter on the second row, a link that points at nothing, would select it.
    const table = requireValue(
      pane('Container').querySelector<HTMLElement>('table[tabindex="0"]'),
      'Container table'
    );
    await act(async () => {
      table.focus();
    });
    await pressKeyOn(table, { key: 'Home' });
    await pressKeyOn(table, { key: 'ArrowDown' });
    await pressKeyOn(table, { key: 'Enter' });
    expect(app.backend.calls('ListContainerDirectory')).toHaveLength(listings);
    expect(selected('Container')).toEqual([]);

    await act(async () => {
      release();
    });
    await app.settle();

    // The new folder takes input again.
    expect(lastListing()).toMatchObject({ path: '/var' });
    await select('Container', 'app.log');
    expect(selected('Container')).toEqual(['app.log']);
  });

  it('refreshes the pane last clicked into with Command+R, and nothing behind the dialog', async () => {
    await open();
    await pointInto('This Computer');
    const local = localRequests().length;
    const container = app.backend.calls('ListContainerDirectory').length;
    // The app's own shortcuts, which refresh the view behind the dialog on this key.
    const reachedApp = vi.fn();
    document.addEventListener('keydown', reachedApp);

    const event = await pressKeyOn(dialog(), { key: 'r', metaKey: true });
    document.removeEventListener('keydown', reachedApp);

    expect(localRequests().slice(local)).toEqual(['/Users/me/Downloads']);
    expect(app.backend.calls('ListContainerDirectory')).toHaveLength(container);
    expect(event.defaultPrevented).toBe(true);
    expect(reachedApp).not.toHaveBeenCalled();
  });

  it('refreshes both panes with Command+R before either is used', async () => {
    await open();
    const local = localRequests().length;
    const container = app.backend.calls('ListContainerDirectory').length;

    await pressKeyOn(dialog(), { key: 'r', ctrlKey: true });

    expect(localRequests()).toHaveLength(local + 1);
    expect(app.backend.calls('ListContainerDirectory')).toHaveLength(container + 1);
  });

  it('shows and hides hidden files with Command+Shift+period', async () => {
    answerWithHiddenEntries();
    await open();
    const hiddenFilesKey = { key: '>', code: 'Period', metaKey: true, shiftKey: true };

    await pressKeyOn(dialog(), hiddenFilesKey);

    expect(hiddenSwitch().checked).toBe(true);
    expect(rows('This Computer')).toContain('.env');
    expect(rows('Container')).toContain('.bashrc');

    await pressKeyOn(dialog(), hiddenFilesKey);

    expect(hiddenSwitch().checked).toBe(false);
    expect(rows('This Computer')).not.toContain('.env');
  });

  it('asks once before replacing when some of several entries already exist', async () => {
    app.backend.answer('ListLocalDirectory', () => ({
      ...LOCAL_DOWNLOADS,
      entries: [entry('heap.hprof', 'file', 1)],
    }));
    await open();
    await select('Container', 'var');
    await select('Container', 'heap.hprof', { metaKey: true });
    await click(requireValue(button('Download'), 'Download button'));

    expect(app.backend.calls('StartFileTransfer')).toEqual([]);
    await click(requireValue(button('Replace'), 'Replace button'));

    expect(app.backend.calls('StartFileTransfer')).toEqual([
      // Agreeing to replace one entry is not agreeing to replace the other.
      [expect.objectContaining({ names: ['var', 'heap.hprof'], replace: ['heap.hprof'] })],
    ]);
  });

  // The backend asks the destination itself, so it can know of a name the
  // listing does not show: one that appeared since, one past the end of a long
  // listing, or one this computer's disk treats as the same name. Without the
  // question that name could never be copied over.
  it('asks before replacing a name that only the backend knows is there', async () => {
    answerExistingOnce('heap.hprof');
    await open();
    await select('Container', 'heap.hprof');
    await click(requireValue(button('Download'), 'Download button'));

    expect(app.backend.calls('StartFileTransfer')).toEqual([
      [expect.objectContaining({ names: ['heap.hprof'], replace: [] })],
    ]);
    // Nothing is running, and nothing failed: the dialog is asking.
    expect(button('Cancel Copy')).toBeUndefined();
    expect(dialog().querySelector('[role="alert"]')).toBeNull();
    await click(requireValue(button('Replace'), 'Replace button'));

    expect(app.backend.calls('StartFileTransfer')[1]?.[0]).toMatchObject({
      names: ['heap.hprof'],
      replace: ['heap.hprof'],
    });
    expect(button('Cancel Copy')).toBeDefined();
  });

  it('asks again about a name the backend adds to those already agreed', async () => {
    app.backend.answer('ListLocalDirectory', () => ({
      ...LOCAL_DOWNLOADS,
      entries: [entry('heap.hprof', 'file', 1)],
    }));
    answerExistingOnce('var');
    await open();
    await select('Container', 'var');
    await select('Container', 'heap.hprof', { metaKey: true });
    await click(requireValue(button('Download'), 'Download button'));
    await click(requireValue(button('Replace'), 'Replace button'));

    // The first agreement covered only the name the listing showed.
    expect(app.backend.calls('StartFileTransfer')).toEqual([
      [expect.objectContaining({ replace: ['heap.hprof'] })],
    ]);
    await click(requireValue(button('Merge and Replace'), 'Merge and Replace button'));

    expect(app.backend.calls('StartFileTransfer')[1]?.[0]).toMatchObject({
      names: ['var', 'heap.hprof'],
      replace: ['var', 'heap.hprof'],
    });
  });

  it('copies nothing when the existing entry is kept, and asks again without another check', async () => {
    answerExistingOnce('heap.hprof');
    await open();
    await select('Container', 'heap.hprof');
    await click(requireValue(button('Download'), 'Download button'));
    await click(requireValue(button('Keep Existing'), 'Keep Existing button'));

    expect(button('Replace')).toBeUndefined();
    await click(requireValue(button('Download'), 'Download button'));

    expect(button('Replace')).toBeDefined();
    expect(app.backend.calls('StartFileTransfer')).toHaveLength(1);
  });

  it('does not carry what one destination folder holds over to another', async () => {
    answerExistingOnce('heap.hprof');
    await open();
    await select('Container', 'heap.hprof');
    await click(requireValue(button('Download'), 'Download button'));
    await click(requireValue(button('Keep Existing'), 'Keep Existing button'));
    await click(requireValue(button('incident', pane('This Computer')), 'incident folder link'));

    await click(requireValue(button('Download'), 'Download button'));

    expect(button('Replace')).toBeUndefined();
    expect(app.backend.calls('StartFileTransfer')[1]?.[0]).toMatchObject({
      localPath: '/Users/me/Downloads/incident',
      replace: [],
    });
  });

  it('does not carry what one container holds over to another', async () => {
    answerContainers('main', 'sidecar');
    answerExistingOnce('notes.md');
    await open({ container: 'main' });
    await select('This Computer', 'notes.md');
    await click(requireValue(button('Upload'), 'Upload button'));
    await click(requireValue(button('Keep Existing'), 'Keep Existing button'));
    await chooseContainer('sidecar');

    await click(requireValue(button('Upload'), 'Upload button'));

    // The other container was never asked, so nothing is taken as agreed.
    expect(button('Replace')).toBeUndefined();
    expect(app.backend.calls('StartFileTransfer')[1]?.[0]).toMatchObject({
      container: 'sidecar',
      replace: [],
    });
  });

  // The question is about one copy. Once the selection or either folder is
  // another, answering it would agree to something that was never asked.
  it('withdraws the question when the copy it asked about changes', async () => {
    app.backend.answer('ListLocalDirectory', (path) =>
      path === '' || path === LOCAL_DOWNLOADS.path
        ? {
            ...LOCAL_DOWNLOADS,
            entries: [...LOCAL_DOWNLOADS.entries, entry('heap.hprof', 'file', 1)],
          }
        : localListing(path)
    );
    await open();
    await select('Container', 'heap.hprof');
    await click(requireValue(button('Download'), 'Download button'));
    expect(button('Replace')).toBeDefined();

    // The destination becomes a folder that has no such file.
    await click(requireValue(button('incident', pane('This Computer')), 'incident folder link'));

    expect(button('Replace')).toBeUndefined();
    expect(button('Keep Existing')).toBeUndefined();
    await click(requireValue(button('Download'), 'Download button'));
    expect(app.backend.calls('StartFileTransfer')).toEqual([
      [expect.objectContaining({ localPath: '/Users/me/Downloads/incident', replace: [] })],
    ]);
  });

  it('withdraws the question when the folder it copies from is left', async () => {
    app.backend.answer('ListLocalDirectory', () => ({
      ...LOCAL_DOWNLOADS,
      entries: [entry('heap.hprof', 'file', 1)],
    }));
    await open();
    await select('Container', 'heap.hprof');
    await click(requireValue(button('Download'), 'Download button'));

    await click(requireValue(button('var', pane('Container')), 'var folder link'));

    expect(button('Replace')).toBeUndefined();
    expect(button('Keep Existing')).toBeUndefined();
  });

  // Cancelling one copy says nothing about the next: its names are asked about.
  it('asks about a copy that follows a cancelled one', async () => {
    await open();
    await select('Container', 'heap.hprof');
    await click(requireValue(button('Download'), 'Download button'));
    await click(requireValue(button('Cancel Copy'), 'Cancel Copy button'));
    await emit(transferEvent('canceled'));
    answerExistingOnce('heap.hprof');

    await click(requireValue(button('Download'), 'Download button'));

    expect(button('Replace')).toBeDefined();
    expect(button('Cancel Copy')).toBeUndefined();
  });

  // An earlier copy ended through its events; its start call is answered only
  // now. That answer must not take away the question the next copy raised.
  it('keeps the question a new copy raised when an earlier copy’s answer arrives late', async () => {
    let releaseFirst: () => void = () => undefined;
    let asked = 0;
    app.backend.answer('StartFileTransfer', (request) => {
      asked += 1;
      if (asked === 1) {
        return new Promise<backend.FileTransferStart>((resolve) => {
          releaseFirst = () => resolve(started(request));
        });
      }
      return asked === 2
        ? { transfer: null, existing: ['heap.hprof'], canceled: false }
        : started(request);
    });
    await open();
    await select('Container', 'heap.hprof');
    await click(requireValue(button('Download'), 'Download button'));
    await emit(transferEvent('completed', { bytesCopied: 2048 }));
    await click(requireValue(button('Download'), 'Download button'));
    expect(button('Replace')).toBeDefined();

    await act(async () => {
      releaseFirst();
    });
    await app.settle();

    expect(button('Replace')).toBeDefined();
    await click(requireValue(button('Replace'), 'Replace button'));
    const calls = app.backend.calls('StartFileTransfer');
    expect(calls[calls.length - 1]?.[0]).toMatchObject({ replace: ['heap.hprof'] });
  });

  it('asks nothing when the copy was cancelled before the backend answered', async () => {
    answerExistingOnce('heap.hprof');
    const release = app.backend.hold('StartFileTransfer');
    await open();
    await select('Container', 'heap.hprof');
    await click(requireValue(button('Download'), 'Download button'));
    await click(requireValue(button('Cancel Copy'), 'Cancel Copy button'));

    await act(async () => {
      release();
    });
    await app.settle();

    expect(button('Replace')).toBeUndefined();
    expect(button('Download')?.disabled).toBe(false);
  });

  // A mounted ConfigMap or Secret is a folder of links to its files.
  const answerWithLinks = () => {
    app.backend.answer('ListContainerDirectory', (request) =>
      remoteListing(request.path, [linkTo('app.yaml', 'file', 6), linkTo('releases', 'directory')])
    );
  };

  it('copies a selected link as the file it points to', async () => {
    answerWithLinks();
    await open();
    await select('Container', 'app.yaml');

    await click(requireValue(button('Download'), 'Download button'));

    expect(app.backend.calls('StartFileTransfer')).toEqual([
      [expect.objectContaining({ direction: 'download', names: ['app.yaml'] })],
    ]);
  });

  it('opens a link to a folder from its name, and offers no such thing for a link to a file', async () => {
    answerWithLinks();
    await open();

    // A link to a file is a file: its name is not a way into a folder.
    expect(button('app.yaml', pane('Container'))).toBeUndefined();
    await click(requireValue(button('releases', pane('Container')), 'releases folder link'));

    expect(lastListing()).toMatchObject({ path: '/releases' });
  });

  it('opens a link to a folder with Enter, as it opens a folder', async () => {
    answerWithLinks();
    await open();
    const table = requireValue(
      pane('Container').querySelector<HTMLElement>('table[tabindex="0"]'),
      'Container table'
    );
    const press = async (key: string) => {
      await act(async () => {
        table.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true }));
      });
      await app.settle();
    };
    await act(async () => {
      table.focus();
    });

    // Rows: releases (a link to a folder), then app.yaml (a link to a file).
    // Focus starts on the first row. Enter on a link to a file selects it and
    // nothing opens.
    await press('ArrowDown');
    await press('Enter');
    expect(selected('Container')).toEqual(['app.yaml']);
    expect(lastListing()).toMatchObject({ path: '' });

    await press('ArrowUp');
    await press('Enter');
    expect(lastListing()).toMatchObject({ path: '/releases' });
  });

  it('lists a link to a folder among the folders, and any other link among the files', async () => {
    app.backend.answer('ListContainerDirectory', (request) =>
      remoteListing(request.path, [
        entry('notes.md', 'file', 4),
        linkTo('bin', 'directory'),
        entry('var', 'directory'),
        linkTo('app.yaml', 'file', 6),
        entry('current', 'symlink'),
        entry('etc', 'directory'),
      ])
    );
    await open();

    expect(rows('Container')).toEqual(['bin', 'etc', 'var', 'app.yaml', 'current', 'notes.md']);
  });

  it('does not offer to copy a link that points at nothing', async () => {
    await open();
    await select('Container', 'current');

    expect(button('Download')?.disabled).toBe(true);
  });

  it('shows the finished download in the local folder and allows another copy', async () => {
    await open();
    await select('Container', 'heap.hprof');
    await click(requireValue(button('Download'), 'Download button'));
    expect(button('Cancel Copy')).toBeDefined();

    app.backend.answer('ListLocalDirectory', () => ({
      ...LOCAL_DOWNLOADS,
      entries: [...LOCAL_DOWNLOADS.entries, entry('heap.hprof', 'file', 2048)],
    }));
    await emit(transferEvent('running', { bytesCopied: 1024 }));
    await emit(transferEvent('completed', { bytesCopied: 2048 }));

    expect(rows('This Computer')).toContain('heap.hprof');
    expect(button('Cancel Copy')).toBeUndefined();
    expect(button('Download')?.disabled).toBe(false);
  });

  // The mark says "this copy brought it". Another folder's file of the same
  // name was not brought by anything.
  it('marks what a copy brought only in the folder it landed in', async () => {
    app.backend.answer('ListLocalDirectory', (path) =>
      path === '' || path === LOCAL_DOWNLOADS.path
        ? {
            ...LOCAL_DOWNLOADS,
            entries: [...LOCAL_DOWNLOADS.entries, entry('heap.hprof', 'file', 2048)],
          }
        : { ...localListing(path), entries: [entry('heap.hprof', 'file', 7)] }
    );
    await open();
    await select('Container', 'heap.hprof');
    await click(requireValue(button('Download'), 'Download button'));
    await click(requireValue(button('Replace'), 'Replace button'));
    await emit(transferEvent('completed', { bytesCopied: 2048 }));
    expect(row('This Computer', 'heap.hprof').className).toContain('file-copy-row--arrived');

    await click(requireValue(button('incident', pane('This Computer')), 'incident folder link'));

    expect(row('This Computer', 'heap.hprof').className).not.toContain('file-copy-row--arrived');
  });

  // Every window hears every copy's events. Only the id tells this dialog's
  // copy from another's, so another copy's failure must not end this one.
  it('ignores the events of a copy it did not ask for', async () => {
    await open();
    await select('Container', 'heap.hprof');
    await click(requireValue(button('Download'), 'Download button'));
    const listed = app.backend.calls('ListLocalDirectory').length;

    await emit(transferEvent('failed', { id: '11111111-1111-4111-8111-111111111111' }));
    await emit(transferEvent('completed', { id: '11111111-1111-4111-8111-111111111111' }));

    expect(button('Cancel Copy')).toBeDefined();
    expect(dialog().querySelector('[role="alert"]')).toBeNull();
    expect(app.backend.calls('ListLocalDirectory')).toHaveLength(listed);
  });

  // The backend measures an upload or a followed link; the listing may not
  // have known the size. Its total is what progress is shown against.
  it('shows progress against the total the backend measured', async () => {
    app.backend.answer('StartFileTransfer', (request) => ({
      ...started(request),
      transfer: { ...requireValue(started(request).transfer, 'transfer'), totalBytes: 4096 },
    }));
    await open();
    await select('Container', 'var');
    await click(requireValue(button('Download'), 'Download button'));

    expect(dialog().querySelector('progress')?.max).toBe(4096);
  });

  // A short copy ends through its events before its start call is answered.
  // That late answer belongs to the copy that is over, not to the next one.
  it('keeps a new copy as it is when an earlier copy’s answer arrives late', async () => {
    let first: string | null = null;
    app.backend.answer('StartFileTransfer', (request) => {
      first ??= request.id;
      const answer = started(request);
      const transfer = requireValue(answer.transfer, 'transfer');
      return {
        ...answer,
        transfer: { ...transfer, totalBytes: request.id === first ? 999_999 : 0 },
      };
    });
    await open();
    await select('Container', 'var');
    const release = app.backend.hold('StartFileTransfer');
    await click(requireValue(button('Download'), 'Download button'));
    await emit(transferEvent('completed', { bytesCopied: 10 }));
    await click(requireValue(button('Download'), 'Download button'));
    expect(app.backend.calls('StartFileTransfer')).toHaveLength(2);

    await act(async () => {
      release();
    });
    await app.settle();

    // The first copy's measured total is not the second copy's, whose size
    // is not known.
    expect(dialog().querySelector('progress')?.hasAttribute('max')).toBe(false);
    await click(requireValue(button('Cancel Copy'), 'Cancel Copy button'));
    expect(app.backend.calls('CancelFileTransfer')).toEqual([[copyId()]]);
  });

  it('keeps a new copy running when an earlier copy’s start is refused late', async () => {
    let first: string | null = null;
    app.backend.answer('StartFileTransfer', (request) => {
      first ??= request.id;
      if (request.id === first) {
        throw new Error('late refusal');
      }
      return started(request);
    });
    await open();
    await select('Container', 'var');
    const release = app.backend.hold('StartFileTransfer');
    await click(requireValue(button('Download'), 'Download button'));
    await emit(transferEvent('completed', { bytesCopied: 10 }));
    await click(requireValue(button('Download'), 'Download button'));

    await act(async () => {
      release();
    });
    await app.settle();
    app.errors.take(() => true);

    expect(button('Cancel Copy')).toBeDefined();
    expect(dialog().querySelector('[role="alert"]')).toBeNull();
  });

  // The backend can report a short copy's end before the start call returns.
  it('applies a final event that arrives before the copy start resolves', async () => {
    await open();
    await select('Container', 'heap.hprof');
    const release = app.backend.hold('StartFileTransfer');
    await click(requireValue(button('Download'), 'Download button'));
    await emit(transferEvent('completed', { bytesCopied: 2048 }));
    await act(async () => {
      release();
    });
    await app.settle();

    expect(button('Cancel Copy')).toBeUndefined();
    expect(button('Download')?.disabled).toBe(false);
  });

  it('cancels a running copy when the dialog is closed', async () => {
    await open();
    await select('Container', 'heap.hprof');
    await click(requireValue(button('Download'), 'Download button'));
    await click(requireValue(button('Close'), 'Close button'));

    expect(app.backend.calls('CancelFileTransfer')).toEqual([[copyId()]]);
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it('lets the user retry cancellation when the request fails', async () => {
    let attempts = 0;
    app.backend.answer('CancelFileTransfer', () => {
      if (++attempts === 1) {
        throw new Error('Could not reach the backend');
      }
    });
    await open();
    await select('Container', 'heap.hprof');
    await click(requireValue(button('Download'), 'Download button'));
    await click(requireValue(button('Cancel Copy'), 'Cancel Copy button'));
    expect(app.errors.take(() => true)).toHaveLength(1);
    await click(requireValue(button('Cancel Copy'), 'Cancel Copy button'));

    expect(app.backend.calls('CancelFileTransfer')).toEqual([[copyId()], [copyId()]]);
  });

  // Cancel is offered from the moment a copy is asked for, while the backend
  // is still checking the destination. The cancel must reach the backend then,
  // not after the backend has answered and the copy is already running.
  it('cancels a copy the backend has not answered yet, and copies nothing', async () => {
    app.backend.answer('StartFileTransfer', () => ({
      transfer: null,
      existing: [],
      canceled: true,
    }));
    const release = app.backend.hold('StartFileTransfer');
    await open();
    await select('Container', 'heap.hprof');
    await click(requireValue(button('Download'), 'Download button'));

    await click(requireValue(button('Cancel Copy'), 'Cancel Copy button'));

    expect(app.backend.calls('CancelFileTransfer')).toEqual([[copyId()]]);
    await act(async () => {
      release();
    });
    await app.settle();
    expect(button('Cancel Copy')).toBeUndefined();
    expect(dialog().querySelector('[role="alert"]')).toBeNull();
    expect(button('Download')?.disabled).toBe(false);
  });

  it('cancels a copy the backend has not answered yet when the dialog is closed', async () => {
    const release = app.backend.hold('StartFileTransfer');
    await open();
    await select('Container', 'heap.hprof');
    await click(requireValue(button('Download'), 'Download button'));

    await click(requireValue(button('Close'), 'Close button'));

    expect(app.backend.calls('CancelFileTransfer')).toEqual([[copyId()]]);
    await act(async () => {
      release();
    });
    await app.settle();
  });

  // A cancelled upload can leave files and folders behind in the container.
  it('lists the destination again after a copy is cancelled part-way', async () => {
    await open();
    await select('This Computer', 'notes.md');
    await click(requireValue(button('Upload'), 'Upload button'));
    await click(requireValue(button('Cancel Copy'), 'Cancel Copy button'));
    const before = app.backend.calls('ListContainerDirectory').length;

    await emit(transferEvent('canceled'));

    expect(app.backend.calls('ListContainerDirectory')).toHaveLength(before + 1);
    expect(lastListing()).toMatchObject({ path: '/' });
    expect(button('Cancel Copy')).toBeUndefined();
  });

  it('keeps the browser usable after a failed copy', async () => {
    await open();
    await select('Container', 'heap.hprof');
    await click(requireValue(button('Download'), 'Download button'));
    await emit(transferEvent('failed', { missingTool: 'tar' }));

    expect(dialog().querySelector('[role="alert"]')?.textContent).toContain('tar');
    expect(button('Cancel Copy')).toBeUndefined();
    expect(button('Download')?.disabled).toBe(false);
  });

  // The listing a copy was planned from can be out of date. When the backend
  // refuses a copy because the destination now holds the name, the dialog
  // must show that name, or every further click would be refused the same way.
  it('lists the destination again after a copy fails, so the next copy asks before replacing', async () => {
    await open();
    await select('This Computer', 'notes.md');
    app.backend.answer('ListContainerDirectory', (request) =>
      remoteListing(request.path, [...REMOTE['/'], entry('notes.md', 'file', 1)])
    );
    app.backend.answer('StartFileTransfer', () => {
      throw new Error('destination already exists: notes.md');
    });

    await click(requireValue(button('Upload'), 'Upload button'));
    app.errors.take(() => true);

    expect(dialog().querySelector('[role="alert"]')?.textContent).toContain('already exists');
    expect(rows('Container')).toContain('notes.md');
    // No copy has arrived, so no row is marked as new.
    expect(row('Container', 'notes.md').className).not.toContain('file-copy-row--arrived');

    await click(requireValue(button('Upload'), 'Upload button'));
    expect(button('Replace')).toBeDefined();
    expect(app.backend.calls('StartFileTransfer')).toHaveLength(1);
  });

  it('lists nothing for a copy that is refused after the dialog has closed', async () => {
    await open();
    await select('This Computer', 'notes.md');
    app.backend.answer('StartFileTransfer', () => {
      throw new Error('destination already exists: notes.md');
    });
    const release = app.backend.hold('StartFileTransfer');
    await click(requireValue(button('Upload'), 'Upload button'));
    await view.show(null);
    const before = app.backend.calls('ListContainerDirectory').length;

    await act(async () => {
      release();
    });
    await app.settle();
    app.errors.take(() => true);

    expect(app.backend.calls('ListContainerDirectory')).toHaveLength(before);
  });

  it('lists the destination again after a copy fails part-way', async () => {
    await open();
    await select('This Computer', 'notes.md');
    await click(requireValue(button('Upload'), 'Upload button'));
    const before = app.backend.calls('ListContainerDirectory').length;

    await emit(transferEvent('failed'));
    // This failure carries no typed reason, so it is reported.
    app.errors.take(() => true);

    // A failed upload can leave files behind; the pane shows what is there now.
    expect(app.backend.calls('ListContainerDirectory')).toHaveLength(before + 1);
    expect(lastListing()).toMatchObject({ path: '/' });
  });

  it("lists this computer's folder again after a download fails part-way", async () => {
    await open();
    await select('Container', 'heap.hprof');
    await click(requireValue(button('Download'), 'Download button'));
    const before = app.backend.calls('ListLocalDirectory').length;

    await emit(transferEvent('failed'));
    // This failure carries no typed reason, so it is reported.
    app.errors.take(() => true);

    // A download writes in place, so a failed one can leave files behind; the
    // pane shows what is there now.
    expect(app.backend.calls('ListLocalDirectory')).toHaveLength(before + 1);
  });

  it('says a container without ls cannot be browsed instead of failing', async () => {
    app.backend.answer('ListContainerDirectory', (request) => ({
      ...remoteListing(request.path, []),
      missingTool: 'ls',
    }));
    await open();

    expect(rows('Container')).toEqual([]);
    expect(pane('Container').querySelector('[role="status"]')?.textContent).toContain('ls');
    // The local side still works.
    expect(rows('This Computer')).toEqual(['incident', 'notes.md']);
  });

  it('waits for a container to be chosen when the pod has more than one', async () => {
    answerContainers('main', 'sidecar');
    await open();

    // Nothing runs in any container until the user picks one.
    expect(app.backend.calls('ListContainerDirectory')).toEqual([]);
    expect(rows('Container')).toEqual([]);
    expect(pane('Container').querySelector('[role="status"]')?.textContent).toContain(
      'Select a container'
    );
    // The local side is ready meanwhile, but there is nowhere to copy to yet.
    expect(rows('This Computer')).toEqual(['incident', 'notes.md']);
    await select('This Computer', 'notes.md');
    expect(button('Upload')?.disabled).toBe(true);
    expect(dialog().querySelector('.file-copy-sentence')?.textContent).toContain(
      'Select a container'
    );

    await chooseContainer('sidecar');

    expect(lastListing()).toMatchObject({ container: 'sidecar', path: '' });
    expect(listedContainers()).toEqual(['sidecar']);
    expect(rows('Container')).toEqual(['var', 'current', 'heap.hprof']);
    // The local file picked beforehand is still the one to copy.
    expect(button('Upload')?.disabled).toBe(false);
  });

  it('drops a container selection when another container is chosen', async () => {
    answerContainers('main', 'sidecar');
    await open({ container: 'main' });
    await select('Container', 'heap.hprof');
    expect(button('Download')?.disabled).toBe(false);

    await chooseContainer('sidecar');

    // Both containers list the same folder, but the file belongs to the first.
    expect(row('Container', 'heap.hprof').dataset.rowSelected).not.toBe('true');
    expect(button('Download')?.disabled).toBe(true);
  });

  // A selection belongs to one visit of a folder. Coming back to the folder
  // later shows its rows afresh: nothing is selected until the user picks.
  it('selects nothing when a folder is opened again after leaving it', async () => {
    await open();
    await select('Container', 'heap.hprof');
    await click(requireValue(button('var', pane('Container')), 'var folder link'));
    expect(lastListing()).toMatchObject({ path: '/var' });

    await click(requireValue(button('..', pane('Container')), 'parent folder link'));

    expect(lastListing()).toMatchObject({ path: '/' });
    expect(selected('Container')).toEqual([]);
    expect(button('Download')?.disabled).toBe(true);
  });

  // A refresh can find a selected file gone. What is no longer listed cannot
  // be copied, so it is no longer selected; rows still listed stay selected.
  it('drops a selected row that a refresh no longer lists, and keeps the rest', async () => {
    await open();
    await select('Container', 'var');
    await select('Container', 'heap.hprof', { metaKey: true });
    expect(selected('Container')).toEqual(['var', 'heap.hprof']);
    app.backend.answer('ListContainerDirectory', (request) =>
      remoteListing(request.path, [entry('var', 'directory')])
    );

    await pressKeyOn(dialog(), { key: 'r', metaKey: true });

    expect(rows('Container')).not.toContain('heap.hprof');
    expect(selected('Container')).toEqual(['var']);
    await click(requireValue(button('Download'), 'Download button'));
    expect(app.backend.calls('StartFileTransfer')).toEqual([
      [expect.objectContaining({ names: ['var'] })],
    ]);
  });

  it('offers no copy once a refresh no longer lists the only selected row', async () => {
    await open();
    await select('Container', 'heap.hprof');
    expect(button('Download')?.disabled).toBe(false);
    app.backend.answer('ListContainerDirectory', (request) =>
      remoteListing(request.path, [entry('var', 'directory')])
    );

    await pressKeyOn(dialog(), { key: 'r', metaKey: true });

    expect(selected('Container')).toEqual([]);
    expect(button('Download')?.disabled).toBe(true);
  });

  // Dropped is dropped: a file that goes and comes back is a row the user has
  // not picked, so it must not be copied on the strength of an old click.
  it('leaves a row unselected when a later refresh lists it again', async () => {
    await open();
    await select('Container', 'var');
    await select('Container', 'heap.hprof', { metaKey: true });
    app.backend.answer('ListContainerDirectory', (request) =>
      remoteListing(request.path, [entry('var', 'directory')])
    );
    await pressKeyOn(dialog(), { key: 'r', metaKey: true });
    expect(selected('Container')).toEqual(['var']);

    app.backend.answer('ListContainerDirectory', (request) => remoteListing(request.path));
    await pressKeyOn(dialog(), { key: 'r', metaKey: true });

    expect(rows('Container')).toContain('heap.hprof');
    expect(selected('Container')).toEqual(['var']);
  });

  // Select-all with nothing to select is not a selection: it must not take
  // away what is picked on the other side.
  it('keeps the other pane’s selection when select-all finds nothing to select', async () => {
    answerContainers('main', 'sidecar');
    await open();
    await select('This Computer', 'notes.md');

    // No container is chosen, so the container pane lists nothing.
    await pointInto('Container');
    await pressSelectAllOn(dialog());

    expect(selected('This Computer')).toEqual(['notes.md']);
    expect(button('Upload')).toBeDefined();
  });

  it('keeps the other pane’s selection when select-all is pressed in an empty folder', async () => {
    app.backend.answer('ListContainerDirectory', (request) => remoteListing(request.path, []));
    await open();
    await select('This Computer', 'notes.md');

    await pointInto('Container');
    await pressSelectAllOn(dialog());

    expect(selected('This Computer')).toEqual(['notes.md']);
  });

  // Opened from a Shell tab the dialog already knows its container. The pod's
  // container list only fills the picker; without it the folder that did list
  // is still there to browse and copy from.
  it('still browses the container it was asked for when the pod’s containers cannot be read', async () => {
    app.backend.answer('GetPodContainers', () => {
      throw new Error('pods "checkout-api" is forbidden');
    });
    await open({ container: 'main' });

    expect(rows('Container')).toContain('heap.hprof');
    await select('Container', 'heap.hprof');
    await click(requireValue(button('Download'), 'Download button'));
    expect(app.backend.calls('StartFileTransfer')).toEqual([
      [expect.objectContaining({ container: 'main', names: ['heap.hprof'] })],
    ]);
  });

  // With no container known there is nothing to browse, and the pane says why.
  it('says why when the pod’s containers cannot be read and none was asked for', async () => {
    app.backend.answer('GetPodContainers', () => {
      throw new Error('pods "checkout-api" is forbidden');
    });
    await open();
    app.errors.take(() => true);

    expect(pane('Container').textContent).toContain('forbidden');
    expect(app.backend.calls('ListContainerDirectory')).toEqual([]);
  });

  it('opens on the container it was asked for, even among several', async () => {
    answerContainers('main', 'sidecar');
    await open({ container: 'sidecar' });

    expect(lastListing()).toMatchObject({ container: 'sidecar', path: '' });
    expect(listedContainers()).toEqual(['sidecar']);
  });

  const hiddenSwitch = () =>
    requireValue(
      [...dialog().querySelectorAll<HTMLLabelElement>('label')]
        .find((label) => label.textContent?.includes('Show hidden files'))
        ?.querySelector<HTMLInputElement>('input[type="checkbox"]'),
      'Show hidden files switch'
    );
  const answerWithHiddenEntries = () => {
    app.backend.answer('ListLocalDirectory', () => ({
      ...LOCAL_DOWNLOADS,
      entries: [...LOCAL_DOWNLOADS.entries, hiddenEntry('.env')],
    }));
    app.backend.answer('ListContainerDirectory', (request) =>
      remoteListing(request.path, [...REMOTE['/'], hiddenEntry('.bashrc')])
    );
  };

  it('leaves hidden entries out of both panes until asked to show them', async () => {
    answerWithHiddenEntries();
    await open();

    expect(hiddenSwitch().checked).toBe(false);
    expect(rows('This Computer')).toEqual(['incident', 'notes.md']);
    expect(rows('Container')).toEqual(['var', 'current', 'heap.hprof']);
    // The pane says something is being left out.
    expect(pane('This Computer').querySelector('.file-copy-pane-status')?.textContent).toContain(
      '1 hidden'
    );

    await click(hiddenSwitch());

    expect(rows('This Computer')).toContain('.env');
    expect(rows('Container')).toContain('.bashrc');
  });

  it('remembers Show hidden files the next time it opens', async () => {
    answerWithHiddenEntries();
    await open();
    await click(hiddenSwitch());
    view.clear();

    await open();

    expect(hiddenSwitch().checked).toBe(true);
    expect(rows('This Computer')).toContain('.env');
    // Turning it off is remembered too.
    await click(hiddenSwitch());
    view.clear();
    await open();
    expect(hiddenSwitch().checked).toBe(false);
    expect(rows('This Computer')).not.toContain('.env');
  });

  it('still asks before replacing a same-named entry that is hidden', async () => {
    app.backend.answer('ListLocalDirectory', () => ({
      ...LOCAL_DOWNLOADS,
      entries: [...LOCAL_DOWNLOADS.entries, hiddenEntry('heap.hprof')],
    }));
    await open();
    expect(rows('This Computer')).not.toContain('heap.hprof');
    await select('Container', 'heap.hprof');
    await click(requireValue(button('Download'), 'Download button'));

    expect(app.backend.calls('StartFileTransfer')).toEqual([]);
    expect(button('Replace')).toBeDefined();
  });

  it('drops a selected hidden row when hidden entries are turned off again', async () => {
    answerWithHiddenEntries();
    await open();
    await click(hiddenSwitch());
    await select('Container', '.bashrc');
    expect(button('Download')?.disabled).toBe(false);

    await click(hiddenSwitch());

    expect(rows('Container')).not.toContain('.bashrc');
    expect(button('Download')?.disabled).toBe(true);

    // Showing hidden entries again lists the row; it does not select it again.
    await click(hiddenSwitch());

    expect(rows('Container')).toContain('.bashrc');
    expect(selected('Container')).toEqual([]);
    expect(button('Download')?.disabled).toBe(true);
  });

  it('drops a selected hidden row when hidden entries are turned off with the key', async () => {
    answerWithHiddenEntries();
    await open();
    const hiddenFilesKey = { key: '>', code: 'Period', metaKey: true, shiftKey: true };
    await pressKeyOn(dialog(), hiddenFilesKey);
    await select('Container', '.bashrc');

    await pressKeyOn(dialog(), hiddenFilesKey);
    await pressKeyOn(dialog(), hiddenFilesKey);

    expect(rows('Container')).toContain('.bashrc');
    expect(selected('Container')).toEqual([]);
    expect(button('Download')?.disabled).toBe(true);
  });

  it('asks nothing about a hidden row that left the selection while the backend was answering', async () => {
    answerWithHiddenEntries();
    answerExistingOnce('.bashrc');
    const release = app.backend.hold('StartFileTransfer');
    await open();
    await click(hiddenSwitch());
    await select('Container', '.bashrc');
    await select('Container', 'heap.hprof', { metaKey: true });
    await click(requireValue(button('Download'), 'Download button'));
    await click(hiddenSwitch());

    await act(async () => {
      release();
    });
    await app.settle();

    // What is selected now is another copy, which has not been asked about.
    expect(selected('Container')).toEqual(['heap.hprof']);
    expect(button('Replace')).toBeUndefined();
    expect(button('Download')?.disabled).toBe(false);
  });

  it('keeps the listed rows of a selection when its hidden ones are turned off', async () => {
    answerWithHiddenEntries();
    await open();
    await click(hiddenSwitch());
    await pointInto('Container');
    await pressSelectAllOn(dialog());
    const everything = selected('Container');
    expect(everything).toContain('.bashrc');

    await click(hiddenSwitch());
    await click(hiddenSwitch());

    // What stayed on screen stayed selected; what was hidden did not come back.
    expect(selected('Container')).toEqual(everything.filter((name) => !name.startsWith('.')));
  });

  const localFolderInput = () =>
    requireValue(
      pane('This Computer').querySelector<HTMLInputElement>('input[aria-label="Local folder"]'),
      'Local folder input'
    );
  const localRequests = () => app.backend.calls('ListLocalDirectory').map(([path]) => path);

  it('reopens in the local folder it last showed', async () => {
    await open();
    await click(requireValue(button('incident', pane('This Computer')), 'incident folder link'));
    expect(localFolderInput().value).toBe('~/Downloads/incident');
    view.clear();

    await open();

    expect(localFolderInput().value).toBe('~/Downloads/incident');
    const requests = localRequests();
    expect(requests[requests.length - 1]).toBe('/Users/me/Downloads/incident');
  });

  it('opens the default folder when the remembered one can no longer be listed', async () => {
    await open();
    await click(requireValue(button('incident', pane('This Computer')), 'incident folder link'));
    view.clear();
    app.backend.answer('ListLocalDirectory', (path) => {
      if (path.endsWith('/incident')) {
        throw new Error('open /Users/me/Downloads/incident: no such file or directory');
      }
      return localListing(path);
    });

    await open();

    expect(rows('This Computer')).toEqual(['incident', 'notes.md']);
    expect(pane('This Computer').querySelector('[role="alert"]')).toBeNull();
    // The missing folder is forgotten: the next open starts from the default.
    view.clear();
    const before = localRequests().length;
    await open();
    expect(localRequests().slice(before)).not.toContain('/Users/me/Downloads/incident');
    expect(localFolderInput().value).toBe('~/Downloads');
  });

  const containerFolderInput = () =>
    requireValue(
      pane('Container').querySelector<HTMLInputElement>('input[aria-label="Container folder"]'),
      'Container folder input'
    );
  const typeContainerFolder = (path: string) => typeFolder(containerFolderInput(), path);
  const typeFolder = async (input: HTMLInputElement, path: string) => {
    await act(async () => {
      const setValue = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set;
      setValue?.call(input, path);
      input.dispatchEvent(new Event('input', { bubbles: true }));
    });
    await act(async () => {
      input.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }));
    });
    await app.settle();
  };
  const paneAlert = (name: 'This Computer' | 'Container') =>
    pane(name).querySelector('[role="alert"]')?.textContent ?? null;
  // Container folders that cannot be listed, as `ls` reports them.
  const denyContainerFolders = (...denied: string[]) => {
    app.backend.answer('ListContainerDirectory', (request) => {
      if (denied.includes(request.path)) {
        throw new Error(`ls: cannot open directory '${request.path}': Permission denied`);
      }
      return remoteListing(request.path);
    });
  };

  // A space is part of a name: "/logs " is not "/logs". Only what comes before
  // a path, which no folder's path starts with, is dropped from typed text.
  it('opens a typed folder whose name ends in a space as that folder', async () => {
    await open();

    await typeContainerFolder('  /logs ');
    expect(lastListing()).toMatchObject({ path: '/logs ' });
    // The field shows the folder's own path, and Enter on it opens it again.
    expect(containerFolderInput().value).toBe('/logs ');
    await typeContainerFolder('/logs ');
    expect(lastListing()).toMatchObject({ path: '/logs ' });

    await typeFolder(localFolderInput(), ' /Users/me/out ');
    expect(localRequests().slice(-1)).toEqual(['/Users/me/out ']);
  });

  it('stays in the folder when a typed one cannot be listed, and says why', async () => {
    denyContainerFolders('/nope');
    await open();

    await typeContainerFolder('/nope');

    expect(lastListing()).toMatchObject({ path: '/nope' });
    expect(paneAlert('Container')).toContain("'/nope': Permission denied");
    // A real listing failure is typed by the backend; this untyped one is reported.
    expect(app.errors.take(() => true)).toHaveLength(1);
    // The pane is still in the folder it was showing.
    expect(containerFolderInput().value).toBe('/');
    expect(rows('Container')).toEqual(['var', 'current', 'heap.hprof']);
  });

  it('stays in the folder when one of its folders cannot be opened, and can still copy from it', async () => {
    denyContainerFolders('/var');
    await open();

    await click(requireValue(button('var', pane('Container')), 'var folder link'));

    expect(paneAlert('Container')).toContain("'/var': Permission denied");
    expect(app.errors.take(() => true)).toHaveLength(1);
    expect(containerFolderInput().value).toBe('/');
    expect(rows('Container')).toEqual(['var', 'current', 'heap.hprof']);

    await select('Container', 'heap.hprof');
    await click(requireValue(button('Download'), 'Download button'));
    expect(app.backend.calls('StartFileTransfer')).toEqual([
      [expect.objectContaining({ direction: 'download', remotePath: '/', names: ['heap.hprof'] })],
    ]);
  });

  it('drops the reason when it is dismissed, and when the next folder opens', async () => {
    denyContainerFolders('/var');
    await open();
    await click(requireValue(button('var', pane('Container')), 'var folder link'));
    app.errors.take(() => true);

    await click(requireValue(button('Dismiss', pane('Container')), 'Dismiss button'));
    expect(paneAlert('Container')).toBeNull();
    expect(rows('Container')).toEqual(['var', 'current', 'heap.hprof']);

    await click(requireValue(button('var', pane('Container')), 'var folder link'));
    app.errors.take(() => true);
    expect(paneAlert('Container')).toContain('Permission denied');
    await click(requireValue(button('Refresh', pane('Container')), 'Refresh button'));

    expect(paneAlert('Container')).toBeNull();
    expect(rows('Container')).toEqual(['var', 'current', 'heap.hprof']);
  });

  it('offers the parent folder when the folder on screen can no longer be listed', async () => {
    await open();
    await click(requireValue(button('var', pane('Container')), 'var folder link'));
    expect(rows('Container')).toEqual(['app.log']);
    denyContainerFolders('/var');

    await click(requireValue(button('Refresh', pane('Container')), 'Refresh button'));

    // Its rows are gone with it; only the way up is left, with the reason.
    expect(paneAlert('Container')).toContain("'/var': Permission denied");
    expect(app.errors.take(() => true)).toHaveLength(1);
    expect(containerFolderInput().value).toBe('/var');
    expect(shownRows('Container').map(entryName)).toEqual(['..']);
    // What cannot be closed is not offered a Dismiss button.
    expect(button('Dismiss', pane('Container'))).toBeUndefined();

    await pointInto('Container');
    await pressKeyOn(dialog(), { key: 'Backspace' });

    expect(containerFolderInput().value).toBe('/');
    expect(rows('Container')).toEqual(['var', 'current', 'heap.hprof']);
    expect(paneAlert('Container')).toBeNull();
  });

  it('opens the parent folder from its row when the folder on screen cannot be listed', async () => {
    await open();
    await click(requireValue(button('var', pane('Container')), 'var folder link'));
    denyContainerFolders('/var');
    await click(requireValue(button('Refresh', pane('Container')), 'Refresh button'));
    app.errors.take(() => true);

    await click(requireValue(button('..', pane('Container')), 'parent folder link'));

    expect(rows('Container')).toEqual(['var', 'current', 'heap.hprof']);
  });

  it('offers the parent folder on this computer when the folder on screen can no longer be listed', async () => {
    await open();
    await click(requireValue(button('incident', pane('This Computer')), 'incident folder link'));
    app.backend.answer('ListLocalDirectory', (path) => {
      if (path.endsWith('/incident')) {
        throw new Error('open /Users/me/Downloads/incident: permission denied');
      }
      return localListing(path);
    });

    await click(requireValue(button('Refresh', pane('This Computer')), 'Refresh button'));

    expect(paneAlert('This Computer')).toContain('permission denied');
    app.errors.take(() => true);
    expect(shownRows('This Computer').map(entryName)).toEqual(['..']);

    await click(requireValue(button('..', pane('This Computer')), 'parent folder link'));

    expect(localFolderInput().value).toBe('~/Downloads');
    expect(rows('This Computer')).toEqual(['incident', 'notes.md']);
    expect(paneAlert('This Computer')).toBeNull();
  });

  it('drops the reason a folder would not open when another container is chosen', async () => {
    answerContainers('main', 'sidecar');
    denyContainerFolders('/var');
    await open({ container: 'main' });
    await click(requireValue(button('var', pane('Container')), 'var folder link'));
    app.errors.take(() => true);
    expect(paneAlert('Container')).toContain('Permission denied');

    const release = app.backend.hold('ListContainerDirectory');
    await chooseContainer('sidecar');

    // The refusal was the first container's: it is gone before the second answers.
    expect(paneAlert('Container')).toBeNull();

    await act(async () => {
      release();
    });
    await app.settle();
    expect(paneAlert('Container')).toBeNull();
    expect(rows('Container')).toEqual(['var', 'current', 'heap.hprof']);
  });

  it('says why when the first folder of a pane cannot be listed', async () => {
    denyContainerFolders('');
    await open();

    expect(paneAlert('Container')).toContain('Permission denied');
    expect(app.errors.take(() => true)).toHaveLength(1);
    expect(shownRows('Container')).toEqual([]);
  });
});
