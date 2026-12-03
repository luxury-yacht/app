//go:build windows

package filetransfer

import (
	"io/fs"
	"syscall"
)

// hiddenByOS reports whether Windows marks the entry with the Hidden
// attribute, which Explorer honors to hide it, as it does for AppData.
func hiddenByOS(info fs.FileInfo) bool {
	data, ok := info.Sys().(*syscall.Win32FileAttributeData)
	return ok && data.FileAttributes&syscall.FILE_ATTRIBUTE_HIDDEN != 0
}
