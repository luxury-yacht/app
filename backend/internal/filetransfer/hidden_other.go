//go:build !darwin && !windows

package filetransfer

import "io/fs"

// hiddenByOS reports nothing here: this OS hides entries by dot-name only.
func hiddenByOS(fs.FileInfo) bool {
	return false
}
