//go:build unix

package filetransfer

import (
	"archive/tar"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// Opening a named pipe for writing waits for a reader, and a cancel cannot
// reach a copy that is waiting there. A name that is taken by anything but a
// file or a folder is refused instead of opened.
func TestExtractRefusesToWriteIntoSomethingThatIsNotAFile(t *testing.T) {
	dest := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(dest, "a.txt"), 0o644); err != nil {
		t.Skipf("this disk has no named pipes: %v", err)
	}
	archive := buildTar(t, []tar.Header{{Name: "./a.txt", Typeflag: tar.TypeReg}}, map[string]string{"./a.txt": "new"})

	done := make(chan error, 1)
	go func() {
		_, err := openTestDestination(t, dest, []string{"a.txt"}).Extract(archive, []string{"a.txt"}, nil)
		done <- err
	}()

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("Extract wrote into a named pipe")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Extract is waiting on the named pipe; a cancel could not end this copy")
	}
}
