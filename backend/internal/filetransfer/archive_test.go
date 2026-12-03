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

// A second name can be the file that is already there: the very same name, or
// on a disk that ignores case one that differs only by case. Copying a file
// onto itself would empty it; its content must survive either way. The same
// name again is nothing new to write. Another spelling is a second entry that
// this disk cannot hold, so it is refused, as two such files are.
func TestExtractKeepsAFileWhoseSecondNameIsTheSameFileHere(t *testing.T) {
	for linked, clashesWhereCaseIsIgnored := range map[string]bool{"./d/readme": false, "./d/README": true} {
		dest := t.TempDir()
		archive := buildTar(t, []tar.Header{
			{Name: "./d/readme", Typeflag: tar.TypeReg},
			{Name: linked, Typeflag: tar.TypeLink, Linkname: "./d/readme"},
		}, map[string]string{"./d/readme": "content"})

		_, err := Extract(archive, dest, nil)

		if clashesWhereCaseIsIgnored && ignoresCase(t, dest) {
			if !errors.Is(err, ErrNameClash) {
				t.Errorf("%s: Extract error = %v, want ErrNameClash", linked, err)
			}
		} else if err != nil {
			t.Errorf("%s: Extract: %v", linked, err)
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

	if err := Commit(staging, dest, []string{"heap.hprof"}, nil); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(dest, "heap.hprof")); string(got) != "new" {
		t.Errorf("heap.hprof = %q, want new", got)
	}
	if _, err := os.Stat(staging); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("staging directory still present after Commit: %v", err)
	}
}

func TestCommitKeepsAnExistingFileUnlessItsNameWasAgreed(t *testing.T) {
	dest := t.TempDir()
	writeFile(t, filepath.Join(dest, "heap.hprof"), "old")
	staging, err := NewStaging(dest)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(staging, "heap.hprof"), "new")

	if err := Commit(staging, dest, []string{"heap.hprof"}, nil); !errors.Is(err, ErrDestinationExists) {
		t.Fatalf("Commit with nothing agreed: error = %v, want ErrDestinationExists", err)
	}
	if got, _ := os.ReadFile(filepath.Join(dest, "heap.hprof")); string(got) != "old" {
		t.Fatalf("existing file was changed to %q", got)
	}

	if err := Commit(staging, dest, []string{"heap.hprof"}, []string{"heap.hprof"}); err != nil {
		t.Fatalf("Commit with the name agreed: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(dest, "heap.hprof")); string(got) != "new" {
		t.Fatalf("heap.hprof = %q after the agreed replace, want new", got)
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

// stagedFor creates a staging folder in dest holding the given files.
func stagedFor(t *testing.T, dest string, files map[string]string) string {
	t.Helper()
	staging, err := NewStaging(dest)
	if err != nil {
		t.Fatalf("NewStaging: %v", err)
	}
	for name, content := range files {
		writeFile(t, filepath.Join(staging, name), content)
	}
	return staging
}

// filesIn reads every regular file directly in dir, by name.
func filesIn(t *testing.T, dir string) map[string]string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for _, entry := range entries {
		if entry.Type().IsRegular() {
			content, err := os.ReadFile(filepath.Join(dir, entry.Name()))
			if err != nil {
				t.Fatal(err)
			}
			files[entry.Name()] = string(content)
		}
	}
	return files
}

// A commit that cannot finish must leave the destination as it found it: an
// entry it was about to replace is data the user still has.
func TestCommitChangesNothingWhenAStagedEntryIsMissing(t *testing.T) {
	dest := t.TempDir()
	writeFile(t, filepath.Join(dest, "a.txt"), "old-a")
	writeFile(t, filepath.Join(dest, "b.txt"), "old-b")
	staging := stagedFor(t, dest, map[string]string{"a.txt": "new-a"})

	if err := Commit(staging, dest, []string{"a.txt", "b.txt"}, []string{"a.txt", "b.txt"}); err == nil {
		t.Fatal("Commit succeeded with a staged entry missing")
	}
	if got, want := filesIn(t, dest), map[string]string{"a.txt": "old-a", "b.txt": "old-b"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("destination = %q, want it untouched: %q", got, want)
	}
}

func TestCommitPutsBackWhatItReplacedWhenALaterEntryCannotBePlaced(t *testing.T) {
	dest := t.TempDir()
	writeFile(t, filepath.Join(dest, "a.txt"), "old-a")
	writeFile(t, filepath.Join(dest, "b.txt"), "old-b")
	staging := stagedFor(t, dest, map[string]string{"a.txt": "new-a", "b.txt": "new-b", "c.txt": "new-c"})
	// The disk fails as the last staged entry is moved into place.
	failure := errors.New("disk failed")
	moves := committer{removeAll: os.RemoveAll, move: func(from, to string) (movedEntry, error) {
		if from == filepath.Join(staging, "c.txt") {
			return movedEntry{}, failure
		}
		return moveInto(from, to)
	}}

	err := moves.commit(staging, dest, []string{"a.txt", "b.txt", "c.txt"}, []string{"a.txt", "b.txt"})

	if !errors.Is(err, failure) {
		t.Fatalf("commit error = %v, want the disk failure", err)
	}
	if got, want := filesIn(t, dest), map[string]string{"a.txt": "old-a", "b.txt": "old-b"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("destination = %q, want the originals back and nothing new: %q", got, want)
	}
	// Only the staging folder, which the caller removes, is left beside them.
	if entries, _ := os.ReadDir(dest); len(entries) != 3 {
		t.Fatalf("destination holds %d entries, want the two files and the staging folder", len(entries))
	}
}

func TestCommitReplacesSeveralEntriesAndLeavesNothingElseBehind(t *testing.T) {
	dest := t.TempDir()
	writeFile(t, filepath.Join(dest, "a.txt"), "old-a")
	writeFile(t, filepath.Join(dest, "logs", "old.log"), "old")
	staging := stagedFor(t, dest, map[string]string{"a.txt": "new-a", "logs/new.log": "new", "c.txt": "new-c"})

	if err := Commit(staging, dest, []string{"a.txt", "logs", "c.txt"}, []string{"a.txt", "logs", "c.txt"}); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if got, want := filesIn(t, dest), map[string]string{"a.txt": "new-a", "c.txt": "new-c"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("destination files = %q, want %q", got, want)
	}
	// A replaced folder is replaced whole, and neither the staging folder nor
	// what was set aside stays behind.
	if got, want := filesIn(t, filepath.Join(dest, "logs")), map[string]string{"new.log": "new"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("logs = %q, want %q", got, want)
	}
	if entries, _ := os.ReadDir(dest); len(entries) != 3 {
		t.Fatalf("destination holds %d entries, want only the three copied", len(entries))
	}
}

// Two names that are one entry cannot both land. Hard links stand in for a
// disk that ignores case here, so the refusal is checked on every platform.
func TestCommitRefusesTwoNamesThatAreOneEntry(t *testing.T) {
	dest := t.TempDir()
	writeFile(t, filepath.Join(dest, "report.txt"), "old")
	staging := stagedFor(t, dest, map[string]string{"report.txt": "new"})
	if err := os.Link(filepath.Join(staging, "report.txt"), filepath.Join(staging, "report-again.txt")); err != nil {
		t.Skipf("hard links are not available here: %v", err)
	}

	err := Commit(staging, dest, []string{"report.txt", "report-again.txt"}, []string{"report.txt", "report-again.txt"})

	if !errors.Is(err, ErrNameClash) {
		t.Fatalf("Commit error = %v, want ErrNameClash", err)
	}
	if got, want := filesIn(t, dest), map[string]string{"report.txt": "old"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("destination = %q, want it untouched: %q", got, want)
	}
}

// The reviewer's case: on a disk that ignores case, folders named Logs and
// logs are staged as one folder. Replacing an existing one must not lose it.
func TestCommitRefusesNamesThatDifferOnlyByCaseOnADiskThatIgnoresCase(t *testing.T) {
	dest := t.TempDir()
	if !ignoresCase(t, dest) {
		t.Skip("this disk tells names apart by case")
	}
	writeFile(t, filepath.Join(dest, "logs", "kept.log"), "old")
	staging := stagedFor(t, dest, map[string]string{"Logs/a.log": "new", "logs/b.log": "new"})

	err := Commit(staging, dest, []string{"Logs", "logs"}, []string{"Logs", "logs"})

	if !errors.Is(err, ErrNameClash) {
		t.Fatalf("Commit error = %v, want ErrNameClash", err)
	}
	if got, want := filesIn(t, filepath.Join(dest, "logs")), map[string]string{"kept.log": "old"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("existing folder = %q, want it untouched: %q", got, want)
	}
}

// Staging starts empty, so a file that is already there when its entry
// arrives means two entries are one name on this disk. Writing the second
// would silently drop the first.
func TestExtractRefusesASecondEntryUnderANameAlreadyWritten(t *testing.T) {
	archive := buildTar(t, []tar.Header{
		{Name: "./d/report.txt", Typeflag: tar.TypeReg},
		{Name: "./d/./report.txt", Typeflag: tar.TypeReg},
	}, map[string]string{"./d/report.txt": "first", "./d/./report.txt": "second"})
	dest := t.TempDir()

	_, err := Extract(archive, dest, nil)

	if !errors.Is(err, ErrNameClash) {
		t.Fatalf("Extract error = %v, want ErrNameClash", err)
	}
	if got, _ := os.ReadFile(filepath.Join(dest, "d", "report.txt")); string(got) != "first" {
		t.Fatalf("report.txt = %q, want the first entry kept", got)
	}
}

func TestExtractRefusesFilesThatDifferOnlyByCaseOnADiskThatIgnoresCase(t *testing.T) {
	dest := t.TempDir()
	if !ignoresCase(t, dest) {
		t.Skip("this disk tells names apart by case")
	}
	archive := buildTar(t, []tar.Header{
		{Name: "./report.txt", Typeflag: tar.TypeReg},
		{Name: "./REPORT.txt", Typeflag: tar.TypeReg},
	}, map[string]string{"./report.txt": "lower", "./REPORT.txt": "upper"})

	if _, err := Extract(archive, dest, nil); !errors.Is(err, ErrNameClash) {
		t.Fatalf("Extract error = %v, want ErrNameClash", err)
	}
}

// When the destination cannot be put back either, what was being replaced
// must still exist somewhere the user can find it: it stays in the set-aside
// folder, and the error says where.
func TestCommitKeepsWhatItReplacedWhenItCannotBePutBack(t *testing.T) {
	dest := t.TempDir()
	writeFile(t, filepath.Join(dest, "a.txt"), "old-a")
	staging := stagedFor(t, dest, map[string]string{"a.txt": "new-a", "b.txt": "new-b"})
	failure := errors.New("disk failed")
	moves := committer{removeAll: os.RemoveAll, move: func(from, to string) (movedEntry, error) {
		placingLast := from == filepath.Join(staging, "b.txt")
		returningOriginal := to == filepath.Join(dest, "a.txt") && from != filepath.Join(staging, "a.txt")
		if placingLast || returningOriginal {
			return movedEntry{}, failure
		}
		return moveInto(from, to)
	}}

	err := moves.commit(staging, dest, []string{"a.txt", "b.txt"}, []string{"a.txt"})

	if !errors.Is(err, failure) {
		t.Fatalf("commit error = %v, want the disk failure", err)
	}
	var kept []string
	walkErr := filepath.WalkDir(dest, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		if content, _ := os.ReadFile(path); string(content) == "old-a" {
			kept = append(kept, path)
		}
		return nil
	})
	if walkErr != nil || len(kept) != 1 {
		t.Fatalf("the replaced file is kept at %v (%v), want exactly one copy", kept, walkErr)
	}
	// The error names the folder that holds it, and the folder is not the
	// staging folder, which the caller removes.
	holder := filepath.Dir(filepath.Dir(kept[0]))
	if !strings.Contains(err.Error(), holder) || strings.HasPrefix(kept[0], staging) {
		t.Fatalf("error %q does not name %s, or the file is in the staging folder", err, holder)
	}
}

// A name that was not agreed and turns up at the destination after the check
// that the names were free is still not replaced, and nothing else lands.
func TestCommitLeavesAnUnagreedEntryThatAppearsWhileItRuns(t *testing.T) {
	dest := t.TempDir()
	staging := stagedFor(t, dest, map[string]string{"a.txt": "new-a", "b.txt": "new-b"})
	moves := committer{removeAll: os.RemoveAll, move: func(from, to string) (movedEntry, error) {
		if from == filepath.Join(staging, "a.txt") {
			writeFile(t, filepath.Join(dest, "b.txt"), "theirs")
		}
		return moveInto(from, to)
	}}

	err := moves.commit(staging, dest, []string{"a.txt", "b.txt"}, nil)

	if !errors.Is(err, ErrDestinationExists) {
		t.Fatalf("commit error = %v, want ErrDestinationExists", err)
	}
	if got, want := filesIn(t, dest), map[string]string{"b.txt": "theirs"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("destination = %q, want only the entry that appeared: %q", got, want)
	}
}

// Agreeing to replace one name is not agreeing to replace another: a name that
// was not agreed refuses the whole commit.
func TestCommitReplacesOnlyTheNamesItWasToldTo(t *testing.T) {
	dest := t.TempDir()
	writeFile(t, filepath.Join(dest, "a.txt"), "old-a")
	writeFile(t, filepath.Join(dest, "b.txt"), "old-b")
	staging := stagedFor(t, dest, map[string]string{"a.txt": "new-a", "b.txt": "new-b"})

	err := Commit(staging, dest, []string{"a.txt", "b.txt"}, []string{"a.txt"})

	if !errors.Is(err, ErrDestinationExists) || !strings.Contains(err.Error(), "b.txt") {
		t.Fatalf("Commit error = %v, want ErrDestinationExists naming b.txt", err)
	}
	if got, want := filesIn(t, dest), map[string]string{"a.txt": "old-a", "b.txt": "old-b"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("destination = %q, want it untouched: %q", got, want)
	}
}

// A name that was not agreed and turns up while the commit runs is kept, and
// the agreed replacement made before it is undone.
func TestCommitKeepsAnUnagreedEntryThatAppearsAfterAnAgreedOneWasReplaced(t *testing.T) {
	dest := t.TempDir()
	writeFile(t, filepath.Join(dest, "a.txt"), "old-a")
	staging := stagedFor(t, dest, map[string]string{"a.txt": "new-a", "b.txt": "new-b"})
	moves := committer{removeAll: os.RemoveAll, move: func(from, to string) (movedEntry, error) {
		if from == filepath.Join(staging, "a.txt") {
			writeFile(t, filepath.Join(dest, "b.txt"), "theirs")
		}
		return moveInto(from, to)
	}}

	err := moves.commit(staging, dest, []string{"a.txt", "b.txt"}, []string{"a.txt"})

	if !errors.Is(err, ErrDestinationExists) {
		t.Fatalf("commit error = %v, want ErrDestinationExists", err)
	}
	if got, want := filesIn(t, dest), map[string]string{"a.txt": "old-a", "b.txt": "theirs"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("destination = %q, want the original and the entry that appeared: %q", got, want)
	}
}

// A replaced folder can hold a folder that cannot be written to, which stops a
// plain delete. The copy landed, so that must not turn it into a failure or
// leave the old folder behind.
func TestCommitThatLandedClearsAwayAReplacedFolderThatIsReadOnlyInside(t *testing.T) {
	dest := t.TempDir()
	locked := filepath.Join(dest, "logs", "2024")
	writeFile(t, filepath.Join(locked, "old.log"), "old")
	if err := os.Chmod(locked, 0o555); err != nil {
		t.Fatal(err)
	}
	// Let the temporary folder be removed if the commit leaves the folder locked.
	t.Cleanup(func() {
		_ = filepath.WalkDir(dest, func(path string, entry fs.DirEntry, err error) error {
			if err == nil && entry.IsDir() {
				_ = os.Chmod(path, 0o755)
			}
			return nil
		})
	})
	staging := stagedFor(t, dest, map[string]string{"logs/new.log": "new"})

	if err := Commit(staging, dest, []string{"logs"}, []string{"logs"}); err != nil {
		t.Fatalf("Commit: %v", err)
	}

	if got, want := filesIn(t, filepath.Join(dest, "logs")), map[string]string{"new.log": "new"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("logs = %q, want only the new folder's file: %q", got, want)
	}
	if entries, _ := os.ReadDir(dest); len(entries) != 1 {
		t.Fatalf("destination holds %d entries, want only logs", len(entries))
	}
}

// When what was replaced cannot be removed at all, the new entries stay where
// they landed and the error says where the old ones are kept.
func TestCommitThatLandedNamesTheFolderItCouldNotClearAway(t *testing.T) {
	dest := t.TempDir()
	writeFile(t, filepath.Join(dest, "a.txt"), "old-a")
	staging := stagedFor(t, dest, map[string]string{"a.txt": "new-a"})
	denied := errors.New("operation not permitted")
	moves := committer{move: moveInto, removeAll: func(path string) error {
		if path == staging {
			return os.RemoveAll(path)
		}
		return denied
	}}

	err := moves.commit(staging, dest, []string{"a.txt"}, []string{"a.txt"})

	if !errors.Is(err, ErrReplacedKept) || !errors.Is(err, denied) {
		t.Fatalf("commit error = %v, want ErrReplacedKept wrapping the cause", err)
	}
	if got, want := filesIn(t, dest), map[string]string{"a.txt": "new-a"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("destination = %q, want the new file to stay: %q", got, want)
	}
	kept, _ := filepath.Glob(filepath.Join(dest, ".luxury-yacht-replaced-*"))
	if len(kept) != 1 || !strings.Contains(err.Error(), kept[0]) {
		t.Fatalf("error %q does not name the kept folder %v", err, kept)
	}
}

// Nothing was replaced, so there is no set-aside folder; an entry that cannot
// be taken back out of the destination is still reported.
func TestCommitReportsAnEntryItCouldNotTakeBackOut(t *testing.T) {
	dest := t.TempDir()
	staging := stagedFor(t, dest, map[string]string{"a.txt": "new-a", "b.txt": "new-b"})
	placeFailure := errors.New("disk failed")
	undoFailure := errors.New("cannot move back")
	moves := committer{removeAll: os.RemoveAll, move: func(from, to string) (movedEntry, error) {
		switch {
		case from == filepath.Join(staging, "b.txt"):
			return movedEntry{}, placeFailure
		case from == filepath.Join(dest, "a.txt"):
			return movedEntry{}, undoFailure
		}
		return moveInto(from, to)
	}}

	err := moves.commit(staging, dest, []string{"a.txt", "b.txt"}, nil)

	if !errors.Is(err, placeFailure) || !errors.Is(err, undoFailure) {
		t.Fatalf("commit error = %v, want both the failure and the entry left behind", err)
	}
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

// On a disk that ignores case an agreed name can replace an entry spelled
// another way. A commit that then cannot finish puts that entry back under
// the spelling it had.
func TestCommitPutsBackAnEntryUnderTheSpellingItHad(t *testing.T) {
	dest := t.TempDir()
	if !ignoresCase(t, dest) {
		t.Skip("this disk tells names apart by case")
	}
	writeFile(t, filepath.Join(dest, "report.txt"), "old")
	staging := stagedFor(t, dest, map[string]string{"REPORT.txt": "new", "b.txt": "new-b"})
	failure := errors.New("disk failed")
	moves := committer{removeAll: os.RemoveAll, move: func(from, to string) (movedEntry, error) {
		if from == filepath.Join(staging, "b.txt") {
			return movedEntry{}, failure
		}
		return moveInto(from, to)
	}}

	err := moves.commit(staging, dest, []string{"REPORT.txt", "b.txt"}, []string{"REPORT.txt"})

	if !errors.Is(err, failure) {
		t.Fatalf("commit error = %v, want the disk failure", err)
	}
	if got, want := filesIn(t, dest), map[string]string{"report.txt": "old"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("destination = %q, want the original under its own spelling: %q", got, want)
	}
}

// An entry can have several names for one file (hard links). Only a spelling
// that differs by case is the entry a name reaches on a disk that ignores it.
func TestOwnSpellingPrefersTheNameThatDiffersOnlyByCase(t *testing.T) {
	cases := map[string]struct {
		sameFile []string
		want     string
	}{
		"no other spelling":           {want: "report.txt"},
		"spelled in another case":     {sameFile: []string{"Report.txt"}, want: "Report.txt"},
		"a hard link beside it":       {sameFile: []string{"backup.txt", "Report.txt"}, want: "Report.txt"},
		"only one other name":         {sameFile: []string{"re\u0301port.txt"}, want: "re\u0301port.txt"},
		"several names, none by case": {sameFile: []string{"backup.txt", "copy.txt"}, want: "report.txt"},
	}
	for name, tc := range cases {
		if got := ownSpelling("report.txt", tc.sameFile); got != tc.want {
			t.Errorf("%s: ownSpelling = %q, want %q", name, got, tc.want)
		}
	}
}

func TestCommitPutsBackAnEntryThatHasAHardLinkBesideIt(t *testing.T) {
	dest := t.TempDir()
	if !ignoresCase(t, dest) {
		t.Skip("this disk tells names apart by case")
	}
	writeFile(t, filepath.Join(dest, "Report.txt"), "old")
	if err := os.Link(filepath.Join(dest, "Report.txt"), filepath.Join(dest, "backup.txt")); err != nil {
		t.Skipf("hard links are not available here: %v", err)
	}
	failure := errors.New("disk failed")
	// Which of the two names is met first is not fixed, so try it many times.
	for range 30 {
		staging := stagedFor(t, dest, map[string]string{"report.txt": "new", "b.txt": "new-b"})
		moves := committer{removeAll: os.RemoveAll, move: func(from, to string) (movedEntry, error) {
			if from == filepath.Join(staging, "b.txt") {
				return movedEntry{}, failure
			}
			return moveInto(from, to)
		}}
		if err := moves.commit(staging, dest, []string{"report.txt", "b.txt"}, []string{"report.txt"}); !errors.Is(err, failure) {
			t.Fatalf("commit error = %v, want the disk failure", err)
		}
		if err := os.RemoveAll(staging); err != nil {
			t.Fatal(err)
		}
		if got, want := filesIn(t, dest), map[string]string{"Report.txt": "old", "backup.txt": "old"}; !reflect.DeepEqual(got, want) {
			t.Fatalf("destination = %q, want both names back: %q", got, want)
		}
	}
}

func writeFolder(t *testing.T, path, content string) {
	t.Helper()
	writeFile(t, filepath.Join(path, "inside.txt"), content)
}

func writeEmptyFolder(t *testing.T, path, _ string) {
	t.Helper()
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

// movesOntoATakenName are the entries a move must leave alone, by what is
// moved and what has the name. A plain rename refuses a folder with something
// in it, but takes the place of an empty folder or a file.
var movesOntoATakenName = map[string]struct {
	moved, taken func(t *testing.T, path, content string)
}{
	"a file onto a file":              {writeFile, writeFile},
	"a folder onto a folder":          {writeFolder, writeFolder},
	"a folder onto an empty folder":   {writeFolder, writeEmptyFolder},
	"a file onto an empty folder":     {writeFile, writeEmptyFolder},
	"an empty folder onto a file":     {writeEmptyFolder, writeFile},
	"an empty folder onto its like":   {writeEmptyFolder, writeEmptyFolder},
	"a folder onto a file":            {writeFolder, writeFile},
	"a file onto a folder with files": {writeFile, writeFolder},
}

// requireMoveNeverReplaces checks one way of moving against every pairing:
// a taken name stops the move with fs.ErrExist and both entries stay, and a
// free name gets the entry.
func requireMoveNeverReplaces(t *testing.T, place func(from, to string) (movedEntry, error)) {
	t.Helper()
	move := func(from, to string) error {
		_, err := place(from, to)
		return err
	}
	for name, tc := range movesOntoATakenName {
		dir := t.TempDir()
		from, to := filepath.Join(dir, "from"), filepath.Join(dir, "to")
		tc.moved(t, from, "new")
		tc.taken(t, to, "theirs")
		requireATakenNameStopsTheMove(t, name, move, from, to)
		requireAFreeNameGetsTheEntry(t, name, move, from, filepath.Join(dir, "free"))
	}
}

func requireATakenNameStopsTheMove(t *testing.T, name string, move func(from, to string) error, from, to string) {
	t.Helper()
	before, err := os.Lstat(to)
	if err != nil {
		t.Fatal(err)
	}
	if err := move(from, to); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("%s: error = %v, want fs.ErrExist", name, err)
	}
	if _, err := os.Lstat(from); err != nil {
		t.Fatalf("%s: what was to be moved is gone: %v", name, err)
	}
	if after, err := os.Lstat(to); err != nil || !os.SameFile(before, after) {
		t.Fatalf("%s: the entry that had the name is not the one there now (%v)", name, err)
	}
}

func requireAFreeNameGetsTheEntry(t *testing.T, name string, move func(from, to string) error, from, free string) {
	t.Helper()
	if err := move(from, free); err != nil {
		t.Fatalf("%s: to a free name: %v", name, err)
	}
	if _, err := os.Lstat(from); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("%s: the entry is still at its old name (%v)", name, err)
	}
	if _, err := os.Lstat(free); err != nil {
		t.Fatalf("%s: the entry did not arrive: %v", name, err)
	}
}

// A move into the destination never takes the place of what is there, however
// late it got there: the check and the move are one step.
func TestMoveIntoNeverReplaces(t *testing.T) {
	requireMoveNeverReplaces(t, moveInto)
}

// Commit itself, with nothing swapped in: another program takes the name while
// the commit runs. Whichever is first, only one of them may have the name; a
// commit that reports success beside a file that was also created has
// replaced it.
func TestCommitAndAnotherProgramNeverBothTakeTheName(t *testing.T) {
	for range 300 {
		dest := t.TempDir()
		staging := stagedFor(t, dest, map[string]string{"a.txt": "new"})
		target := filepath.Join(dest, "a.txt")
		created := make(chan bool, 1)
		go func() {
			file, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o644)
			if err == nil {
				_, _ = file.WriteString("theirs")
				_ = file.Close()
			}
			created <- err == nil
		}()

		err := Commit(staging, dest, []string{"a.txt"}, nil)

		theirsCreated := <-created
		got, _ := os.ReadFile(target)
		switch {
		case err == nil && theirsCreated:
			t.Fatalf("the commit succeeded and the other file was created too; a.txt = %q", got)
		case err == nil && string(got) != "new":
			t.Fatalf("the commit succeeded but a.txt = %q", got)
		case err != nil && theirsCreated && string(got) != "theirs":
			t.Fatalf("the commit was refused (%v) but the other file = %q", err, got)
		}
	}
}

// A file created after the commit's last look at the name and before the move
// was not agreed, so it stays and nothing lands.
func TestCommitKeepsAFileThatAppearsAtTheMomentItsNameIsTaken(t *testing.T) {
	dest := t.TempDir()
	staging := stagedFor(t, dest, map[string]string{"a.txt": "new-a"})
	moves := committer{removeAll: os.RemoveAll, move: func(from, to string) (movedEntry, error) {
		if from == filepath.Join(staging, "a.txt") {
			writeFile(t, to, "theirs")
		}
		return moveInto(from, to)
	}}

	err := moves.commit(staging, dest, []string{"a.txt"}, nil)

	if !errors.Is(err, ErrDestinationExists) {
		t.Fatalf("commit error = %v, want ErrDestinationExists", err)
	}
	if got, want := filesIn(t, dest), map[string]string{"a.txt": "theirs"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("destination = %q, want the file that appeared: %q", got, want)
	}
}

// Agreeing to replace the file that was there is not agreeing to replace one
// that turns up after it was moved aside. Both are kept.
func TestCommitKeepsAFileThatAppearsWhereAnAgreedOneWasMovedAside(t *testing.T) {
	dest := t.TempDir()
	writeFile(t, filepath.Join(dest, "a.txt"), "old")
	staging := stagedFor(t, dest, map[string]string{"a.txt": "new"})
	moves := committer{removeAll: os.RemoveAll, move: func(from, to string) (movedEntry, error) {
		if from == filepath.Join(staging, "a.txt") {
			writeFile(t, to, "theirs")
		}
		return moveInto(from, to)
	}}

	err := moves.commit(staging, dest, []string{"a.txt"}, []string{"a.txt"})

	if !errors.Is(err, ErrDestinationExists) {
		t.Fatalf("commit error = %v, want ErrDestinationExists", err)
	}
	if got, _ := os.ReadFile(filepath.Join(dest, "a.txt")); string(got) != "theirs" {
		t.Fatalf("a.txt = %q, want the file that appeared", got)
	}
	// The original cannot go back to a name that is taken; the error says
	// where it is kept.
	kept, _ := filepath.Glob(filepath.Join(dest, ".luxury-yacht-replaced-*", "*", "a.txt"))
	if len(kept) != 1 {
		t.Fatalf("the original is kept at %v, want one place", kept)
	}
	if got, _ := os.ReadFile(kept[0]); string(got) != "old" {
		t.Fatalf("kept original = %q, want old", got)
	}
	if !strings.Contains(err.Error(), filepath.Dir(filepath.Dir(kept[0]))) {
		t.Fatalf("error %q does not name where the original is kept (%s)", err, kept[0])
	}
}

func nestedArchive(t *testing.T, files ...string) *bytes.Buffer {
	t.Helper()
	headers := make([]tar.Header, 0, len(files))
	bodies := map[string]string{}
	for _, name := range files {
		headers = append(headers, tar.Header{Name: name, Typeflag: tar.TypeReg})
		bodies[name] = "x"
	}
	return buildTar(t, headers, bodies)
}

// Two folders that are one folder on this disk would be merged into it. That
// is refused at any depth, as two such files are.
func TestExtractRefusesFoldersThatDifferOnlyByCaseOnADiskThatIgnoresCase(t *testing.T) {
	dir := t.TempDir()
	if !ignoresCase(t, dir) {
		t.Skip("this disk tells names apart by case")
	}
	for name, archive := range map[string]*bytes.Buffer{
		"nested, named only by their files": nestedArchive(t, "./project/logs/one.txt", "./project/Logs/two.txt"),
		"at the top":                        nestedArchive(t, "./logs/one.txt", "./Logs/two.txt"),
		"named by their own entries": buildTar(t, []tar.Header{
			{Name: "./project/logs/", Typeflag: tar.TypeDir, Mode: 0o755},
			{Name: "./project/Logs/", Typeflag: tar.TypeDir, Mode: 0o755},
		}, nil),
	} {
		into := filepath.Join(dir, name)
		if err := os.Mkdir(into, 0o755); err != nil {
			t.Fatal(err)
		}
		if _, err := Extract(archive, into, func(int64) {}); !errors.Is(err, ErrNameClash) {
			t.Fatalf("%s: Extract error = %v, want ErrNameClash", name, err)
		}
		if merged, _ := filepath.Glob(filepath.Join(into, "*", "*", "two.txt")); len(merged) > 0 {
			t.Fatalf("%s: the second folder's file was written into the first: %v", name, merged)
		}
	}
}

// A folder is only ever one this extraction made. A name it already gave to a
// file is a clash on any disk.
func TestExtractRefusesAFolderWhereItAlreadyWroteAFile(t *testing.T) {
	archive := nestedArchive(t, "./project/logs", "./project/logs/one.txt")

	_, err := Extract(archive, t.TempDir(), func(int64) {})

	if !errors.Is(err, ErrNameClash) {
		t.Fatalf("Extract error = %v, want ErrNameClash", err)
	}
}

// tar lists a folder before what is in it, but an archive may also name the
// folder after its files, or more than once. That is one folder, not a clash.
func TestExtractAcceptsAFolderNamedAgainUnderTheSameSpelling(t *testing.T) {
	dir := t.TempDir()
	archive := buildTar(t, []tar.Header{
		{Name: "./project/logs/one.txt", Typeflag: tar.TypeReg},
		{Name: "./project/logs/", Typeflag: tar.TypeDir, Mode: 0o755},
		{Name: "./project/", Typeflag: tar.TypeDir, Mode: 0o755},
		{Name: "./project/logs/two.txt", Typeflag: tar.TypeReg},
	}, map[string]string{"./project/logs/one.txt": "1", "./project/logs/two.txt": "2"})

	if _, err := Extract(archive, dir, func(int64) {}); err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if got, want := filesIn(t, filepath.Join(dir, "project", "logs")), map[string]string{"one.txt": "1", "two.txt": "2"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("project/logs = %q, want %q", got, want)
	}
}

// replaceWith stands in for another program that deletes the entry under a
// name and writes its own there.
func replaceWith(t *testing.T, path, content string) {
	t.Helper()
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, content)
}

// Undoing a commit takes back the entries the commit put there, not whatever
// has their names by then. Another program's file under a landed name is not
// the copy's to move, and staging is deleted afterwards.
func TestCommitThatIsUndoneLeavesAnotherProgramsFileUnderALandedName(t *testing.T) {
	for kind, staged := range map[string]map[string]string{
		"a file":   {"a.txt": "new-a", "b.txt": "new-b"},
		"a folder": {"a.txt/inside.txt": "new-a", "b.txt": "new-b"},
	} {
		dest := t.TempDir()
		staging := stagedFor(t, dest, staged)
		failure := errors.New("disk failed")
		theirs := filepath.Join(dest, "a.txt")
		movedTheirs := false
		moves := committer{removeAll: os.RemoveAll, move: func(from, to string) (movedEntry, error) {
			switch from {
			case filepath.Join(staging, "b.txt"):
				// a.txt has landed; another program replaces it before the
				// commit fails and is undone.
				replaceWith(t, theirs, "theirs")
				return movedEntry{}, failure
			case theirs:
				movedTheirs = true
			}
			return moveInto(from, to)
		}}

		err := moves.commit(staging, dest, []string{"a.txt", "b.txt"}, nil)
		_ = os.RemoveAll(staging)

		if !errors.Is(err, failure) {
			t.Fatalf("%s: commit error = %v, want the disk failure", kind, err)
		}
		// Moving it away and back would take it from the other program for a
		// moment, and the way back can be lost.
		if movedTheirs {
			t.Fatalf("%s: the other program's file was moved", kind)
		}
		if got, want := filesIn(t, dest), map[string]string{"a.txt": "theirs"}; !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: destination = %q, want the other program's file kept: %q", kind, got, want)
		}
	}
}

// The other program can get in at the last instant, between the commit's look
// at the name and its move. What was moved is then not the copy's own entry,
// and it goes back where it was.
func TestCommitThatIsUndoneReturnsAnotherProgramsFileItMovedByMistake(t *testing.T) {
	dest := t.TempDir()
	staging := stagedFor(t, dest, map[string]string{"a.txt": "new-a", "b.txt": "new-b"})
	failure := errors.New("disk failed")
	landed := filepath.Join(dest, "a.txt")
	moves := committer{removeAll: os.RemoveAll, move: func(from, to string) (movedEntry, error) {
		switch {
		case from == filepath.Join(staging, "b.txt"):
			return movedEntry{}, failure
		case from == landed:
			replaceWith(t, landed, "theirs")
		}
		return moveInto(from, to)
	}}

	err := moves.commit(staging, dest, []string{"a.txt", "b.txt"}, nil)
	_ = os.RemoveAll(staging)

	if !errors.Is(err, failure) {
		t.Fatalf("commit error = %v, want the disk failure", err)
	}
	if got, want := filesIn(t, dest), map[string]string{"a.txt": "theirs"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("destination = %q, want the other program's file back: %q", got, want)
	}
}

// If the name is taken yet again by the time the file would go back, it is
// kept in a folder the error names, never left in staging to be deleted.
func TestCommitThatIsUndoneKeepsAnotherProgramsFileItCannotReturn(t *testing.T) {
	dest := t.TempDir()
	staging := stagedFor(t, dest, map[string]string{"a.txt": "new-a", "b.txt": "new-b"})
	failure := errors.New("disk failed")
	landed := filepath.Join(dest, "a.txt")
	taken := false
	moves := committer{removeAll: os.RemoveAll, move: func(from, to string) (movedEntry, error) {
		switch {
		case from == filepath.Join(staging, "b.txt"):
			return movedEntry{}, failure
		case from == landed:
			replaceWith(t, landed, "theirs")
		case to == landed && taken:
			writeFile(t, landed, "a third file")
		}
		taken = taken || from == landed
		return moveInto(from, to)
	}}

	err := moves.commit(staging, dest, []string{"a.txt", "b.txt"}, nil)
	_ = os.RemoveAll(staging)

	if !errors.Is(err, failure) {
		t.Fatalf("commit error = %v, want the disk failure", err)
	}
	kept, _ := filepath.Glob(filepath.Join(dest, ".luxury-yacht-replaced-*", "*", "a.txt"))
	if len(kept) != 1 {
		t.Fatalf("the other program's file is kept at %v, want one place", kept)
	}
	if got, _ := os.ReadFile(kept[0]); string(got) != "theirs" {
		t.Fatalf("kept file = %q, want theirs", got)
	}
	if !strings.Contains(err.Error(), filepath.Dir(filepath.Dir(kept[0]))) {
		t.Fatalf("error %q does not name the folder that holds it", err)
	}
}

// Undoing a commit still takes back what the commit itself put there, files
// and folders alike.
func TestCommitThatIsUndoneTakesBackItsOwnEntries(t *testing.T) {
	dest := t.TempDir()
	staging := stagedFor(t, dest, map[string]string{"logs/new.log": "new", "a.txt": "new-a", "b.txt": "new-b"})
	failure := errors.New("disk failed")
	moves := committer{removeAll: os.RemoveAll, move: func(from, to string) (movedEntry, error) {
		if from == filepath.Join(staging, "b.txt") {
			return movedEntry{}, failure
		}
		return moveInto(from, to)
	}}

	err := moves.commit(staging, dest, []string{"logs", "a.txt", "b.txt"}, nil)
	_ = os.RemoveAll(staging)

	if !errors.Is(err, failure) {
		t.Fatalf("commit error = %v, want the disk failure", err)
	}
	if entries, _ := os.ReadDir(dest); len(entries) != 0 {
		t.Fatalf("destination holds %d entries after the commit was undone, want none", len(entries))
	}
}

// A file the copy landed that another program has since written into holds
// that program's work. Being the same file on disk does not make it the
// copy's to take back and delete.
func TestCommitThatIsUndoneLeavesALandedFileAnotherProgramWroteInto(t *testing.T) {
	dest := t.TempDir()
	staging := stagedFor(t, dest, map[string]string{"a.txt": "new-a", "b.txt": "new-b"})
	failure := errors.New("disk failed")
	moves := committer{removeAll: os.RemoveAll, move: func(from, to string) (movedEntry, error) {
		if from == filepath.Join(staging, "b.txt") {
			// Written in place: the same file, with other content.
			writeFile(t, filepath.Join(dest, "a.txt"), "edited by another program")
			return movedEntry{}, failure
		}
		return moveInto(from, to)
	}}

	err := moves.commit(staging, dest, []string{"a.txt", "b.txt"}, nil)
	_ = os.RemoveAll(staging)

	if !errors.Is(err, failure) {
		t.Fatalf("commit error = %v, want the disk failure", err)
	}
	if got, want := filesIn(t, dest), map[string]string{"a.txt": "edited by another program"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("destination = %q, want the edited file kept: %q", got, want)
	}
	// A copy that failed and left something behind says so.
	if !errors.Is(err, ErrChangedKept) {
		t.Fatalf("commit error = %v, want it to say the edited file was left (ErrChangedKept)", err)
	}
}

// A folder the copy landed that another program has since worked in holds
// that program's work, however deep inside. It stays where it is, and the
// failed copy says it left it.
func TestCommitThatIsUndoneLeavesALandedFolderAnotherProgramWorkedIn(t *testing.T) {
	work := map[string]func(t *testing.T, landed string){
		"adds a file to it": func(t *testing.T, landed string) {
			writeFile(t, filepath.Join(landed, "theirs.txt"), "theirs")
		},
		"adds a file to a folder inside it": func(t *testing.T, landed string) {
			writeFile(t, filepath.Join(landed, "sub", "theirs.txt"), "theirs")
		},
		"writes into a file inside it": func(t *testing.T, landed string) {
			writeFile(t, filepath.Join(landed, "sub", "deep.txt"), "edited by another program")
		},
	}
	for name, change := range work {
		t.Run(name, func(t *testing.T) {
			dest := t.TempDir()
			staging := stagedFor(t, dest, map[string]string{"logs/inside.txt": "i", "logs/sub/deep.txt": "d", "b.txt": "new-b"})
			failure := errors.New("disk failed")
			moves := committer{removeAll: os.RemoveAll, move: func(from, to string) (movedEntry, error) {
				if from == filepath.Join(staging, "b.txt") {
					change(t, filepath.Join(dest, "logs"))
					return movedEntry{}, failure
				}
				return moveInto(from, to)
			}}

			err := moves.commit(staging, dest, []string{"logs", "b.txt"}, nil)
			_ = os.RemoveAll(staging)

			if !errors.Is(err, failure) || !errors.Is(err, ErrChangedKept) {
				t.Fatalf("commit error = %v, want the disk failure and ErrChangedKept", err)
			}
			if _, statErr := os.Stat(filepath.Join(dest, "logs", "sub", "deep.txt")); statErr != nil {
				t.Fatalf("the folder another program worked in is gone: %v", statErr)
			}
		})
	}
}

// A caller that made the new folders itself says which they are, and any
// other name that is a folder is refused before any of it is archived.
func TestWriteTarRefusesAFolderThatIsNotAmongTheOnesAllowed(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "made", "a.txt"), "a")
	writeFile(t, filepath.Join(dir, "notes", "inside.txt"), "new")
	writeFile(t, filepath.Join(dir, "plain.txt"), "p")
	madeFirst := func(name string) bool { return name == "made" }

	var archive bytes.Buffer
	err := WriteTar(&archive, TarSource{Dir: dir, Names: []string{"plain.txt", "made", "notes"}, MayBeFolder: madeFirst})

	if !errors.Is(err, ErrBecameFolder) {
		t.Fatalf("WriteTar error = %v, want ErrBecameFolder", err)
	}
	reader := tar.NewReader(&archive)
	for {
		header, err := reader.Next()
		if err != nil {
			break
		}
		if strings.HasPrefix(header.Name, "notes") {
			t.Fatalf("the archive holds %s, part of a folder that was not allowed", header.Name)
		}
	}

	// Unless the caller says otherwise, any name may be a folder.
	if err := WriteTar(io.Discard, TarSource{Dir: dir, Names: []string{"notes"}}); err != nil {
		t.Fatalf("WriteTar of any folder: %v", err)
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

	result, err := Extract(archive, dest, nil)

	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if want := []string{"current", "pipe"}; !reflect.DeepEqual(result.SkippedTop, want) {
		t.Fatalf("SkippedTop = %q, want %q", result.SkippedTop, want)
	}
}
