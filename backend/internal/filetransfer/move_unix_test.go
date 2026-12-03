//go:build !windows

package filetransfer

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// Where the disk cannot move without replacing in one step, the name is taken
// another way first. That must not replace either.
func TestMoveWithoutDiskSupportNeverReplaces(t *testing.T) {
	requireMoveNeverReplaces(t, moveWithoutDiskSupport)
}

// A disk that says it has no single step gets the other way; any other answer
// is the move's own failure and nothing else is tried.
func TestMoveUsesTheOtherWayOnlyWhenTheDiskHasNoSingleStep(t *testing.T) {
	requireMoveNeverReplaces(t, func(from, to string) error {
		return moveUsing(func(_, _ string) error { return syscall.ENOTSUP }, from, to)
	})

	dir := t.TempDir()
	from, to := filepath.Join(dir, "from"), filepath.Join(dir, "to")
	writeFile(t, from, "new")
	denied := moveUsing(func(_, _ string) error { return syscall.EACCES }, from, to)
	if !errors.Is(denied, fs.ErrPermission) {
		t.Fatalf("a move the disk refused: error = %v, want the disk's refusal", denied)
	}
	if _, err := os.Lstat(to); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a refused move still put an entry under the name (%v)", err)
	}
}

// A symbolic link is moved as the link it is, not as what it points to.
func TestMoveWithoutDiskSupportMovesALinkAsALink(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "real.txt"), "real")
	from, to := filepath.Join(dir, "link"), filepath.Join(dir, "moved")
	if err := os.Symlink("real.txt", from); err != nil {
		t.Fatal(err)
	}

	if err := moveWithoutDiskSupport(from, to); err != nil {
		t.Fatalf("moving a link: %v", err)
	}
	if pointsTo, err := os.Readlink(to); err != nil || pointsTo != "real.txt" {
		t.Fatalf("moved entry points to %q (%v), want the link to real.txt", pointsTo, err)
	}
	if _, err := os.Lstat(from); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the link is still at its old name (%v)", err)
	}

	// A taken name stops a link too, and the entry there is kept.
	if err := os.Symlink("real.txt", from); err != nil {
		t.Fatal(err)
	}
	taken := filepath.Join(dir, "real.txt")
	if err := moveWithoutDiskSupport(from, taken); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("a link onto a taken name: error = %v, want fs.ErrExist", err)
	}
	if got, _ := os.ReadFile(taken); string(got) != "real" {
		t.Fatalf("the file that was there = %q, want it kept", got)
	}
}

// Taking the name comes before the move. A move that then fails must not
// leave the name taken by an empty folder or a half-written file.
func TestAMoveThatFailsLeavesTheNameFree(t *testing.T) {
	dir := t.TempDir()
	to := filepath.Join(dir, "to")

	if err := moveFolderInto(filepath.Join(dir, "gone"), to); err == nil {
		t.Fatal("moving a folder that is not there succeeded")
	}
	if _, err := os.Lstat(to); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a failed folder move left the name taken (%v)", err)
	}

	// Reading a folder as a file fails once the new file is open.
	unreadable := filepath.Join(dir, "folder")
	writeFolder(t, unreadable, "x")
	info, err := os.Lstat(unreadable)
	if err != nil {
		t.Fatal(err)
	}
	if err := copyInto(unreadable, to, info); err == nil {
		t.Fatal("copying what cannot be read succeeded")
	}
	if _, err := os.Lstat(to); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a failed copy left a file under the name (%v)", err)
	}
}

// A disk without hard links gets a copy, made only under a free name.
func TestCopyIntoNeverReplaces(t *testing.T) {
	dir := t.TempDir()
	from, to := filepath.Join(dir, "from"), filepath.Join(dir, "to")
	writeFile(t, from, "new")
	if err := os.Chmod(from, 0o750); err != nil {
		t.Fatal(err)
	}
	writeFile(t, to, "theirs")
	info, err := os.Lstat(from)
	if err != nil {
		t.Fatal(err)
	}

	if err := copyInto(from, to, info); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("onto a taken name: error = %v, want fs.ErrExist", err)
	}
	if got, _ := os.ReadFile(to); string(got) != "theirs" {
		t.Fatalf("the file that was there = %q, want it kept", got)
	}
	if got, _ := os.ReadFile(from); string(got) != "new" {
		t.Fatalf("the file to move = %q, want it untouched", got)
	}

	free := filepath.Join(dir, "free")
	if err := copyInto(from, free, info); err != nil {
		t.Fatalf("to a free name: %v", err)
	}
	moved, err := os.Lstat(free)
	if err != nil || moved.Mode().Perm() != 0o750 {
		t.Fatalf("moved file mode = %v (%v), want the one it had", moved.Mode().Perm(), err)
	}
	if got, _ := os.ReadFile(free); string(got) != "new" {
		t.Fatalf("moved file = %q, want new", got)
	}
	if _, err := os.Lstat(from); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the file is still at its old name (%v)", err)
	}
}

// What cannot be moved without the risk of replacing is refused, not moved the
// plain way.
func TestMoveWithoutDiskSupportRefusesWhatItCannotMoveSafely(t *testing.T) {
	dir := t.TempDir()
	from, to := filepath.Join(dir, "pipe"), filepath.Join(dir, "to")
	if err := syscall.Mkfifo(from, 0o600); err != nil {
		t.Skipf("named pipes are not available here: %v", err)
	}

	if err := moveWithoutDiskSupport(from, to); !errors.Is(err, errors.ErrUnsupported) {
		t.Fatalf("moving a named pipe: error = %v, want it refused as unsupported", err)
	}
	if _, err := os.Lstat(from); err != nil {
		t.Fatalf("the refused entry is gone: %v", err)
	}
	if _, err := os.Lstat(to); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a refused move put an entry under the name (%v)", err)
	}
}
