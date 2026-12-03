// Package filetransfer holds the cluster-independent half of copying files to
// and from a container: the commands run in the container, the parsing of
// their output, and the tar streams on this computer's side.
//
// Like `kubectl cp`, a copy is a tar stream over pods/exec, so the container
// needs a `tar` binary; browsing a container directory needs `find` or `ls`.
package filetransfer

import (
	"errors"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

var (
	// ErrInvalidRemotePath rejects a container path that is not an absolute path
	// the commands can take as a single argument.
	ErrInvalidRemotePath = errors.New("invalid container path")
	// ErrInvalidEntryName rejects a name that is not one entry of the folder a
	// copy reads from.
	ErrInvalidEntryName = errors.New("invalid entry name")
)

// StatFormat prints type, size, modification time and path. The path is last
// so a "|" inside a file name cannot shift the other fields.
const StatFormat = "%F|%s|%Y|%n"

// CleanRemotePath validates and normalizes a container path. Every command
// here receives paths as arguments, never through a shell, and an absolute
// path can never be read as an option. The path is taken as it is: a space is
// part of a name, so "/logs " and "/logs" are two folders, and so is a line
// break, which a name may hold. Only a NUL cannot be in an argument.
func CleanRemotePath(raw string) (string, error) {
	if !strings.HasPrefix(raw, "/") {
		return "", fmt.Errorf("%w: %q is not an absolute path", ErrInvalidRemotePath, raw)
	}
	if strings.Contains(raw, "\x00") {
		return "", fmt.Errorf("%w: path contains a NUL", ErrInvalidRemotePath)
	}
	return path.Clean(raw), nil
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

// RemoteRoot is the top of a container's filesystem.
const RemoteRoot = "/"

// WorkingDirectoryCommand prints the directory a command starts in: the
// container's working directory, since exec runs commands there.
func WorkingDirectoryCommand() []string {
	return []string{"pwd"}
}

// ParseWorkingDirectory reads `pwd` output: one absolute path and the line
// break that ends it. Anything else (nothing, a directory outside the
// container's root, which prints as "(unreachable)/…") is not a directory
// that can be listed.
func ParseWorkingDirectory(output string) (string, bool) {
	line := strings.TrimSuffix(output, "\n")
	cleaned, err := CleanRemotePath(line)
	if line == "" || err != nil {
		return "", false
	}
	return cleaned, true
}

// NamesCommand lists a directory's entries, dotfiles included, each as its
// path followed by a NUL: the one byte a name cannot hold, so every name
// arrives exactly as it is, whatever it contains. The directory is named with
// a trailing slash, so a link to a directory lists what it points to and
// anything that is not a directory is an error.
func NamesCommand(dir string) ([]string, error) {
	cleaned, err := CleanRemotePath(dir)
	if err != nil {
		return nil, err
	}
	return []string{"find", joinRemote(cleaned, ""), "-mindepth", "1", "-maxdepth", "1", "-print0"}, nil
}

// FoldersCommand is NamesCommand for the entries that are directories, for a
// container without `stat` to say which they are.
func FoldersCommand(dir string) ([]string, error) {
	return namesOfKindCommand(dir, "d")
}

// SocketsCommand is NamesCommand for the entries that are sockets. tar leaves
// a socket out of an archive without failing, so this is how a download tells
// a socket from an entry the container did not send.
func SocketsCommand(dir string) ([]string, error) {
	return namesOfKindCommand(dir, "s")
}

// namesOfKindCommand is NamesCommand for the entries of one of find's types.
func namesOfKindCommand(dir, kind string) ([]string, error) {
	cleaned, err := CleanRemotePath(dir)
	if err != nil {
		return nil, err
	}
	return []string{"find", joinRemote(cleaned, ""), "-mindepth", "1", "-maxdepth", "1", "-type", kind, "-print0"}, nil
}

// ListCommand lists a directory one name per line, including dotfiles, with a
// trailing slash on directories. It is what a container without `find` is
// asked instead of NamesCommand. `ls` does not always print a name as it is:
// a line break inside one splits it in two, and BusyBox prints `?` for a
// character it will not show.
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
	return statCommand(dir, names)
}

// FollowedStatCommand is StatCommand for what the named links point to.
func FollowedStatCommand(dir string, names []string) []string {
	return statCommand(dir, names, "-L")
}

func statCommand(dir string, names []string, flags ...string) []string {
	command := make([]string, 0, len(names)+len(flags)+3)
	command = append(command, "stat")
	command = append(command, flags...)
	command = append(command, "-c", StatFormat)
	for _, name := range names {
		command = append(command, joinRemote(dir, name))
	}
	return command
}

// CleanEntryNames validates the entries of one folder that a copy names. Each
// must be a single entry of that folder, so no name can reach another place:
// not empty, not "." or "..", and holding no path separator of the container
// or of this computer. A name given twice is refused too.
func CleanEntryNames(names []string) ([]string, error) {
	if len(names) == 0 {
		return nil, fmt.Errorf("%w: nothing was named to copy", ErrInvalidEntryName)
	}
	seen := make(map[string]struct{}, len(names))
	for _, name := range names {
		if !isSingleEntryName(name) {
			return nil, fmt.Errorf("%w: %q is not an entry of the folder", ErrInvalidEntryName, name)
		}
		if _, repeated := seen[name]; repeated {
			return nil, fmt.Errorf("%w: %q is named twice", ErrInvalidEntryName, name)
		}
		seen[name] = struct{}{}
	}
	return slices.Clone(names), nil
}

func isSingleEntryName(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	return !strings.ContainsAny(name, "/\x00"+string(filepath.Separator))
}

// archiveForm is one way tar archives named entries of a directory.
type archiveForm struct {
	// mode is tar's operation and options.
	mode string
	// suffix follows each "./<name>" argument.
	suffix string
}

var (
	// archiveAsListed archives each entry as it is; a link stays a link.
	archiveAsListed = archiveForm{mode: "cf"}
	// archiveLinkedFiles follows links (-h). tar follows every link a command
	// meets, so this form is only for names known to be links to files.
	archiveLinkedFiles = archiveForm{mode: "chf"}
	// archiveLinkedFolders names each link through itself ("name/."), which
	// archives the folder it points to and leaves the links inside as links.
	archiveLinkedFolders = archiveForm{mode: "cf", suffix: "/."}
)

// command archives entries of one directory to stdout. The archive is rooted
// at the directory and names each entry "./<name>", so extraction sees
// relative names and a name starting with "-" is not an option.
func (f archiveForm) command(dir string, names []string) ([]string, error) {
	cleaned, err := CleanRemotePath(dir)
	if err != nil {
		return nil, err
	}
	entries, err := CleanEntryNames(names)
	if err != nil {
		return nil, err
	}
	command := make([]string, 0, len(entries)+5)
	command = append(command, "tar", f.mode, "-", "-C", cleaned)
	for _, name := range entries {
		command = append(command, "./"+name+f.suffix)
	}
	return command, nil
}

// commands is command for as many commands as it takes to give each at most
// batch names, in order. Exec passes a command's arguments in the request, so
// a long selection cannot go in one.
func (f archiveForm) commands(dir string, names []string, batch int) ([][]string, error) {
	entries, err := CleanEntryNames(names)
	if err != nil {
		return nil, err
	}
	commands := make([][]string, 0, (len(entries)+batch-1)/batch)
	for chunk := range slices.Chunk(entries, batch) {
		command, err := f.command(dir, chunk)
		if err != nil {
			return nil, err
		}
		commands = append(commands, command)
	}
	return commands, nil
}

// DownloadCommand archives entries of one directory to stdout, each as it is
// listed: a symbolic link is archived as a link, not as what it points to.
func DownloadCommand(dir string, names []string) ([]string, error) {
	return archiveAsListed.command(dir, names)
}

// DownloadCommands is DownloadCommand for a selection of any length, in
// commands of at most batch names.
func DownloadCommands(dir string, names []string, batch int) ([][]string, error) {
	return archiveAsListed.commands(dir, names, batch)
}

// LinkedFileCommands archives the files that the named links point to, each
// under its link's name. Without names there is nothing to run.
func LinkedFileCommands(dir string, names []string, batch int) ([][]string, error) {
	if len(names) == 0 {
		return nil, nil
	}
	return archiveLinkedFiles.commands(dir, names, batch)
}

// LinkedFolderCommands archives the folders that the named links point to,
// each under its link's name. Without names there is nothing to run.
func LinkedFolderCommands(dir string, names []string, batch int) ([][]string, error) {
	if len(names) == 0 {
		return nil, nil
	}
	return archiveLinkedFolders.commands(dir, names, batch)
}

// UploadCommand extracts a tar stream from stdin into a directory. With
// overwrite it is the command `kubectl cp` runs. Without, tar keeps every file
// that is already there and reports it as an error (-k), so nothing in the
// container is replaced that the user did not agree to replace, whatever
// appeared there since the folder was listed.
func UploadCommand(destinationDir string, overwrite bool) ([]string, error) {
	cleaned, err := CleanRemotePath(destinationDir)
	if err != nil {
		return nil, err
	}
	mode := "-xmkf"
	if overwrite {
		mode = "-xmf"
	}
	return []string{"tar", mode, "-", "-C", cleaned}, nil
}

// UploadStep is one tar command of an upload and the entries it receives.
type UploadStep struct {
	Names   []string
	Command []string
	// Keeps is set for the step whose tar keeps what the directory has. That
	// tar still adds to a folder that is there, so each folder among its
	// names must be one the upload made first (ClaimFolder).
	Keeps bool
}

// UploadSteps are the commands an upload of names runs, in order. replace are
// the names the user agreed may replace what the directory has. tar keeps or
// replaces for a whole archive, so the names that were not agreed go first, to
// a tar that keeps whatever is there, and the agreed ones follow, to a tar
// that replaces. A step that would receive nothing is left out.
func UploadSteps(destinationDir string, names, replace []string) ([]UploadStep, error) {
	keep := Unagreed(names, replace)
	agreed := slices.DeleteFunc(slices.Clone(names), func(name string) bool {
		return !slices.Contains(replace, name)
	})
	var steps []UploadStep
	for _, step := range []struct {
		names     []string
		overwrite bool
	}{{keep, false}, {agreed, true}} {
		command, err := UploadCommand(destinationDir, step.overwrite)
		if err != nil {
			return nil, err
		}
		if len(step.names) > 0 {
			steps = append(steps, UploadStep{Names: step.names, Command: command, Keeps: !step.overwrite})
		}
	}
	return steps, nil
}

// FolderClaim is how an upload takes a new folder's name before tar writes
// into it.
type FolderClaim struct {
	Name string
	// Folder is the folder's path in the container.
	Folder string
	// Create makes the folder and fails when its name is taken, by anything.
	Create []string
}

// ClaimFolder builds the claim for a folder an upload is about to create in a
// directory. tar told to keep what is there (-k) still adds to a folder that
// is already there, so nothing but making the folder first tells a new folder
// from one that appeared since the directory was asked what it has. tar then
// leaves the folder's mode alone (GNU), so it is made with the local folder's:
// its owner can always write, and group and others never can, as under the
// usual umask.
func ClaimFolder(destinationDir, name string, perm fs.FileMode) (FolderClaim, error) {
	cleaned, err := CleanRemotePath(destinationDir)
	if err != nil {
		return FolderClaim{}, err
	}
	names, err := CleanEntryNames([]string{name})
	if err != nil {
		return FolderClaim{}, err
	}
	folder := joinRemote(cleaned, names[0])
	mode := strconv.FormatUint(uint64(perm.Perm()&^0o022|0o700), 8)
	return FolderClaim{Name: names[0], Folder: folder, Create: []string{"mkdir", "-m", mode, folder}}, nil
}

// ExistingCheck is one command that asks which of some names a directory has,
// and the names it asks about.
type ExistingCheck struct {
	Names   []string
	Command []string
}

// ExistingChecks ask which of the named entries a directory already has:
// `ls -d` prints the path of each one that exists, complains about the rest,
// and exits with success only when all of them exist. BusyBox counts a link
// that points at nothing as missing; tar's -k still keeps it. The names go in
// checks of at most batch each.
func ExistingChecks(dir string, names []string, batch int) ([]ExistingCheck, error) {
	cleaned, err := CleanRemotePath(dir)
	if err != nil {
		return nil, err
	}
	entries, err := CleanEntryNames(names)
	if err != nil {
		return nil, err
	}
	checks := make([]ExistingCheck, 0, (len(entries)+batch-1)/batch)
	for chunk := range slices.Chunk(entries, batch) {
		command := make([]string, 0, len(chunk)+2)
		command = append(command, "ls", "-d")
		for _, name := range chunk {
			command = append(command, joinRemote(cleaned, name))
		}
		checks = append(checks, ExistingCheck{Names: chunk, Command: command})
	}
	return checks, nil
}

// ReadExisting reads an ExistingCheck's output for an already cleaned
// directory. It returns the names the output reports as there, and whether the
// output holds a line that could not be read as one of the names. `ls` does
// not always print a name as it is: BusyBox prints `?` for a character it will
// not show, and a newline inside a name splits its line in two. A line with a
// `?` is never trusted either, since it may be another name changed that way.
// When a line could not be read, the names not found may still be there and
// have to be asked about one at a time, where the exit status answers.
func ReadExisting(dir string, names []string, output string) (existing []string, unread bool) {
	prefix := joinRemote(dir, "")
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			continue
		}
		name, under := strings.CutPrefix(line, prefix)
		readable := under && !strings.Contains(name, "?") && slices.Contains(names, name)
		if !readable || slices.Contains(existing, name) {
			unread = true
			continue
		}
		existing = append(existing, name)
	}
	return existing, unread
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

// IsCommandExit reports whether an exec failed because of the command itself:
// it ran and exited with an error status, or the container has no such
// program. That is an answer from the container. Any other failure means the
// exec was cut off (cancelled, timed out, connection lost) and says nothing
// about what the command would have reported.
func IsCommandExit(err error, stderr string) bool {
	if err == nil {
		return false
	}
	if IsMissingExecutable(err, stderr) {
		return true
	}
	var exit interface{ ExitStatus() int }
	return errors.As(err, &exit) || strings.Contains(err.Error(), "exit code")
}
