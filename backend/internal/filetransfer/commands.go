// Package filetransfer holds the cluster-independent half of copying files to
// and from a container: the commands run in the container, the parsing of
// their output, and the tar streams on this computer's side.
//
// Like `kubectl cp`, a copy is a tar stream over pods/exec, so the container
// needs a `tar` binary; browsing a container directory needs `ls`.
package filetransfer

import (
	"errors"
	"fmt"
	"path"
	"strings"
)

// ErrInvalidRemotePath rejects a container path that is not an absolute path
// the commands can take as a single argument.
var ErrInvalidRemotePath = errors.New("invalid container path")

// StatFormat prints type, size, modification time and path. The path is last
// so a "|" inside a file name cannot shift the other fields.
const StatFormat = "%F|%s|%Y|%n"

// CleanRemotePath validates and normalizes a container path. Every command
// here receives paths as arguments, never through a shell, and an absolute
// path can never be read as an option.
func CleanRemotePath(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, "/") {
		return "", fmt.Errorf("%w: %q is not an absolute path", ErrInvalidRemotePath, raw)
	}
	if strings.ContainsAny(trimmed, "\x00\n\r") {
		return "", fmt.Errorf("%w: path contains a control character", ErrInvalidRemotePath)
	}
	return path.Clean(trimmed), nil
}

// RemoteParent returns the directory above dir, or "" for the root.
func RemoteParent(dir string) string {
	if dir == "/" || dir == "" {
		return ""
	}
	return path.Dir(dir)
}

// joinRemote appends a name to a cleaned directory without doubling the root slash.
func joinRemote(dir, name string) string {
	if dir == "/" {
		return "/" + name
	}
	return dir + "/" + name
}

// ListCommand lists a directory one name per line, including dotfiles, with a
// trailing slash on directories.
func ListCommand(dir string) ([]string, error) {
	cleaned, err := CleanRemotePath(dir)
	if err != nil {
		return nil, err
	}
	return []string{"ls", "-1Ap", cleaned}, nil
}

// StatCommand reads type, size and modification time for names inside an
// already cleaned directory.
func StatCommand(dir string, names []string) []string {
	command := make([]string, 0, len(names)+3)
	command = append(command, "stat", "-c", StatFormat)
	for _, name := range names {
		command = append(command, joinRemote(dir, name))
	}
	return command
}

// DownloadCommand archives one file or directory to stdout. The archive is
// rooted at the entry's parent and names the entry "./<base>", so extraction
// sees relative names and a base name starting with "-" is not an option.
func DownloadCommand(remotePath string) ([]string, error) {
	cleaned, err := CleanRemotePath(remotePath)
	if err != nil {
		return nil, err
	}
	if cleaned == "/" {
		return nil, fmt.Errorf("%w: the filesystem root cannot be copied", ErrInvalidRemotePath)
	}
	return []string{"tar", "cf", "-", "-C", path.Dir(cleaned), "./" + path.Base(cleaned)}, nil
}

// UploadCommand extracts a tar stream from stdin into a directory. It is the
// command `kubectl cp` runs.
func UploadCommand(destinationDir string) ([]string, error) {
	cleaned, err := CleanRemotePath(destinationDir)
	if err != nil {
		return nil, err
	}
	return []string{"tar", "-xmf", "-", "-C", cleaned}, nil
}

// IsMissingExecutable reports whether an exec failed because the container has
// no such program. Runtimes report that when starting the process; a shell
// wrapper reports it as exit status 126 or 127.
func IsMissingExecutable(err error, stderr string) bool {
	if err == nil {
		return false
	}
	message := err.Error()
	if strings.Contains(message, "executable file not found") ||
		strings.Contains(stderr, "executable file not found") {
		return true
	}
	var exit interface{ ExitStatus() int }
	if errors.As(err, &exit) {
		return exit.ExitStatus() == 126 || exit.ExitStatus() == 127
	}
	return strings.Contains(message, "exit code 127") || strings.Contains(message, "exit code 126")
}
