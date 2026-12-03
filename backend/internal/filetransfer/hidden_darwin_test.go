//go:build darwin

package filetransfer

import (
	"path/filepath"
	"syscall"
	"testing"
)

// Finder hides entries carrying the hidden flag, such as ~/Library, whatever
// their name; so does the local pane.
func TestListLocalMarksFlaggedEntriesHiddenOnMacOS(t *testing.T) {
	dir := t.TempDir()
	flagged := filepath.Join(dir, "Library")
	writeFile(t, filepath.Join(flagged, "inner.txt"), "x")
	writeFile(t, filepath.Join(dir, "plain.txt"), "x")
	if err := syscall.Chflags(flagged, userHiddenFlag); err != nil {
		t.Skipf("cannot set the hidden flag here: %v", err)
	}

	entries, err := ListLocal(dir)
	if err != nil {
		t.Fatalf("ListLocal: %v", err)
	}
	for _, entry := range entries {
		if want := entry.Name == "Library"; entry.Hidden != want {
			t.Errorf("%s hidden = %v, want %v", entry.Name, entry.Hidden, want)
		}
	}
}
