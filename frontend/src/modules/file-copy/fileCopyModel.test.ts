import { describe, expect, it } from 'vitest';
import {
  abbreviateHome,
  type BrowserEntry,
  formatFileSize,
  joinLocalPath,
  joinRemotePath,
  localParent,
  nextSelection,
  planCopy,
  progressFraction,
  remoteParent,
  withKnownExisting,
} from './fileCopyModel';

const entry = (
  name: string,
  kind: 'directory' | 'file' | 'symlink' | 'other',
  size = 0
): BrowserEntry => ({
  name,
  kind: kind as BrowserEntry['kind'],
  size,
  modifiedUnix: 1_700_000_000,
  hasDetails: true,
  hidden: false,
});

// A link, with what the backend followed it to; none when it could not.
const link = (name: string, linkTo?: 'directory' | 'file' | 'other', size = 0): BrowserEntry => ({
  ...entry(name, 'symlink', size),
  ...(linkTo ? { linkTo: linkTo as BrowserEntry['kind'] } : {}),
});

const panes = {
  local: { path: '/Users/me/Downloads', entries: [entry('notes.md', 'file', 5)] },
  remote: { path: '/var/log/app', entries: [entry('heap.hprof', 'file', 2048)] },
};

describe('planCopy', () => {
  it('downloads a container selection into the local folder', () => {
    const plan = planCopy({ side: 'remote', entries: [entry('heap.hprof', 'file', 2048)] }, panes);
    expect(plan).toEqual({
      status: 'ready',
      direction: 'download',
      names: ['heap.hprof'],
      remotePath: '/var/log/app',
      localPath: '/Users/me/Downloads',
      destination: '/Users/me/Downloads',
      replaces: [],
      folders: [],
      unverified: [],
      leftOut: 0,
      knownBytes: 2048,
    });
  });

  it('uploads a local selection into the container folder', () => {
    const plan = planCopy({ side: 'local', entries: [entry('notes.md', 'file', 5)] }, panes);
    expect(plan).toMatchObject({
      status: 'ready',
      direction: 'upload',
      names: ['notes.md'],
      remotePath: '/var/log/app',
      localPath: '/Users/me/Downloads',
      destination: '/var/log/app',
      replaces: [],
    });
  });

  it('names only the selected entries that already exist on the destination side', () => {
    const clash = {
      ...panes,
      local: { path: '/Users/me/Downloads', entries: [entry('heap.hprof', 'file', 1)] },
    };
    const plan = planCopy(
      { side: 'remote', entries: [entry('app.log', 'file', 3), entry('heap.hprof', 'file', 2048)] },
      clash
    );
    expect(plan).toMatchObject({
      status: 'ready',
      names: ['app.log', 'heap.hprof'],
      replaces: ['heap.hprof'],
    });
  });

  it('counts a name the backend reported only for the folder and side it was reported for', () => {
    const selection = {
      side: 'local' as const,
      entries: [entry('notes.md', 'file', 5), entry('todo.md', 'file', 1)],
    };
    // Both sides show a folder with the same path.
    const sameName = {
      local: { path: '/tmp', entries: [] },
      remote: { path: '/tmp', entries: [] },
    };
    const upload = planCopy(selection, sameName);
    const reported = { destination: '/tmp', names: ['todo.md', 'not-selected'] };

    expect(withKnownExisting(upload, { ...reported, direction: 'upload' })).toMatchObject({
      replaces: ['todo.md'],
    });
    expect(withKnownExisting(upload, { ...reported, direction: 'download' })).toMatchObject({
      replaces: [],
    });
  });

  it('adds up file sizes, and knows no total once a folder or a bare name is included', () => {
    const files = planCopy(
      { side: 'remote', entries: [entry('a.log', 'file', 10), entry('b.log', 'file', 32)] },
      panes
    );
    expect(files).toMatchObject({ status: 'ready', knownBytes: 42 });
    const withFolder = planCopy(
      { side: 'remote', entries: [entry('a.log', 'file', 10), entry('archive', 'directory')] },
      panes
    );
    expect(withFolder).toMatchObject({ status: 'ready', knownBytes: null });
    const bare = planCopy(
      { side: 'remote', entries: [{ ...entry('app.log', 'file', 0), hasDetails: false }] },
      panes
    );
    expect(bare).toMatchObject({ status: 'ready', knownBytes: null });
  });

  it('copies a link as the file or folder it points to', () => {
    // The files of a mounted ConfigMap are links; each is copied as its file.
    expect(
      planCopy({ side: 'remote', entries: [link('app.yaml', 'file', 2048)] }, panes)
    ).toMatchObject({ status: 'ready', names: ['app.yaml'], leftOut: 0, knownBytes: 2048 });
    // A folder's size is not listed, whether it is reached through a link or not.
    expect(
      planCopy(
        { side: 'local', entries: [link('app.yaml', 'file', 2048), link('current', 'directory')] },
        panes
      )
    ).toMatchObject({
      status: 'ready',
      direction: 'upload',
      names: ['app.yaml', 'current'],
      leftOut: 0,
      knownBytes: null,
    });
  });

  it('leaves links and special files out of a copy of several entries', () => {
    const plan = planCopy(
      {
        side: 'remote',
        entries: [
          entry('current', 'symlink'),
          entry('heap.hprof', 'file', 2048),
          entry('sock', 'other'),
        ],
      },
      panes
    );
    expect(plan).toMatchObject({ status: 'ready', names: ['heap.hprof'], leftOut: 2 });
  });

  it('refuses a selection that holds nothing a copy can take', () => {
    // A link that could not be followed points at nothing a copy could take.
    expect(planCopy({ side: 'remote', entries: [link('current')] }, panes)).toEqual({
      status: 'blocked',
      reason: 'brokenLink',
      name: 'current',
    });
    expect(planCopy({ side: 'remote', entries: [link('tty', 'other')] }, panes)).toEqual({
      status: 'blocked',
      reason: 'special',
      name: 'tty',
    });
    expect(planCopy({ side: 'local', entries: [entry('sock', 'other')] }, panes)).toEqual({
      status: 'blocked',
      reason: 'special',
      name: 'sock',
    });
    expect(
      planCopy(
        { side: 'local', entries: [entry('sock', 'other'), entry('current', 'symlink')] },
        panes
      )
    ).toEqual({ status: 'blocked', reason: 'nothingCopyable', count: 2 });
  });

  it('has nothing to copy without a selection', () => {
    expect(planCopy(null, panes)).toEqual({ status: 'idle' });
    expect(planCopy({ side: 'remote', entries: [] }, panes)).toEqual({ status: 'idle' });
  });
});

describe('nextSelection', () => {
  const rows = ['a', 'b', 'c', 'd', 'e'];
  const plain = { toggle: false, range: false };
  const toggle = { toggle: true, range: false };
  const range = { toggle: false, range: true };

  it('a plain click selects only that row and anchors there', () => {
    expect(nextSelection(rows, { names: ['a', 'c'], anchor: 'a' }, 'd', plain)).toEqual({
      names: ['d'],
      anchor: 'd',
    });
  });

  it('a toggle click adds or removes one row and keeps the rest, in listed order', () => {
    expect(nextSelection(rows, { names: ['d'], anchor: 'd' }, 'b', toggle)).toEqual({
      names: ['b', 'd'],
      anchor: 'b',
    });
    expect(nextSelection(rows, { names: ['b', 'd'], anchor: 'b' }, 'd', toggle)).toEqual({
      names: ['b'],
      anchor: 'd',
    });
  });

  it('a range click selects from the anchor to the row, in either direction', () => {
    expect(nextSelection(rows, { names: ['b'], anchor: 'b' }, 'd', range)).toEqual({
      names: ['b', 'c', 'd'],
      anchor: 'b',
    });
    // A second range from the same anchor replaces the first.
    expect(nextSelection(rows, { names: ['b', 'c', 'd'], anchor: 'b' }, 'a', range)).toEqual({
      names: ['a', 'b'],
      anchor: 'b',
    });
  });

  it('a range click with the toggle key adds the range to what is selected', () => {
    expect(
      nextSelection(rows, { names: ['a', 'c'], anchor: 'c' }, 'e', { toggle: true, range: true })
    ).toEqual({ names: ['a', 'c', 'd', 'e'], anchor: 'c' });
  });

  it('a range click without a usable anchor selects just that row', () => {
    expect(nextSelection(rows, { names: [], anchor: null }, 'c', range)).toEqual({
      names: ['c'],
      anchor: 'c',
    });
    // The anchor row is no longer listed (the folder was refreshed).
    expect(nextSelection(rows, { names: [], anchor: 'gone' }, 'c', range)).toEqual({
      names: ['c'],
      anchor: 'c',
    });
  });
});

describe('paths', () => {
  it('joins container paths without doubling the root slash', () => {
    expect(joinRemotePath('/', 'etc')).toBe('/etc');
    expect(joinRemotePath('/var/log', 'app.log')).toBe('/var/log/app.log');
  });

  it('finds the container parent, with none above the root', () => {
    expect(remoteParent('/var/log')).toBe('/var');
    expect(remoteParent('/var')).toBe('/');
    expect(remoteParent('/')).toBeNull();
  });

  it('finds the folder above a folder on this computer', () => {
    expect(localParent('/Users/me/Downloads')).toBe('/Users/me');
    expect(localParent('/Users')).toBe('/');
    expect(localParent('/')).toBeNull();
    expect(localParent('C:\\Users\\me')).toBe('C:\\Users');
    expect(localParent('C:\\Users')).toBe('C:\\');
    expect(localParent('C:\\')).toBeNull();
  });

  // A folder that could not be listed has only the path that was typed for
  // it, which need not be the clean path a listing reports.
  it('finds the folder above a typed path that could not be listed', () => {
    expect(localParent('~/missing')).toBe('~');
    expect(localParent('~/a/b')).toBe('~/a');
    expect(localParent('~')).toBeNull();
    expect(localParent('C:/Users/me/missing')).toBe('C:/Users/me');
    expect(localParent('C:/Users')).toBe('C:/');
    expect(localParent('~\\missing')).toBe('~');
  });

  // A share is a root: there is no folder above it to list.
  it('offers nothing above a network share', () => {
    expect(localParent('\\\\server\\share\\dir')).toBe('\\\\server\\share');
    expect(localParent('\\\\server\\share')).toBeNull();
    expect(localParent('\\\\server\\share\\')).toBeNull();
    expect(localParent('\\\\server')).toBeNull();
  });

  it('joins local paths with the separator the folder already uses', () => {
    expect(joinLocalPath('/Users/me/Downloads', 'a.txt')).toBe('/Users/me/Downloads/a.txt');
    expect(joinLocalPath('C:\\Users\\me', 'a.txt')).toBe('C:\\Users\\me\\a.txt');
    expect(joinLocalPath('/', 'a.txt')).toBe('/a.txt');
    expect(joinLocalPath('\\\\server\\share', 'a.txt')).toBe('\\\\server\\share\\a.txt');
  });

  // Where a slash separates the parts of a path, a backslash is an ordinary
  // character of a name. A folder named with one is still joined, and left,
  // with slashes.
  it('treats a backslash in a folder name as part of the name', () => {
    expect(joinLocalPath('/Users/me/back\\slash', 'a.txt')).toBe('/Users/me/back\\slash/a.txt');
    expect(localParent('/Users/me/back\\slash')).toBe('/Users/me');
    expect(localParent('/back\\slash')).toBe('/');
    expect(abbreviateHome('/Users/me\\x/y', '/Users/me')).toBe('/Users/me\\x/y');
    expect(abbreviateHome('C:\\Users\\me\\Desktop', 'C:\\Users\\me')).toBe('~\\Desktop');
  });

  it('shortens the home folder only at a path boundary', () => {
    expect(abbreviateHome('/Users/me/Downloads', '/Users/me')).toBe('~/Downloads');
    expect(abbreviateHome('/Users/me', '/Users/me')).toBe('~');
    expect(abbreviateHome('/Users/meow/x', '/Users/me')).toBe('/Users/meow/x');
    expect(abbreviateHome('/tmp/x', '')).toBe('/tmp/x');
  });
});

describe('formatFileSize', () => {
  it('scales by 1024 and keeps small sizes exact', () => {
    expect(formatFileSize(0)).toBe('0 B');
    expect(formatFileSize(900)).toBe('900 B');
    expect(formatFileSize(1024)).toBe('1.0 KB');
    expect(formatFileSize(2_202_009)).toBe('2.1 MB');
    expect(formatFileSize(5 * 1024 ** 3)).toBe('5.0 GB');
  });
});

describe('progressFraction', () => {
  it('is unknown without a total, and never exceeds one', () => {
    expect(progressFraction(10, 0)).toBeNull();
    expect(progressFraction(50, 200)).toBe(0.25);
    expect(progressFraction(300, 200)).toBe(1);
  });
});
