package filetransfer

import (
	"errors"

	"golang.org/x/sys/unix"
)

// renameNoReplace moves from to the name to as one step that fails with
// EEXIST when the name is taken. A disk that cannot do that answers EINVAL,
// reported here as unsupported like a kernel without the call.
func renameNoReplace(from, to string) error {
	err := unix.Renameat2(unix.AT_FDCWD, from, unix.AT_FDCWD, to, unix.RENAME_NOREPLACE)
	if errors.Is(err, unix.EINVAL) {
		return errors.ErrUnsupported
	}
	return err
}
