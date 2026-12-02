package filetransfer

import (
	"errors"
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

// The archive is rooted at the entry's parent and names it "./<base>", so a
// file whose name starts with "-" cannot be read by tar as an option.
func TestDownloadCommandArchivesRelativeToTheParent(t *testing.T) {
	got, err := DownloadCommand("/var/log/-weird name.log")
	if err != nil {
		t.Fatalf("DownloadCommand: %v", err)
	}
	want := []string{"tar", "cf", "-", "-C", "/var/log", "./-weird name.log"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("DownloadCommand = %q, want %q", got, want)
	}
}

func TestDownloadCommandRefusesTheFilesystemRoot(t *testing.T) {
	if _, err := DownloadCommand("/"); !errors.Is(err, ErrInvalidRemotePath) {
		t.Fatalf("DownloadCommand(/) error = %v, want ErrInvalidRemotePath", err)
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
