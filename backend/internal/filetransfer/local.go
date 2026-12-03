package filetransfer

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
)

func localKind(mode fs.FileMode) EntryKind {
	switch {
	case mode.IsDir():
		return KindDirectory
	case mode.IsRegular():
		return KindFile
	case mode&fs.ModeSymlink != 0:
		return KindSymlink
	default:
		return KindOther
	}
}

// ListLocal lists a directory on this computer. A symlink is reported as a
// link, with what it points to when that can be reached.
func ListLocal(dir string) ([]Entry, error) {
	dirEntries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	entries := make([]Entry, 0, len(dirEntries))
	for _, dirEntry := range dirEntries {
		info, err := dirEntry.Info()
		if err != nil {
			// The entry vanished between the read and the stat.
			continue
		}
		entry := Entry{
			Name:         dirEntry.Name(),
			Kind:         localKind(info.Mode()),
			ModifiedUnix: info.ModTime().Unix(),
			HasDetails:   true,
			Hidden:       hiddenName(dirEntry.Name()) || hiddenByOS(info),
		}
		if entry.Kind == KindFile || entry.Kind == KindSymlink {
			entry.Size = info.Size()
		}
		if entry.Kind == KindSymlink {
			entry = followLocalLink(entry, filepath.Join(dir, entry.Name))
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

// followLocalLink gives a link entry the kind, size and time of what it
// points to. A link that cannot be followed is returned as it was.
func followLocalLink(entry Entry, path string) Entry {
	target, err := os.Stat(path)
	if err != nil {
		return entry
	}
	entry.LinkTo = localKind(target.Mode())
	entry.ModifiedUnix = target.ModTime().Unix()
	entry.Size = 0
	if entry.LinkTo == KindFile {
		entry.Size = target.Size()
	}
	return entry
}

// resolveNamed returns path, or what it points to when it is a link. Only an
// entry a copy names is followed this way; links below it are not.
func resolveNamed(path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if info.Mode()&fs.ModeSymlink == 0 {
		return path, nil
	}
	return filepath.EvalSymlinks(path)
}

// LocalSize is the number of file-content bytes an upload of path sends: the
// file's size, or the sum of the regular files under a directory. A path that
// is a link counts what it points to. It stops when ctx ends.
func LocalSize(ctx context.Context, path string) (int64, error) {
	root, err := resolveNamed(path)
	if err != nil {
		return 0, err
	}
	var total int64
	err = filepath.WalkDir(root, func(_ string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		// A large folder takes a while; the copy can be cancelled meanwhile.
		if err := ctx.Err(); err != nil {
			return err
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		total += info.Size()
		return nil
	})
	return total, err
}
