package filetransfer

import (
	"archive/tar"
	"bytes"
	"errors"
	"io"
	"io/fs"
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
// A link inside a copied folder stays a link: only the entries that were named
// are followed.
func TestWriteTarKeepsLinksInsideAFolderAsLinks(t *testing.T) {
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

// A named entry that is a link is archived as what it points to, under the
// link's own name: a file's content, or a folder's whole tree.
func TestWriteTarFollowsANamedLink(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "release", "v2.txt"), "two")
	if err := os.Symlink(filepath.Join("release", "v2.txt"), filepath.Join(dir, "current.txt")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := os.Symlink("release", filepath.Join(dir, "latest")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("v2.txt", filepath.Join(dir, "release", "inner")); err != nil {
		t.Fatal(err)
	}

	var archive bytes.Buffer
	var written int64
	if err := WriteTar(&archive, dir, []string{"current.txt", "latest"}, func(n int64) { written += n }); err != nil {
		t.Fatalf("WriteTar: %v", err)
	}
	got := map[string]byte{}
	for _, header := range readTarHeaders(t, archive.Bytes()) {
		got[header.Name] = header.Typeflag
	}
	want := map[string]byte{
		"current.txt":   tar.TypeReg,
		"latest/":       tar.TypeDir,
		"latest/v2.txt": tar.TypeReg,
		"latest/inner":  tar.TypeSymlink,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("archive entries = %v, want %v", got, want)
	}
	if written != 6 {
		t.Errorf("content bytes = %d, want both copies of the 3-byte file", written)
	}
}

func TestWriteTarFailsForANamedLinkThatPointsNowhere(t *testing.T) {
	dir := t.TempDir()
	if err := os.Symlink("gone", filepath.Join(dir, "broken")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := WriteTar(io.Discard, dir, []string{"broken"}, nil); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("WriteTar error = %v, want a not-exist error", err)
	}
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
		{Name: "./app/fifo", Typeflag: tar.TypeFifo},
		{Name: "./latest", Typeflag: tar.TypeSymlink, Linkname: "app"},
	}, map[string]string{"./app/real.log": "line"})

	result, err := Extract(archive, dest, nil)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if result.Skipped != 3 {
		t.Errorf("Skipped = %d, want 3 (two symlinks, fifo)", result.Skipped)
	}
	// Only a link that was itself named to the archive can be followed later.
	if !reflect.DeepEqual(result.Links, []string{"latest"}) {
		t.Errorf("Links = %v, want the one top-level link", result.Links)
	}
	for _, name := range []string{"app/current", "app/fifo", "latest"} {
		if _, err := os.Lstat(filepath.Join(dest, filepath.FromSlash(name))); err == nil {
			t.Errorf("%s was created; links and special files must be skipped", name)
		}
	}
	if got, err := os.ReadFile(filepath.Join(dest, "app", "real.log")); err != nil || string(got) != "line" {
		t.Errorf("real.log = %q, %v", got, err)
	}
}

// tar archives a second name for a file it already archived (a hard link, or
// with -h a second link to the same file) as a reference to the first. That
// name is a file the user asked for, so it lands as a copy; no link is made.
func TestExtractCopiesAFileArchivedUnderASecondName(t *testing.T) {
	dest := t.TempDir()
	archive := buildTar(t, []tar.Header{
		{Name: "./app.yaml", Typeflag: tar.TypeReg},
		{Name: "./same.yaml", Typeflag: tar.TypeLink, Linkname: "./app.yaml"},
	}, map[string]string{"./app.yaml": "key: 1"})

	var counted int64
	result, err := Extract(archive, dest, func(n int64) { counted += n })
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if result.Skipped != 0 || result.Bytes != 12 || counted != 12 {
		t.Errorf("result = %+v (counted %d), want both files counted and none skipped", result, counted)
	}
	if !reflect.DeepEqual(result.TopLevel, []string{"app.yaml", "same.yaml"}) {
		t.Errorf("TopLevel = %v, want both names", result.TopLevel)
	}
	info, err := os.Lstat(filepath.Join(dest, "same.yaml"))
	if err != nil || !info.Mode().IsRegular() {
		t.Fatalf("same.yaml = %v, %v; want a regular file", info, err)
	}
	if got, _ := os.ReadFile(filepath.Join(dest, "same.yaml")); string(got) != "key: 1" {
		t.Errorf("same.yaml = %q, want the first file's content", got)
	}
}

// On a disk that ignores case, a second name that differs only by case is the
// file that is already there. Copying it onto itself would empty it; the
// content must survive on every filesystem.
func TestExtractKeepsAFileWhoseSecondNameIsTheSameFileHere(t *testing.T) {
	dest := t.TempDir()
	archive := buildTar(t, []tar.Header{
		{Name: "./d/readme", Typeflag: tar.TypeReg},
		{Name: "./d/README", Typeflag: tar.TypeLink, Linkname: "./d/readme"},
	}, map[string]string{"./d/readme": "content"})

	if _, err := Extract(archive, dest, nil); err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(dest, "d", "readme")); err != nil || string(got) != "content" {
		t.Errorf("readme = %q, %v; want its content kept", got, err)
	}
}

// The reference comes from the container too. One that leaves the destination
// is refused like any other entry; one to something that was not extracted
// has nothing to copy.
func TestExtractDoesNotFollowASecondNameOutOfTheArchive(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "secret.txt"), "secret")
	for _, linkname := range []string{"../secret.txt", filepath.Join(root, "secret.txt")} {
		dest := filepath.Join(root, "dest")
		if err := os.MkdirAll(dest, 0o755); err != nil {
			t.Fatal(err)
		}
		archive := buildTar(t, []tar.Header{{Name: "./copy.txt", Typeflag: tar.TypeLink, Linkname: linkname}}, nil)
		if _, err := Extract(archive, dest, nil); !errors.Is(err, ErrUnsafeArchive) {
			t.Errorf("Extract(link to %q) error = %v, want ErrUnsafeArchive", linkname, err)
		}
		if _, err := os.Lstat(filepath.Join(dest, "copy.txt")); err == nil {
			t.Errorf("link to %q was written", linkname)
		}
	}

	dest := t.TempDir()
	archive := buildTar(t, []tar.Header{
		{Name: "./dir/", Typeflag: tar.TypeDir, Mode: 0o755},
		{Name: "./missing.txt", Typeflag: tar.TypeLink, Linkname: "./never-archived.txt"},
		{Name: "./folder.txt", Typeflag: tar.TypeLink, Linkname: "./dir"},
	}, nil)
	result, err := Extract(archive, dest, nil)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if result.Skipped != 2 || !reflect.DeepEqual(result.TopLevel, []string{"dir"}) {
		t.Errorf("result = %+v, want both references skipped", result)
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
