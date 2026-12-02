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
  ({ name, kind, size, modifiedUnix: 1_700_000_000, hasDetails: true }) as filetransfer.Entry;

const LOCAL_DOWNLOADS = {
  path: '/Users/me/Downloads',
  parent: '/Users/me',
  home: '/Users/me',
  entries: [entry('incident', 'directory'), entry('notes.md', 'file', 5)],
};

const REMOTE: Record<string, filetransfer.Entry[]> = {
  '/': [entry('var', 'directory'), entry('heap.hprof', 'file', 2048), entry('current', 'symlink')],
  '/var': [entry('app.log', 'file', 10)],
};

const remoteListing = (path: string, entries = REMOTE[path] ?? []) => ({
  path,
  parent: path === '/' ? '' : '/',
  entries,
  truncated: false,
  detailsAvailable: true,
});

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
  const click = async (element: Element) => {
    await act(async () => {
      element.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }));
    });
    await app.settle();
  };
  // Selecting is a pointer click on a cell that holds no control of its own.
  const select = (name: 'This Computer' | 'Container', wanted: string) =>
    click(requireValue(row(name, wanted).querySelector('[data-column="size"]'), `${wanted} size`));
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
    app.backend.answer('GetPodContainers', () => [
      { name: 'init-db', isInit: true, isEphemeral: false },
      { name: 'main', isInit: false, isEphemeral: false },
      { name: 'sidecar', isInit: false, isEphemeral: false },
    ]);
    app.backend.answer('ListLocalDirectory', () => LOCAL_DOWNLOADS);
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

  it('lists the default local folder and the first runnable container, scoped to the pod', async () => {
    await open();

    expect(rows('This Computer')).toEqual(['incident', 'notes.md']);
    expect(rows('Container')).toEqual(['var', 'current', 'heap.hprof']);
    // An empty path asks the backend for its default folder.
    expect(new Set(app.backend.calls('ListLocalDirectory').flat())).toEqual(new Set(['']));
    // Init containers cannot be exec'd into, so the first regular container opens.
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
      path: '/',
    });
    expect(listedContainers()).toEqual(['main']);
    expect(button('Download')?.disabled).toBe(true);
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
          remotePath: '/heap.hprof',
          localPath: '/Users/me/Downloads',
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
          localPath: '/Users/me/Downloads/notes.md',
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

  it('does not offer to copy a symbolic link', async () => {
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

  it('opens on the container it was asked for', async () => {
    await open({ container: 'sidecar' });

    expect(lastListing()).toMatchObject({ container: 'sidecar', path: '/' });
    expect(listedContainers()).toEqual(['sidecar']);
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
