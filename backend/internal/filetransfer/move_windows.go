package filetransfer

import (
	"os"

	"golang.org/x/sys/windows"
)

// moveInto moves the entry at from to the name to, which must be free: an
// entry already at to is never replaced, and the move fails with fs.ErrExist.
// Windows checks and moves as one step when it is not told to replace.
func moveInto(from, to string) error {
	fromPath, err := windows.UTF16PtrFromString(from)
	if err != nil {
		return err
	}
	toPath, err := windows.UTF16PtrFromString(to)
	if err != nil {
		return err
	}
	if err := windows.MoveFileEx(fromPath, toPath, 0); err != nil {
		return &os.LinkError{Op: "rename", Old: from, New: to, Err: err}
	}
	return nil
}
