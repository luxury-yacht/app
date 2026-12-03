//go:build unix

package filetransfer

import (
	"io/fs"
	"os"
	"syscall"
)

func destinationIdentity(root *os.Root, name string, file *os.File) (destinationID, error) {
	var info fs.FileInfo
	var err error
	if file == nil {
		info, err = root.Stat(name)
	} else {
		info, err = file.Stat()
	}
	if err != nil {
		return destinationID{}, err
	}
	stat := info.Sys().(*syscall.Stat_t)
	return destinationID{device: uint64(stat.Dev), node: uint64(stat.Ino)}, nil
}
