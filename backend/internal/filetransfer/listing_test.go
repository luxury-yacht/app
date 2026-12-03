package filetransfer

import (
	"reflect"
	"testing"
)

func TestParseNameListingMarksDirectoriesAndKeepsOddNames(t *testing.T) {
	// Captured from `ls -1Ap /t` in a GNU coreutils image.
	output := ".hidden\ndir with space/\nfile.txt\nlink-to-dir\nname with space.log\nsub/\n"
	got := ParseNameListing(output)
	want := []Entry{
		{Name: ".hidden", Kind: KindFile, Hidden: true},
		{Name: "dir with space", Kind: KindDirectory},
		{Name: "file.txt", Kind: KindFile},
		{Name: "link-to-dir", Kind: KindFile},
		{Name: "name with space.log", Kind: KindFile},
		{Name: "sub", Kind: KindDirectory},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ParseNameListing = %+v, want %+v", got, want)
	}
}

// A dot-name is hidden in a container listing, and stays so once stat adds details.
func TestHiddenNamesStayHiddenThroughStatDetails(t *testing.T) {
	entries := ParseNameListing(".config/\n.env\nvisible.txt\n")
	entries = ApplyStatDetails(entries, "/app", "directory|0|1700000000|/app/.config\nregular file|9|1700000000|/app/.env\nregular file|3|1700000000|/app/visible.txt\n")
	hidden := map[string]bool{}
	for _, entry := range entries {
		if !entry.HasDetails {
			t.Fatalf("%s lost its stat details", entry.Name)
		}
		hidden[entry.Name] = entry.Hidden
	}
	want := map[string]bool{".config": true, ".env": true, "visible.txt": false}
	if !reflect.DeepEqual(hidden, want) {
		t.Fatalf("hidden = %v, want %v", hidden, want)
	}
}

func TestParseNameListingIgnoresBlankLinesAndDotEntries(t *testing.T) {
	got := ParseNameListing("\n./\n../\n\r\nreal\r\n")
	if want := []Entry{{Name: "real", Kind: KindFile}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("ParseNameListing = %+v, want %+v", got, want)
	}
}

func TestApplyStatDetailsAddsSizeTimeAndRealKind(t *testing.T) {
	entries := []Entry{
		{Name: "dir with space", Kind: KindDirectory},
		{Name: "file.txt", Kind: KindFile},
		{Name: "link-to-dir", Kind: KindFile},
		{Name: "a|b.bin", Kind: KindFile},
		{Name: "socket", Kind: KindFile},
		{Name: "unlisted", Kind: KindFile},
	}
	// Captured format: `stat -c '%F|%s|%Y|%n'`; the name is last so a "|" in it survives.
	output := "directory|0|1796179012|/t/dir with space\n" +
		"regular empty file|0|1796179012|/t/file.txt\n" +
		"symbolic link|6|1796179013|/t/link-to-dir\n" +
		"regular file|2048|1796179014|/t/a|b.bin\n" +
		"socket|0|1796179015|/t/socket\n"
	got := ApplyStatDetails(entries, "/t", output)

	want := []Entry{
		{Name: "dir with space", Kind: KindDirectory, ModifiedUnix: 1796179012, HasDetails: true},
		{Name: "file.txt", Kind: KindFile, ModifiedUnix: 1796179012, HasDetails: true},
		{Name: "link-to-dir", Kind: KindSymlink, Size: 6, ModifiedUnix: 1796179013, HasDetails: true},
		{Name: "a|b.bin", Kind: KindFile, Size: 2048, ModifiedUnix: 1796179014, HasDetails: true},
		{Name: "socket", Kind: KindOther, ModifiedUnix: 1796179015, HasDetails: true},
		{Name: "unlisted", Kind: KindFile},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ApplyStatDetails =\n %+v\nwant\n %+v", got, want)
	}
}

func TestApplyStatDetailsUnderRoot(t *testing.T) {
	got := ApplyStatDetails([]Entry{{Name: "etc", Kind: KindDirectory}}, "/", "directory|4096|1700000000|/etc\n")
	if !got[0].HasDetails || got[0].ModifiedUnix != 1700000000 {
		t.Fatalf("entry under / not matched: %+v", got[0])
	}
}

// `stat -L` reports what each link points to. A link takes its target's kind,
// size and time; one stat could not follow (a broken link) stays unresolved,
// and nothing but links is touched.
func TestApplyLinkTargetsResolvesOnlyLinks(t *testing.T) {
	entries := []Entry{
		{Name: "app.yaml", Kind: KindSymlink, Size: 15, ModifiedUnix: 100, HasDetails: true},
		{Name: "current", Kind: KindSymlink, Size: 11, ModifiedUnix: 100, HasDetails: true},
		{Name: "broken", Kind: KindSymlink, Size: 4, ModifiedUnix: 100, HasDetails: true},
		{Name: "tty", Kind: KindSymlink, Size: 8, ModifiedUnix: 100, HasDetails: true},
		{Name: "plain.txt", Kind: KindFile, Size: 7, ModifiedUnix: 100, HasDetails: true},
	}
	output := "regular file|2048|200|/etc/config/app.yaml\n" +
		"directory|4096|300|/etc/config/current\n" +
		"character special file|0|400|/etc/config/tty\n" +
		"directory|4096|500|/etc/config/plain.txt\n"
	got := ApplyLinkTargets(entries, "/etc/config", output)

	want := []Entry{
		{Name: "app.yaml", Kind: KindSymlink, LinkTo: KindFile, Size: 2048, ModifiedUnix: 200, HasDetails: true},
		{Name: "current", Kind: KindSymlink, LinkTo: KindDirectory, ModifiedUnix: 300, HasDetails: true},
		{Name: "broken", Kind: KindSymlink, Size: 4, ModifiedUnix: 100, HasDetails: true},
		{Name: "tty", Kind: KindSymlink, LinkTo: KindOther, ModifiedUnix: 400, HasDetails: true},
		{Name: "plain.txt", Kind: KindFile, Size: 7, ModifiedUnix: 100, HasDetails: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ApplyLinkTargets =\n %+v\nwant\n %+v", got, want)
	}
}

// Captured from `find /t/d/ -mindepth 1 -maxdepth 1 -print0` in GNU and
// BusyBox images, which print the same bytes: every name as it is, line
// breaks, tabs and backslashes included.
func TestParseNamesKeepsEveryNameAsItIs(t *testing.T) {
	output := "/t/d/sub\x00/t/d/plain.txt\x00/t/d/new\nline.txt\x00/t/d/tab\there\x00/t/d/back\\slash\x00/t/d/\u00fcn\u00ef\x00/t/d/.env\x00"

	got := ParseNames("/t/d", output)

	want := []string{"sub", "plain.txt", "new\nline.txt", "tab\there", "back\\slash", "\u00fcn\u00ef", ".env"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ParseNames = %q, want %q", got, want)
	}
	if got := ParseNames("/", "/bin\x00/etc\x00"); !reflect.DeepEqual(got, []string{"bin", "etc"}) {
		t.Fatalf("ParseNames under the root = %q", got)
	}
	// Output that was cut short ends inside a name; half a name is no name.
	if got := ParseNames("/t/d", "/t/d/whole\x00/t/d/cut-sh"); !reflect.DeepEqual(got, []string{"whole"}) {
		t.Fatalf("ParseNames of cut-off output = %q, want only the whole name", got)
	}
	if got := ParseNames("/t/d", ""); len(got) != 0 {
		t.Fatalf("ParseNames of nothing = %q", got)
	}
}

func TestNamedEntriesAreFilesUntilMarkedAsFolders(t *testing.T) {
	got := MarkFolders(NamedEntries([]string{".config", "app.log", "dir\nnl"}), []string{"dir\nnl", ".config"})

	want := []Entry{
		{Name: ".config", Kind: KindDirectory, Hidden: true},
		{Name: "app.log", Kind: KindFile},
		{Name: "dir\nnl", Kind: KindDirectory},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("entries = %+v, want %+v", got, want)
	}
}

// A name may hold a line break, and stat prints it as it is, so a record is
// not a line. Captured from `stat -c '%F|%s|%Y|%n'` in GNU and BusyBox images;
// "gone" was asked about too and has no record.
func TestApplyStatDetailsReadsARecordWhoseNameHoldsALineBreak(t *testing.T) {
	entries := NamedEntries([]string{"plain.txt", "new\nline.txt", "gone", "dir\nnl", "new", "linkdir"})
	output := "regular file|1|1796262251|/t/d/plain.txt\n" +
		"regular file|7|1796262252|/t/d/new\nline.txt\n" +
		"directory|0|1796262253|/t/d/dir\nnl\n" +
		"symbolic link|3|1796262254|/t/d/linkdir\n"

	got := ApplyStatDetails(entries, "/t/d", output)

	want := []Entry{
		{Name: "plain.txt", Kind: KindFile, Size: 1, ModifiedUnix: 1796262251, HasDetails: true},
		{Name: "new\nline.txt", Kind: KindFile, Size: 7, ModifiedUnix: 1796262252, HasDetails: true},
		{Name: "gone", Kind: KindFile},
		{Name: "dir\nnl", Kind: KindDirectory, ModifiedUnix: 1796262253, HasDetails: true},
		// Its own record is missing; the start of another name's record is not it.
		{Name: "new", Kind: KindFile},
		{Name: "linkdir", Kind: KindSymlink, Size: 3, ModifiedUnix: 1796262254, HasDetails: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ApplyStatDetails =\n %+v\nwant\n %+v", got, want)
	}
}

// "new" was asked about before "new\nline.txt" and stat could not read it.
// The record that follows starts like one for "new" and is not.
func TestApplyStatDetailsDoesNotTakeAnotherNamesRecordForAShorterName(t *testing.T) {
	entries := NamedEntries([]string{"new", "new\nline.txt", "z.txt"})
	output := "regular file|7|100|/t/d/new\nline.txt\nregular file|2|200|/t/d/z.txt\n"

	got := ApplyStatDetails(entries, "/t/d", output)

	want := []Entry{
		{Name: "new", Kind: KindFile},
		{Name: "new\nline.txt", Kind: KindFile, Size: 7, ModifiedUnix: 100, HasDetails: true},
		{Name: "z.txt", Kind: KindFile, Size: 2, ModifiedUnix: 200, HasDetails: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ApplyStatDetails =\n %+v\nwant\n %+v", got, want)
	}
}
