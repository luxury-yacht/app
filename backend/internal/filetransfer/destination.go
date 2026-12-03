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
	dir         string
	replace     []string
	directories map[string]struct{}
	claimed     map[destinationID]string
}

func NewDestination(dir string, replace []string) *Destination {
	return &Destination{
		dir: dir, replace: slices.Clone(replace),
		directories: make(map[string]struct{}), claimed: make(map[destinationID]string),
	}
}

type destinationID struct {
	device uint64
	node   uint64
}

func (d *Destination) path(relative string) string {
	return filepath.Join(d.dir, filepath.FromSlash(relative))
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
	target := d.path(relative)
	err := os.Mkdir(target, 0o755)
	if errors.Is(err, fs.ErrExist) && d.canReplace(relative) {
		if info, statErr := os.Stat(target); statErr == nil && info.IsDir() {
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
	target := d.path(relative)
	id, err := destinationIdentity(target, file)
	if err == nil {
		err = d.collision(id, relative)
	}
	if err != nil {
		return &fs.PathError{Op: "copy", Path: target, Err: err}
	}
	d.claimed[id] = relative
	return nil
}

func (d *Destination) writeError(relative string, writeErr error) error {
	if !errors.Is(writeErr, fs.ErrExist) {
		return writeErr
	}
	target := d.path(relative)
	if id, err := destinationIdentity(target, nil); err == nil {
		if err := d.collision(id, relative); err != nil {
			return &fs.PathError{Op: "copy", Path: target, Err: err}
		}
	}
	return writeErr
}
