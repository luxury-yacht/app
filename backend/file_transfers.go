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
// unwritable folder, a full disk, a name already taken) as routine rather than
// an application failure.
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
func followContainerLinks(
	dir string,
	entries []filetransfer.Entry,
	run func(command []string) (containerCommandResult, error),
) ([]filetransfer.Entry, error) {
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
		entries = filetransfer.ApplyLinkTargets(entries, dir, result.stdout)
	}
	return entries, nil
}

// ListContainerDirectory lists one directory of a container, as `ls` and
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

// readContainerDirectory lists one directory with `ls`, then `stat` for details.
func (o *OperationsCoordinator) readContainerDirectory(
	ctx context.Context,
	deps common.Dependencies,
	req ContainerDirectoryRequest,
	requested string,
) (*ContainerDirectoryListing, error) {
	command, err := filetransfer.ListCommand(requested)
	if err != nil {
		return nil, errorstatus.BadRequest(err)
	}
	dir := command[len(command)-1]
	listing := &ContainerDirectoryListing{Path: dir, Parent: filetransfer.RemoteParent(dir), Entries: []filetransfer.Entry{}}
	result, err := o.runContainerCommand(ctx, deps, req.Target, req.Container, command)
	if filetransfer.IsMissingExecutable(err, result.stderr) {
		listing.MissingTool = "ls"
		return listing, nil
	}
	if err != nil {
		return nil, containerCommandError(err, result.stderr)
	}
	entries := filetransfer.ParseNameListing(result.stdout)
	if filetransfer.ListsItself(entries) {
		return nil, errorstatus.NotFound(fmt.Errorf("%s is not a folder", dir))
	}
	listing.Truncated = result.truncated || len(entries) > config.ContainerDirectoryMaxEntries
	if len(entries) > config.ContainerDirectoryMaxEntries {
		entries = entries[:config.ContainerDirectoryMaxEntries]
	}
	described := o.describeContainerEntries(ctx, deps, req, dir, entries)
	listing.Entries, err = followContainerLinks(dir, described, func(command []string) (containerCommandResult, error) {
		return o.runContainerCommand(ctx, deps, req.Target, req.Container, command)
	})
	if err != nil {
		return nil, err
	}
	listing.DetailsAvailable = len(entries) == 0 || anyEntryHasDetails(listing.Entries)
	return listing, nil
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
// at a time. A container without a usable stat keeps the bare names.
func (o *OperationsCoordinator) describeContainerEntries(
	ctx context.Context,
	deps common.Dependencies,
	req ContainerDirectoryRequest,
	dir string,
	entries []filetransfer.Entry,
) []filetransfer.Entry {
	for start := 0; start < len(entries); start += config.ContainerDirectoryStatBatch {
		batch := entries[start:min(start+config.ContainerDirectoryStatBatch, len(entries))]
		names := make([]string, len(batch))
		for i, entry := range batch {
			names[i] = entry.Name
		}
		result, err := o.runContainerCommand(ctx, deps, req.Target, req.Container, filetransfer.StatCommand(dir, names))
		if err != nil && result.stdout == "" {
			break
		}
		// stat exits non-zero when one entry vanished; what it did print still applies.
		copy(batch, filetransfer.ApplyStatDetails(batch, dir, result.stdout))
	}
	return entries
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
	// done closes once the copy has ended and removed anything partial.
	done   chan struct{}
	copied atomic.Int64
}

func (t *fileTransfer) addBytes(n int64) { t.copied.Add(n) }

// fileTransferPaths are a request's folders and entry names after validation,
// with the commands the container runs.
type fileTransferPaths struct {
	// remote and local are the container folder and the folder on this computer.
	remote string
	local  string
	names  []string
	// commands are the tar commands the container runs, in order: one per
	// batch of names for a download, one per step for an upload.
	commands [][]string
	// uploads are the entries each of an upload's commands receives.
	uploads []filetransfer.UploadStep
	// claims take the names of the folders an upload creates, before its
	// first command.
	claims []filetransfer.FolderClaim
	total  int64
}

type fileTransferPlan struct {
	request FileTransferRequest
	paths   fileTransferPaths
	deps    common.Dependencies
	// existing are the requested names the destination already has and the
	// user did not agree to replace. A plan that has any must not run.
	existing []string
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

// uploadSize is the file content an upload of the named entries sends. Every
// entry must be a file or a folder that exists, or a link to one.
func uploadSize(local string, names []string) (int64, error) {
	var total int64
	for _, name := range names {
		source := filepath.Join(local, name)
		// A named link is uploaded as what it points to.
		info, err := os.Stat(source)
		if err != nil {
			return 0, localFileError(err)
		}
		if !info.IsDir() && !info.Mode().IsRegular() {
			return 0, errorstatus.BadRequest(fmt.Errorf("%s is not a file or folder", source))
		}
		size, err := filetransfer.LocalSize(source)
		if err != nil {
			return 0, localFileError(err)
		}
		total += size
	}
	return total, nil
}

// newFolderClaims are the claims for the folders among names, which are the
// entries an upload was not told it may replace: the destination said it has
// none of them, so each folder is one the upload creates.
func newFolderClaims(remote, local string, names []string) ([]filetransfer.FolderClaim, error) {
	var claims []filetransfer.FolderClaim
	for _, name := range names {
		// A named link is uploaded as what it points to.
		info, err := os.Stat(filepath.Join(local, name))
		if err != nil {
			return nil, localFileError(err)
		}
		if !info.IsDir() {
			continue
		}
		claim, err := filetransfer.ClaimFolder(remote, name, info.Mode().Perm())
		if err != nil {
			return nil, errorstatus.BadRequest(err)
		}
		claims = append(claims, claim)
	}
	return claims, nil
}

func planUploadPaths(req FileTransferRequest) (fileTransferPaths, error) {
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
	total, err := uploadSize(local, names)
	if err != nil {
		return fileTransferPaths{}, err
	}
	steps, err := filetransfer.UploadSteps(remote, names, req.Replace)
	if err != nil {
		return fileTransferPaths{}, errorstatus.BadRequest(err)
	}
	claims, err := newFolderClaims(remote, local, filetransfer.Unagreed(names, req.Replace))
	if err != nil {
		return fileTransferPaths{}, err
	}
	paths := fileTransferPaths{remote: remote, local: local, names: names, uploads: steps, claims: claims, total: total}
	for _, step := range steps {
		paths.commands = append(paths.commands, step.Command)
	}
	return paths, nil
}

func planFileTransferPaths(req FileTransferRequest) (fileTransferPaths, error) {
	switch req.Direction {
	case FileTransferDownload:
		return planDownloadPaths(req)
	case FileTransferUpload:
		return planUploadPaths(req)
	default:
		return fileTransferPaths{}, errorstatus.BadRequest(fmt.Errorf("unknown copy direction %q", req.Direction))
	}
}

func (o *OperationsCoordinator) prepareFileTransfer(req FileTransferRequest) (fileTransferPlan, error) {
	if err := validateContainerTarget(req.Target, req.Container); err != nil {
		return fileTransferPlan{}, err
	}
	paths, err := planFileTransferPaths(req)
	if err != nil {
		return fileTransferPlan{}, err
	}
	deps, err := o.resolveShellDependencies(req.Target.ClusterID)
	if err != nil {
		return fileTransferPlan{}, err
	}
	ctx, cancel := context.WithTimeout(o.operationContext(), config.FileTransferRequestTimeout)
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
// answer; the upload's tar still keeps what is there (-k). A check that was
// cut off says nothing about the folder and fails the upload.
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
// file-transfer:progress events carrying the returned ID. When the destination
// already has names the request did not agree to replace, nothing is copied
// and the answer lists them instead.
func (o *OperationsCoordinator) StartFileTransfer(req FileTransferRequest) (*FileTransferStart, error) {
	clusterID := req.Target.ClusterID
	epoch := o.clusterOperationEpoch(clusterID)
	plan, err := o.prepareFileTransfer(req)
	if err != nil {
		return nil, userActionError(req.Target, err)
	}
	if len(plan.existing) > 0 {
		return &FileTransferStart{Existing: plan.existing}, nil
	}
	ctx, cancel := context.WithCancel(o.operationContext())
	transfer := &fileTransfer{
		id:          uuid.NewString(),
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
	// A cluster stopped since the epoch was read rejects the registration, so a
	// late start never outlives its cluster.
	if !o.registerFileTransfer(transfer) {
		cancel()
		return nil, userActionError(req.Target, errFileTransferClusterDisconnected)
	}
	go o.runFileTransfer(ctx, transfer, plan)
	return &FileTransferStart{Transfer: &FileTransfer{ID: transfer.id, ClusterID: clusterID, Direction: req.Direction, TotalBytes: transfer.total}}, nil
}

// CancelFileTransfer stops a running copy. A copy that already ended is not an error.
func (o *OperationsCoordinator) CancelFileTransfer(transferID string) error {
	if transfer := o.fileTransfer(transferID); transfer != nil {
		transfer.cancel()
	}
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

func (o *OperationsCoordinator) registerFileTransfer(transfer *fileTransfer) bool {
	o.fileTransfersMu.Lock()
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
		o.removeFileTransfer(id)
	}
	return registered
}

// stopFileTransfer cancels a copy for cluster removal or shutdown and waits,
// bounded, until it has removed its partial download.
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
			o.logger.Warn(fmt.Sprintf("File copy %s on cluster %s did not stop within %s", id, transfer.clusterID, config.FileTransferStopTimeout), logsources.App)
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

// extractDownload unpacks the command's archive into the staging directory.
func extractDownload(reader *io.PipeReader, staging string, transfer *fileTransfer, stopStream func()) downloadExtraction {
	stream := &streamReader{reader: reader}
	result, err := filetransfer.Extract(stream, staging, transfer.addBytes)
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

// extractionError classifies a failed extraction: this computer's filesystem
// (including two entries its disk gives one name), or an archive the container
// sent that cannot be used.
func extractionError(err error) error {
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) || errors.Is(err, filetransfer.ErrNameClash) {
		return localFileError(err)
	}
	return errorstatus.ClusterOutcome(err)
}

// downloadFiles extracts the container's archives into a staging directory
// inside the destination and renames the result into place only on success,
// so a failed or cancelled download leaves nothing behind. A long selection
// arrives as several archives, one command after another, and a selected link
// is fetched again as what it points to.
func downloadFiles(ctx context.Context, transfer *fileTransfer, plan fileTransferPlan) fileCopyResult {
	staging, err := filetransfer.NewStaging(plan.paths.local)
	if err != nil {
		return fileCopyResult{err: localFileError(err)}
	}
	defer os.RemoveAll(staging)

	extracted, failure := downloadArchives(ctx, transfer, plan.executors, staging)
	if failure != nil {
		return *failure
	}
	followed, failure := downloadLinkTargets(ctx, transfer, plan, staging, extracted.Links)
	if failure != nil {
		return *failure
	}
	return commitDownload(staging, plan, mergeFollowedLinks(extracted, followed))
}

// mergeFollowedLinks adds what following the links fetched to the first
// archives' result. Each link was counted as left out when it first arrived
// as a link. One that then landed is not left out, and one that arrived as a
// link again was counted a second time; either way it is counted once too often.
func mergeFollowedLinks(first, followed filetransfer.ExtractResult) filetransfer.ExtractResult {
	merged := first.Merge(followed)
	for _, name := range first.Links {
		if slices.Contains(followed.TopLevel, name) || slices.Contains(followed.Links, name) {
			merged.Skipped--
		}
	}
	return merged
}

// downloadArchives runs tar commands one after another and extracts each
// archive into the staging directory. It returns how the copy failed, or nil.
func downloadArchives(
	ctx context.Context,
	transfer *fileTransfer,
	executors []remotecommand.Executor,
	staging string,
) (filetransfer.ExtractResult, *fileCopyResult) {
	var extracted filetransfer.ExtractResult
	for _, executor := range executors {
		if err := ctx.Err(); err != nil {
			return extracted, &fileCopyResult{err: err}
		}
		archive, failure := downloadArchive(ctx, transfer, executor, staging)
		if failure != nil {
			return extracted, failure
		}
		extracted = extracted.Merge(archive)
	}
	return extracted, nil
}

// downloadLinkTargets fetches what the selected links point to, each under its
// link's name. links are the entries the first archives held as links; only
// those that were asked for and that the container can follow to a file or a
// folder are fetched. The rest stay left out: a link that points at nothing,
// or one in a container without `stat` to say what it points to.
func downloadLinkTargets(
	ctx context.Context,
	transfer *fileTransfer,
	plan fileTransferPlan,
	staging string,
	links []string,
) (filetransfer.ExtractResult, *fileCopyResult) {
	commands, err := linkTargetCommands(ctx, plan, links)
	if err != nil {
		return filetransfer.ExtractResult{}, &fileCopyResult{err: err}
	}
	executors, err := buildFileTransferExecutors(plan.newExecutor, commands)
	if err != nil {
		return filetransfer.ExtractResult{}, &fileCopyResult{err: err}
	}
	return downloadArchives(ctx, transfer, executors, staging)
}

// linkTargetCommands are the tar commands that fetch what links point to: one
// form for links to files, another for links to folders, since tar can only
// follow every link a command meets or none.
func linkTargetCommands(ctx context.Context, plan fileTransferPlan, links []string) ([][]string, error) {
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
		return nil, err
	}
	// A cancel while the links were asked about ends the copy here.
	if err := ctx.Err(); err != nil {
		return nil, err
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
		return nil, errorstatus.BadRequest(err)
	}
	folderCommands, err := filetransfer.LinkedFolderCommands(plan.paths.remote, folders, config.FileTransferDownloadBatch)
	if err != nil {
		return nil, errorstatus.BadRequest(err)
	}
	return append(commands, folderCommands...), nil
}

// downloadArchive runs one tar command and extracts its archive into the
// staging directory. It returns how the copy failed, or nil.
func downloadArchive(
	ctx context.Context,
	transfer *fileTransfer,
	executor remotecommand.Executor,
	staging string,
) (filetransfer.ExtractResult, *fileCopyResult) {
	streamCtx, stopStream := context.WithCancel(ctx)
	defer stopStream()
	reader, writer := io.Pipe()
	extracted := make(chan downloadExtraction, 1)
	go func() { extracted <- extractDownload(reader, staging, transfer, stopStream) }()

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

// unrequestedEntry returns the first extracted top-level name that was not asked for.
func unrequestedEntry(extracted, requested []string) (string, bool) {
	for _, name := range extracted {
		if !slices.Contains(requested, name) {
			return name, true
		}
	}
	return "", false
}

// commitDownload moves the entries that were asked for into the destination.
// The archive comes from the container, so anything else in it is refused. A
// requested entry that held nothing copyable is simply not there to move.
func commitDownload(staging string, plan fileTransferPlan, extracted filetransfer.ExtractResult) fileCopyResult {
	if len(extracted.TopLevel) == 0 {
		return fileCopyResult{skipped: extracted.Skipped, err: errorstatus.ClusterOutcome(
			fmt.Errorf("%s holds nothing that can be copied; links that point at nothing and special files are skipped", describeRequested(plan.paths.names)))}
	}
	if name, found := unrequestedEntry(extracted.TopLevel, plan.paths.names); found {
		return fileCopyResult{err: errorstatus.ClusterOutcome(
			fmt.Errorf("%w: the archive holds %s, which was not asked for", filetransfer.ErrUnsafeArchive, name))}
	}
	if err := filetransfer.Commit(staging, plan.paths.local, extracted.TopLevel, plan.request.Replace); err != nil {
		return fileCopyResult{err: localFileError(err)}
	}
	return fileCopyResult{skipped: extracted.Skipped}
}

// errUploadStreamEnded tells the archive writer the command stopped reading.
var errUploadStreamEnded = errors.New("upload stream ended")

// uploadFiles streams the selected local entries into the container, one tar
// per step, after taking the names of the folders it creates. A step that
// fails ends the copy, so nothing agreed is replaced after a name that was not
// agreed turned out to be there. A cancelled or failed upload may leave
// partial files in the container; nothing there can roll them back. The
// folders it made and put nothing in are removed again.
func uploadFiles(ctx context.Context, transfer *fileTransfer, plan fileTransferPlan) fileCopyResult {
	made, err := claimNewFolders(ctx, plan)
	result := fileCopyResult{err: err}
	if err == nil {
		result = uploadArchives(ctx, transfer, plan)
	}
	if result.err != nil {
		releaseFolders(ctx, plan, made)
	}
	return result
}

// uploadArchives runs the upload's tar steps in order and stops at the first
// that fails.
func uploadArchives(ctx context.Context, transfer *fileTransfer, plan fileTransferPlan) fileCopyResult {
	for index, step := range plan.paths.uploads {
		if err := ctx.Err(); err != nil {
			return fileCopyResult{err: err}
		}
		if result := uploadArchive(ctx, transfer, plan.paths.local, step.Names, plan.executors[index]); result.err != nil {
			return result
		}
	}
	return fileCopyResult{}
}

// claimNewFolders makes each folder the upload creates, before any tar runs,
// and returns the ones it made. The destination said these names were free,
// but tar would add to a folder that appeared since, and making the folder is
// the one step that fails when its name is taken. A folder that cannot be made
// ends the upload with the container's explanation. A container without mkdir
// cannot be asked; its upload goes on, and tar still keeps every file that is
// there.
func claimNewFolders(ctx context.Context, plan fileTransferPlan) ([]filetransfer.FolderClaim, error) {
	claims := plan.paths.claims
	for made, claim := range claims {
		if err := ctx.Err(); err != nil {
			return claims[:made], err
		}
		result, err := plan.run(ctx, claim.Create)
		switch {
		case err == nil:
			continue
		case filetransfer.IsMissingExecutable(err, result.stderr):
			return claims[:made], nil
		}
		return claims[:made], containerCommandError(err, result.stderr)
	}
	return claims, nil
}

// releaseFolders removes the folders an upload made, for one that did not
// complete: only a folder that is still empty goes (rmdir), so what tar wrote
// stays. Each was made by this upload, so none is anyone else's. It runs after
// a cancel as well, on a short time limit of its own, and nothing depends on
// it: a folder that stays is one the next try is asked about.
func releaseFolders(ctx context.Context, plan fileTransferPlan, made []filetransfer.FolderClaim) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), config.FileTransferReleaseTimeout)
	defer cancel()
	for _, release := range filetransfer.ReleaseFolders(made, config.ContainerDirectoryStatBatch) {
		_, _ = plan.run(ctx, release)
	}
}

// uploadArchive streams one tar of the named local entries into a tar command.
func uploadArchive(
	ctx context.Context,
	transfer *fileTransfer,
	local string,
	names []string,
	executor remotecommand.Executor,
) fileCopyResult {
	reader, writer := io.Pipe()
	packed := make(chan error, 1)
	go func() {
		err := filetransfer.WriteTar(writer, local, names, transfer.addBytes)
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
	}
	return fileCopyResult{}
}
