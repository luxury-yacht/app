package filetransfer

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"reflect"
	"testing"
)

func TestCleanRemotePathRejectsPathsThatCouldBecomeOptionsOrEscapeArgv(t *testing.T) {
	for _, raw := range []string{"", "   ", " /etc", "relative/path", "-rf", "./x", "/a\x00b"} {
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
		// A space is part of a name: "/logs " and "/logs" are two folders.
		"/logs ":        "/logs ",
		"/srv/ app /x/": "/srv/ app /x",
		// So is a line break: a name may hold one.
		"/srv/two\nlines/x": "/srv/two\nlines/x",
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
	got, err := UploadCommand("/etc/checkout/", true)
	if err != nil {
		t.Fatalf("UploadCommand: %v", err)
	}
	want := []string{"tar", "-xmf", "-", "-C", "/etc/checkout"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("UploadCommand = %q, want %q", got, want)
	}
}

// Without overwrite tar must keep every file that is already there (-k).
func TestUploadCommandKeepsExistingFilesUnlessOverwriteIsSet(t *testing.T) {
	got, err := UploadCommand("/etc/checkout", false)
	if err != nil {
		t.Fatalf("UploadCommand: %v", err)
	}
	if want := []string{"tar", "-xmkf", "-", "-C", "/etc/checkout"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("UploadCommand = %q, want %q", got, want)
	}
}

func TestExistingChecksAskAboutEachNamedEntryByPath(t *testing.T) {
	got, err := ExistingChecks("/srv/app", []string{"a.txt", "-rf", "b c"}, 2)
	if err != nil {
		t.Fatalf("ExistingChecks: %v", err)
	}
	// An absolute path is never read as an option.
	want := []ExistingCheck{
		{Names: []string{"a.txt", "-rf"}, Command: []string{"ls", "-d", "/srv/app/a.txt", "/srv/app/-rf"}},
		{Names: []string{"b c"}, Command: []string{"ls", "-d", "/srv/app/b c"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ExistingChecks = %q, want %q", got, want)
	}
	if _, err := ExistingChecks("/srv/app", []string{"../etc"}, 2); !errors.Is(err, ErrInvalidEntryName) {
		t.Fatalf("ExistingChecks with a path for a name: error = %v, want ErrInvalidEntryName", err)
	}
}

// `ls` does not always print a name as it is. A line that is not exactly a
// name that was asked about must be noticed, never taken for "not there".
func TestReadExistingNamesWhatIsThereAndNoticesLinesItCannotRead(t *testing.T) {
	names := []string{"a.txt", "b c", "logs ", "new", "what?.txt"}
	cases := map[string]struct {
		dir, output string
		want        []string
		unread      bool
	}{
		"nothing printed":             {dir: "/srv/app", output: ""},
		"one of the names":            {dir: "/srv/app", output: "/srv/app/b c\n", want: []string{"b c"}},
		"every name that is there":    {dir: "/srv/app", output: "/srv/app/a.txt\n/srv/app/b c\n", want: []string{"a.txt", "b c"}},
		"carriage returns":            {dir: "/srv/app", output: "/srv/app/a.txt\r\n", want: []string{"a.txt"}},
		"a name ending in a space":    {dir: "/srv/app", output: "/srv/app/logs \n", want: []string{"logs "}},
		"under the root":              {dir: "/", output: "/a.txt\n", want: []string{"a.txt"}},
		"characters ls will not show": {dir: "/srv/app", output: "/srv/app/???.txt\n/srv/app/a.txt\n", want: []string{"a.txt"}, unread: true},
		// The line could be the name itself, or another name ls has changed.
		"a name with a question mark": {dir: "/srv/app", output: "/srv/app/what?.txt\n", unread: true},
		"a newline inside a name":     {dir: "/srv/app", output: "/srv/app/new\nline.txt\n", want: []string{"new"}, unread: true},
		"the same line twice":         {dir: "/srv/app", output: "/srv/app/a.txt\n/srv/app/a.txt\n", want: []string{"a.txt"}, unread: true},
	}
	for name, tc := range cases {
		got, unread := ReadExisting(tc.dir, names, tc.output)
		if !reflect.DeepEqual(got, tc.want) || unread != tc.unread {
			t.Errorf("%s: ReadExisting = %q, unread %v; want %q, unread %v", name, got, unread, tc.want, tc.unread)
		}
	}
}

// A folder whose name ends in a space is listed and copied as itself, never as
// the folder of the same name without the space.
func TestCommandsKeepAFolderNameThatEndsInASpace(t *testing.T) {
	list, err := ListCommand("/logs ")
	if err != nil || !reflect.DeepEqual(list, []string{"ls", "-1Ap", "/logs "}) {
		t.Fatalf("ListCommand = %q, %v", list, err)
	}
	download, err := DownloadCommand("/logs ", []string{"app.log "})
	if err != nil || !reflect.DeepEqual(download, []string{"tar", "cf", "-", "-C", "/logs ", "./app.log "}) {
		t.Fatalf("DownloadCommand = %q, %v", download, err)
	}
	upload, err := UploadCommand("/logs ", true)
	if err != nil || !reflect.DeepEqual(upload, []string{"tar", "-xmf", "-", "-C", "/logs "}) {
		t.Fatalf("UploadCommand = %q, %v", upload, err)
	}
	if dir, ok := ParseWorkingDirectory("/logs \n"); !ok || dir != "/logs " {
		t.Fatalf("ParseWorkingDirectory = %q, %v", dir, ok)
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
		"a line break in it": {output: "/srv/two\nlines\n", want: "/srv/two\nlines", ok: true},
	}
	for name, tc := range cases {
		got, ok := ParseWorkingDirectory(tc.output)
		if got != tc.want || ok != tc.ok {
			t.Errorf("%s: ParseWorkingDirectory(%q) = %q, %v; want %q, %v", name, tc.output, got, ok, tc.want, tc.ok)
		}
	}
}

// A selected link is copied as what it points to. tar follows links for the
// whole command (-h), so only links to files go in such a command; a link to a
// folder is named through itself ("name/."), which archives the folder while
// the links inside it stay links.
func TestLinkedCommandsFollowOnlyTheNamedLinks(t *testing.T) {
	files, err := LinkedFileCommands("/etc/config/", []string{"app.yaml", "-db.yaml", "third"}, 2)
	if err != nil {
		t.Fatalf("LinkedFileCommands: %v", err)
	}
	wantFiles := [][]string{
		{"tar", "chf", "-", "-C", "/etc/config", "./app.yaml", "./-db.yaml"},
		{"tar", "chf", "-", "-C", "/etc/config", "./third"},
	}
	if !reflect.DeepEqual(files, wantFiles) {
		t.Errorf("LinkedFileCommands = %q, want %q", files, wantFiles)
	}

	folders, err := LinkedFolderCommands("/srv", []string{"current", "previous"}, 500)
	if err != nil {
		t.Fatalf("LinkedFolderCommands: %v", err)
	}
	wantFolders := [][]string{{"tar", "cf", "-", "-C", "/srv", "./current/.", "./previous/."}}
	if !reflect.DeepEqual(folders, wantFolders) {
		t.Errorf("LinkedFolderCommands = %q, want %q", folders, wantFolders)
	}

	if _, err := LinkedFileCommands("/srv", []string{"../etc/shadow"}, 500); !errors.Is(err, ErrInvalidEntryName) {
		t.Errorf("a name outside the folder: error = %v, want ErrInvalidEntryName", err)
	}
	if commands, err := LinkedFolderCommands("/srv", nil, 500); err != nil || len(commands) != 0 {
		t.Errorf("no names = %q, %v; want no commands", commands, err)
	}
}

func TestFollowedStatCommandReadsWhatLinksPointTo(t *testing.T) {
	got := FollowedStatCommand("/etc/config", []string{"app.yaml", "-odd"})
	want := []string{"stat", "-L", "-c", StatFormat, "/etc/config/app.yaml", "/etc/config/-odd"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("FollowedStatCommand = %q, want %q", got, want)
	}
}

// A command that ran and reported failure is an answer; an exec that was cut
// off is not.
func TestIsCommandExitTellsACommandsOwnFailureFromACutOffExec(t *testing.T) {
	answers := []error{
		errors.New("command terminated with exit code 1"),
		errors.New(`exec: "stat": executable file not found in $PATH`),
	}
	for _, err := range answers {
		if !IsCommandExit(err, "") {
			t.Errorf("IsCommandExit(%q) = false, want the command's own failure", err)
		}
	}
	cutOff := []error{
		nil,
		context.Canceled,
		context.DeadlineExceeded,
		errors.New("error reading from error stream: connection reset by peer"),
	}
	for _, err := range cutOff {
		if IsCommandExit(err, "") {
			t.Errorf("IsCommandExit(%v) = true, want not an answer from the command", err)
		}
	}
}

// Names that were not agreed go first, to a tar that keeps whatever is there;
// the agreed names follow, to a tar that replaces.
func TestUploadStepsKeepWhatWasNotAgreedAndReplaceWhatWas(t *testing.T) {
	keep := []string{"tar", "-xmkf", "-", "-C", "/etc/checkout"}
	replace := []string{"tar", "-xmf", "-", "-C", "/etc/checkout"}
	names := []string{"a.yaml", "b.yaml", "c.yaml"}
	cases := map[string]struct {
		agreed []string
		want   []UploadStep
	}{
		"nothing agreed":    {want: []UploadStep{{Names: names, Command: keep, Keeps: true}}},
		"everything agreed": {agreed: names, want: []UploadStep{{Names: names, Command: replace}}},
		"one name agreed": {agreed: []string{"b.yaml"}, want: []UploadStep{
			{Names: []string{"a.yaml", "c.yaml"}, Command: keep, Keeps: true},
			{Names: []string{"b.yaml"}, Command: replace},
		}},
		"an agreed name that is not copied": {agreed: []string{"other"}, want: []UploadStep{{Names: names, Command: keep, Keeps: true}}},
	}
	for name, tc := range cases {
		got, err := UploadSteps("/etc/checkout/", names, tc.agreed)
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: UploadSteps = %+v, %v; want %+v", name, got, err, tc.want)
		}
	}
	if _, err := UploadSteps("etc", names, nil); err == nil {
		t.Error("UploadSteps accepted a folder that is not absolute")
	}
}

// A new folder's name is taken with a command that fails when it is in use.
func TestClaimFolderCreatesTheFolderOnlyIfItsNameIsFree(t *testing.T) {
	cases := map[string]struct {
		dir, name string
		perm      fs.FileMode
		want      FolderClaim
	}{
		"the local folder's mode": {dir: "/srv/", name: "conf", perm: 0o750, want: FolderClaim{
			Name: "conf", Create: []string{"mkdir", "-m", "750", "/srv/conf"}, Folder: "/srv/conf",
		}},
		// tar must be able to write into the folder it is about to fill.
		"a folder its owner cannot write to": {dir: "/srv", name: "conf", perm: 0o555, want: FolderClaim{
			Name: "conf", Create: []string{"mkdir", "-m", "755", "/srv/conf"}, Folder: "/srv/conf",
		}},
		// As tar makes it under the usual umask: others never get to write.
		"a folder anyone can write to": {dir: "/srv", name: "conf", perm: 0o777, want: FolderClaim{
			Name: "conf", Create: []string{"mkdir", "-m", "755", "/srv/conf"}, Folder: "/srv/conf",
		}},
		"in the root folder": {dir: "/", name: "a b", perm: 0o700, want: FolderClaim{
			Name: "a b", Create: []string{"mkdir", "-m", "700", "/a b"}, Folder: "/a b",
		}},
	}
	for name, tc := range cases {
		got, err := ClaimFolder(tc.dir, tc.name, tc.perm)
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: ClaimFolder = %+v, %v; want %+v", name, got, err, tc.want)
		}
	}
	if _, err := ClaimFolder("srv", "conf", 0o755); err == nil {
		t.Error("ClaimFolder accepted a folder that is not absolute")
	}
	if _, err := ClaimFolder("/srv", "../etc", 0o755); err == nil {
		t.Error("ClaimFolder accepted a name outside the folder")
	}
}

// The listing names the directory with a trailing slash and asks for each
// path with a NUL after it, so a name arrives as it is.
func TestNamesAndFoldersCommandsAskForExactNames(t *testing.T) {
	names, err := NamesCommand("/var/log/")
	if want := []string{"find", "/var/log/", "-mindepth", "1", "-maxdepth", "1", "-print0"}; err != nil || !reflect.DeepEqual(names, want) {
		t.Fatalf("NamesCommand = %q, %v; want %q", names, err, want)
	}
	root, err := NamesCommand("/")
	if err != nil || root[1] != "/" {
		t.Fatalf("NamesCommand(/) = %q, %v; want the root named once", root, err)
	}
	folders, err := FoldersCommand("/var/log")
	if want := []string{"find", "/var/log/", "-mindepth", "1", "-maxdepth", "1", "-type", "d", "-print0"}; err != nil || !reflect.DeepEqual(folders, want) {
		t.Fatalf("FoldersCommand = %q, %v; want %q", folders, err, want)
	}
	sockets, err := SocketsCommand("/var/run")
	if want := []string{"find", "/var/run/", "-mindepth", "1", "-maxdepth", "1", "-type", "s", "-print0"}; err != nil || !reflect.DeepEqual(sockets, want) {
		t.Fatalf("SocketsCommand = %q, %v; want %q", sockets, err, want)
	}
	if _, err := NamesCommand("var/log"); !errors.Is(err, ErrInvalidRemotePath) {
		t.Fatalf("NamesCommand accepted a path that is not absolute: %v", err)
	}
}
