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
	"strings"
	"testing"
)

func openTestDestination(t *testing.T, dir string, replace []string) *Destination {
	t.Helper()
	destination, err := OpenDestination(dir, replace)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = destination.Close() })
	return destination
}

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
	if err := WriteTar(&archive, TarSource{Dir: filepath.Dir(source), Names: []string{"export"}, OnBytes: func(n int64) { written += n }}); err != nil {
		t.Fatalf("WriteTar: %v", err)
	}
	if written != int64(len("alpha")+len("bravo!")) {
		t.Errorf("WriteTar reported %d content bytes, want 11", written)
	}

	dest := t.TempDir()
	var extracted int64
	result, err := openTestDestination(t, dest, nil).Extract(&archive, []string{"export"}, func(n int64) { extracted += n })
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
	if err := WriteTar(&archive, TarSource{Dir: dir, Names: []string{"a.txt", "conf"}, OnBytes: func(n int64) { written += n }}); err != nil {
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
	if err := WriteTar(&archive, TarSource{Dir: dir, Names: []string{"one.txt"}}); err != nil {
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
	if err := WriteTar(&archive, TarSource{Dir: filepath.Dir(source), Names: []string{"release"}}); err != nil {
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
	if err := WriteTar(&archive, TarSource{Dir: dir, Names: []string{"current.txt", "latest"}, OnBytes: func(n int64) { written += n }}); err != nil {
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
	if err := WriteTar(io.Discard, TarSource{Dir: dir, Names: []string{"broken"}}); !errors.Is(err, fs.ErrNotExist) {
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
		// Only a file has content; a second name for one shares its name here.
		if header.Typeflag != tar.TypeReg {
			continue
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
		// Every first segment is allowed, so only the escape can refuse these.
		if _, err := openTestDestination(t, dest, nil).Extract(archive, []string{"..", "ok", "etc"}, nil); !errors.Is(err, ErrUnsafeArchive) {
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

	result, err := openTestDestination(t, dest, nil).Extract(archive, []string{"app", "latest"}, nil)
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
	result, err := openTestDestination(t, dest, nil).Extract(archive, []string{"app.yaml", "same.yaml"}, func(n int64) { counted += n })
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

func TestDownloadRefusesTwoSourcePathsThatLandOnOneFile(t *testing.T) {
	dir := t.TempDir()
	first := filepath.Join(dir, "first.txt")
	second := filepath.Join(dir, "second.txt")
	writeFile(t, first, "original")
	if err := os.Link(first, second); err != nil {
		t.Fatal(err)
	}
	names := []string{"first.txt", "second.txt"}
	destination := openTestDestination(t, dir, names)
	archive := func(name, body string) io.Reader {
		return buildTar(t, []tar.Header{{Name: name, Typeflag: tar.TypeReg}}, map[string]string{name: body})
	}
	if _, err := destination.Extract(archive("first.txt", "one"), names, nil); err != nil {
		t.Fatalf("first archive: %v", err)
	}
	_, err := destination.Extract(archive("second.txt", "two"), names, nil)
	if err == nil || !strings.Contains(err.Error(), "first.txt") || !strings.Contains(err.Error(), "second.txt") {
		t.Errorf("second archive: %v, want name collision", err)
	}
	if got, err := os.ReadFile(first); err != nil || string(got) != "one" {
		t.Errorf("first file = %q, %v; want one", got, err)
	}
}

// A repeated reference to its own path keeps the content. Two different paths
// that the destination cannot tell apart must fail and still keep that content.
func TestExtractKeepsAFileWhoseSecondNameIsTheSameFileHere(t *testing.T) {
	for _, linked := range []string{"./d/readme", "./d/README"} {
		dest := t.TempDir()
		archive := buildTar(t, []tar.Header{
			{Name: "./d/readme", Typeflag: tar.TypeReg},
			{Name: linked, Typeflag: tar.TypeLink, Linkname: "./d/readme"},
		}, map[string]string{"./d/readme": "content"})

		_, err := openTestDestination(t, dest, nil).Extract(archive, []string{"d"}, nil)
		if collides := linked == "./d/README" && ignoresCase(t, dest); (err != nil) != collides {
			t.Errorf("%s: Extract: %v, collision expected: %t", linked, err, collides)
		}
		if got, err := os.ReadFile(filepath.Join(dest, "d", "readme")); err != nil || string(got) != "content" {
			t.Errorf("%s: readme = %q, %v; want its content kept", linked, got, err)
		}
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
		if _, err := openTestDestination(t, dest, nil).Extract(archive, []string{"copy.txt"}, nil); !errors.Is(err, ErrUnsafeArchive) {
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
	result, err := openTestDestination(t, dest, nil).Extract(archive, []string{"dir", "missing.txt", "folder.txt"}, nil)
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

	if _, err := openTestDestination(t, dest, nil).Extract(archive, []string{"jump"}, nil); err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if _, err := os.Stat(filepath.Join(outside, "planted.txt")); err == nil {
		t.Fatal("Extract wrote through an archived symlink")
	}
}

func TestDownloadKeepsWritesInTheSelectedFolder(t *testing.T) {
	root := t.TempDir()
	dest := filepath.Join(root, "downloads")
	if err := os.Mkdir(dest, 0o755); err != nil {
		t.Fatal(err)
	}
	protected := filepath.Join(root, "notes.txt")
	writeFile(t, protected, "keep")
	if err := os.Symlink(filepath.Join("..", "notes.txt"), filepath.Join(dest, "notes.txt")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	archive := buildTar(t, []tar.Header{{Name: "notes.txt", Typeflag: tar.TypeReg}}, map[string]string{"notes.txt": "copy"})

	if _, err := openTestDestination(t, dest, []string{"notes.txt"}).Extract(archive, []string{"notes.txt"}, nil); err == nil {
		t.Error("the copy should refuse a destination outside the selected folder")
	}
	if got, err := os.ReadFile(protected); err != nil || string(got) != "keep" {
		t.Errorf("file outside the destination = %q, %v; want original content", got, err)
	}
}

func TestDownloadFollowsARelativeLinkWithinTheSelectedFolder(t *testing.T) {
	dest := t.TempDir()
	target := filepath.Join(dest, "local-notes.txt")
	writeFile(t, target, "old")
	if err := os.Symlink("local-notes.txt", filepath.Join(dest, "notes.txt")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	archive := buildTar(t, []tar.Header{{Name: "notes.txt", Typeflag: tar.TypeReg}}, map[string]string{"notes.txt": "copy"})
	if _, err := openTestDestination(t, dest, []string{"notes.txt"}).Extract(archive, []string{"notes.txt"}, nil); err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != "copy" {
		t.Errorf("file in the selected folder = %q, %v; want downloaded content", got, err)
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

// ignoresCase reports whether dir is on a disk where names that differ only
// by case are one entry, as macOS and Windows disks are by default.
func ignoresCase(t *testing.T, dir string) bool {
	t.Helper()
	probe := filepath.Join(dir, "case-probe")
	writeFile(t, probe, "")
	defer os.Remove(probe)
	_, err := os.Lstat(filepath.Join(dir, "CASE-PROBE"))
	return err == nil
}

func TestExistingDestinationsNamesEveryEntryThatIsTaken(t *testing.T) {
	dest := t.TempDir()
	writeFile(t, filepath.Join(dest, "a.txt"), "x")
	writeFile(t, filepath.Join(dest, "logs", "app.log"), "x")
	if err := os.Symlink("nowhere", filepath.Join(dest, "dangling")); err != nil {
		t.Fatal(err)
	}

	got, err := ExistingDestinations(dest, []string{"a.txt", "new.txt", "logs", "dangling"})

	if want := []string{"a.txt", "logs", "dangling"}; err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("ExistingDestinations = %q, %v; want %q", got, err, want)
	}
}

// On a disk that ignores case a name is taken by an entry spelled differently.
func TestExistingDestinationsSeesANameTakenInAnotherCase(t *testing.T) {
	dest := t.TempDir()
	if !ignoresCase(t, dest) {
		t.Skip("this disk tells names apart by case")
	}
	writeFile(t, filepath.Join(dest, "report.txt"), "x")

	got, err := ExistingDestinations(dest, []string{"REPORT.txt"})

	if want := []string{"REPORT.txt"}; err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("ExistingDestinations = %q, %v; want %q", got, err, want)
	}
}

// tar lists a folder before what is in it, but an archive may also name the
// folder after its files, or more than once. That is one folder.
func TestExtractAcceptsAFolderNamedAgainUnderTheSameSpelling(t *testing.T) {
	dir := t.TempDir()
	archive := buildTar(t, []tar.Header{
		{Name: "./project/logs/one.txt", Typeflag: tar.TypeReg},
		{Name: "./project/logs/", Typeflag: tar.TypeDir, Mode: 0o755},
		{Name: "./project/", Typeflag: tar.TypeDir, Mode: 0o755},
		{Name: "./project/logs/two.txt", Typeflag: tar.TypeReg},
	}, map[string]string{"./project/logs/one.txt": "1", "./project/logs/two.txt": "2"})

	if _, err := openTestDestination(t, dir, nil).Extract(archive, []string{"project"}, func(int64) {}); err != nil {
		t.Fatalf("Extract: %v", err)
	}
	for name, want := range map[string]string{"one.txt": "1", "two.txt": "2"} {
		if got, err := os.ReadFile(filepath.Join(dir, "project", "logs", name)); err != nil || string(got) != want {
			t.Errorf("project/logs/%s = %q, %v; want %q", name, got, err, want)
		}
	}
}

// A download lands in a folder the user already has things in, the way
// `kubectl cp` does: a folder that is there is added to, and a file that is
// there is written over. What the archive does not name is left alone.
func TestExtractAddsToWhatIsAlreadyThere(t *testing.T) {
	dest := t.TempDir()
	writeFile(t, filepath.Join(dest, "conf", "app.yaml"), "the old and longer content")
	writeFile(t, filepath.Join(dest, "conf", "kept.yaml"), "kept")
	writeFile(t, filepath.Join(dest, "notes.txt"), "the old and longer notes")
	writeFile(t, filepath.Join(dest, "beside.txt"), "beside")
	archive := buildTar(t, []tar.Header{
		{Name: "./conf/", Typeflag: tar.TypeDir, Mode: 0o755},
		{Name: "./conf/app.yaml", Typeflag: tar.TypeReg},
		{Name: "./conf/sub/new.yaml", Typeflag: tar.TypeReg},
		{Name: "./notes.txt", Typeflag: tar.TypeReg},
	}, map[string]string{"./conf/app.yaml": "new", "./conf/sub/new.yaml": "added", "./notes.txt": "new notes"})

	result, err := openTestDestination(t, dest, []string{"conf", "notes.txt"}).Extract(archive, []string{"conf", "notes.txt"}, nil)

	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if want := []string{"conf", "notes.txt"}; !reflect.DeepEqual(result.TopLevel, want) {
		t.Errorf("TopLevel = %q, want %q", result.TopLevel, want)
	}
	for name, want := range map[string]string{
		"conf/app.yaml": "new", "conf/kept.yaml": "kept", "conf/sub/new.yaml": "added",
		"notes.txt": "new notes", "beside.txt": "beside",
	} {
		if got, err := os.ReadFile(filepath.Join(dest, filepath.FromSlash(name))); err != nil || string(got) != want {
			t.Errorf("%s = %q, %v; want %q", name, got, err, want)
		}
	}
}

// The archive comes from the container. It may only write under the names
// that were asked for: anything else, such as a file planted beside them in
// the folder the user chose, is refused before it is written.
func TestExtractRefusesAnEntryThatWasNotAskedFor(t *testing.T) {
	for _, planted := range []tar.Header{
		{Name: "./.zshrc", Typeflag: tar.TypeReg},
		{Name: "./.ssh/authorized_keys", Typeflag: tar.TypeReg},
		{Name: "./.config/", Typeflag: tar.TypeDir, Mode: 0o755},
		{Name: "./.profile", Typeflag: tar.TypeLink, Linkname: "./app.log"},
	} {
		dest := t.TempDir()
		archive := buildTar(t, []tar.Header{{Name: "./app.log", Typeflag: tar.TypeReg}, planted},
			map[string]string{"./app.log": "log", planted.Name: "planted"})

		_, err := openTestDestination(t, dest, nil).Extract(archive, []string{"app.log"}, nil)

		if !errors.Is(err, ErrUnsafeArchive) {
			t.Errorf("%s: Extract error = %v, want ErrUnsafeArchive", planted.Name, err)
		}
		entries, readErr := os.ReadDir(dest)
		if readErr != nil || len(entries) != 1 || entries[0].Name() != "app.log" {
			t.Errorf("%s: destination holds %v (%v), want only app.log", planted.Name, entries, readErr)
		}
	}
}

// Agreeing to replace a name does not turn what is there into another kind of
// entry: a folder where a file is, or a file where a folder is, fails as this
// computer's refusal and leaves what was there as it was.
func TestExtractFailsWhenWhatIsThereIsOfAnotherKind(t *testing.T) {
	cases := map[string]tar.Header{
		"a folder where a file is": {Name: "./notes/", Typeflag: tar.TypeDir, Mode: 0o755},
		"a file where a folder is": {Name: "./conf", Typeflag: tar.TypeReg},
	}
	for name, entry := range cases {
		dest := t.TempDir()
		writeFile(t, filepath.Join(dest, "notes"), "a file")
		writeFile(t, filepath.Join(dest, "conf", "app.yaml"), "in a folder")
		archive := buildTar(t, []tar.Header{entry}, map[string]string{entry.Name: "new"})

		_, err := openTestDestination(t, dest, []string{"notes", "conf"}).Extract(archive, []string{"notes", "conf"}, nil)

		var pathErr *fs.PathError
		if !errors.As(err, &pathErr) {
			t.Errorf("%s: Extract error = %v, want a failure of this computer's filesystem", name, err)
		}
		for file, want := range map[string]string{"notes": "a file", "conf/app.yaml": "in a folder"} {
			if got, err := os.ReadFile(filepath.Join(dest, filepath.FromSlash(file))); err != nil || string(got) != want {
				t.Errorf("%s: %s = %q, %v; want it as it was", name, file, got, err)
			}
		}
	}
}

// A second name refers to a file earlier in the same archive. A file that was
// in the folder already is not one of those, whatever the archive says: it is
// the user's, and is never copied under another name.
func TestExtractDoesNotCopyAFileThatWasAlreadyThere(t *testing.T) {
	dest := t.TempDir()
	writeFile(t, filepath.Join(dest, "mine.txt"), "mine")
	archive := buildTar(t, []tar.Header{
		{Name: "./copy.txt", Typeflag: tar.TypeLink, Linkname: "./mine.txt"},
	}, nil)

	result, err := openTestDestination(t, dest, nil).Extract(archive, []string{"copy.txt"}, nil)

	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if result.Skipped != 1 {
		t.Errorf("Skipped = %d, want the reference left out", result.Skipped)
	}
	if _, err := os.Lstat(filepath.Join(dest, "copy.txt")); err == nil {
		t.Error("a file that was already there was copied under another name")
	}
}

// cutOffAfter is a stream whose reader stops taking bytes after a number of them.
type cutOffAfter struct {
	left    int
	stopped error
}

func (c *cutOffAfter) Write(p []byte) (int, error) {
	if len(p) > c.left {
		taken := c.left
		c.left = 0
		return taken, c.stopped
	}
	c.left -= len(p)
	return len(p), nil
}

// A reader that stops before it has every entry has an incomplete archive. One
// that stops after them lacks only the marker that closes it, and WriteTar
// tells the two apart.
func TestWriteTarTellsAMissingEndMarkerFromAMissingEntry(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "a.txt"), "alpha")
	stopped := errors.New("reader stopped")
	source := TarSource{Dir: dir, Names: []string{"a.txt"}}

	// One header block and one block of content are the whole entry.
	err := WriteTar(&cutOffAfter{left: 1024, stopped: stopped}, source)
	if !errors.Is(err, ErrEndMarkerUnwritten) || !errors.Is(err, stopped) {
		t.Fatalf("stopped after the entry: error = %v, want ErrEndMarkerUnwritten", err)
	}

	err = WriteTar(&cutOffAfter{left: 600, stopped: stopped}, source)
	if !errors.Is(err, stopped) || errors.Is(err, ErrEndMarkerUnwritten) {
		t.Fatalf("stopped inside the entry: error = %v, want the reader's error alone", err)
	}
}

// A caller that asked for names can tell one that arrived and holds nothing
// copyable from one that never arrived: the first is listed.
func TestExtractListsTheRootEntriesItSkipped(t *testing.T) {
	dest := t.TempDir()
	archive := buildTar(t, []tar.Header{
		{Name: "./kept.txt", Typeflag: tar.TypeReg},
		{Name: "./current", Typeflag: tar.TypeSymlink, Linkname: "kept.txt"},
		{Name: "./pipe", Typeflag: tar.TypeFifo},
		{Name: "./d/inner", Typeflag: tar.TypeSymlink, Linkname: "x"},
	}, map[string]string{"./kept.txt": "k"})

	result, err := openTestDestination(t, dest, nil).Extract(archive, []string{"kept.txt", "current", "pipe", "d"}, nil)

	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if want := []string{"current", "pipe"}; !reflect.DeepEqual(result.SkippedTop, want) {
		t.Fatalf("SkippedTop = %q, want %q", result.SkippedTop, want)
	}
}
