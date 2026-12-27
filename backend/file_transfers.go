package backend

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/luxury-yacht/app/backend/internal/config"
	"github.com/luxury-yacht/app/backend/internal/errorstatus"
	"github.com/luxury-yacht/app/backend/internal/filetransfer"
	"github.com/luxury-yacht/app/backend/internal/logsources"
	"github.com/luxury-yacht/app/backend/resources/common"
	podspkg "github.com/luxury-yacht/app/backend/resources/pods"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/tools/remotecommand"
)

// containerCommandErrorLimit caps how much of a command's stderr is kept to
// explain its failure.
const containerCommandErrorLimit = 8 << 10

// cappedBuffer keeps the first limit bytes written to it and drops the rest,
// so a command's output cannot grow the app's memory without bound.
type cappedBuffer struct {
	mu        sync.Mutex
	buffer    bytes.Buffer
	limit     int
	truncated bool
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if room := b.limit - b.buffer.Len(); room >= len(p) {
		b.buffer.Write(p)
	} else {
		b.truncated = true
		if room > 0 {
			b.buffer.Write(p[:room])
		}
	}
	// Report the whole write so the stream keeps draining the command.
	return len(p), nil
}

func (b *cappedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.String()
}

func (b *cappedBuffer) wasTruncated() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.truncated
}

// containerCommandError is a command's failure as the container explained it.
// It is the container's outcome, not an application failure.
func containerCommandError(err error, stderr string) error {
	if explanation := strings.TrimSpace(stderr); explanation != "" {
		err = errorstatus.WithMessage(explanation, err)
	}
	return errorstatus.ClusterOutcome(err)
}

// localFileError marks a failure of this computer's filesystem (a missing or
// unwritable folder, a full disk, a name taken by another kind of entry) as
// routine rather than an application failure.
func localFileError(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return errorstatus.NotFound(err)
	}
	return errorstatus.Conflict(err)
}

// validateContainerTarget requires a complete Pod reference and a container.
func validateContainerTarget(target ObjectRef, container string) error {
	if err := requireTargetIdentity(target, podspkg.Identity); err != nil {
		return err
	}
	if err := requirePodObject(target.Namespace, target.Name); err != nil {
		return err
	}
	if strings.TrimSpace(container) == "" {
		return errorstatus.BadRequest(fmt.Errorf("container is required"))
	}
	return nil
}

type containerCommandResult struct {
	stdout    string
	stderr    string
	truncated bool
}

// runContainerCommand runs a command in a container and captures its output.
func (o *OperationsCoordinator) runContainerCommand(
	ctx context.Context,
	deps common.Dependencies,
	target ObjectRef,
	container string,
	command []string,
) (containerCommandResult, error) {
	executor, err := o.buildShellExecutor(deps, target.Namespace, target.Name, "exec", &corev1.PodExecOptions{
		Container: container,
		Command:   command,
		Stdout:    true,
		Stderr:    true,
	})
	if err != nil {
		return containerCommandResult{}, err
	}
	return captureContainerCommand(ctx, executor)
}

// captureContainerCommand runs a prepared command and captures its output.
func captureContainerCommand(ctx context.Context, executor remotecommand.Executor) (containerCommandResult, error) {
	stdout := &cappedBuffer{limit: config.ContainerCommandOutputLimit}
	stderr := &cappedBuffer{limit: containerCommandErrorLimit}
	err := executor.StreamWithContext(ctx, remotecommand.StreamOptions{Stdout: stdout, Stderr: stderr})
	return containerCommandResult{stdout: stdout.String(), stderr: stderr.String(), truncated: stdout.wasTruncated()}, err
}

// followContainerLinks asks the container what the links among entries of dir
// point to and records it on them (`stat -L`, a batch at a time). stat exits
// non-zero when it cannot follow one link, and what it did print still
// applies; a container without stat leaves every link unfollowed. An exec
// that was cut off is an error: it says nothing about the links. A folder
// without links runs nothing.
func followContainerLinks(dir string, entries []filetransfer.Entry, run runInContainer) ([]filetransfer.Entry, error) {
	var links []string
	for _, entry := range entries {
		if entry.Kind == filetransfer.KindSymlink {
			links = append(links, entry.Name)
		}
	}
	for batch := range slices.Chunk(links, config.ContainerDirectoryStatBatch) {
		result, err := run(filetransfer.FollowedStatCommand(dir, batch))
		if err != nil && !filetransfer.IsCommandExit(err, result.stderr) {
			return nil, containerCommandError(err, result.stderr)
		}
		if result.truncated {
			continue
		}
		entries = filetransfer.ApplyLinkTargets(entries, dir, result.stdout)
	}
	return entries, nil
}

// ListContainerDirectory lists one directory of a container, as `find` and
// `stat` inside it report it; a request without a path lists the container's
// working directory. It needs the same pods/exec permission as a shell.
func (o *OperationsCoordinator) ListContainerDirectory(req ContainerDirectoryRequest) (*ContainerDirectoryListing, error) {
	listing, err := o.listContainerDirectory(req)
	if err != nil {
		return nil, userActionError(req.Target, err)
	}
	return listing, nil
}

func (o *OperationsCoordinator) listContainerDirectory(req ContainerDirectoryRequest) (*ContainerDirectoryListing, error) {
	// No path asks for the working directory. Any other is taken as it is: a
	// space is part of a name.
	requested := req.Path
	if requested != "" {
		if _, err := filetransfer.CleanRemotePath(requested); err != nil {
			return nil, errorstatus.BadRequest(err)
		}
	}
	if err := validateContainerTarget(req.Target, req.Container); err != nil {
		return nil, err
	}
	deps, err := o.resolveShellDependencies(req.Target.ClusterID)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(o.operationContext(), config.FileTransferRequestTimeout)
	defer cancel()
	if err := o.requireShellExecPermission(ctx, deps, ShellSessionRequest{Target: req.Target}); err != nil {
		return nil, err
	}
	if requested != "" {
		return o.readContainerDirectory(ctx, deps, req, requested)
	}
	return o.readContainerStartDirectory(ctx, deps, req)
}

// readContainerStartDirectory lists where a browser of the container opens:
// its working directory, or its root when that directory cannot be listed
// (not readable by the container's user, or gone). Only this default falls
// back; a directory asked for by path reports its own failure.
func (o *OperationsCoordinator) readContainerStartDirectory(
	ctx context.Context,
	deps common.Dependencies,
	req ContainerDirectoryRequest,
) (*ContainerDirectoryListing, error) {
	start := o.containerWorkingDirectory(ctx, deps, req)
	listing, err := o.readContainerDirectory(ctx, deps, req, start)
	if err == nil || start == filetransfer.RemoteRoot {
		return listing, err
	}
	return o.readContainerDirectory(ctx, deps, req, filetransfer.RemoteRoot)
}

// containerWorkingDirectory is the directory the container's commands start
// in, as `pwd` there reports it. A container that cannot say (no `pwd`, or an
// answer that is not one absolute path) is browsed from its root; if exec
// itself is failing, the listing that follows reports why.
func (o *OperationsCoordinator) containerWorkingDirectory(
	ctx context.Context,
	deps common.Dependencies,
	req ContainerDirectoryRequest,
) string {
	result, err := o.runContainerCommand(ctx, deps, req.Target, req.Container, filetransfer.WorkingDirectoryCommand())
	if err != nil {
		return filetransfer.RemoteRoot
	}
	if dir, ok := filetransfer.ParseWorkingDirectory(result.stdout); ok {
		return dir
	}
	return filetransfer.RemoteRoot
}

// runInContainer runs a command in the container being browsed and captures
// what it prints.
type runInContainer func(command []string) (containerCommandResult, error)

// readContainerDirectory lists one directory: its names, then `stat` for
// details.
func (o *OperationsCoordinator) readContainerDirectory(
	ctx context.Context,
	deps common.Dependencies,
	req ContainerDirectoryRequest,
	requested string,
) (*ContainerDirectoryListing, error) {
	dir, err := filetransfer.CleanRemotePath(requested)
	if err != nil {
		return nil, errorstatus.BadRequest(err)
	}
	run := func(command []string) (containerCommandResult, error) {
		return o.runContainerCommand(ctx, deps, req.Target, req.Container, command)
	}
	listing := &ContainerDirectoryListing{Path: dir, Parent: filetransfer.RemoteParent(dir), Entries: []filetransfer.Entry{}}
	names, err := listContainerNames(dir, run)
	if err != nil {
		return nil, err
	}
	if names.missingTool != "" {
		listing.MissingTool = names.missingTool
		return listing, nil
	}
	entries := names.entries
	listing.Truncated = names.cutShort || len(entries) > config.ContainerDirectoryMaxEntries
	if len(entries) > config.ContainerDirectoryMaxEntries {
		entries = entries[:config.ContainerDirectoryMaxEntries]
	}
	described, err := describeContainerEntries(dir, entries, run)
	if err != nil {
		return nil, err
	}
	if names.kindsUnknown && !anyEntryHasDetails(described) {
		described = markContainerFolders(dir, described, run)
	}
	listing.Entries, err = followContainerLinks(dir, described, run)
	if err != nil {
		return nil, err
	}
	listing.DetailsAvailable = len(entries) == 0 || anyEntryHasDetails(listing.Entries)
	return listing, nil
}

// containerNames are the names a container reported for one directory.
type containerNames struct {
	entries []filetransfer.Entry
	// cutShort is set when these may not be all of the directory's names.
	cutShort bool
	// kindsUnknown is set when nothing yet says which entries are folders.
	kindsUnknown bool
	// missingTool names the program the container lacks when it has no way to
	// list a directory.
	missingTool string
}

// listContainerNames asks the container for a directory's names with `find`,
// which prints each one exactly as it is. find exits with an error when it
// could not look at an entry, one that vanished meanwhile for instance; the
// names it did print still apply, though they may not be all of them. A
// directory it could not read at all prints nothing and is an error, and so
// is an exec that was cut off. A container without find is asked with `ls`.
func listContainerNames(dir string, run runInContainer) (containerNames, error) {
	command, err := filetransfer.NamesCommand(dir)
	if err != nil {
		return containerNames{}, errorstatus.BadRequest(err)
	}
	result, err := run(command)
	switch {
	case filetransfer.IsMissingExecutable(err, result.stderr):
		return listContainerNamesWithLs(dir, run)
	case err != nil && (result.stdout == "" || !filetransfer.IsCommandExit(err, result.stderr)):
		return containerNames{}, containerCommandError(err, result.stderr)
	}
	return containerNames{
		entries:      filetransfer.NamedEntries(filetransfer.ParseNames(dir, result.stdout)),
		cutShort:     result.truncated || err != nil,
		kindsUnknown: true,
	}, nil
}

// listContainerNamesWithLs asks a container that has no `find` for a
// directory's names with `ls`, which marks the folders. ls does not print
// every name as it is (see filetransfer.ListCommand), so an entry with such a
// name may not open or copy.
func listContainerNamesWithLs(dir string, run runInContainer) (containerNames, error) {
	command, err := filetransfer.ListCommand(dir)
	if err != nil {
		return containerNames{}, errorstatus.BadRequest(err)
	}
	result, err := run(command)
	if filetransfer.IsMissingExecutable(err, result.stderr) {
		return containerNames{missingTool: "ls"}, nil
	}
	if err != nil {
		return containerNames{}, containerCommandError(err, result.stderr)
	}
	entries := filetransfer.ParseNameListing(result.stdout)
	if filetransfer.ListsItself(entries) {
		return containerNames{}, errorstatus.NotFound(fmt.Errorf("%s is not a folder", dir))
	}
	return containerNames{entries: entries, cutShort: result.truncated}, nil
}

func anyEntryHasDetails(entries []filetransfer.Entry) bool {
	for _, entry := range entries {
		if entry.HasDetails {
			return true
		}
	}
	return false
}

// describeContainerEntries adds size, time and real kind from `stat`, a batch
// at a time. A container without a usable stat keeps the bare names. An exec
// that was cut off is an error: its output may end part-way through a record,
// and part of one record can read as another entry's.
func describeContainerEntries(dir string, entries []filetransfer.Entry, run runInContainer) ([]filetransfer.Entry, error) {
	for batch := range slices.Chunk(entries, config.ContainerDirectoryStatBatch) {
		names := make([]string, len(batch))
		for i, entry := range batch {
			names[i] = entry.Name
		}
		result, err := run(filetransfer.StatCommand(dir, names))
		switch {
		case err != nil && !filetransfer.IsCommandExit(err, result.stderr):
			return nil, containerCommandError(err, result.stderr)
		case err != nil && result.stdout == "":
			return entries, nil
		case result.truncated:
			// More output than is kept: where it was cut is not known either.
			continue
		}
		// stat exits non-zero when one entry vanished; what it did print still applies.
		copy(batch, filetransfer.ApplyStatDetails(batch, dir, result.stdout))
	}
	return entries, nil
}

// markContainerFolders asks a container without `stat` which of a directory's
// entries are folders, so they can still be opened. One that cannot answer
// leaves every entry a file.
func markContainerFolders(dir string, entries []filetransfer.Entry, run runInContainer) []filetransfer.Entry {
	command, err := filetransfer.FoldersCommand(dir)
	if err != nil || len(entries) == 0 {
		return entries
	}
	result, err := run(command)
	if err != nil && result.stdout == "" {
		return entries
	}
	return filetransfer.MarkFolders(entries, filetransfer.ParseNames(dir, result.stdout))
}

// fileTransfer is one running copy.
type fileTransfer struct {
	id          string
	clusterID   string
	clusterName string
	target      RuntimeOperationTargetRef
	container   string
	direction   FileTransferDirection
	total       int64
	startedAt   time.Time
	epoch       uint64
	cancel      context.CancelFunc
	// done closes once the copy has ended and writes nothing more.
	done   chan struct{}
	copied atomic.Int64
}

func (t *fileTransfer) addBytes(n int64) { t.copied.Add(n) }

// fileTransferPaths are a request's folders and entry names after validation,
// with the commands the container runs.
type fileTransferPaths struct {
	// remote and local are the container folder and the folder on this computer.
	remote      string
	local       string
	names       []string
	destination *filetransfer.Destination
	// commands are the tar commands the container runs, in order.
	commands [][]string
	uploads  []uploadBatch
	total    int64
}

type uploadBatch struct {
	names    []string
	rootKind filetransfer.EntryKind
}

type fileTransferPlan struct {
	request FileTransferRequest
	paths   fileTransferPaths
	deps    common.Dependencies
	// existing are the requested names the destination already has and the
	// user did not agree to replace. A plan that has any must not run.
	existing []string
	// unverified are the upload names whose create-only mode is unavailable.
	unverified []string
	// executors run paths.commands, in order.
	executors []remotecommand.Executor
	// newExecutor prepares a command a download only learns it needs while it
	// runs: following the links among the entries it was asked for.
	newExecutor func(command []string) (remotecommand.Executor, error)
	// run runs a command in the container that reads nothing and captures
	// what it prints.
	run func(ctx context.Context, command []string) (containerCommandResult, error)
}

// absoluteLocalPath takes a request's folder on this computer as it is: a
// space is part of a name.
func absoluteLocalPath(raw string) (string, error) {
	if !filepath.IsAbs(raw) {
		return "", errorstatus.BadRequest(fmt.Errorf("local path %q is not absolute", raw))
	}
	return filepath.Clean(raw), nil
}

// localFolder is a request's folder on this computer, which must exist.
func localFolder(raw string) (string, error) {
	local, err := absoluteLocalPath(raw)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(local)
	if err != nil {
		return "", localFileError(err)
	}
	if !info.IsDir() {
		return "", errorstatus.BadRequest(fmt.Errorf("%s is not a folder", local))
	}
	return local, nil
}

func planDownloadPaths(req FileTransferRequest) (fileTransferPaths, error) {
	commands, err := filetransfer.DownloadCommands(req.RemotePath, req.Names, config.FileTransferDownloadBatch)
	if err != nil {
		return fileTransferPaths{}, errorstatus.BadRequest(err)
	}
	remote, _ := filetransfer.CleanRemotePath(req.RemotePath)
	local, err := localFolder(req.LocalPath)
	if err != nil {
		return fileTransferPaths{}, err
	}
	return fileTransferPaths{remote: remote, local: local, names: req.Names, commands: commands}, nil
}

// uploadBatches measures the selected entries and groups them by the write
// decision each requires in the container.
func uploadBatches(ctx context.Context, local string, names, replace []string) ([]uploadBatch, int64, error) {
	files := uploadBatch{rootKind: filetransfer.KindFile}
	folders := uploadBatch{rootKind: filetransfer.KindDirectory}
	approved := uploadBatch{}
	var total int64
	for _, name := range names {
		source := filepath.Join(local, name)
		// A named link is uploaded as what it points to.
		info, err := os.Stat(source)
		if err != nil {
			return nil, 0, localFileError(err)
		}
		if !info.IsDir() && !info.Mode().IsRegular() {
			return nil, 0, errorstatus.BadRequest(fmt.Errorf("%s is not a file or folder", source))
		}
		size, err := filetransfer.LocalSize(ctx, source)
		if err != nil {
			return nil, 0, localFileError(err)
		}
		total += size
		switch {
		case slices.Contains(replace, name):
			approved.names = append(approved.names, name)
		case info.IsDir():
			folders.names = append(folders.names, name)
		default:
			files.names = append(files.names, name)
		}
	}
	batches := []uploadBatch{files, folders, approved}
	return slices.DeleteFunc(batches, func(batch uploadBatch) bool { return len(batch.names) == 0 }), total, nil
}

func planUploadPaths(ctx context.Context, req FileTransferRequest) (fileTransferPaths, error) {
	remote, err := filetransfer.CleanRemotePath(req.RemotePath)
	if err != nil {
		return fileTransferPaths{}, errorstatus.BadRequest(err)
	}
	names, err := filetransfer.CleanEntryNames(req.Names)
	if err != nil {
		return fileTransferPaths{}, errorstatus.BadRequest(err)
	}
	local, err := absoluteLocalPath(req.LocalPath)
	if err != nil {
		return fileTransferPaths{}, err
	}
	batches, total, err := uploadBatches(ctx, local, names, req.Replace)
	if err != nil {
		return fileTransferPaths{}, err
	}
	commands := make([][]string, 0, len(batches))
	for _, batch := range batches {
		command, err := filetransfer.UploadCommand(remote, batch.rootKind == filetransfer.KindFile)
		if err != nil {
			return fileTransferPaths{}, errorstatus.BadRequest(err)
		}
		commands = append(commands, command)
	}
	return fileTransferPaths{remote: remote, local: local, names: names, commands: commands, uploads: batches, total: total}, nil
}

func planFileTransferPaths(ctx context.Context, req FileTransferRequest) (fileTransferPaths, error) {
	switch req.Direction {
	case FileTransferDownload:
		return planDownloadPaths(req)
	case FileTransferUpload:
		return planUploadPaths(ctx, req)
	default:
		return fileTransferPaths{}, errorstatus.BadRequest(fmt.Errorf("unknown copy direction %q", req.Direction))
	}
}

// prepareFileTransfer checks a request and plans its copy. ctx is the copy's:
// cancelling it ends the checks that ask the cluster.
func (o *OperationsCoordinator) prepareFileTransfer(ctx context.Context, req FileTransferRequest) (fileTransferPlan, error) {
	if err := validateContainerTarget(req.Target, req.Container); err != nil {
		return fileTransferPlan{}, err
	}
	paths, err := planFileTransferPaths(ctx, req)
	if err != nil {
		return fileTransferPlan{}, err
	}
	deps, err := o.resolveShellDependencies(req.Target.ClusterID)
	if err != nil {
		return fileTransferPlan{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, config.FileTransferRequestTimeout)
	defer cancel()
	if err := o.requireShellExecPermission(ctx, deps, ShellSessionRequest{Target: req.Target}); err != nil {
		return fileTransferPlan{}, err
	}
	existing, err := o.existingDestinations(ctx, deps, req, paths)
	if err != nil {
		return fileTransferPlan{}, err
	}
	if len(existing) > 0 {
		return fileTransferPlan{request: req, paths: paths, deps: deps, existing: existing}, nil
	}
	unverified, err := o.unverifiedUploads(ctx, deps, req, paths.uploads)
	if err != nil {
		return fileTransferPlan{}, err
	}
	if len(unverified) > 0 {
		return fileTransferPlan{request: req, paths: paths, deps: deps, unverified: unverified}, nil
	}
	return o.prepareTransferExecutors(req, paths, deps)
}

func (o *OperationsCoordinator) prepareTransferExecutors(req FileTransferRequest, paths fileTransferPaths, deps common.Dependencies) (fileTransferPlan, error) {
	newExecutor := func(command []string) (remotecommand.Executor, error) {
		return o.buildShellExecutor(deps, req.Target.Namespace, req.Target.Name, "exec", &corev1.PodExecOptions{
			Container: req.Container,
			Command:   command,
			Stdin:     req.Direction == FileTransferUpload,
			Stdout:    true,
			Stderr:    true,
		})
	}
	executors, err := buildFileTransferExecutors(newExecutor, paths.commands)
	if err != nil {
		return fileTransferPlan{}, err
	}
	run := func(ctx context.Context, command []string) (containerCommandResult, error) {
		return o.runContainerCommand(ctx, deps, req.Target, req.Container, command)
	}
	return fileTransferPlan{request: req, paths: paths, deps: deps, executors: executors, newExecutor: newExecutor, run: run}, nil
}

func (o *OperationsCoordinator) unverifiedUploads(ctx context.Context, deps common.Dependencies, req FileTransferRequest, batches []uploadBatch) ([]string, error) {
	var unverified []string
	for _, batch := range batches {
		var tool string
		switch batch.rootKind {
		case filetransfer.KindFile:
			tool = "tar"
		case filetransfer.KindDirectory:
			tool = "mkdir"
		default:
			continue
		}
		result, err := o.runContainerCommand(ctx, deps, req.Target, req.Container, []string{tool, "--help"})
		if err != nil && !filetransfer.IsCommandExit(err, result.stderr) {
			return nil, containerCommandError(err, result.stderr)
		}
		if !hasUploadProtection(tool, result, err) {
			unverified = append(unverified, batch.names...)
		}
	}
	return unverified, nil
}

func hasUploadProtection(tool string, result containerCommandResult, err error) bool {
	missing := filetransfer.IsMissingExecutable(err, result.stderr)
	if tool == "mkdir" {
		return !missing
	}
	// GNU and BusyBox tar fail on a conflicting file with -k. Some other
	// implementations (including BSD tar) silently report success after a skip.
	// If tar is missing altogether, let the copy show the usual missing-tool error.
	help := result.stdout + result.stderr
	return missing || strings.Contains(help, "GNU tar") || strings.HasPrefix(help, "BusyBox ")
}

// existingDestinations asks the destination itself which of the request's
// names it already has, leaving out the names the user agreed to replace. The
// listing the user looked at cannot answer this: it may be out of date or cut
// short, and a disk that ignores case takes a name spelled another way.
func (o *OperationsCoordinator) existingDestinations(
	ctx context.Context,
	deps common.Dependencies,
	req FileTransferRequest,
	paths fileTransferPaths,
) ([]string, error) {
	unagreed := filetransfer.Unagreed(paths.names, req.Replace)
	if len(unagreed) == 0 {
		return nil, nil
	}
	if req.Direction == FileTransferUpload {
		return o.existingContainerEntries(ctx, deps, req, paths.remote, unagreed)
	}
	existing, err := filetransfer.ExistingDestinations(paths.local, unagreed)
	if err != nil {
		return nil, localFileError(err)
	}
	return existing, nil
}

// existingContainerEntries asks the container which of names its folder has
// (`ls -d`), before an upload writes anything. A container without `ls` cannot
// answer, so no name is reported as taken and the write itself protects what
// is there (see uploadFiles). A check that was cut off says nothing about the
// folder and fails the upload.
func (o *OperationsCoordinator) existingContainerEntries(
	ctx context.Context,
	deps common.Dependencies,
	req FileTransferRequest,
	remote string,
	names []string,
) ([]string, error) {
	checks, err := filetransfer.ExistingChecks(remote, names, config.ContainerDirectoryStatBatch)
	if err != nil {
		return nil, errorstatus.BadRequest(err)
	}
	ask := func(command []string) (existingAnswer, error) {
		result, err := o.runContainerCommand(ctx, deps, req.Target, req.Container, command)
		if err != nil && !filetransfer.IsCommandExit(err, result.stderr) {
			return existingAnswer{}, containerCommandError(err, result.stderr)
		}
		return existingAnswer{printed: result.stdout, succeeded: err == nil}, nil
	}
	var existing []string
	for _, check := range checks {
		found, err := existingAmong(remote, check, ask)
		if err != nil {
			return nil, err
		}
		existing = append(existing, found...)
	}
	return existing, nil
}

// existingAnswer is what one `ls -d` said: the paths it printed, and whether
// it exited with success, which it does only when every path exists.
type existingAnswer struct {
	printed   string
	succeeded bool
}

// existingAmong runs one check and returns the names it found. When `ls`
// printed something that is not one of the names, a name was printed in a form
// that cannot be read back (see filetransfer.ReadExisting), so each name not
// found is asked about alone: `ls -d` of one path succeeds only if it exists.
func existingAmong(
	remote string,
	check filetransfer.ExistingCheck,
	ask func(command []string) (existingAnswer, error),
) ([]string, error) {
	answer, err := ask(check.Command)
	if err != nil {
		return nil, err
	}
	found, unread := filetransfer.ReadExisting(remote, check.Names, answer.printed)
	if !unread {
		return found, nil
	}
	alone, err := filetransfer.ExistingChecks(remote, check.Names, 1)
	if err != nil {
		return nil, errorstatus.BadRequest(err)
	}
	var existing []string
	for _, one := range alone {
		if slices.Contains(found, one.Names[0]) {
			existing = append(existing, one.Names[0])
			continue
		}
		answer, err := ask(one.Command)
		if err != nil {
			return nil, err
		}
		if answer.succeeded {
			existing = append(existing, one.Names[0])
		}
	}
	return existing, nil
}

// buildFileTransferExecutors prepares one exec per command. Nothing runs in
// the container until an executor streams.
func buildFileTransferExecutors(
	newExecutor func(command []string) (remotecommand.Executor, error),
	commands [][]string,
) ([]remotecommand.Executor, error) {
	executors := make([]remotecommand.Executor, 0, len(commands))
	for _, command := range commands {
		executor, err := newExecutor(command)
		if err != nil {
			return nil, err
		}
		executors = append(executors, executor)
	}
	return executors, nil
}

var errFileTransferClusterDisconnected = errors.New("cluster disconnected before the copy started")

// StartFileTransfer starts a copy between this computer and a container and
// returns once it is running. Progress and the outcome arrive as
// file-transfer:progress events carrying the request's ID. When the destination
// already has names the request did not agree to replace, nothing is copied
// and the answer lists them instead. The copy can be cancelled by its ID from
// the moment it is asked for; one cancelled before it started copies nothing
// and the answer says so.
func (o *OperationsCoordinator) StartFileTransfer(req FileTransferRequest) (*FileTransferStart, error) {
	clusterID := req.Target.ClusterID
	// Read before the copy is let in, so a cluster stopped at any point after
	// this shows as a newer epoch.
	epoch := o.clusterOperationEpoch(clusterID)
	ctx, pending, err := o.admitFileTransfer(req.ID, clusterID)
	if err != nil {
		return nil, userActionError(req.Target, err)
	}
	if pending == nil {
		return &FileTransferStart{Canceled: true}, nil
	}
	answer, err := o.startAdmittedFileTransfer(ctx, pending, epoch, req)
	if err != nil || answer.Transfer == nil {
		// Nothing runs under the ID.
		o.forgetPendingFileTransfer(req.ID, pending)
		pending.cancel()
	}
	if err != nil {
		return nil, userActionError(req.Target, err)
	}
	return answer, nil
}

// pendingFileTransfer is a copy that was asked for and is still being
// checked. cancel ends the copy's own context: the checks, and later the copy.
type pendingFileTransfer struct {
	clusterID string
	cancel    context.CancelFunc
}

// startAdmittedFileTransfer checks a copy that was let in and starts it. ctx
// is the copy's own.
func (o *OperationsCoordinator) startAdmittedFileTransfer(
	ctx context.Context,
	pending *pendingFileTransfer,
	epoch uint64,
	req FileTransferRequest,
) (*FileTransferStart, error) {
	plan, err := o.prepareFileTransfer(ctx, req)
	var transfer *fileTransfer
	if err == nil && len(plan.existing) == 0 && len(plan.unverified) == 0 {
		transfer = newFileTransfer(req, plan, epoch, pending.cancel)
		err = o.registerFileTransfer(ctx, transfer)
	}
	switch {
	case err == nil && transfer != nil:
		go o.runFileTransfer(ctx, transfer, plan)
		return &FileTransferStart{Transfer: &FileTransfer{ID: transfer.id, ClusterID: transfer.clusterID, Direction: req.Direction, TotalBytes: transfer.total}}, nil
	case ctx.Err() != nil:
		// Stopped before it started, whatever the checks then said.
		return o.stoppedBeforeStart(pending.clusterID, epoch)
	case err != nil:
		return nil, err
	}
	return &FileTransferStart{Existing: plan.existing, Unverified: plan.unverified}, nil
}

// stoppedBeforeStart answers for a copy whose context ended while it was
// being checked. Its user cancelled it, unless its cluster was removed or the
// app is quitting, which is a refusal and not something the user asked for.
func (o *OperationsCoordinator) stoppedBeforeStart(clusterID string, epoch uint64) (*FileTransferStart, error) {
	o.operationEpochsMu.Lock()
	stopped := o.shuttingDown || o.operationEpochs[clusterID] != epoch
	o.operationEpochsMu.Unlock()
	if stopped {
		return nil, errFileTransferClusterDisconnected
	}
	return &FileTransferStart{Canceled: true}, nil
}

func newFileTransfer(req FileTransferRequest, plan fileTransferPlan, epoch uint64, cancel context.CancelFunc) *fileTransfer {
	clusterID := req.Target.ClusterID
	return &fileTransfer{
		id:          req.ID,
		clusterID:   clusterID,
		clusterName: plan.deps.ClusterName,
		target:      *runtimeOperationTarget(clusterID, podspkg.Identity.Group, podspkg.Identity.Version, podspkg.Identity.Kind, req.Target.Namespace, req.Target.Name),
		container:   req.Container,
		direction:   req.Direction,
		total:       plan.paths.total,
		startedAt:   time.Now(),
		epoch:       epoch,
		cancel:      cancel,
		done:        make(chan struct{}),
	}
}

// admitFileTransfer lets a copy in under its ID, as pending, and returns the
// context it runs on. From here on CancelFileTransfer reaches the copy. The
// answer is nil when the copy was cancelled before it was asked for: the two
// requests travel separately and the cancel can be handled first. The ID is
// the caller's choice, so it must be new: not a copy's, pending or running,
// and not another operation's.
func (o *OperationsCoordinator) admitFileTransfer(id, clusterID string) (context.Context, *pendingFileTransfer, error) {
	if _, err := uuid.Parse(id); err != nil {
		return nil, nil, errorstatus.BadRequest(fmt.Errorf("copy id %q is not a UUID", id))
	}
	// Every kind of operation is kept in the registry by its ID alone, a
	// running copy among them. Asked before fileTransfersMu is taken, which is
	// never held together with the registry's locks.
	if o.ensureRuntimeOperationRegistry().has(id) {
		return nil, nil, errorstatus.BadRequest(fmt.Errorf("id %s is already in use", id))
	}
	o.fileTransfersMu.Lock()
	defer o.fileTransfersMu.Unlock()
	o.forgetOldFileTransferCancels(time.Now())
	if _, canceled := o.canceledFileTransfers[id]; canceled {
		delete(o.canceledFileTransfers, id)
		return nil, nil, nil
	}
	_, pending := o.pendingFileTransfers[id]
	if _, running := o.fileTransfers[id]; running || pending {
		return nil, nil, errorstatus.BadRequest(fmt.Errorf("copy %s has already been asked for", id))
	}
	ctx, cancel := context.WithCancel(o.operationContext())
	if o.pendingFileTransfers == nil {
		o.pendingFileTransfers = make(map[string]*pendingFileTransfer)
	}
	admitted := &pendingFileTransfer{clusterID: clusterID, cancel: cancel}
	o.pendingFileTransfers[id] = admitted
	return ctx, admitted, nil
}

// forgetPendingFileTransfer gives up a request's claim to its ID, and only
// its own: by now the claim may be gone and another request may hold the ID.
func (o *OperationsCoordinator) forgetPendingFileTransfer(id string, pending *pendingFileTransfer) {
	o.fileTransfersMu.Lock()
	defer o.fileTransfersMu.Unlock()
	if o.pendingFileTransfers[id] == pending {
		delete(o.pendingFileTransfers, id)
	}
}

// forgetOldFileTransferCancels drops the cancels remembered for longer than
// a copy's request can lag behind its cancel. The caller holds fileTransfersMu.
func (o *OperationsCoordinator) forgetOldFileTransferCancels(now time.Time) {
	for remembered, at := range o.canceledFileTransfers {
		if now.Sub(at) > config.FileTransferCancelMemory {
			delete(o.canceledFileTransfers, remembered)
		}
	}
}

// stopPendingFileTransfers ends the copies of a cluster that are still being
// checked (every cluster's when clusterID is empty). They have written
// nothing, so there is nothing to wait for.
func (o *OperationsCoordinator) stopPendingFileTransfers(clusterID string) {
	o.fileTransfersMu.Lock()
	var cancels []context.CancelFunc
	for _, pending := range o.pendingFileTransfers {
		if clusterID == "" || pending.clusterID == clusterID {
			cancels = append(cancels, pending.cancel)
		}
	}
	o.fileTransfersMu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
}

// CancelFileTransfer stops a copy by its ID, whether it is running or still
// being checked before it starts. A copy that already ended is not an error.
// One that has not been asked for yet is remembered for a while, so that its
// request is refused when it arrives.
func (o *OperationsCoordinator) CancelFileTransfer(transferID string) error {
	if cancel := o.fileTransferCancel(transferID); cancel != nil {
		cancel()
	}
	return nil
}

// fileTransferCancel applies a pending cancellation or returns a running
// transfer's cancel function. It remembers a cancel for an unknown ID.
func (o *OperationsCoordinator) fileTransferCancel(id string) context.CancelFunc {
	o.fileTransfersMu.Lock()
	defer o.fileTransfersMu.Unlock()
	if transfer := o.fileTransfers[id]; transfer != nil {
		return transfer.cancel
	}
	if pending := o.pendingFileTransfers[id]; pending != nil {
		// Apply it before registration can promote this pending transfer.
		pending.cancel()
		return nil
	}
	if _, err := uuid.Parse(id); err != nil {
		return nil
	}
	now := time.Now()
	o.forgetOldFileTransferCancels(now)
	if o.canceledFileTransfers == nil {
		o.canceledFileTransfers = make(map[string]time.Time)
	}
	o.canceledFileTransfers[id] = now
	return nil
}

func (o *OperationsCoordinator) fileTransfer(id string) *fileTransfer {
	o.fileTransfersMu.Lock()
	defer o.fileTransfersMu.Unlock()
	return o.fileTransfers[id]
}

func (o *OperationsCoordinator) removeFileTransfer(id string) {
	o.fileTransfersMu.Lock()
	defer o.fileTransfersMu.Unlock()
	delete(o.fileTransfers, id)
}

// registerFileTransfer turns a copy that was being checked into a running
// one. A copy cancelled in the meantime is not started: the answer is its
// context's error. Cancelling and this step take the same lock, so a cancel
// either finds the copy still pending, and is seen here, or finds it running.
func (o *OperationsCoordinator) registerFileTransfer(ctx context.Context, transfer *fileTransfer) error {
	o.fileTransfersMu.Lock()
	delete(o.pendingFileTransfers, transfer.id)
	if err := ctx.Err(); err != nil {
		o.fileTransfersMu.Unlock()
		return err
	}
	if o.fileTransfers == nil {
		o.fileTransfers = make(map[string]*fileTransfer)
	}
	o.fileTransfers[transfer.id] = transfer
	o.fileTransfersMu.Unlock()

	id := transfer.id
	registered := o.registerRuntimeOperationAtEpoch(runtimeOperationFromFileTransfer(transfer), func(string) error {
		o.stopFileTransfer(id)
		return nil
	}, transfer.epoch)
	if !registered {
		// A cluster stopped since the epoch was read rejects the registration,
		// so a late start never outlives its cluster.
		o.removeFileTransfer(id)
		return errFileTransferClusterDisconnected
	}
	return nil
}

// stopFileTransfer cancels a copy for cluster removal or shutdown and waits,
// bounded, until it has ended and writes nothing more.
func (o *OperationsCoordinator) stopFileTransfer(id string) {
	transfer := o.fileTransfer(id)
	if transfer == nil {
		return
	}
	transfer.cancel()
	deadline := time.NewTimer(config.FileTransferStopTimeout)
	defer deadline.Stop()
	select {
	case <-transfer.done:
	case <-deadline.C:
		if o.logger != nil {
			o.logger.Warn(fmt.Sprintf("File copy %s on cluster %s did not stop within %s", id, transfer.clusterName, config.FileTransferStopTimeout), logsources.App, transfer.clusterID, transfer.clusterName)
		}
	}
}

func runtimeOperationFromFileTransfer(transfer *fileTransfer) RuntimeOperation {
	target := transfer.target
	return RuntimeOperation{
		ID:          transfer.id,
		Type:        RuntimeOperationFileTransfer,
		ClusterID:   transfer.clusterID,
		ClusterName: transfer.clusterName,
		Target:      &target,
		Status:      string(FileTransferStatusRunning),
		StartedAt:   transfer.startedAt.Format(time.RFC3339),
		DisplayName: fmt.Sprintf("Copy files %s/%s", target.Namespace, target.Name),
		Summary: map[string]string{
			"container": transfer.container,
			"direction": string(transfer.direction),
		},
	}
}

// fileCopyResult is how a copy ended.
type fileCopyResult struct {
	err         error
	missingTool string
	skipped     int
}

func (o *OperationsCoordinator) runFileTransfer(ctx context.Context, transfer *fileTransfer, plan fileTransferPlan) {
	defer close(transfer.done)
	// However the copy ends, its context is released. This runs after the final
	// event, which reads the context to tell a cancelled copy from a failed one.
	defer transfer.cancel()
	stopProgress := o.reportFileTransferProgress(transfer)
	var result fileCopyResult
	if plan.request.Direction == FileTransferUpload {
		result = uploadFiles(ctx, transfer, plan)
	} else {
		result = downloadFiles(ctx, transfer, plan)
	}
	// Progress stops first so the final event is the last one for this copy.
	stopProgress()
	o.finishFileTransfer(ctx, transfer, result)
}

// reportFileTransferProgress publishes the running byte count on an interval
// and returns the function that stops it and waits for it to stop.
func (o *OperationsCoordinator) reportFileTransferProgress(transfer *fileTransfer) func() {
	quit := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		ticker := time.NewTicker(config.FileTransferProgressInterval)
		defer ticker.Stop()
		for {
			select {
			case <-quit:
				return
			case <-ticker.C:
				o.publishFileTransfer(transfer, FileTransferProgressEvent{Status: FileTransferStatusRunning})
			}
		}
	}()
	return func() {
		close(quit)
		<-stopped
	}
}

func (o *OperationsCoordinator) publishFileTransfer(transfer *fileTransfer, event FileTransferProgressEvent) {
	event.ID = transfer.id
	event.ClusterID = transfer.clusterID
	event.BytesCopied = transfer.copied.Load()
	event.TotalBytes = transfer.total
	o.publishEvent(fileTransferProgressEventName, event)
}

func (o *OperationsCoordinator) finishFileTransfer(ctx context.Context, transfer *fileTransfer, result fileCopyResult) {
	o.removeFileTransfer(transfer.id)
	o.unregisterRuntimeOperation(transfer.id)
	event := FileTransferProgressEvent{Status: FileTransferStatusCompleted, Skipped: result.skipped}
	switch {
	case result.err == nil:
	case ctx.Err() != nil:
		// Cancelled by the user, cluster removal or shutdown; not a failure.
		event.Status = FileTransferStatusCanceled
	default:
		event.Status = FileTransferStatusFailed
		event.MissingTool = result.missingTool
		status := errorstatus.Classify(result.err)
		event.ErrorDetails = &status
	}
	o.publishFileTransfer(transfer, event)
}

// streamFailure is a failed tar command, naming tar when the container has none.
func streamFailure(streamErr error, stderr string) fileCopyResult {
	result := fileCopyResult{err: containerCommandError(streamErr, stderr)}
	if filetransfer.IsMissingExecutable(streamErr, stderr) {
		result.missingTool = "tar"
	}
	return result
}

type downloadExtraction struct {
	result filetransfer.ExtractResult
	err    error
	// own is set when the extraction failed by itself, not because the
	// command's stream did.
	own bool
}

// streamReader remembers whether the stream it reads from failed.
type streamReader struct {
	reader io.Reader
	failed bool
}

func (r *streamReader) Read(p []byte) (int, error) {
	n, err := r.reader.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		r.failed = true
	}
	return n, err
}

// extractDownload unpacks the command's archive into the destination folder.
func extractDownload(reader *io.PipeReader, paths fileTransferPaths, transfer *fileTransfer, stopStream func()) downloadExtraction {
	stream := &streamReader{reader: reader}
	result, err := paths.destination.Extract(stream, paths.names, transfer.addBytes)
	if err != nil {
		// Nothing more will be read: stop the command and unblock its writer.
		stopStream()
		_ = reader.CloseWithError(err)
		return downloadExtraction{result: result, err: err, own: !stream.failed}
	}
	// tar pads its output past the end-of-archive marker; read that through so
	// the command can finish writing and exit.
	_, _ = io.Copy(io.Discard, reader)
	return downloadExtraction{result: result}
}

// extractionError classifies a failed extraction: this computer's filesystem,
// or an archive the container sent that cannot be used.
func extractionError(err error) error {
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		return localFileError(err)
	}
	return errorstatus.ClusterOutcome(err)
}

// downloadFiles extracts the container's archives straight into the
// destination folder, the way `kubectl cp` does. A name the user agreed to
// replace is added to when it is a folder and written over when it is a file;
// any other name that is there fails the copy (see filetransfer.Destination).
// A failed or cancelled download leaves what it had written, a file cut short
// included.
// A long selection arrives as several archives, one command after another,
// and a selected link is fetched again as what it points to.
func downloadFiles(ctx context.Context, transfer *fileTransfer, plan fileTransferPlan) fileCopyResult {
	destination, err := filetransfer.OpenDestination(plan.paths.local, plan.request.Replace)
	if err != nil {
		return fileCopyResult{err: localFileError(err)}
	}
	defer destination.Close()
	plan.paths.destination = destination

	extracted, failure := downloadArchives(ctx, transfer, plan.executors, plan.paths)
	if failure != nil {
		return *failure
	}
	extracted, failure = downloadLinkTargets(ctx, transfer, plan, extracted)
	if failure != nil {
		return *failure
	}
	return downloadOutcome(plan, skipLeftOutSockets(ctx, plan, extracted))
}

// skipLeftOutSockets counts the sockets among the names that did not arrive
// as skipped. tar leaves a socket out of an archive without failing, so a
// socket that was asked for is missing from an archive that is complete. The
// container is asked which of the missing names are sockets; one it does not
// name, or any when it cannot answer, stays an entry it did not send.
func skipLeftOutSockets(ctx context.Context, plan fileTransferPlan, extracted filetransfer.ExtractResult) filetransfer.ExtractResult {
	missing := missingEntries(extracted, plan.paths.names)
	command, err := filetransfer.SocketsCommand(plan.paths.remote)
	if len(missing) == 0 || err != nil {
		return extracted
	}
	// Whatever find printed before a failure still names sockets.
	result, _ := plan.run(ctx, command)
	for _, name := range filetransfer.ParseNames(plan.paths.remote, result.stdout) {
		if slices.Contains(missing, name) {
			extracted.SkippedTop = append(extracted.SkippedTop, name)
			extracted.Skipped++
		}
	}
	return extracted
}

// mergeFollowedLinks adds what following the links fetched to the first
// archives' result. Each link was counted as left out when it first arrived
// as a link. One that then landed is not left out, and one that arrived as a
// link again was counted a second time; either way it is counted once too
// often. asked are the links whose targets were fetched by name: that the
// link itself arrived first says nothing about whether its target did.
func mergeFollowedLinks(first, followed filetransfer.ExtractResult, asked []string) filetransfer.ExtractResult {
	first.SkippedTop = slices.DeleteFunc(slices.Clone(first.SkippedTop), func(name string) bool {
		return slices.Contains(asked, name)
	})
	merged := first.Merge(followed)
	for _, name := range first.Links {
		if slices.Contains(followed.TopLevel, name) || slices.Contains(followed.Links, name) {
			merged.Skipped--
		}
	}
	return merged
}

// downloadArchives runs tar commands one after another and extracts each
// archive into the destination folder. It returns how the copy failed, or nil.
func downloadArchives(
	ctx context.Context,
	transfer *fileTransfer,
	executors []remotecommand.Executor,
	paths fileTransferPaths,
) (filetransfer.ExtractResult, *fileCopyResult) {
	var extracted filetransfer.ExtractResult
	for _, executor := range executors {
		if err := ctx.Err(); err != nil {
			return extracted, &fileCopyResult{err: err}
		}
		archive, failure := downloadArchive(ctx, transfer, executor, paths)
		if failure != nil {
			return extracted, failure
		}
		extracted = extracted.Merge(archive)
	}
	return extracted, nil
}

// downloadLinkTargets fetches what the selected links point to, each under its
// link's name, and returns the first archives' result with that added. Of the
// entries the first archives held as links, only those that were asked for
// and that the container can follow to a file or a folder are fetched. The
// rest stay left out: a link that points at nothing, or one in a container
// without `stat` to say what it points to.
func downloadLinkTargets(
	ctx context.Context,
	transfer *fileTransfer,
	plan fileTransferPlan,
	first filetransfer.ExtractResult,
) (filetransfer.ExtractResult, *fileCopyResult) {
	targets, err := linkTargetCommands(ctx, plan, first.Links)
	if err != nil {
		return first, &fileCopyResult{err: err}
	}
	executors, err := buildFileTransferExecutors(plan.newExecutor, targets.commands)
	if err != nil {
		return first, &fileCopyResult{err: err}
	}
	followed, failure := downloadArchives(ctx, transfer, executors, plan.paths)
	if failure != nil {
		return first, failure
	}
	return mergeFollowedLinks(first, followed, targets.names), nil
}

// linkTargets are the links a download follows and the tar commands that
// fetch what they point to.
type linkTargets struct {
	names    []string
	commands [][]string
}

// linkTargetCommands are the tar commands that fetch what links point to: one
// form for links to files, another for links to folders, since tar can only
// follow every link a command meets or none.
func linkTargetCommands(ctx context.Context, plan fileTransferPlan, links []string) (linkTargets, error) {
	entries := make([]filetransfer.Entry, 0, len(links))
	for _, name := range links {
		// The archive came from the container; follow only what was asked for.
		if slices.Contains(plan.paths.names, name) {
			entries = append(entries, filetransfer.Entry{Name: name, Kind: filetransfer.KindSymlink})
		}
	}
	entries, err := followContainerLinks(plan.paths.remote, entries, func(command []string) (containerCommandResult, error) {
		executor, err := plan.newExecutor(command)
		if err != nil {
			return containerCommandResult{}, err
		}
		return captureContainerCommand(ctx, executor)
	})
	if err != nil {
		return linkTargets{}, err
	}
	// A cancel while the links were asked about ends the copy here.
	if err := ctx.Err(); err != nil {
		return linkTargets{}, err
	}
	var files, folders []string
	for _, entry := range entries {
		switch entry.LinkTo {
		case filetransfer.KindFile:
			files = append(files, entry.Name)
		case filetransfer.KindDirectory:
			folders = append(folders, entry.Name)
		}
	}
	commands, err := filetransfer.LinkedFileCommands(plan.paths.remote, files, config.FileTransferDownloadBatch)
	if err != nil {
		return linkTargets{}, errorstatus.BadRequest(err)
	}
	folderCommands, err := filetransfer.LinkedFolderCommands(plan.paths.remote, folders, config.FileTransferDownloadBatch)
	if err != nil {
		return linkTargets{}, errorstatus.BadRequest(err)
	}
	return linkTargets{names: append(files, folders...), commands: append(commands, folderCommands...)}, nil
}

// downloadArchive runs one tar command and extracts its archive into the
// destination folder. It returns how the copy failed, or nil.
func downloadArchive(
	ctx context.Context,
	transfer *fileTransfer,
	executor remotecommand.Executor,
	paths fileTransferPaths,
) (filetransfer.ExtractResult, *fileCopyResult) {
	streamCtx, stopStream := context.WithCancel(ctx)
	defer stopStream()
	reader, writer := io.Pipe()
	extracted := make(chan downloadExtraction, 1)
	go func() { extracted <- extractDownload(reader, paths, transfer, stopStream) }()

	stderr := &cappedBuffer{limit: containerCommandErrorLimit}
	streamErr := executor.StreamWithContext(streamCtx, remotecommand.StreamOptions{Stdout: writer, Stderr: stderr})
	_ = writer.CloseWithError(streamErr)
	extraction := <-extracted

	// An extraction that failed by itself stopped the stream, so its error is
	// the cause; otherwise a stream error is.
	switch {
	case extraction.own:
		return extraction.result, &fileCopyResult{err: extractionError(extraction.err)}
	case streamErr != nil:
		failure := streamFailure(streamErr, stderr.String())
		return extraction.result, &failure
	}
	return extraction.result, nil
}

// describeRequested names what a copy was asked for, for its failure message.
func describeRequested(names []string) string {
	if len(names) == 1 {
		return names[0]
	}
	return "The selection"
}

// missingEntries returns the requested names the archives did not hold at
// all: neither written, nor there and skipped as a kind that is not copied.
func missingEntries(extracted filetransfer.ExtractResult, requested []string) []string {
	var missing []string
	for _, name := range requested {
		if !slices.Contains(extracted.TopLevel, name) && !slices.Contains(extracted.SkippedTop, name) {
			missing = append(missing, name)
		}
	}
	return missing
}

// downloadOutcome says how a download whose archives all arrived ended. One
// that lacks an entry that was asked for has not made the copy, though its tar
// ended well; what did arrive is in the destination already and stays. A
// requested entry that arrived and held nothing copyable is counted as skipped.
func downloadOutcome(plan fileTransferPlan, extracted filetransfer.ExtractResult) fileCopyResult {
	if missing := missingEntries(extracted, plan.paths.names); len(missing) > 0 {
		return fileCopyResult{skipped: extracted.Skipped, err: errorstatus.ClusterOutcome(
			fmt.Errorf("the container did not send %s", missing[0]))}
	}
	if len(extracted.TopLevel) == 0 {
		return fileCopyResult{skipped: extracted.Skipped, err: errorstatus.ClusterOutcome(
			fmt.Errorf("%s holds nothing that can be copied; links that point at nothing and special files are skipped", describeRequested(plan.paths.names)))}
	}
	return fileCopyResult{skipped: extracted.Skipped}
}

// errUploadStreamEnded tells the archive writer the command stopped reading.
var errUploadStreamEnded = errors.New("upload stream ended")

// uploadFiles streams each batch into its final destination. New files use
// tar's keep-existing mode. New folders must be created here before regular
// tar can populate them. The user already approved the remaining entries.
func uploadFiles(ctx context.Context, transfer *fileTransfer, plan fileTransferPlan) fileCopyResult {
	for i, batch := range plan.paths.uploads {
		if err := ctx.Err(); err != nil {
			return fileCopyResult{err: err}
		}
		if batch.rootKind == filetransfer.KindDirectory {
			if err := claimUploadDirectories(ctx, plan, batch.names); err != nil {
				return fileCopyResult{err: err}
			}
		}
		source := filetransfer.TarSource{Dir: plan.paths.local, Names: batch.names, RootKind: batch.rootKind, OnBytes: transfer.addBytes}
		if result := uploadArchive(ctx, source, plan.executors[i]); result.err != nil {
			return result
		}
	}
	return fileCopyResult{}
}

func claimUploadDirectories(ctx context.Context, plan fileTransferPlan, names []string) error {
	for batch := range slices.Chunk(names, config.ContainerDirectoryStatBatch) {
		if err := ctx.Err(); err != nil {
			return err
		}
		result, err := plan.run(ctx, filetransfer.ClaimUploadDirectories(plan.paths.remote, batch))
		if err != nil {
			return containerCommandError(err, result.stderr)
		}
	}
	return ctx.Err()
}

// uploadArchive streams one tar of local entries into a tar command.
func uploadArchive(
	ctx context.Context,
	source filetransfer.TarSource,
	executor remotecommand.Executor,
) fileCopyResult {
	reader, writer := io.Pipe()
	packed := make(chan error, 1)
	go func() {
		err := filetransfer.WriteTar(writer, source)
		_ = writer.CloseWithError(err)
		packed <- err
	}()

	stderr := &cappedBuffer{limit: containerCommandErrorLimit}
	streamErr := executor.StreamWithContext(ctx, remotecommand.StreamOptions{Stdin: reader, Stdout: io.Discard, Stderr: stderr})
	// Unblock the archive writer if the command stopped reading early.
	_ = reader.CloseWithError(errUploadStreamEnded)
	packErr := <-packed

	switch {
	case packErr != nil && !errors.Is(packErr, errUploadStreamEnded):
		// Reading the local files failed, which also ended the stream.
		return fileCopyResult{err: localFileError(packErr)}
	case streamErr != nil:
		return streamFailure(streamErr, stderr.String())
	case packErr != nil && !errors.Is(packErr, filetransfer.ErrEndMarkerUnwritten):
		// The command ended well but stopped reading before it had every
		// entry. Only the marker that closes the archive may go unread.
		return fileCopyResult{err: errorstatus.ClusterOutcome(
			errors.New("the container's tar ended before it had read everything that was sent, so the copy is incomplete"))}
	}
	return fileCopyResult{}
}
