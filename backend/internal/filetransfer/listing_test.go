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
		{Name: ".hidden", Kind: KindFile},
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
		"socket|0|1796179015|/t/socket\n" +
		"garbage line\n"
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
