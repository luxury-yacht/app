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
// that cannot, the name is taken first in a way that fails if it is taken. It
// reports the entry it took and the entry it placed.
func moveInto(from, to string) (movedEntry, error) {
	return moveUsing(renameNoReplace, from, to)
}

// moveUsing is moveInto with the single step given: singleStep answers
// errors.ErrUnsupported where the disk has none.
func moveUsing(singleStep func(from, to string) error, from, to string) (movedEntry, error) {
	// Read before the move: a rename keeps the entry what it is.
	entry, err := identify(from)
	if err != nil {
		return movedEntry{}, err
	}
	err = singleStep(from, to)
	if err == nil {
		return movedEntry{took: entry, placed: entry}, nil
	}
	if !errors.Is(err, errors.ErrUnsupported) {
		return movedEntry{}, &os.LinkError{Op: "rename", Old: from, New: to, Err: err}
	}
	return moveWithoutDiskSupport(from, to)
}

// moveWithoutDiskSupport is moveInto for a disk that cannot check and move as
// one step. Each kind of entry takes the name in a way that fails when it is
// taken, so nothing is replaced, but the move is no longer a single step.
func moveWithoutDiskSupport(from, to string) (movedEntry, error) {
	info, err := identify(from)
	if err != nil {
		return movedEntry{}, err
	}
	switch {
	case info.IsDir():
		return movedAs(info, info, moveFolderInto(from, to))
	case info.Mode()&fs.ModeSymlink != 0:
		return moveLinkInto(from, to, info)
	case info.Mode().IsRegular():
		return moveFileInto(from, to, info)
	}
	return movedEntry{}, fmt.Errorf("%s cannot be moved to %s on this disk without the risk of replacing a file: %w", from, to, errors.ErrUnsupported)
}

// movedAs is a move's answer: what it took and placed, unless it failed.
func movedAs(took, placed fs.FileInfo, err error) (movedEntry, error) {
	if err != nil {
		return movedEntry{}, err
	}
	return movedEntry{took: took, placed: placed}, nil
}

// moveFolderInto makes an empty folder under the name, which fails if the
// name is taken, and moves the folder over it. A folder is only moved over an
// empty one, so anything put there in between stops the move.
func moveFolderInto(from, to string) error {
	if err := os.Mkdir(to, 0o700); err != nil {
		return err
	}
	made, statErr := identify(to)
	// os.Rename refuses any folder as the new name; the system call takes an
	// empty one.
	if err := syscall.Rename(from, to); err != nil {
		if statErr == nil {
			removeFolderIfSame(to, made)
		}
		return &os.LinkError{Op: "rename", Old: from, New: to, Err: err}
	}
	return nil
}

// removeFolderIfSame removes the empty folder this move made under the name,
// and nothing else: not a folder another program has put there since, and
// never a file or a folder with anything in it.
func removeFolderIfSame(path string, made fs.FileInfo) {
	if there, err := os.Lstat(path); err == nil && os.SameFile(made, there) {
		_ = syscall.Rmdir(path)
	}
}

// moveLinkInto makes the same symbolic link under the new name, which fails
// if the name is taken, and removes the old one, link.
func moveLinkInto(from, to string, link fs.FileInfo) (movedEntry, error) {
	pointsTo, err := os.Readlink(from)
	if err != nil {
		return movedEntry{}, err
	}
	if err := os.Symlink(pointsTo, to); err != nil {
		return movedEntry{}, err
	}
	made, statErr := identify(to)
	if statErr != nil {
		made = nil
	}
	return movedAs(link, made, leaveOldName(remade{from: from, source: link, to: to, made: made}))
}

// remade is a move made in two steps: the entry source at the old name from
// now has a second name or a copy, made, at the new name to. made is nil when
// it could not be read.
type remade struct {
	from   string
	source fs.FileInfo
	to     string
	made   fs.FileInfo
}

// leaveOldName finishes a two-step move by removing the old name, if the
// entry that was moved still has it: what another program has put there since
// is not the move's to remove. If the old name cannot be removed the new one
// is given up again, so that a move which fails leaves the entry where it was.
func leaveOldName(move remade) error {
	there, err := os.Lstat(move.from)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err == nil && !sameEntry(move.source, there):
		return nil
	case err == nil:
		err = os.Remove(move.from)
	}
	if err != nil && move.made != nil {
		removeIfSame(move.to, move.made)
	}
	return err
}

// moveFileInto gives the file a second name, which fails if the name is
// taken, and removes the first. A disk without hard links gets a copy instead.
func moveFileInto(from, to string, info fs.FileInfo) (movedEntry, error) {
	err := os.Link(from, to)
	switch {
	case err == nil:
		// The second name is the same file as the first.
		return movedAs(info, info, leaveOldName(remade{from: from, source: info, to: to, made: info}))
	case errors.Is(err, fs.ErrExist):
		return movedEntry{}, err
	}
	return copyInto(from, to, info)
}

// copyInto writes the file's content into a new file at to and removes the
// file at from. The new file is only ever created, never opened, so a file
// already at to stops the copy and is left as it is.
func copyInto(from, to string, info fs.FileInfo) (movedEntry, error) {
	source, err := os.Open(from)
	if err != nil {
		return movedEntry{}, err
	}
	defer source.Close()
	// The file whose content is copied, whatever has the name by now.
	taken, err := source.Stat()
	if err != nil {
		return movedEntry{}, err
	}
	target, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_EXCL, info.Mode().Perm()|0o600)
	if err != nil {
		return movedEntry{}, err
	}
	_, copyErr := io.Copy(target, source)
	// Read while the file is open: it tells the new file from any other.
	created, statErr := target.Stat()
	if err := errors.Join(copyErr, statErr, target.Close()); err != nil {
		if statErr == nil {
			removeIfSame(to, created)
		}
		return movedEntry{}, err
	}
	_ = os.Chmod(to, info.Mode().Perm())
	_ = os.Chtimes(to, info.ModTime(), info.ModTime())
	return movedAs(taken, asItEndedUp(to, created), leaveOldName(remade{from: from, source: taken, to: to, made: created}))
}

// asItEndedUp is the new file with the mode and time it was just given, read
// by name. If the name no longer holds that file, the file as it was created
// stands for it, which nothing under the name will match.
func asItEndedUp(path string, created fs.FileInfo) fs.FileInfo {
	if there, err := identify(path); err == nil && os.SameFile(created, there) {
		return there
	}
	return created
}

// removeIfSame removes the entry at path when it is still the one this move
// put there, so a move that failed does not leave it under the name.
func removeIfSame(path string, created fs.FileInfo) {
	if there, err := os.Lstat(path); err == nil && os.SameFile(created, there) {
		_ = os.Remove(path)
	}
}
