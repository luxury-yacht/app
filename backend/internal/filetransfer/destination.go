package filetransfer

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// Destination owns write decisions for one download, across all its archives.
type Destination struct {
	root        *os.Root
	replace     []string
	directories map[string]struct{}
	claimed     map[destinationID]string
}

// OpenDestination anchors a download to the selected directory until Close.
// os.Root keeps every write inside it. A link that is already there is followed
// only when it is relative and stays inside; an absolute link is refused even
// when it points back into the directory.
func OpenDestination(dir string, replace []string) (*Destination, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	return &Destination{
		root: root, replace: slices.Clone(replace),
		directories: make(map[string]struct{}), claimed: make(map[destinationID]string),
	}, nil
}

func (d *Destination) Close() error {
	return d.root.Close()
}

type destinationID struct {
	device uint64
	node   uint64
}

func (d *Destination) displayPath(relative string) string {
	return filepath.Join(d.root.Name(), filepath.FromSlash(relative))
}

func (d *Destination) canReplace(relative string) bool {
	top, _, _ := strings.Cut(relative, "/")
	return slices.Contains(d.replace, top)
}

// mkdir claims a directory by its final name. Children and later directory
// headers can reuse a directory that this download already claimed.
func (d *Destination) mkdir(relative string) error {
	if relative == "." {
		return nil
	}
	if _, ok := d.directories[relative]; ok {
		return nil
	}
	if err := d.mkdir(path.Dir(relative)); err != nil {
		return err
	}
	err := d.root.Mkdir(relative, 0o755)
	if errors.Is(err, fs.ErrExist) && d.canReplace(relative) {
		info, statErr := d.root.Stat(relative)
		if statErr != nil {
			return statErr
		}
		if info.IsDir() {
			err = nil
		}
	}
	if err != nil {
		return d.writeError(relative, err)
	}
	if err := d.claim(relative, nil); err != nil {
		return err
	}
	d.directories[relative] = struct{}{}
	return nil
}

func (d *Destination) collision(id destinationID, relative string) error {
	if first, ok := d.claimed[id]; ok && first != relative {
		return fmt.Errorf("%q and %q refer to the same destination entry", first, relative)
	}
	return nil
}

func (d *Destination) claim(relative string, file *os.File) error {
	id, err := destinationIdentity(d.root, relative, file)
	if err == nil {
		err = d.collision(id, relative)
	}
	if err != nil {
		return &fs.PathError{Op: "copy", Path: d.displayPath(relative), Err: err}
	}
	d.claimed[id] = relative
	return nil
}

func (d *Destination) writeError(relative string, writeErr error) error {
	if !errors.Is(writeErr, fs.ErrExist) {
		return writeErr
	}
	if id, err := destinationIdentity(d.root, relative, nil); err == nil {
		if err := d.collision(id, relative); err != nil {
			return &fs.PathError{Op: "copy", Path: d.displayPath(relative), Err: err}
		}
	}
	return writeErr
}
