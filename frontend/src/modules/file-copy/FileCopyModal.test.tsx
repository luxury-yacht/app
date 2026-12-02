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
    id: 'transfer-1',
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
  const tableRows = (name: 'This Computer' | 'Container') => [
    ...pane(name).querySelectorAll<HTMLElement>('.gridtable-row[data-row-key]'),
  ];
  const entryName = (tableRow: HTMLElement) =>
    tableRow.querySelector('[data-column="name"]')?.textContent?.trim() ?? '';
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
  // The names of the selected rows, in the order the pane shows them.
  const selected = (name: 'This Computer' | 'Container') =>
    tableRows(name)
      .filter((candidate) => candidate.dataset.rowSelected === 'true')
      .map(entryName);
  // The select-all key, pressed with the keyboard on `element`.
  const pressSelectAllOn = async (element: HTMLElement) => {
    const event = new KeyboardEvent('keydown', {
      key: 'a',
      ctrlKey: true,
      bubbles: true,
      cancelable: true,
    });
    await act(async () => {
      element.dispatchEvent(event);
    });
    await app.settle();
    return event;
  };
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
  const emit = async (event: backend.FileTransferProgressEvent) => {
    await act(async () => {
      app.events.emit('file-transfer:progress', { ...event, clusterId: target.clusterId });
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
    app.backend.answer('StartFileTransfer', (request) => ({
      id: 'transfer-1',
      clusterId: request.target.clusterId,
      direction: request.direction,
      totalBytes: 0,
    }));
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
          target: expect.objectContaining({ clusterId: target.clusterId, name: 'checkout-api' }),
          container: 'main',
          direction: 'download',
          remotePath: '/',
          localPath: '/Users/me/Downloads',
          names: ['heap.hprof'],
          overwrite: false,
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
      [expect.objectContaining({ direction: 'download', overwrite: true })],
    ]);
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
          overwrite: false,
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
      [expect.objectContaining({ names: ['var', 'heap.hprof'], overwrite: true })],
    ]);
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

    // Rows: app.yaml (a link to a file), then releases (a link to a folder).
    // Focus starts on the first row; Enter on a link to a file selects it and
    // nothing opens.
    await press('Enter');
    expect(selected('Container')).toEqual(['app.yaml']);
    expect(lastListing()).toMatchObject({ path: '' });

    await press('ArrowDown');
    await press('Enter');
    expect(lastListing()).toMatchObject({ path: '/releases' });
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

    expect(app.backend.calls('CancelFileTransfer')).toEqual([['transfer-1']]);
    expect(onClose).toHaveBeenCalledTimes(1);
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

  it('goes to a typed container folder and reports one that cannot be listed', async () => {
    app.backend.answer('ListContainerDirectory', (request) => {
      if (request.path === '/nope') {
        throw new Error('ls: /nope: No such file or directory');
      }
      return remoteListing(request.path);
    });
    await open();
    const input = requireValue(
      pane('Container').querySelector<HTMLInputElement>('input[aria-label="Container folder"]'),
      'Container folder input'
    );
    await act(async () => {
      const setValue = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set;
      setValue?.call(input, '/nope');
      input.dispatchEvent(new Event('input', { bubbles: true }));
    });
    await act(async () => {
      input.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }));
    });
    await app.settle();

    expect(lastListing()).toMatchObject({ path: '/nope' });
    expect(pane('Container').querySelector('[role="alert"]')?.textContent).toContain('/nope');
    // A real listing failure is typed by the backend; this untyped one is reported.
    expect(app.errors.take(() => true)).toHaveLength(1);
  });
});
