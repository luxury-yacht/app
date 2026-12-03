package filetransfer

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func writeFile(t *testing.T, path string, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestListLocalReportsKindsAndSizes(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "notes.md"), "12345")
	writeFile(t, filepath.Join(dir, "sub", "inner.txt"), "x")
	if err := os.Symlink(filepath.Join(dir, "notes.md"), filepath.Join(dir, "link")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	entries, err := ListLocal(dir)
	if err != nil {
		t.Fatalf("ListLocal: %v", err)
	}
	byName := map[string]Entry{}
	for _, entry := range entries {
		byName[entry.Name] = entry
	}
	if got := byName["notes.md"]; got.Kind != KindFile || got.Size != 5 || !got.HasDetails || got.ModifiedUnix == 0 {
		t.Errorf("notes.md = %+v, want a 5-byte file with details", got)
	}
	if got := byName["sub"]; got.Kind != KindDirectory {
		t.Errorf("sub = %+v, want a directory", got)
	}
	// A link reports what it points to, with that file's size.
	if got := byName["link"]; got.Kind != KindSymlink || got.LinkTo != KindFile || got.Size != 5 {
		t.Errorf("link = %+v, want a symlink to a 5-byte file", got)
	}
	if len(entries) != 3 {
		t.Errorf("got %d entries, want 3", len(entries))
	}
}

func TestListLocalSaysWhatLinksPointTo(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "release", "v2.txt"), "two")
	if err := os.Symlink("release", filepath.Join(dir, "current")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := os.Symlink("gone", filepath.Join(dir, "broken")); err != nil {
		t.Fatal(err)
	}

	entries, err := ListLocal(dir)
	if err != nil {
		t.Fatalf("ListLocal: %v", err)
	}
	linkTo := map[string]EntryKind{}
	for _, entry := range entries {
		if entry.Kind == KindSymlink {
			linkTo[entry.Name] = entry.LinkTo
		}
	}
	// A broken link points at nothing a copy could take.
	if want := map[string]EntryKind{"current": KindDirectory, "broken": ""}; !reflect.DeepEqual(linkTo, want) {
		t.Fatalf("link targets = %v, want %v", linkTo, want)
	}
}

func TestLocalSizeFollowsTheNamedLink(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "release", "v2.txt"), "two")
	writeFile(t, filepath.Join(dir, "release", "notes.md"), "12345")
	if err := os.Symlink("release", filepath.Join(dir, "current")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if size, err := LocalSize(context.Background(), filepath.Join(dir, "current")); err != nil || size != 8 {
		t.Fatalf("LocalSize = %d, %v; want the 8 bytes under the folder the link points to", size, err)
	}
}

func TestListLocalMarksDotNamesHidden(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, ".env"), "x")
	writeFile(t, filepath.Join(dir, ".config", "inner.txt"), "x")
	writeFile(t, filepath.Join(dir, "visible.txt"), "x")

	entries, err := ListLocal(dir)
	if err != nil {
		t.Fatalf("ListLocal: %v", err)
	}
	hidden := map[string]bool{}
	for _, entry := range entries {
		hidden[entry.Name] = entry.Hidden
	}
	want := map[string]bool{".env": true, ".config": true, "visible.txt": false}
	if len(hidden) != len(want) {
		t.Fatalf("hidden = %v, want %v", hidden, want)
	}
	for name, expected := range want {
		if hidden[name] != expected {
			t.Errorf("%s hidden = %v, want %v", name, hidden[name], expected)
		}
	}
}

func TestListLocalFailsForAFile(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "f")
	writeFile(t, file, "x")
	if _, err := ListLocal(file); err == nil {
		t.Fatal("ListLocal on a file must fail")
	}
}

func TestLocalSizeSumsRegularFiles(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "a"), "123")
	writeFile(t, filepath.Join(dir, "nested", "b"), "4567")

	if got, err := LocalSize(context.Background(), dir); err != nil || got != 7 {
		t.Fatalf("LocalSize(context.Background(), dir) = %d, %v; want 7", got, err)
	}
	if got, err := LocalSize(context.Background(), filepath.Join(dir, "a")); err != nil || got != 3 {
		t.Fatalf("LocalSize(file) = %d, %v; want 3", got, err)
	}
}

// Measuring a large folder takes time, and the copy it is for can be cancelled
// meanwhile. The walk stops then instead of running to the end.
func TestLocalSizeStopsWhenItsCopyIsCancelled(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a"), []byte("abc"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := LocalSize(ctx, dir); !errors.Is(err, context.Canceled) {
		t.Fatalf("LocalSize of a cancelled copy = %v, want context.Canceled", err)
	}
}
