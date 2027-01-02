//go:build !headless

package backend

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/luxury-yacht/app/backend/internal/errorstatus"
)

func setTestHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	return home
}

func TestListLocalDirectoryOpensDownloadsByDefault(t *testing.T) {
	home := setTestHome(t)
	downloads := filepath.Join(home, "Downloads")
	if err := os.MkdirAll(filepath.Join(downloads, "incident"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(downloads, "notes.md"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}

	listing, err := (&DesktopShell{}).ListLocalDirectory("")
	if err != nil {
		t.Fatalf("ListLocalDirectory: %v", err)
	}
	if listing.Path != downloads || listing.Parent != home || listing.Home != home {
		t.Fatalf("listing = %+v, want Downloads under %s", listing, home)
	}
	sizes := map[string]int64{}
	for _, entry := range listing.Entries {
		sizes[entry.Name] = entry.Size
	}
	if len(sizes) != 2 || sizes["notes.md"] != 5 {
		t.Fatalf("entries = %+v, want incident and a 5-byte notes.md", listing.Entries)
	}
}

func TestListLocalDirectoryFallsBackToHomeWithoutDownloads(t *testing.T) {
	home := setTestHome(t)
	listing, err := (&DesktopShell{}).ListLocalDirectory("")
	if err != nil {
		t.Fatalf("ListLocalDirectory: %v", err)
	}
	if listing.Path != home {
		t.Fatalf("Path = %q, want the home directory %q", listing.Path, home)
	}
}

func TestListLocalDirectoryExpandsTheHomeShorthand(t *testing.T) {
	home := setTestHome(t)
	if err := os.MkdirAll(filepath.Join(home, "Desktop"), 0o755); err != nil {
		t.Fatal(err)
	}
	listing, err := (&DesktopShell{}).ListLocalDirectory("~/Desktop")
	if err != nil {
		t.Fatalf("ListLocalDirectory: %v", err)
	}
	if listing.Path != filepath.Join(home, "Desktop") {
		t.Fatalf("Path = %q", listing.Path)
	}
}

// A space is part of a name: the folder asked for is the one listed.
func TestListLocalDirectoryKeepsAFolderNameThatEndsInASpace(t *testing.T) {
	home := setTestHome(t)
	plain := filepath.Join(home, "logs")
	spaced := plain + " "
	if err := os.Mkdir(plain, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(spaced, 0o755); err != nil {
		t.Skipf("this disk has no folder names that end in a space: %v", err)
	}
	if err := os.WriteFile(filepath.Join(spaced, "inner.txt"), []byte("x"), 0o644); err != nil {
		t.Skipf("this disk drops a trailing space from a folder name: %v", err)
	}
	if _, err := os.Stat(filepath.Join(plain, "inner.txt")); err == nil {
		t.Skip("this disk drops a trailing space from a folder name")
	}

	listing, err := (&DesktopShell{}).ListLocalDirectory(spaced)
	if err != nil {
		t.Fatalf("ListLocalDirectory: %v", err)
	}
	if listing.Path != spaced || len(listing.Entries) != 1 || listing.Entries[0].Name != "inner.txt" {
		t.Fatalf("listing = %+v, want the folder with the space and its file", listing)
	}
}

// The path bar is free text, so a path that cannot be listed is a routine
// outcome the pane shows, never an application failure.
func TestListLocalDirectoryTreatsUnlistablePathsAsRoutine(t *testing.T) {
	home := setTestHome(t)
	file := filepath.Join(home, "file.txt")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, path := range map[string]string{
		"missing":  filepath.Join(home, "nope"),
		"relative": "Downloads",
		"a file":   file,
	} {
		_, err := (&DesktopShell{}).ListLocalDirectory(path)
		if err == nil {
			t.Errorf("%s: expected an error", name)
			continue
		}
		if status := errorstatus.Classify(err); !status.Expected {
			t.Errorf("%s: status = %+v, want an expected outcome", name, status)
		}
	}
}

// A browser builds the path of an entry from the listed folder's own path, and
// tells which separator this computer uses from how that path starts. That
// holds because the listed path is absolute and cleaned, whatever was asked
// for, even where a name holds the other system's separator.
func TestListLocalDirectoryReportsACleanAbsolutePath(t *testing.T) {
	odd := filepath.Join(t.TempDir(), `back\slash`)
	if err := os.Mkdir(odd, 0o755); err != nil {
		t.Skipf("this disk has no backslash in names: %v", err)
	}

	listing, err := (&DesktopShell{}).ListLocalDirectory(odd + string(filepath.Separator))

	if err != nil {
		t.Fatalf("ListLocalDirectory: %v", err)
	}
	if listing.Path != odd || !filepath.IsAbs(listing.Path) || listing.Parent != filepath.Dir(odd) {
		t.Fatalf("listing = %q under %q, want %q under %q", listing.Path, listing.Parent, odd, filepath.Dir(odd))
	}
}
