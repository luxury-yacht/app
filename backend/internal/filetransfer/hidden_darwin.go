//go:build darwin

package filetransfer

import (
	"io/fs"
	"syscall"
)

// userHiddenFlag is UF_HIDDEN from <sys/stat.h>: the flag Finder honors to
// hide an entry whatever its name, as it does for ~/Library.
const userHiddenFlag = 0x8000

// hiddenByOS reports whether macOS flags the entry as hidden.
func hiddenByOS(info fs.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Flags&userHiddenFlag != 0
}
