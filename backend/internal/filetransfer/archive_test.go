package filetransfer

import (
	"archive/tar"
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func readTarHeaders(t *testing.T, data []byte) []*tar.Header {
	t.Helper()
	var headers []*tar.Header
	reader := tar.NewReader(bytes.NewReader(data))
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return headers
		}
		if err != nil {
			t.Fatalf("reading tar: %v", err)
		}
		headers = append(headers, header)
	}
}

func TestWriteTarThenExtractRoundTripsADirectory(t *testing.T) {
	source := filepath.Join(t.TempDir(), "export")
	writeFile(t, filepath.Join(source, "a.txt"), "alpha")
	writeFile(t, filepath.Join(source, "nested", "b.bin"), "bravo!")
	if err := os.MkdirAll(filepath.Join(source, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}

	var archive bytes.Buffer
	var written int64
	if err := WriteTar(&archive, filepath.Dir(source), []string{"export"}, func(n int64) { written += n }); err != nil {
		t.Fatalf("WriteTar: %v", err)
	}
	if written != int64(len("alpha")+len("bravo!")) {
		t.Errorf("WriteTar reported %d content bytes, want 11", written)
	}

	dest := t.TempDir()
	var extracted int64
	result, err := Extract(&archive, dest, func(n int64) { extracted += n })
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if extracted != 11 || result.Bytes != 11 {
		t.Errorf("Extract reported %d / %d content bytes, want 11", extracted, result.Bytes)
	}
	if len(result.TopLevel) != 1 || result.TopLevel[0] != "export" {
		t.Errorf("TopLevel = %v, want [export]", result.TopLevel)
	}
	for path, want := range map[string]string{"export/a.txt": "alpha", "export/nested/b.bin": "bravo!"} {
		got, err := os.ReadFile(filepath.Join(dest, filepath.FromSlash(path)))
		if err != nil || string(got) != want {
			t.Errorf("%s = %q, %v; want %q", path, got, err, want)
		}
	}
	if info, err := os.Stat(filepath.Join(dest, "export", "empty")); err != nil || !info.IsDir() {
		t.Errorf("empty directory not recreated: %v", err)
	}
}

// An upload of several entries is one archive: each named entry under its own
// name, and nothing else from the folder.
func TestWriteTarArchivesOnlyTheNamedEntriesInOneStream(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "a.txt"), "alpha")
	writeFile(t, filepath.Join(dir, "conf", "b.yaml"), "bravo!")
	writeFile(t, filepath.Join(dir, "not-selected.txt"), "private")

	var archive bytes.Buffer
	var written int64
	if err := WriteTar(&archive, dir, []string{"a.txt", "conf"}, func(n int64) { written += n }); err != nil {
		t.Fatalf("WriteTar: %v", err)
	}
	if written != 11 {
		t.Errorf("WriteTar reported %d content bytes, want 11", written)
	}
	var names []string
	for _, header := range readTarHeaders(t, archive.Bytes()) {
		names = append(names, header.Name)
	}
	if want := []string{"a.txt", "conf/", "conf/b.yaml"}; !reflect.DeepEqual(names, want) {
		t.Fatalf("archived entries = %q, want %q", names, want)
	}
}

// A root process in the container would otherwise chown uploads to the local
// user's uid.
func TestWriteTarDoesNotCarryLocalOwnership(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "one.txt"), "x")
	var archive bytes.Buffer
	if err := WriteTar(&archive, dir, []string{"one.txt"}, nil); err != nil {
		t.Fatalf("WriteTar: %v", err)
	}
	headers := readTarHeaders(t, archive.Bytes())
	if len(headers) != 1 || headers[0].Name != "one.txt" {
		t.Fatalf("headers = %+v, want the single file named by its base name", headers)
	}
	header := headers[0]
	if header.Uid != 0 || header.Gid != 0 || header.Uname != "" || header.Gname != "" {
		t.Errorf("ownership leaked into the archive: uid=%d gid=%d uname=%q gname=%q", header.Uid, header.Gid, header.Uname, header.Gname)
	}
}

// Like `kubectl cp`, an upload carries a link as a link rather than a copy of
// what it points at.
func TestWriteTarKeepsSymlinksAsLinks(t *testing.T) {
	source := filepath.Join(t.TempDir(), "release")
	writeFile(t, filepath.Join(source, "v2.txt"), "two")
	if err := os.Symlink("v2.txt", filepath.Join(source, "current")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	var archive bytes.Buffer
	if err := WriteTar(&archive, filepath.Dir(source), []string{"release"}, nil); err != nil {
		t.Fatalf("WriteTar: %v", err)
	}
	for _, header := range readTarHeaders(t, archive.Bytes()) {
		if header.Name == "release/current" {
			if header.Typeflag != tar.TypeSymlink || header.Linkname != "v2.txt" {
				t.Fatalf("current = type %q -> %q, want a symlink to v2.txt", header.Typeflag, header.Linkname)
			}
			return
		}
	}
	t.Fatal("the symlink is missing from the archive")
}

func buildTar(t *testing.T, entries []tar.Header, bodies map[string]string) *bytes.Buffer {
	t.Helper()
	var buffer bytes.Buffer
	writer := tar.NewWriter(&buffer)
	for i := range entries {
		header := entries[i]
		body := bodies[header.Name]
		if header.Typeflag == tar.TypeReg {
			header.Size = int64(len(body))
		}
		if header.Mode == 0 {
			header.Mode = 0o644
		}
		if err := writer.WriteHeader(&header); err != nil {
			t.Fatal(err)
		}
		if _, err := writer.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return &buffer
}

func TestExtractRejectsEntriesThatEscapeTheDestination(t *testing.T) {
	for _, name := range []string{"../evil.txt", "ok/../../evil.txt", "/etc/evil.txt"} {
		root := t.TempDir()
		dest := filepath.Join(root, "dest")
		if err := os.Mkdir(dest, 0o755); err != nil {
			t.Fatal(err)
		}
		archive := buildTar(t, []tar.Header{{Name: name, Typeflag: tar.TypeReg}}, map[string]string{name: "pwned"})
		if _, err := Extract(archive, dest, nil); !errors.Is(err, ErrUnsafeArchive) {
			t.Errorf("Extract(%q) error = %v, want ErrUnsafeArchive", name, err)
		}
		if _, err := os.Stat(filepath.Join(root, "evil.txt")); err == nil {
			t.Errorf("Extract(%q) wrote outside the destination", name)
		}
	}
}

func TestExtractSkipsLinksAndSpecialFiles(t *testing.T) {
	dest := t.TempDir()
	archive := buildTar(t, []tar.Header{
		{Name: "./app/", Typeflag: tar.TypeDir, Mode: 0o755},
		{Name: "./app/real.log", Typeflag: tar.TypeReg},
		{Name: "./app/current", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"},
		{Name: "./app/hard", Typeflag: tar.TypeLink, Linkname: "./app/real.log"},
		{Name: "./app/fifo", Typeflag: tar.TypeFifo},
	}, map[string]string{"./app/real.log": "line"})

	result, err := Extract(archive, dest, nil)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if result.Skipped != 3 {
		t.Errorf("Skipped = %d, want 3 (symlink, hard link, fifo)", result.Skipped)
	}
	for _, name := range []string{"current", "hard", "fifo"} {
		if _, err := os.Lstat(filepath.Join(dest, "app", name)); err == nil {
			t.Errorf("%s was created; links and special files must be skipped", name)
		}
	}
	if got, err := os.ReadFile(filepath.Join(dest, "app", "real.log")); err != nil || string(got) != "line" {
		t.Errorf("real.log = %q, %v", got, err)
	}
}

// A symlink planted earlier in the same archive must not redirect a later
// entry outside the destination; links are never created, so it cannot.
func TestExtractDoesNotWriteThroughAnArchivedLink(t *testing.T) {
	root := t.TempDir()
	dest := filepath.Join(root, "dest")
	outside := filepath.Join(root, "outside")
	for _, dir := range []string{dest, outside} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	archive := buildTar(t, []tar.Header{
		{Name: "jump", Typeflag: tar.TypeSymlink, Linkname: outside},
		{Name: "jump/planted.txt", Typeflag: tar.TypeReg},
	}, map[string]string{"jump/planted.txt": "x"})

	if _, err := Extract(archive, dest, nil); err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if _, err := os.Stat(filepath.Join(outside, "planted.txt")); err == nil {
		t.Fatal("Extract wrote through an archived symlink")
	}
}

func TestCommitMovesStagedEntriesIntoPlace(t *testing.T) {
	dest := t.TempDir()
	staging, err := NewStaging(dest)
	if err != nil {
		t.Fatalf("NewStaging: %v", err)
	}
	writeFile(t, filepath.Join(staging, "heap.hprof"), "new")

	if err := Commit(staging, dest, []string{"heap.hprof"}, false); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(dest, "heap.hprof")); string(got) != "new" {
		t.Errorf("heap.hprof = %q, want new", got)
	}
	if _, err := os.Stat(staging); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("staging directory still present after Commit: %v", err)
	}
}

func TestCommitKeepsAnExistingFileUnlessOverwriteIsSet(t *testing.T) {
	dest := t.TempDir()
	writeFile(t, filepath.Join(dest, "heap.hprof"), "old")
	staging, err := NewStaging(dest)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(staging, "heap.hprof"), "new")

	if err := Commit(staging, dest, []string{"heap.hprof"}, false); !errors.Is(err, ErrDestinationExists) {
		t.Fatalf("Commit without overwrite error = %v, want ErrDestinationExists", err)
	}
	if got, _ := os.ReadFile(filepath.Join(dest, "heap.hprof")); string(got) != "old" {
		t.Fatalf("existing file was changed to %q", got)
	}

	if err := Commit(staging, dest, []string{"heap.hprof"}, true); err != nil {
		t.Fatalf("Commit with overwrite: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(dest, "heap.hprof")); string(got) != "new" {
		t.Fatalf("heap.hprof = %q after overwrite, want new", got)
	}
}

func TestDestinationExists(t *testing.T) {
	dest := t.TempDir()
	writeFile(t, filepath.Join(dest, "here"), "x")
	if exists, err := DestinationExists(dest, "here"); err != nil || !exists {
		t.Errorf("DestinationExists(here) = %v, %v; want true", exists, err)
	}
	if exists, err := DestinationExists(dest, "missing"); err != nil || exists {
		t.Errorf("DestinationExists(missing) = %v, %v; want false", exists, err)
	}
}
