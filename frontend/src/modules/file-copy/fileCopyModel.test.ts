import { describe, expect, it } from 'vitest';
import {
  abbreviateHome,
  type BrowserEntry,
  formatFileSize,
  joinLocalPath,
  joinRemotePath,
  planCopy,
  progressFraction,
  remoteParent,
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

const panes = {
  local: { path: '/Users/me/Downloads', entries: [entry('notes.md', 'file', 5)] },
  remote: { path: '/var/log/app', entries: [entry('heap.hprof', 'file', 2048)] },
};

describe('planCopy', () => {
  it('downloads a container selection into the local folder', () => {
    const plan = planCopy({ side: 'remote', entry: entry('heap.hprof', 'file', 2048) }, panes);
    expect(plan).toEqual({
      status: 'ready',
      direction: 'download',
      name: 'heap.hprof',
      remotePath: '/var/log/app/heap.hprof',
      localPath: '/Users/me/Downloads',
      destination: '/Users/me/Downloads',
      replaces: false,
      knownBytes: 2048,
    });
  });

  it('uploads a local selection into the container folder', () => {
    const plan = planCopy({ side: 'local', entry: entry('notes.md', 'file', 5) }, panes);
    expect(plan).toMatchObject({
      status: 'ready',
      direction: 'upload',
      remotePath: '/var/log/app',
      localPath: '/Users/me/Downloads/notes.md',
      destination: '/var/log/app',
      replaces: false,
    });
  });

  it('flags a name that already exists on the destination side', () => {
    const clash = {
      ...panes,
      local: { path: '/Users/me/Downloads', entries: [entry('heap.hprof', 'file', 1)] },
    };
    const plan = planCopy({ side: 'remote', entry: entry('heap.hprof', 'file', 2048) }, clash);
    expect(plan).toMatchObject({ status: 'ready', replaces: true });
  });

  it('does not know the size of a folder or of an entry without details', () => {
    const folder = planCopy({ side: 'remote', entry: entry('archive', 'directory') }, panes);
    expect(folder).toMatchObject({ status: 'ready', knownBytes: null });
    const bare = planCopy(
      { side: 'remote', entry: { ...entry('app.log', 'file', 0), hasDetails: false } },
      panes
    );
    expect(bare).toMatchObject({ status: 'ready', knownBytes: null });
  });

  it('refuses links and special files, which a copy skips', () => {
    expect(planCopy({ side: 'remote', entry: entry('current', 'symlink') }, panes)).toEqual({
      status: 'blocked',
      reason: 'symlink',
      name: 'current',
    });
    expect(planCopy({ side: 'local', entry: entry('sock', 'other') }, panes)).toEqual({
      status: 'blocked',
      reason: 'special',
      name: 'sock',
    });
  });

  it('has nothing to copy without a selection', () => {
    expect(planCopy(null, panes)).toEqual({ status: 'idle' });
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

  it('joins local paths with the separator the folder already uses', () => {
    expect(joinLocalPath('/Users/me/Downloads', 'a.txt')).toBe('/Users/me/Downloads/a.txt');
    expect(joinLocalPath('C:\\Users\\me', 'a.txt')).toBe('C:\\Users\\me\\a.txt');
    expect(joinLocalPath('/', 'a.txt')).toBe('/a.txt');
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
