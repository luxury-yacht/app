package filetransfer

import (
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

// ListLocal lists a directory on this computer. Symlinks are reported as
// links, not followed.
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
		entries = append(entries, entry)
	}
	return entries, nil
}

// LocalSize is the number of file-content bytes an upload of path sends: the
// file's size, or the sum of the regular files under a directory.
func LocalSize(path string) (int64, error) {
	var total int64
	err := filepath.WalkDir(path, func(_ string, entry fs.DirEntry, err error) error {
		if err != nil {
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
