//go:build windows

package filetransfer

import (
	"archive/tar"
	"errors"
	"os"
	"testing"
)

// Windows reads a backslash as a path separator and a colon as a drive or a
// stream, so a container name holding one could land under another name than
// the one that was checked. Such a name is refused.
func TestExtractRefusesNamesWindowsWouldReadAsAnotherPath(t *testing.T) {
	for _, name := range []string{`conf/..\victim.txt`, `conf/a:b`, `conf\sub.txt`} {
		dest := t.TempDir()
		archive := buildTar(t, []tar.Header{{Name: name, Typeflag: tar.TypeReg}}, map[string]string{name: "x"})

		if _, err := openTestDestination(t, dest, nil).Extract(archive, []string{"conf"}, nil); !errors.Is(err, ErrUnsafeArchive) {
			t.Errorf("%s: Extract error = %v, want ErrUnsafeArchive", name, err)
		}
		if entries, _ := os.ReadDir(dest); len(entries) != 0 {
			t.Errorf("%s: destination holds %v, want nothing written", name, entries)
		}
	}
}
