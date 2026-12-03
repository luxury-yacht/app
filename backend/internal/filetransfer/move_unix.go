//go:build !windows

package filetransfer

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"syscall"
)

// moveInto moves the entry at from to the name to, which must be free: an
// entry already at to is never replaced, and the move fails with fs.ErrExist.
// On a disk that can check and move as one step that is what happens. On one
// that cannot, the name is taken first in a way that fails if it is taken.
func moveInto(from, to string) error {
	return moveUsing(renameNoReplace, from, to)
}

// moveUsing is moveInto with the single step given: singleStep answers
// errors.ErrUnsupported where the disk has none.
func moveUsing(singleStep func(from, to string) error, from, to string) error {
	err := singleStep(from, to)
	if err == nil {
		return nil
	}
	if !errors.Is(err, errors.ErrUnsupported) {
		return &os.LinkError{Op: "rename", Old: from, New: to, Err: err}
	}
	return moveWithoutDiskSupport(from, to)
}

// moveWithoutDiskSupport is moveInto for a disk that cannot check and move as
// one step. Each kind of entry takes the name in a way that fails when it is
// taken, so nothing is replaced, but the move is no longer a single step.
func moveWithoutDiskSupport(from, to string) error {
	info, err := os.Lstat(from)
	if err != nil {
		return err
	}
	switch {
	case info.IsDir():
		return moveFolderInto(from, to)
	case info.Mode()&fs.ModeSymlink != 0:
		return moveLinkInto(from, to)
	case info.Mode().IsRegular():
		return moveFileInto(from, to, info)
	}
	return fmt.Errorf("%s cannot be moved to %s on this disk without the risk of replacing a file: %w", from, to, errors.ErrUnsupported)
}

// moveFolderInto makes an empty folder under the name, which fails if the
// name is taken, and moves the folder over it. A folder is only moved over an
// empty one, so anything put there in between stops the move.
func moveFolderInto(from, to string) error {
	if err := os.Mkdir(to, 0o700); err != nil {
		return err
	}
	// os.Rename refuses any folder as the new name; the system call takes an
	// empty one.
	if err := syscall.Rename(from, to); err != nil {
		// Removes a folder, and only an empty one: the one made above, unless
		// something else has the name by now.
		_ = syscall.Rmdir(to)
		return &os.LinkError{Op: "rename", Old: from, New: to, Err: err}
	}
	return nil
}

// moveLinkInto makes the same symbolic link under the new name, which fails
// if the name is taken, and removes the old one.
func moveLinkInto(from, to string) error {
	pointsTo, err := os.Readlink(from)
	if err != nil {
		return err
	}
	if err := os.Symlink(pointsTo, to); err != nil {
		return err
	}
	made, statErr := os.Lstat(to)
	return leaveOldName(from, to, made, statErr)
}

// leaveOldName finishes a move whose new name is in place by removing the old
// one. If that fails the new name is given up again, so that a move which
// fails leaves the entry where it was. made is the entry now at to.
func leaveOldName(from, to string, made fs.FileInfo, statErr error) error {
	err := os.Remove(from)
	if err != nil && statErr == nil {
		removeIfSame(to, made)
	}
	return err
}

// moveFileInto gives the file a second name, which fails if the name is
// taken, and removes the first. A disk without hard links gets a copy instead.
func moveFileInto(from, to string, info fs.FileInfo) error {
	err := os.Link(from, to)
	switch {
	case err == nil:
		// The second name is the same file as the first.
		return leaveOldName(from, to, info, nil)
	case errors.Is(err, fs.ErrExist):
		return err
	}
	return copyInto(from, to, info)
}

// copyInto writes the file's content into a new file at to and removes the
// file at from. The new file is only ever created, never opened, so a file
// already at to stops the copy and is left as it is.
func copyInto(from, to string, info fs.FileInfo) error {
	source, err := os.Open(from)
	if err != nil {
		return err
	}
	defer source.Close()
	target, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_EXCL, info.Mode().Perm()|0o600)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(target, source)
	// Read while the file is open: it tells the new file from any other.
	created, statErr := target.Stat()
	if err := errors.Join(copyErr, target.Close()); err != nil {
		if statErr == nil {
			removeIfSame(to, created)
		}
		return err
	}
	_ = os.Chmod(to, info.Mode().Perm())
	_ = os.Chtimes(to, info.ModTime(), info.ModTime())
	return leaveOldName(from, to, created, statErr)
}

// removeIfSame removes the entry at path when it is still the one this move
// put there, so a move that failed does not leave it under the name.
func removeIfSame(path string, created fs.FileInfo) {
	if there, err := os.Lstat(path); err == nil && os.SameFile(created, there) {
		_ = os.Remove(path)
	}
}
