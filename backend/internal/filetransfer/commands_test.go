package filetransfer

import (
	"errors"
	"path/filepath"
	"reflect"
	"testing"
)

func TestCleanRemotePathRejectsPathsThatCouldBecomeOptionsOrEscapeArgv(t *testing.T) {
	for _, raw := range []string{"", "   ", "relative/path", "-rf", "./x", "/a\x00b", "/a\nb"} {
		if _, err := CleanRemotePath(raw); !errors.Is(err, ErrInvalidRemotePath) {
			t.Errorf("CleanRemotePath(%q) error = %v, want ErrInvalidRemotePath", raw, err)
		}
	}
}

func TestCleanRemotePathNormalizes(t *testing.T) {
	cases := map[string]string{
		"/":                "/",
		"/var/log/":        "/var/log",
		"/var//log/../app": "/var/app",
		"  /etc/checkout ": "/etc/checkout",
	}
	for raw, want := range cases {
		got, err := CleanRemotePath(raw)
		if err != nil || got != want {
			t.Errorf("CleanRemotePath(%q) = %q, %v; want %q", raw, got, err, want)
		}
	}
}

func TestRemoteParent(t *testing.T) {
	cases := map[string]string{"/": "", "/var": "/", "/var/log/app": "/var/log"}
	for dir, want := range cases {
		if got := RemoteParent(dir); got != want {
			t.Errorf("RemoteParent(%q) = %q, want %q", dir, got, want)
		}
	}
}

// The archive is rooted at the folder and names each entry "./<name>", so a
// file whose name starts with "-" cannot be read by tar as an option.
func TestDownloadCommandArchivesTheNamedEntriesOfTheFolder(t *testing.T) {
	got, err := DownloadCommand("/var/log/", []string{"-weird name.log", "archive"})
	if err != nil {
		t.Fatalf("DownloadCommand: %v", err)
	}
	want := []string{"tar", "cf", "-", "-C", "/var/log", "./-weird name.log", "./archive"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("DownloadCommand = %q, want %q", got, want)
	}
	// An entry of the filesystem root is copied like any other.
	root, err := DownloadCommand("/", []string{"etc"})
	if want := []string{"tar", "cf", "-", "-C", "/", "./etc"}; err != nil || !reflect.DeepEqual(root, want) {
		t.Fatalf("DownloadCommand under / = %q, %v; want %q", root, err, want)
	}
}

func TestDownloadCommandRejectsAFolderOrNamesItCannotPassSafely(t *testing.T) {
	if _, err := DownloadCommand("var/log", []string{"app.log"}); !errors.Is(err, ErrInvalidRemotePath) {
		t.Errorf("relative folder error = %v, want ErrInvalidRemotePath", err)
	}
	if _, err := DownloadCommand("/var/log", []string{"../etc"}); !errors.Is(err, ErrInvalidEntryName) {
		t.Errorf("name outside the folder error = %v, want ErrInvalidEntryName", err)
	}
}

// A name is one entry of the folder being copied from. Anything that could
// name a different place, or the same entry twice, is refused.
func TestCleanEntryNamesAcceptsOnlySingleEntriesOfTheFolder(t *testing.T) {
	rejected := map[string][]string{
		"no names":         nil,
		"empty name":       {"app.log", ""},
		"the folder":       {"."},
		"the parent":       {".."},
		"a nested path":    {"logs/app.log"},
		"a local path":     {"logs" + string(filepath.Separator) + "app.log"},
		"a NUL":            {"a\x00b"},
		"the same twice":   {"app.log", "heap.hprof", "app.log"},
		"an absolute path": {"/etc/passwd"},
	}
	for label, names := range rejected {
		if _, err := CleanEntryNames(names); !errors.Is(err, ErrInvalidEntryName) {
			t.Errorf("%s: CleanEntryNames(%q) error = %v, want ErrInvalidEntryName", label, names, err)
		}
	}
	names := []string{"-dash", " padded ", "..hidden", "a b"}
	got, err := CleanEntryNames(names)
	if err != nil || !reflect.DeepEqual(got, names) {
		t.Fatalf("CleanEntryNames(%q) = %q, %v; want the names unchanged", names, got, err)
	}
}

// Exec passes the command in the request, so a long selection is archived by
// several commands, each taking the next names in order.
func TestDownloadCommandsSplitALongSelection(t *testing.T) {
	got, err := DownloadCommands("/data", []string{"a", "b", "c", "d", "e"}, 2)
	if err != nil {
		t.Fatalf("DownloadCommands: %v", err)
	}
	want := [][]string{
		{"tar", "cf", "-", "-C", "/data", "./a", "./b"},
		{"tar", "cf", "-", "-C", "/data", "./c", "./d"},
		{"tar", "cf", "-", "-C", "/data", "./e"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("DownloadCommands = %q, want %q", got, want)
	}
	if _, err := DownloadCommands("/data", []string{"a", "a"}, 1); !errors.Is(err, ErrInvalidEntryName) {
		t.Fatalf("a name repeated across commands error = %v, want ErrInvalidEntryName", err)
	}
}

func TestUploadCommandExtractsIntoTheDestination(t *testing.T) {
	got, err := UploadCommand("/etc/checkout/")
	if err != nil {
		t.Fatalf("UploadCommand: %v", err)
	}
	want := []string{"tar", "-xmf", "-", "-C", "/etc/checkout"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("UploadCommand = %q, want %q", got, want)
	}
}

func TestListAndStatCommandsPassPathsAsArguments(t *testing.T) {
	list, err := ListCommand("/var/log")
	if err != nil {
		t.Fatalf("ListCommand: %v", err)
	}
	if want := []string{"ls", "-1Ap", "/var/log"}; !reflect.DeepEqual(list, want) {
		t.Fatalf("ListCommand = %q, want %q", list, want)
	}
	stat := StatCommand("/var/log", []string{"app.log", "-dash", "a b"})
	want := []string{"stat", "-c", StatFormat, "/var/log/app.log", "/var/log/-dash", "/var/log/a b"}
	if !reflect.DeepEqual(stat, want) {
		t.Fatalf("StatCommand = %q, want %q", stat, want)
	}
	if root := StatCommand("/", []string{"etc"}); root[len(root)-1] != "/etc" {
		t.Fatalf("StatCommand under / = %q, want last arg /etc", root)
	}
}

func TestIsMissingExecutable(t *testing.T) {
	missing := errors.New(`error executing command in container: failed to exec in container: failed to start exec "ab": OCI runtime exec failed: exec failed: unable to start container process: exec: "tar": executable file not found in $PATH: unknown`)
	if !IsMissingExecutable(missing, "") {
		t.Error("runtime 'executable file not found' error must be classified as a missing executable")
	}
	if !IsMissingExecutable(errors.New("command terminated with exit code 127"), "sh: ls: not found") {
		t.Error("exit 127 with a 'not found' stderr must be classified as a missing executable")
	}
	if IsMissingExecutable(errors.New("command terminated with exit code 2"), "tar: /nope: Cannot stat: No such file or directory") {
		t.Error("a missing source path must not be classified as a missing executable")
	}
	if IsMissingExecutable(nil, "") {
		t.Error("nil error is not a missing executable")
	}
}

func TestParseWorkingDirectoryTakesOnlyAnAbsoluteFolderPath(t *testing.T) {
	cases := map[string]struct {
		output string
		want   string
		ok     bool
	}{
		"a folder":           {output: "/srv/app\n", want: "/srv/app", ok: true},
		"the root":           {output: "/\n", want: "/", ok: true},
		"a trailing slash":   {output: "/srv/app/\n", want: "/srv/app", ok: true},
		"nothing":            {output: "", ok: false},
		"outside the root":   {output: "(unreachable)/srv/app\n", ok: false},
		"more than one line": {output: "/srv/app\n/other\n", ok: false},
	}
	for name, tc := range cases {
		got, ok := ParseWorkingDirectory(tc.output)
		if got != tc.want || ok != tc.ok {
			t.Errorf("%s: ParseWorkingDirectory(%q) = %q, %v; want %q, %v", name, tc.output, got, ok, tc.want, tc.ok)
		}
	}
}
