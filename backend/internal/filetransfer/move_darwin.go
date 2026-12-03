package filetransfer

import "golang.org/x/sys/unix"

// renameNoReplace moves from to the name to as one step that fails with
// EEXIST when the name is taken. A disk that cannot do that answers ENOTSUP.
func renameNoReplace(from, to string) error {
	return unix.RenamexNp(from, to, unix.RENAME_EXCL)
}
