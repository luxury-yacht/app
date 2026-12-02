package backend

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/luxury-yacht/app/backend/internal/errorstatus"
	"github.com/luxury-yacht/app/backend/internal/filetransfer"
	"github.com/luxury-yacht/app/backend/resourcemodel"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/remotecommand"
)

// containerExec is one command the app ran in a container.
type containerExec struct {
	container string
	command   []string
}

type containerExecHandler func(ctx context.Context, exec containerExec, streams remotecommand.StreamOptions) error

type scriptedExecutor struct {
	exec    containerExec
	handler containerExecHandler
	record  func(containerExec)
}

func (e scriptedExecutor) Stream(streams remotecommand.StreamOptions) error {
	return e.StreamWithContext(context.Background(), streams)
}

func (e scriptedExecutor) StreamWithContext(ctx context.Context, streams remotecommand.StreamOptions) error {
	e.record(e.exec)
	return e.handler(ctx, e.exec, streams)
}

// fileTransferFixture is a coordinator whose cluster has one pod, allows exec,
// and answers every exec from a test-supplied script standing in for the
// container. Only that container and the Wails event sink are faked.
type fileTransferFixture struct {
	operations *OperationsCoordinator
	client     *fake.Clientset

	mu     sync.Mutex
	execs  []containerExec
	events []FileTransferProgressEvent
	final  chan FileTransferProgressEvent
}

func newFileTransferFixture(t *testing.T, handler containerExecHandler) *fileTransferFixture {
	t.Helper()
	base := newOperationsCoordinatorFixture(t)
	setTestAppRuntimeReady(t, base.runtime.Lifecycle, context.Background())
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "pod-1"},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "main"}, {Name: "sidecar"}}},
	}
	client := fake.NewClientset(pod)
	allowSelfSubjectAccessReviews(client)
	base.runtime.ClusterRuntime.clusterClients = map[string]*clusterClients{
		shellClusterID: {
			meta:              ClusterMeta{ID: shellClusterID, Name: "ctx"},
			kubeconfigPath:    "/path",
			kubeconfigContext: "ctx",
			client:            execURLClientset{Clientset: client},
			restConfig:        &rest.Config{},
		},
	}
	fixture := &fileTransferFixture{
		operations: base.coordinator,
		client:     client,
		final:      make(chan FileTransferProgressEvent, 8),
	}
	executorFor := func(target *url.URL) remotecommand.Executor {
		query := target.Query()
		return scriptedExecutor{
			exec:    containerExec{container: query.Get("container"), command: query["command"]},
			handler: handler,
			record: func(exec containerExec) {
				fixture.mu.Lock()
				defer fixture.mu.Unlock()
				fixture.execs = append(fixture.execs, exec)
			},
		}
	}
	fixture.operations.websocketExec = func(_ *rest.Config, _ string, raw string) (remotecommand.Executor, error) {
		parsed, err := url.Parse(raw)
		if err != nil {
			return nil, err
		}
		return executorFor(parsed), nil
	}
	fixture.operations.spdyExecutor = func(_ *rest.Config, _ string, target *url.URL) (remotecommand.Executor, error) {
		return executorFor(target), nil
	}
	base.runtime.Lifecycle.signalState().eventEmitter = func(_ context.Context, name string, args ...interface{}) {
		if name != fileTransferProgressEventName || len(args) != 1 {
			return
		}
		event, ok := args[0].(FileTransferProgressEvent)
		if !ok {
			return
		}
		fixture.mu.Lock()
		fixture.events = append(fixture.events, event)
		fixture.mu.Unlock()
		if event.Status != FileTransferStatusRunning {
			fixture.final <- event
		}
	}
	return fixture
}

func (f *fileTransferFixture) ranCommands() []containerExec {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]containerExec(nil), f.execs...)
}

func (f *fileTransferFixture) waitForFinal(t *testing.T) FileTransferProgressEvent {
	t.Helper()
	select {
	case event := <-f.final:
		return event
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the transfer's final event")
		return FileTransferProgressEvent{}
	}
}

func tarOf(t *testing.T, files map[string]string, extra ...tar.Header) []byte {
	t.Helper()
	var buffer bytes.Buffer
	writer := tar.NewWriter(&buffer)
	for name, body := range files {
		if err := writer.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := writer.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	for i := range extra {
		if err := writer.WriteHeader(&extra[i]); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func listDir(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

func podDirectoryRequest(path string) ContainerDirectoryRequest {
	return ContainerDirectoryRequest{Target: shellPodTarget("default", "pod-1"), Container: "main", Path: path}
}

func downloadRequest(remotePath, localDir string) FileTransferRequest {
	return FileTransferRequest{
		Target: shellPodTarget("default", "pod-1"), Container: "main",
		Direction: FileTransferDownload, RemotePath: remotePath, LocalPath: localDir,
	}
}

func TestListContainerDirectoryReturnsEntriesWithDetails(t *testing.T) {
	fixture := newFileTransferFixture(t, func(_ context.Context, exec containerExec, streams remotecommand.StreamOptions) error {
		switch exec.command[0] {
		case "ls":
			_, _ = io.WriteString(streams.Stdout, "archive/\napp.log\n")
		case "stat":
			_, _ = io.WriteString(streams.Stdout, "directory|4096|1700000000|/var/log/archive\nregular file|2048|1700000100|/var/log/app.log\n")
		}
		return nil
	})

	listing, err := fixture.operations.ListContainerDirectory(podDirectoryRequest("/var/log/"))
	if err != nil {
		t.Fatalf("ListContainerDirectory: %v", err)
	}
	want := ContainerDirectoryListing{
		Path:   "/var/log",
		Parent: "/var",
		Entries: []filetransfer.Entry{
			{Name: "archive", Kind: filetransfer.KindDirectory, ModifiedUnix: 1700000000, HasDetails: true},
			{Name: "app.log", Kind: filetransfer.KindFile, Size: 2048, ModifiedUnix: 1700000100, HasDetails: true},
		},
		DetailsAvailable: true,
	}
	if !reflect.DeepEqual(*listing, want) {
		t.Fatalf("listing =\n %+v\nwant\n %+v", *listing, want)
	}
	// Both commands run in the requested container with the path as an argument.
	wantExecs := []containerExec{
		{container: "main", command: []string{"ls", "-1Ap", "/var/log"}},
		{container: "main", command: []string{"stat", "-c", filetransfer.StatFormat, "/var/log/archive", "/var/log/app.log"}},
	}
	if got := fixture.ranCommands(); !reflect.DeepEqual(got, wantExecs) {
		t.Fatalf("commands = %+v, want %+v", got, wantExecs)
	}
}

func TestListContainerDirectoryWithoutStatStillListsNames(t *testing.T) {
	fixture := newFileTransferFixture(t, func(_ context.Context, exec containerExec, streams remotecommand.StreamOptions) error {
		if exec.command[0] == "ls" {
			_, _ = io.WriteString(streams.Stdout, "bin/\nbusybox\n")
			return nil
		}
		return errors.New(`exec: "stat": executable file not found in $PATH`)
	})

	listing, err := fixture.operations.ListContainerDirectory(podDirectoryRequest("/"))
	if err != nil {
		t.Fatalf("ListContainerDirectory: %v", err)
	}
	if listing.DetailsAvailable || listing.MissingTool != "" || listing.Parent != "" {
		t.Fatalf("listing = %+v, want names only at the root", *listing)
	}
	want := []filetransfer.Entry{{Name: "bin", Kind: filetransfer.KindDirectory}, {Name: "busybox", Kind: filetransfer.KindFile}}
	if !reflect.DeepEqual(listing.Entries, want) {
		t.Fatalf("entries = %+v, want %+v", listing.Entries, want)
	}
}

// A container with no `ls` is a normal outcome (distroless images), reported
// as data so the pane can say so instead of showing a failure.
func TestListContainerDirectoryReportsAMissingLs(t *testing.T) {
	fixture := newFileTransferFixture(t, func(context.Context, containerExec, remotecommand.StreamOptions) error {
		return errors.New(`OCI runtime exec failed: exec: "ls": executable file not found in $PATH: unknown`)
	})

	listing, err := fixture.operations.ListContainerDirectory(podDirectoryRequest("/"))
	if err != nil {
		t.Fatalf("ListContainerDirectory: %v", err)
	}
	if listing.MissingTool != "ls" || len(listing.Entries) != 0 {
		t.Fatalf("listing = %+v, want MissingTool ls and no entries", *listing)
	}
}

func TestListContainerDirectoryFailureCarriesTheCommandOutput(t *testing.T) {
	fixture := newFileTransferFixture(t, func(_ context.Context, _ containerExec, streams remotecommand.StreamOptions) error {
		_, _ = io.WriteString(streams.Stderr, "ls: cannot open directory '/root': Permission denied\n")
		return errors.New("command terminated with exit code 2")
	})

	_, err := fixture.operations.ListContainerDirectory(podDirectoryRequest("/root"))
	if err == nil || !strings.Contains(err.Error(), "Permission denied") {
		t.Fatalf("error = %v, want the command's own explanation", err)
	}
	// The container's answer is not an application failure.
	if status := errorstatus.Classify(err); !status.Expected {
		t.Fatalf("status = %+v, want an expected outcome", status)
	}
}

// `ls` given a file prints that path back. That is not a directory holding one
// oddly named entry, and the path bar and link names can both lead there.
func TestListContainerDirectoryRejectsAPathThatIsNotAFolder(t *testing.T) {
	fixture := newFileTransferFixture(t, func(_ context.Context, _ containerExec, streams remotecommand.StreamOptions) error {
		_, _ = io.WriteString(streams.Stdout, "/var/log/app.log\n")
		return nil
	})

	_, err := fixture.operations.ListContainerDirectory(podDirectoryRequest("/var/log/app.log"))
	if err == nil {
		t.Fatal("expected a file path to be rejected as not a folder")
	}
	if status := errorstatus.Classify(err); !status.Expected || status.Reason != errorstatus.ReasonNotFound {
		t.Fatalf("status = %+v, want an expected NotFound", status)
	}
	if ran := fixture.ranCommands(); len(ran) != 1 {
		t.Fatalf("commands = %+v, want only the listing", ran)
	}
}

func TestListContainerDirectoryRequiresExecPermission(t *testing.T) {
	fixture := newFileTransferFixture(t, func(context.Context, containerExec, remotecommand.StreamOptions) error {
		return nil
	})
	denySelfSubjectAccessReviews(fixture.client, "exec denied")

	_, err := fixture.operations.ListContainerDirectory(podDirectoryRequest("/"))
	if err == nil {
		t.Fatal("expected an exec permission denial")
	}
	if status := errorstatus.Classify(err); status.Reason != errorstatus.ReasonForbidden {
		t.Fatalf("status reason = %q, want Forbidden", status.Reason)
	}
	if ran := fixture.ranCommands(); len(ran) != 0 {
		t.Fatalf("commands ran despite the denial: %+v", ran)
	}
}

func TestListContainerDirectoryRejectsRequestsItCannotScope(t *testing.T) {
	fixture := newFileTransferFixture(t, func(context.Context, containerExec, remotecommand.StreamOptions) error {
		return nil
	})
	cases := map[string]ContainerDirectoryRequest{
		"relative path": podDirectoryRequest("var/log"),
		"no container":  {Target: shellPodTarget("default", "pod-1"), Path: "/"},
		"not a pod": {Target: resourcemodel.ResourceRef{
			ClusterID: shellClusterID, Group: "apps", Version: "v1", Kind: "Deployment", Namespace: "default", Name: "web",
		}, Container: "main", Path: "/"},
	}
	for name, request := range cases {
		if _, err := fixture.operations.ListContainerDirectory(request); err == nil {
			t.Errorf("%s: expected the request to be rejected", name)
		}
	}
	if ran := fixture.ranCommands(); len(ran) != 0 {
		t.Fatalf("commands ran for rejected requests: %+v", ran)
	}
}

func TestDownloadWritesTheFileAndReportsCompletion(t *testing.T) {
	archive := tarOf(t, map[string]string{"./heap.hprof": "heap-bytes"})
	observed := make(chan []RuntimeOperation, 1)
	var fixture *fileTransferFixture
	fixture = newFileTransferFixture(t, func(_ context.Context, _ containerExec, streams remotecommand.StreamOptions) error {
		observed <- fixture.operations.ListRuntimeOperations()
		_, err := streams.Stdout.Write(archive)
		return err
	})
	localDir := t.TempDir()

	transfer, err := fixture.operations.StartFileTransfer(downloadRequest("/var/log/heap.hprof", localDir))
	if err != nil {
		t.Fatalf("StartFileTransfer: %v", err)
	}
	final := fixture.waitForFinal(t)

	if final.ID != transfer.ID || final.ClusterID != shellClusterID || final.Status != FileTransferStatusCompleted || final.BytesCopied != int64(len("heap-bytes")) {
		t.Fatalf("final event = %+v, want completed with 10 bytes for transfer %s", final, transfer.ID)
	}
	if got, err := os.ReadFile(filepath.Join(localDir, "heap.hprof")); err != nil || string(got) != "heap-bytes" {
		t.Fatalf("downloaded file = %q, %v", got, err)
	}
	if names := listDir(t, localDir); !reflect.DeepEqual(names, []string{"heap.hprof"}) {
		t.Fatalf("local directory = %v, want only the downloaded file", names)
	}
	wantExec := []containerExec{{container: "main", command: []string{"tar", "cf", "-", "-C", "/var/log", "./heap.hprof"}}}
	if got := fixture.ranCommands(); !reflect.DeepEqual(got, wantExec) {
		t.Fatalf("commands = %+v, want %+v", got, wantExec)
	}
	// While it ran, the transfer was a cluster-scoped runtime operation with
	// the pod's complete identity, so cluster removal can cancel it.
	during := <-observed
	wantTarget := resourcemodel.ResourceRef{ClusterID: shellClusterID, Version: "v1", Kind: "Pod", Namespace: "default", Name: "pod-1"}
	if len(during) != 1 || during[0].Type != RuntimeOperationFileTransfer || during[0].ID != transfer.ID || during[0].Target == nil || *during[0].Target != wantTarget {
		t.Fatalf("runtime operations during the copy = %+v", during)
	}
	if after := fixture.operations.ListRuntimeOperations(); len(after) != 0 {
		t.Fatalf("runtime operations after the copy = %+v, want none", after)
	}
}

func TestDownloadKeepsAnExistingFileUnlessOverwriteIsRequested(t *testing.T) {
	archive := tarOf(t, map[string]string{"./heap.hprof": "new"})
	fixture := newFileTransferFixture(t, func(_ context.Context, _ containerExec, streams remotecommand.StreamOptions) error {
		_, err := streams.Stdout.Write(archive)
		return err
	})
	localDir := t.TempDir()
	existing := filepath.Join(localDir, "heap.hprof")
	if err := os.WriteFile(existing, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}

	_, err := fixture.operations.StartFileTransfer(downloadRequest("/var/log/heap.hprof", localDir))
	if status := errorstatus.Classify(err); err == nil || status.Reason != errorstatus.ReasonConflict {
		t.Fatalf("error = %v (reason %q), want a Conflict before anything runs", err, status.Reason)
	}
	if ran := fixture.ranCommands(); len(ran) != 0 {
		t.Fatalf("commands ran for a refused download: %+v", ran)
	}
	if got, _ := os.ReadFile(existing); string(got) != "old" {
		t.Fatalf("existing file changed to %q", got)
	}

	request := downloadRequest("/var/log/heap.hprof", localDir)
	request.Overwrite = true
	if _, err := fixture.operations.StartFileTransfer(request); err != nil {
		t.Fatalf("StartFileTransfer with overwrite: %v", err)
	}
	if final := fixture.waitForFinal(t); final.Status != FileTransferStatusCompleted {
		t.Fatalf("final event = %+v, want completed", final)
	}
	if got, _ := os.ReadFile(existing); string(got) != "new" {
		t.Fatalf("file = %q after overwrite, want new", got)
	}
}

// blockingDownload sends the start of an archive and then holds the stream
// open until the transfer is cancelled, as a large file would.
func blockingDownload(started chan<- struct{}) containerExecHandler {
	return func(ctx context.Context, _ containerExec, streams remotecommand.StreamOptions) error {
		header := &tar.Header{Name: "./big.bin", Typeflag: tar.TypeReg, Mode: 0o644, Size: 1 << 20}
		writer := tar.NewWriter(streams.Stdout)
		_ = writer.WriteHeader(header)
		_, _ = writer.Write(bytes.Repeat([]byte("x"), 4096))
		_ = writer.Flush()
		close(started)
		<-ctx.Done()
		return ctx.Err()
	}
}

func TestCancelFileTransferStopsTheCopyAndLeavesNoPartialFile(t *testing.T) {
	started := make(chan struct{})
	fixture := newFileTransferFixture(t, blockingDownload(started))
	localDir := t.TempDir()

	transfer, err := fixture.operations.StartFileTransfer(downloadRequest("/data/big.bin", localDir))
	if err != nil {
		t.Fatalf("StartFileTransfer: %v", err)
	}
	<-started
	if err := fixture.operations.CancelFileTransfer(transfer.ID); err != nil {
		t.Fatalf("CancelFileTransfer: %v", err)
	}
	final := fixture.waitForFinal(t)

	if final.Status != FileTransferStatusCanceled || final.ErrorDetails != nil {
		t.Fatalf("final event = %+v, want canceled without an error", final)
	}
	if names := listDir(t, localDir); len(names) != 0 {
		t.Fatalf("local directory = %v after cancel, want it empty", names)
	}
	if operations := fixture.operations.ListRuntimeOperations(); len(operations) != 0 {
		t.Fatalf("runtime operations after cancel = %+v", operations)
	}
	// Cancelling again, after the copy is gone, is not an error.
	if err := fixture.operations.CancelFileTransfer(transfer.ID); err != nil {
		t.Fatalf("second CancelFileTransfer: %v", err)
	}
}

func TestStopClusterCancelsItsTransfersBeforeReturning(t *testing.T) {
	started := make(chan struct{})
	fixture := newFileTransferFixture(t, blockingDownload(started))
	localDir := t.TempDir()

	if _, err := fixture.operations.StartFileTransfer(downloadRequest("/data/big.bin", localDir)); err != nil {
		t.Fatalf("StartFileTransfer: %v", err)
	}
	<-started
	fixture.operations.StopCluster(shellClusterID)

	// Cleanup has finished by the time StopCluster returns: no partial file is
	// left for a quitting app to abandon.
	if names := listDir(t, localDir); len(names) != 0 {
		t.Fatalf("local directory = %v after StopCluster, want it empty", names)
	}
	if final := fixture.waitForFinal(t); final.Status != FileTransferStatusCanceled {
		t.Fatalf("final event = %+v, want canceled", final)
	}
	if operations := fixture.operations.ListRuntimeOperations(); len(operations) != 0 {
		t.Fatalf("runtime operations after StopCluster = %+v", operations)
	}
}

// A start reads its cluster's operation epoch first. If the cluster is stopped
// before the copy registers, the copy must not outlive it.
func TestFileTransferFromBeforeAClusterStopIsNotRegistered(t *testing.T) {
	fixture := newFileTransferFixture(t, func(context.Context, containerExec, remotecommand.StreamOptions) error {
		return nil
	})
	epoch := fixture.operations.clusterOperationEpoch(shellClusterID)
	fixture.operations.StopCluster(shellClusterID)

	late := &fileTransfer{
		id:        "late",
		clusterID: shellClusterID,
		target:    *runtimeOperationTarget(shellClusterID, "", "v1", "Pod", "default", "pod-1"),
		startedAt: time.Now(),
		epoch:     epoch,
		cancel:    func() {},
		done:      make(chan struct{}),
	}
	if fixture.operations.registerFileTransfer(late) {
		t.Fatal("a copy from before the cluster stop was registered")
	}
	if fixture.operations.fileTransfer("late") != nil {
		t.Fatal("the rejected copy is still tracked")
	}
	if operations := fixture.operations.ListRuntimeOperations(); len(operations) != 0 {
		t.Fatalf("runtime operations = %+v, want none", operations)
	}
}

func TestDownloadReportsAMissingTar(t *testing.T) {
	fixture := newFileTransferFixture(t, func(context.Context, containerExec, remotecommand.StreamOptions) error {
		return errors.New(`OCI runtime exec failed: exec: "tar": executable file not found in $PATH: unknown`)
	})
	localDir := t.TempDir()

	if _, err := fixture.operations.StartFileTransfer(downloadRequest("/var/log/app.log", localDir)); err != nil {
		t.Fatalf("StartFileTransfer: %v", err)
	}
	final := fixture.waitForFinal(t)
	if final.Status != FileTransferStatusFailed || final.MissingTool != "tar" {
		t.Fatalf("final event = %+v, want failed with MissingTool tar", final)
	}
	if names := listDir(t, localDir); len(names) != 0 {
		t.Fatalf("local directory = %v, want it empty", names)
	}
}

func TestDownloadFailureIsTheContainersOutcome(t *testing.T) {
	fixture := newFileTransferFixture(t, func(_ context.Context, _ containerExec, streams remotecommand.StreamOptions) error {
		_, _ = io.WriteString(streams.Stderr, "tar: ./gone.log: Cannot stat: No such file or directory\n")
		return errors.New("command terminated with exit code 2")
	})
	localDir := t.TempDir()

	if _, err := fixture.operations.StartFileTransfer(downloadRequest("/var/log/gone.log", localDir)); err != nil {
		t.Fatalf("StartFileTransfer: %v", err)
	}
	final := fixture.waitForFinal(t)
	if final.Status != FileTransferStatusFailed || final.ErrorDetails == nil || !final.ErrorDetails.Expected {
		t.Fatalf("final event = %+v, want failed with an expected (non-application) error", final)
	}
	if !strings.Contains(final.ErrorDetails.Message, "Cannot stat") {
		t.Fatalf("error message = %q, want the command's own explanation", final.ErrorDetails.Message)
	}
	if names := listDir(t, localDir); len(names) != 0 {
		t.Fatalf("local directory = %v, want it empty", names)
	}
}

// The archive comes from the container. Only the entry that was asked for may
// land in the destination, even with overwrite on.
func TestDownloadRefusesAnArchiveWithOtherTopLevelEntries(t *testing.T) {
	archive := tarOf(t, map[string]string{"./app.log": "ok", "./.zshrc": "planted"})
	fixture := newFileTransferFixture(t, func(_ context.Context, _ containerExec, streams remotecommand.StreamOptions) error {
		_, err := streams.Stdout.Write(archive)
		return err
	})
	localDir := t.TempDir()
	request := downloadRequest("/var/log/app.log", localDir)
	request.Overwrite = true

	if _, err := fixture.operations.StartFileTransfer(request); err != nil {
		t.Fatalf("StartFileTransfer: %v", err)
	}
	if final := fixture.waitForFinal(t); final.Status != FileTransferStatusFailed {
		t.Fatalf("final event = %+v, want failed", final)
	}
	if names := listDir(t, localDir); len(names) != 0 {
		t.Fatalf("local directory = %v, want nothing written", names)
	}
}

func TestUploadStreamsTheLocalFileIntoTheContainer(t *testing.T) {
	received := make(chan []byte, 1)
	fixture := newFileTransferFixture(t, func(_ context.Context, _ containerExec, streams remotecommand.StreamOptions) error {
		data, err := io.ReadAll(streams.Stdin)
		received <- data
		return err
	})
	source := filepath.Join(t.TempDir(), "feature-flags.json")
	if err := os.WriteFile(source, []byte(`{"a":true}`), 0o644); err != nil {
		t.Fatal(err)
	}

	transfer, err := fixture.operations.StartFileTransfer(FileTransferRequest{
		Target: shellPodTarget("default", "pod-1"), Container: "sidecar",
		Direction: FileTransferUpload, RemotePath: "/etc/checkout/", LocalPath: source,
	})
	if err != nil {
		t.Fatalf("StartFileTransfer: %v", err)
	}
	if transfer.TotalBytes != 10 {
		t.Fatalf("TotalBytes = %d, want the file's 10 bytes", transfer.TotalBytes)
	}
	final := fixture.waitForFinal(t)
	if final.Status != FileTransferStatusCompleted || final.BytesCopied != 10 || final.TotalBytes != 10 {
		t.Fatalf("final event = %+v, want completed 10 of 10 bytes", final)
	}

	wantExec := []containerExec{{container: "sidecar", command: []string{"tar", "-xmf", "-", "-C", "/etc/checkout"}}}
	if got := fixture.ranCommands(); !reflect.DeepEqual(got, wantExec) {
		t.Fatalf("commands = %+v, want %+v", got, wantExec)
	}
	reader := tar.NewReader(bytes.NewReader(<-received))
	header, err := reader.Next()
	if err != nil {
		t.Fatalf("reading uploaded archive: %v", err)
	}
	body, _ := io.ReadAll(reader)
	if header.Name != "feature-flags.json" || string(body) != `{"a":true}` {
		t.Fatalf("uploaded entry = %q %q", header.Name, body)
	}
}

func TestStartFileTransferRejectsRequestsBeforeTouchingTheCluster(t *testing.T) {
	fixture := newFileTransferFixture(t, func(context.Context, containerExec, remotecommand.StreamOptions) error {
		return nil
	})
	localDir := t.TempDir()
	missing := filepath.Join(localDir, "missing.txt")
	cases := map[string]FileTransferRequest{
		"download of the root":         downloadRequest("/", localDir),
		"download to a missing folder": downloadRequest("/var/log/app.log", filepath.Join(localDir, "nope")),
		"relative local path":          downloadRequest("/var/log/app.log", "relative/dir"),
		"unknown direction": {
			Target: shellPodTarget("default", "pod-1"), Container: "main",
			Direction: "sideways", RemotePath: "/tmp", LocalPath: localDir,
		},
		"upload of a missing file": {
			Target: shellPodTarget("default", "pod-1"), Container: "main",
			Direction: FileTransferUpload, RemotePath: "/tmp", LocalPath: missing,
		},
	}
	for name, request := range cases {
		if _, err := fixture.operations.StartFileTransfer(request); err == nil {
			t.Errorf("%s: expected the request to be rejected", name)
		}
	}
	if ran := fixture.ranCommands(); len(ran) != 0 {
		t.Fatalf("commands ran for rejected requests: %+v", ran)
	}
	if operations := fixture.operations.ListRuntimeOperations(); len(operations) != 0 {
		t.Fatalf("rejected requests left runtime operations: %+v", operations)
	}
}

func TestStartFileTransferRequiresExecPermission(t *testing.T) {
	fixture := newFileTransferFixture(t, func(context.Context, containerExec, remotecommand.StreamOptions) error {
		return nil
	})
	denySelfSubjectAccessReviews(fixture.client, "exec denied")

	_, err := fixture.operations.StartFileTransfer(downloadRequest("/var/log/app.log", t.TempDir()))
	if status := errorstatus.Classify(err); err == nil || status.Reason != errorstatus.ReasonForbidden || !status.UserAction {
		t.Fatalf("error = %v (status %+v), want a Forbidden user-action outcome", err, status)
	}
	if ran := fixture.ranCommands(); len(ran) != 0 {
		t.Fatalf("commands ran despite the denial: %+v", ran)
	}
}
