package filetransfer

import (
	"os"

	"golang.org/x/sys/windows"
)

// moveInto moves the entry at from to the name to, which must be free: an
// entry already at to is never replaced, and the move fails with fs.ErrExist.
// Windows checks and moves as one step when it is not told to replace. It
// reports the entry it took and placed, which a move keeps one and the same.
func moveInto(from, to string) (movedEntry, error) {
	entry, err := identify(from)
	if err != nil {
		return movedEntry{}, err
	}
	fromPath, err := windows.UTF16PtrFromString(from)
	if err != nil {
		return movedEntry{}, err
	}
	toPath, err := windows.UTF16PtrFromString(to)
	if err != nil {
		return movedEntry{}, err
	}
	if err := windows.MoveFileEx(fromPath, toPath, 0); err != nil {
		return movedEntry{}, &os.LinkError{Op: "rename", Old: from, New: to, Err: err}
	}
	return movedEntry{took: entry, placed: entry}, nil
}
