package backend

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/luxury-yacht/app/backend/internal/config"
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

// downloadRequest copies the named entries of a container folder into a local one.
func downloadRequest(remoteDir, localDir string, names ...string) FileTransferRequest {
	return FileTransferRequest{
		Target: shellPodTarget("default", "pod-1"), Container: "main",
		Direction: FileTransferDownload, RemotePath: remoteDir, LocalPath: localDir, Names: names,
	}
}

// uploadRequest copies the named entries of a local folder into a container one.
func uploadRequest(localDir, remoteDir string, names ...string) FileTransferRequest {
	return FileTransferRequest{
		Target: shellPodTarget("default", "pod-1"), Container: "main",
		Direction: FileTransferUpload, RemotePath: remoteDir, LocalPath: localDir, Names: names,
	}
}

// archiveOfRequestedNames answers each tar command with an archive of exactly
// the entries it was asked for, each holding its own name.
func archiveOfRequestedNames(t *testing.T) containerExecHandler {
	return func(_ context.Context, exec containerExec, streams remotecommand.StreamOptions) error {
		files := map[string]string{}
		for _, name := range exec.command[5:] {
			files[name] = strings.TrimPrefix(name, "./")
		}
		_, err := streams.Stdout.Write(tarOf(t, files))
		return err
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

// A space is part of a name. A folder named "logs " is not the folder "logs":
// the listing, the paths it hands back, and a copy all use it as it is.
func TestAContainerFolderWhoseNameEndsInASpaceIsUsedAsItself(t *testing.T) {
	received := make(chan []byte, 1)
	fixture := newFileTransferFixture(t, func(ctx context.Context, exec containerExec, streams remotecommand.StreamOptions) error {
		switch {
		case exec.command[0] == "ls" && exec.command[1] == "-1Ap":
			_, _ = io.WriteString(streams.Stdout, "app.log\n")
		case exec.command[0] == "stat":
			_, _ = io.WriteString(streams.Stdout, "regular file|3|1700000100|/srv/logs /app.log\n")
		case exec.command[0] == "tar" && exec.command[1] == "cf":
			_, _ = streams.Stdout.Write(tarOf(t, map[string]string{"./app.log": "log"}))
		default:
			return uploadContainer(received)(ctx, exec, streams)
		}
		return nil
	})
	localDir := t.TempDir()

	listing, err := fixture.operations.ListContainerDirectory(podDirectoryRequest("/srv/logs "))
	if err != nil {
		t.Fatalf("ListContainerDirectory: %v", err)
	}
	if listing.Path != "/srv/logs " || listing.Parent != "/srv" || len(listing.Entries) != 1 || !listing.Entries[0].HasDetails {
		t.Fatalf("listing = %+v, want the folder with the space and its one described entry", *listing)
	}
	if _, err := fixture.operations.StartFileTransfer(downloadRequest("/srv/logs ", localDir, "app.log")); err != nil {
		t.Fatalf("download: %v", err)
	}
	if final := fixture.waitForFinal(t); final.Status != FileTransferStatusCompleted {
		t.Fatalf("download final event = %+v, want completed", final)
	}
	if _, err := fixture.operations.StartFileTransfer(uploadRequest(localDir, "/srv/logs ", "app.log")); err != nil {
		t.Fatalf("upload: %v", err)
	}
	if final := fixture.waitForFinal(t); final.Status != FileTransferStatusCompleted {
		t.Fatalf("upload final event = %+v, want completed", final)
	}

	want := [][]string{
		{"ls", "-1Ap", "/srv/logs "},
		{"stat", "-c", filetransfer.StatFormat, "/srv/logs /app.log"},
		{"tar", "cf", "-", "-C", "/srv/logs ", "./app.log"},
		{"ls", "-d", "/srv/logs /app.log"},
		{"tar", "-xmkf", "-", "-C", "/srv/logs "},
	}
	ran := fixture.ranCommands()
	got := make([][]string, len(ran))
	for i, exec := range ran {
		got[i] = exec.command
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("commands = %q, want %q", got, want)
	}
}

// The same holds on this computer: a copy lands in, and reads from, the
// folder that was named, not one whose name lacks the trailing space.
func TestALocalFolderWhoseNameEndsInASpaceIsUsedAsItself(t *testing.T) {
	root := t.TempDir()
	spaced, plain := filepath.Join(root, "out "), filepath.Join(root, "out")
	if err := os.Mkdir(plain, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(spaced, 0o755); err != nil {
		t.Skipf("this disk has no folder names that end in a space: %v", err)
	}
	if entries, _ := os.ReadDir(root); len(entries) != 2 {
		t.Skip("this disk drops a trailing space from a folder name")
	}
	fixture := newFileTransferFixture(t, func(_ context.Context, _ containerExec, streams remotecommand.StreamOptions) error {
		_, err := streams.Stdout.Write(tarOf(t, map[string]string{"./app.log": "log"}))
		return err
	})

	if _, err := fixture.operations.StartFileTransfer(downloadRequest("/var/log", spaced, "app.log")); err != nil {
		t.Fatalf("StartFileTransfer: %v", err)
	}
	if final := fixture.waitForFinal(t); final.Status != FileTransferStatusCompleted {
		t.Fatalf("final event = %+v, want completed", final)
	}
	if names := listDir(t, spaced); !reflect.DeepEqual(names, []string{"app.log"}) {
		t.Fatalf("the named folder holds %v, want the downloaded file", names)
	}
	if names := listDir(t, plain); len(names) != 0 {
		t.Fatalf("the folder without the space holds %v, want nothing", names)
	}
}

// A request without a path opens where the container's own commands start: its
// image's or pod spec's working directory, as `pwd` there reports it.
func TestListContainerDirectoryWithoutAPathOpensTheWorkingDirectory(t *testing.T) {
	fixture := newFileTransferFixture(t, func(_ context.Context, exec containerExec, streams remotecommand.StreamOptions) error {
		switch exec.command[0] {
		case "pwd":
			_, _ = io.WriteString(streams.Stdout, "/srv/app\n")
		case "ls":
			_, _ = io.WriteString(streams.Stdout, "server.jar\n")
		case "stat":
			_, _ = io.WriteString(streams.Stdout, "regular file|4096|1700000000|/srv/app/server.jar\n")
		}
		return nil
	})

	listing, err := fixture.operations.ListContainerDirectory(podDirectoryRequest(""))
	if err != nil {
		t.Fatalf("ListContainerDirectory: %v", err)
	}
	want := ContainerDirectoryListing{
		Path:   "/srv/app",
		Parent: "/srv",
		Entries: []filetransfer.Entry{
			{Name: "server.jar", Kind: filetransfer.KindFile, Size: 4096, ModifiedUnix: 1700000000, HasDetails: true},
		},
		DetailsAvailable: true,
	}
	if !reflect.DeepEqual(*listing, want) {
		t.Fatalf("listing =\n %+v\nwant\n %+v", *listing, want)
	}
	wantExecs := []containerExec{
		{container: "main", command: []string{"pwd"}},
		{container: "main", command: []string{"ls", "-1Ap", "/srv/app"}},
		{container: "main", command: []string{"stat", "-c", filetransfer.StatFormat, "/srv/app/server.jar"}},
	}
	if got := fixture.ranCommands(); !reflect.DeepEqual(got, wantExecs) {
		t.Fatalf("commands = %+v, want %+v", got, wantExecs)
	}
}

// A container that cannot say where it starts (no `pwd`, or an answer that is
// not a folder path) is still browsable, from its root.
func TestListContainerDirectoryWithoutAPathOpensTheRootWhenTheWorkingDirectoryIsUnknown(t *testing.T) {
	answers := map[string]func(streams remotecommand.StreamOptions) error{
		"no pwd": func(remotecommand.StreamOptions) error {
			return errors.New(`exec: "pwd": executable file not found in $PATH`)
		},
		"pwd fails": func(streams remotecommand.StreamOptions) error {
			_, _ = io.WriteString(streams.Stderr, "pwd: error retrieving current directory\n")
			return errors.New("command terminated with exit code 1")
		},
		"not a path": func(streams remotecommand.StreamOptions) error {
			_, _ = io.WriteString(streams.Stdout, "(unreachable)/srv/app\n")
			return nil
		},
		"nothing": func(remotecommand.StreamOptions) error { return nil },
	}
	for name, pwd := range answers {
		t.Run(name, func(t *testing.T) {
			fixture := newFileTransferFixture(t, func(_ context.Context, exec containerExec, streams remotecommand.StreamOptions) error {
				switch exec.command[0] {
				case "pwd":
					return pwd(streams)
				case "ls":
					_, _ = io.WriteString(streams.Stdout, "etc/\n")
				}
				return nil
			})

			listing, err := fixture.operations.ListContainerDirectory(podDirectoryRequest(""))
			if err != nil {
				t.Fatalf("ListContainerDirectory: %v", err)
			}
			if listing.Path != "/" || listing.Parent != "" || len(listing.Entries) != 1 || listing.Entries[0].Name != "etc" {
				t.Fatalf("listing = %+v, want the root folder", *listing)
			}
		})
	}
}

// A working directory that cannot be listed (not readable by the container's
// user, or removed since the container started) must not leave the browser on
// an error with nowhere to go: the root opens instead.
func TestListContainerDirectoryWithoutAPathOpensTheRootWhenTheWorkingDirectoryCannotBeListed(t *testing.T) {
	fixture := newFileTransferFixture(t, func(_ context.Context, exec containerExec, streams remotecommand.StreamOptions) error {
		switch {
		case exec.command[0] == "pwd":
			_, _ = io.WriteString(streams.Stdout, "/srv/app\n")
		case reflect.DeepEqual(exec.command, []string{"ls", "-1Ap", "/srv/app"}):
			_, _ = io.WriteString(streams.Stderr, "ls: cannot open directory '/srv/app': Permission denied\n")
			return errors.New("command terminated with exit code 2")
		case exec.command[0] == "ls":
			_, _ = io.WriteString(streams.Stdout, "etc/\n")
		case exec.command[0] == "stat":
			_, _ = io.WriteString(streams.Stdout, "directory|4096|1700000000|/etc\n")
		}
		return nil
	})

	listing, err := fixture.operations.ListContainerDirectory(podDirectoryRequest(""))
	if err != nil {
		t.Fatalf("ListContainerDirectory: %v", err)
	}
	want := ContainerDirectoryListing{
		Path:             "/",
		Entries:          []filetransfer.Entry{{Name: "etc", Kind: filetransfer.KindDirectory, ModifiedUnix: 1700000000, HasDetails: true}},
		DetailsAvailable: true,
	}
	if !reflect.DeepEqual(*listing, want) {
		t.Fatalf("listing =\n %+v\nwant\n %+v", *listing, want)
	}
}

// When the root cannot be listed either, the container's own explanation of
// that is the answer. A folder that was asked for by path never falls back:
// its failure is what the user needs to see.
func TestListContainerDirectoryFallsBackOnlyForTheWorkingDirectory(t *testing.T) {
	fixture := newFileTransferFixture(t, func(_ context.Context, exec containerExec, streams remotecommand.StreamOptions) error {
		if exec.command[0] == "pwd" {
			_, _ = io.WriteString(streams.Stdout, "/srv/app\n")
			return nil
		}
		_, _ = io.WriteString(streams.Stderr, "ls: cannot open directory '"+exec.command[len(exec.command)-1]+"': Permission denied\n")
		return errors.New("command terminated with exit code 2")
	})

	_, err := fixture.operations.ListContainerDirectory(podDirectoryRequest(""))
	if err == nil || !strings.Contains(err.Error(), "cannot open directory '/'") {
		t.Fatalf("error = %v, want the root's own failure", err)
	}
	if status := errorstatus.Classify(err); !status.Expected {
		t.Fatalf("status = %+v, want an expected outcome", status)
	}

	_, err = fixture.operations.ListContainerDirectory(podDirectoryRequest("/srv/app"))
	if err == nil || !strings.Contains(err.Error(), "cannot open directory '/srv/app'") {
		t.Fatalf("error = %v, want the requested folder's own failure", err)
	}
	wantExecs := []containerExec{
		{container: "main", command: []string{"pwd"}},
		{container: "main", command: []string{"ls", "-1Ap", "/srv/app"}},
		{container: "main", command: []string{"ls", "-1Ap", "/"}},
		{container: "main", command: []string{"ls", "-1Ap", "/srv/app"}},
	}
	if got := fixture.ranCommands(); !reflect.DeepEqual(got, wantExecs) {
		t.Fatalf("commands = %+v, want %+v", got, wantExecs)
	}
}

// Mounted ConfigMaps and Secrets are folders of links. Each link is reported
// with what it points to, so the browser knows it can be copied; a broken one
// stays unresolved.
func TestListContainerDirectoryResolvesWhatLinksPointTo(t *testing.T) {
	fixture := newFileTransferFixture(t, func(_ context.Context, exec containerExec, streams remotecommand.StreamOptions) error {
		switch {
		case exec.command[0] == "ls":
			_, _ = io.WriteString(streams.Stdout, "app.yaml\nbroken\nnotes.txt\n")
		case exec.command[0] == "stat" && exec.command[1] == "-L":
			_, _ = io.WriteString(streams.Stdout, "regular file|2048|200|/etc/config/app.yaml\n")
			_, _ = io.WriteString(streams.Stderr, "stat: cannot statx '/etc/config/broken': No such file or directory\n")
			return errors.New("command terminated with exit code 1")
		case exec.command[0] == "stat":
			_, _ = io.WriteString(streams.Stdout, "symbolic link|15|100|/etc/config/app.yaml\n"+
				"symbolic link|4|100|/etc/config/broken\nregular file|7|100|/etc/config/notes.txt\n")
		}
		return nil
	})

	listing, err := fixture.operations.ListContainerDirectory(podDirectoryRequest("/etc/config"))
	if err != nil {
		t.Fatalf("ListContainerDirectory: %v", err)
	}
	want := []filetransfer.Entry{
		{Name: "app.yaml", Kind: filetransfer.KindSymlink, LinkTo: filetransfer.KindFile, Size: 2048, ModifiedUnix: 200, HasDetails: true},
		{Name: "broken", Kind: filetransfer.KindSymlink, Size: 4, ModifiedUnix: 100, HasDetails: true},
		{Name: "notes.txt", Kind: filetransfer.KindFile, Size: 7, ModifiedUnix: 100, HasDetails: true},
	}
	if !reflect.DeepEqual(listing.Entries, want) {
		t.Fatalf("entries =\n %+v\nwant\n %+v", listing.Entries, want)
	}
	// Only the links are followed, in one more command.
	wantExecs := []containerExec{
		{container: "main", command: []string{"ls", "-1Ap", "/etc/config"}},
		{container: "main", command: []string{"stat", "-c", filetransfer.StatFormat, "/etc/config/app.yaml", "/etc/config/broken", "/etc/config/notes.txt"}},
		{container: "main", command: []string{"stat", "-L", "-c", filetransfer.StatFormat, "/etc/config/app.yaml", "/etc/config/broken"}},
	}
	if got := fixture.ranCommands(); !reflect.DeepEqual(got, wantExecs) {
		t.Fatalf("commands = %+v, want %+v", got, wantExecs)
	}
}

// When the links cannot be asked about at all (the exec was cut off, not a
// link that would not follow), the listing fails rather than calling every
// link broken.
func TestListContainerDirectoryFailsWhenTheLinksCannotBeAskedAbout(t *testing.T) {
	fixture := newFileTransferFixture(t, func(_ context.Context, exec containerExec, streams remotecommand.StreamOptions) error {
		switch {
		case exec.command[0] == "ls":
			_, _ = io.WriteString(streams.Stdout, "app.yaml\n")
		case exec.command[0] == "stat" && exec.command[1] == "-L":
			return errors.New("error reading from error stream: connection reset by peer")
		case exec.command[0] == "stat":
			_, _ = io.WriteString(streams.Stdout, "symbolic link|15|100|/etc/config/app.yaml\n")
		}
		return nil
	})

	_, err := fixture.operations.ListContainerDirectory(podDirectoryRequest("/etc/config"))
	if err == nil || !strings.Contains(err.Error(), "connection reset") {
		t.Fatalf("error = %v, want the exec failure", err)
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

	// With no path the working directory is asked for first; that needs exec too.
	for _, path := range []string{"/", ""} {
		_, err := fixture.operations.ListContainerDirectory(podDirectoryRequest(path))
		if err == nil {
			t.Fatalf("path %q: expected an exec permission denial", path)
		}
		if status := errorstatus.Classify(err); status.Reason != errorstatus.ReasonForbidden {
			t.Fatalf("path %q: status reason = %q, want Forbidden", path, status.Reason)
		}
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
		"relative path":         podDirectoryRequest("var/log"),
		"no container":          {Target: shellPodTarget("default", "pod-1"), Path: "/"},
		"no container, no path": {Target: shellPodTarget("default", "pod-1")},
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

	answer, err := fixture.operations.StartFileTransfer(downloadRequest("/var/log", localDir, "heap.hprof"))
	if err != nil {
		t.Fatalf("StartFileTransfer: %v", err)
	}
	transfer := answer.Transfer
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

func TestDownloadKeepsAnExistingFileUnlessItsNameWasAgreed(t *testing.T) {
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

	answer, err := fixture.operations.StartFileTransfer(downloadRequest("/var/log", localDir, "heap.hprof"))
	if err != nil || answer.Transfer != nil || !reflect.DeepEqual(answer.Existing, []string{"heap.hprof"}) {
		t.Fatalf("answer = %+v, %v; want no copy and the existing name to agree on", answer, err)
	}
	if ran := fixture.ranCommands(); len(ran) != 0 {
		t.Fatalf("commands ran for a download that did not start: %+v", ran)
	}
	if operations := fixture.operations.ListRuntimeOperations(); len(operations) != 0 {
		t.Fatalf("a download that did not start left runtime operations: %+v", operations)
	}
	if got, _ := os.ReadFile(existing); string(got) != "old" {
		t.Fatalf("existing file changed to %q", got)
	}

	request := downloadRequest("/var/log", localDir, "heap.hprof")
	request.Replace = []string{"heap.hprof"}
	if _, err := fixture.operations.StartFileTransfer(request); err != nil {
		t.Fatalf("StartFileTransfer with the name agreed: %v", err)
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

	answer, err := fixture.operations.StartFileTransfer(downloadRequest("/data", localDir, "big.bin"))
	if err != nil {
		t.Fatalf("StartFileTransfer: %v", err)
	}
	transfer := answer.Transfer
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

// A copy's context is cancellable for as long as it runs. Once it has ended,
// however it ended, the context must be released, or each copy leaves its
// cancellation registered with the app's context until shutdown.
func TestAFinishedTransferReleasesItsContext(t *testing.T) {
	for name, tarFailure := range map[string]error{
		"completed": nil,
		"failed":    errors.New("command terminated with exit code 2"),
	} {
		t.Run(name, func(t *testing.T) {
			received := make(chan []byte, 1)
			streamContext := make(chan context.Context, 1)
			fixture := newFileTransferFixture(t, func(ctx context.Context, exec containerExec, streams remotecommand.StreamOptions) error {
				if exec.command[0] == "tar" {
					streamContext <- ctx
					if err := uploadContainer(received)(ctx, exec, streams); err != nil {
						return err
					}
					return tarFailure
				}
				return uploadContainer(received)(ctx, exec, streams)
			})
			localDir := t.TempDir()
			if err := os.WriteFile(filepath.Join(localDir, "a.yaml"), []byte("new"), 0o644); err != nil {
				t.Fatal(err)
			}

			if _, err := fixture.operations.StartFileTransfer(uploadRequest(localDir, "/etc/checkout", "a.yaml")); err != nil {
				t.Fatalf("StartFileTransfer: %v", err)
			}
			final := fixture.waitForFinal(t)
			if want := FileTransferStatus(name); final.Status != want {
				t.Fatalf("final event = %+v, want %s", final, want)
			}

			select {
			case <-(<-streamContext).Done():
			case <-time.After(2 * time.Second):
				t.Fatal("the copy ended but its context is still active")
			}
		})
	}
}

func TestStopClusterCancelsItsTransfersBeforeReturning(t *testing.T) {
	started := make(chan struct{})
	fixture := newFileTransferFixture(t, blockingDownload(started))
	localDir := t.TempDir()

	if _, err := fixture.operations.StartFileTransfer(downloadRequest("/data", localDir, "big.bin")); err != nil {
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

	if _, err := fixture.operations.StartFileTransfer(downloadRequest("/var/log", localDir, "app.log")); err != nil {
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

	if _, err := fixture.operations.StartFileTransfer(downloadRequest("/var/log", localDir, "gone.log")); err != nil {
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

// The archive comes from the container. Only the entries that were asked for
// may land in the destination, even with overwrite on.
// An archive can stop part-way: the command ends without finishing it, or its
// stream breaks. Either way nothing of it is kept, and a broken stream is
// reported as the container explained it.
func TestDownloadOfAnArchiveThatStopsPartWayLeavesNothing(t *testing.T) {
	archive := tarOf(t, map[string]string{"./a.log": strings.Repeat("a", 4096), "./b.log": strings.Repeat("b", 4096)})
	half := archive[:len(archive)/2]
	cases := map[string]struct {
		end         error
		wantMessage string
	}{
		"the command ends early": {},
		"the stream breaks":      {end: errors.New("command terminated with exit code 2"), wantMessage: "Unexpected EOF in archive"},
	}
	for name, tc := range cases {
		fixture := newFileTransferFixture(t, func(_ context.Context, _ containerExec, streams remotecommand.StreamOptions) error {
			if _, err := streams.Stdout.Write(half); err != nil {
				return err
			}
			if tc.end != nil {
				_, _ = io.WriteString(streams.Stderr, "tar: Unexpected EOF in archive\n")
			}
			return tc.end
		})
		localDir := t.TempDir()

		if _, err := fixture.operations.StartFileTransfer(downloadRequest("/var/log", localDir, "a.log", "b.log")); err != nil {
			t.Fatalf("%s: StartFileTransfer: %v", name, err)
		}
		final := fixture.waitForFinal(t)

		if final.Status != FileTransferStatusFailed || final.ErrorDetails == nil || !final.ErrorDetails.Expected {
			t.Fatalf("%s: final event = %+v (details %+v), want failed as an outcome, not an application error", name, final, final.ErrorDetails)
		}
		if !strings.Contains(final.ErrorDetails.Message, tc.wantMessage) {
			t.Fatalf("%s: error message = %q, want it to hold %q", name, final.ErrorDetails.Message, tc.wantMessage)
		}
		if names := listDir(t, localDir); len(names) != 0 {
			t.Fatalf("%s: local directory = %v, want nothing kept", name, names)
		}
	}
}

func TestDownloadRefusesAnArchiveWithOtherTopLevelEntries(t *testing.T) {
	archive := tarOf(t, map[string]string{"./app.log": "ok", "./heap.hprof": "ok", "./.zshrc": "planted"})
	fixture := newFileTransferFixture(t, func(_ context.Context, _ containerExec, streams remotecommand.StreamOptions) error {
		_, err := streams.Stdout.Write(archive)
		return err
	})
	localDir := t.TempDir()
	request := downloadRequest("/var/log", localDir, "app.log", "heap.hprof")
	request.Replace = []string{"app.log", "heap.hprof"}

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

func TestDownloadCopiesSeveralEntriesInOneTransfer(t *testing.T) {
	fixture := newFileTransferFixture(t, func(_ context.Context, _ containerExec, streams remotecommand.StreamOptions) error {
		_, err := streams.Stdout.Write(tarOf(t, map[string]string{
			"./app.log": "log", "./conf/app.yaml": "yaml!", "./heap.hprof": "heap-bytes",
		}))
		return err
	})
	localDir := t.TempDir()

	answer, err := fixture.operations.StartFileTransfer(downloadRequest("/var/log", localDir, "app.log", "conf", "heap.hprof"))
	if err != nil {
		t.Fatalf("StartFileTransfer: %v", err)
	}
	transfer := answer.Transfer
	final := fixture.waitForFinal(t)
	if final.ID != transfer.ID || final.Status != FileTransferStatusCompleted || final.BytesCopied != 18 {
		t.Fatalf("final event = %+v, want one completed transfer of 18 bytes", final)
	}
	for path, want := range map[string]string{"app.log": "log", "conf/app.yaml": "yaml!", "heap.hprof": "heap-bytes"} {
		if got, err := os.ReadFile(filepath.Join(localDir, filepath.FromSlash(path))); err != nil || string(got) != want {
			t.Errorf("%s = %q, %v; want %q", path, got, err, want)
		}
	}
	// Nothing but the three entries is left: the staging folder is gone.
	if names := listDir(t, localDir); !reflect.DeepEqual(names, []string{"app.log", "conf", "heap.hprof"}) {
		t.Fatalf("local directory = %v, want only the three entries", names)
	}
	wantExec := []containerExec{{container: "main", command: []string{"tar", "cf", "-", "-C", "/var/log", "./app.log", "./conf", "./heap.hprof"}}}
	if got := fixture.ranCommands(); !reflect.DeepEqual(got, wantExec) {
		t.Fatalf("commands = %+v, want %+v", got, wantExec)
	}
}

// One clash anywhere in the selection refuses the whole copy before anything
// runs, so the entries ahead of it are not written either.
// Agreeing to replace one name is not agreeing to replace another: every
// existing name that was not agreed is named, and nothing is copied.
func TestDownloadDoesNotStartWhileAnExistingNameIsNotAgreed(t *testing.T) {
	fixture := newFileTransferFixture(t, archiveOfRequestedNames(t))
	localDir := t.TempDir()
	for _, name := range []string{"agreed.log", "heap.hprof", "trace.out"} {
		if err := os.WriteFile(filepath.Join(localDir, name), []byte("old"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	request := downloadRequest("/var/log", localDir, "agreed.log", "app.log", "heap.hprof", "trace.out")
	request.Replace = []string{"agreed.log"}

	answer, err := fixture.operations.StartFileTransfer(request)

	if err != nil || answer.Transfer != nil || !reflect.DeepEqual(answer.Existing, []string{"heap.hprof", "trace.out"}) {
		t.Fatalf("answer = %+v, %v; want no copy and both names that were not agreed", answer, err)
	}
	if ran := fixture.ranCommands(); len(ran) != 0 {
		t.Fatalf("commands ran for a download that did not start: %+v", ran)
	}
	for _, name := range []string{"agreed.log", "heap.hprof", "trace.out"} {
		if got, _ := os.ReadFile(filepath.Join(localDir, name)); string(got) != "old" {
			t.Fatalf("%s = %q, want it untouched", name, got)
		}
	}
}

// A name that was not agreed can turn up while the copy runs. It is kept, and
// so is the file the copy had been allowed to replace.
func TestDownloadKeepsAnUnagreedFileThatAppearsWhileItRuns(t *testing.T) {
	localDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(localDir, "a.txt"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	archive := tarOf(t, map[string]string{"./a.txt": "new", "./b.txt": "new"})
	fixture := newFileTransferFixture(t, func(_ context.Context, _ containerExec, streams remotecommand.StreamOptions) error {
		if err := os.WriteFile(filepath.Join(localDir, "b.txt"), []byte("theirs"), 0o644); err != nil {
			return err
		}
		_, err := streams.Stdout.Write(archive)
		return err
	})
	request := downloadRequest("/var/log", localDir, "a.txt", "b.txt")
	request.Replace = []string{"a.txt"}

	if _, err := fixture.operations.StartFileTransfer(request); err != nil {
		t.Fatalf("StartFileTransfer: %v", err)
	}
	final := fixture.waitForFinal(t)

	if final.Status != FileTransferStatusFailed || final.ErrorDetails == nil || final.ErrorDetails.Reason != errorstatus.ReasonConflict {
		t.Fatalf("final event = %+v (details %+v), want failed with a Conflict", final, final.ErrorDetails)
	}
	for name, want := range map[string]string{"a.txt": "old", "b.txt": "theirs"} {
		if got, _ := os.ReadFile(filepath.Join(localDir, name)); string(got) != want {
			t.Fatalf("%s = %q, want %q", name, got, want)
		}
	}
	if names := listDir(t, localDir); !reflect.DeepEqual(names, []string{"a.txt", "b.txt"}) {
		t.Fatalf("local directory = %v, want only the two files", names)
	}
}

// A download that cannot finish must not cost the user a file it was allowed
// to replace. Two archive entries under one name is how a container folder
// holding report.txt and REPORT.txt arrives on a disk that ignores case.
func TestDownloadThatCannotLandLeavesTheFileItWouldHaveReplaced(t *testing.T) {
	archive := tarOf(t, map[string]string{"./report.txt": "new"},
		tar.Header{Name: "./report.txt", Typeflag: tar.TypeReg, Mode: 0o644})
	fixture := newFileTransferFixture(t, func(_ context.Context, _ containerExec, streams remotecommand.StreamOptions) error {
		_, err := streams.Stdout.Write(archive)
		return err
	})
	localDir := t.TempDir()
	existing := filepath.Join(localDir, "report.txt")
	if err := os.WriteFile(existing, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	request := downloadRequest("/var/log", localDir, "report.txt")
	request.Replace = []string{"report.txt"}

	if _, err := fixture.operations.StartFileTransfer(request); err != nil {
		t.Fatalf("StartFileTransfer: %v", err)
	}
	final := fixture.waitForFinal(t)

	// The clash is this computer's outcome, not an application failure.
	if final.Status != FileTransferStatusFailed || final.ErrorDetails == nil || final.ErrorDetails.Reason != errorstatus.ReasonConflict {
		t.Fatalf("final event = %+v (details %+v), want failed with a Conflict", final, final.ErrorDetails)
	}
	if got, _ := os.ReadFile(existing); string(got) != "old" {
		t.Fatalf("existing file = %q, want it kept", got)
	}
	if names := listDir(t, localDir); !reflect.DeepEqual(names, []string{"report.txt"}) {
		t.Fatalf("local directory = %v, want only the existing file", names)
	}
}

// The reviewer's case, on a disk where it happens: names that differ only by
// case, both agreed, where one of them already exists.
func TestDownloadOfNamesThatDifferOnlyByCaseKeepsTheExistingFile(t *testing.T) {
	localDir := t.TempDir()
	existing := filepath.Join(localDir, "report.txt")
	if err := os.WriteFile(existing, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(localDir, "REPORT.txt")); err != nil {
		t.Skip("this disk tells names apart by case")
	}
	fixture := newFileTransferFixture(t, archiveOfRequestedNames(t))
	request := downloadRequest("/var/log", localDir, "report.txt", "REPORT.txt")
	request.Replace = []string{"report.txt", "REPORT.txt"}

	if _, err := fixture.operations.StartFileTransfer(request); err != nil {
		t.Fatalf("StartFileTransfer: %v", err)
	}
	if final := fixture.waitForFinal(t); final.Status != FileTransferStatusFailed {
		t.Fatalf("final event = %+v, want failed", final)
	}
	if got, _ := os.ReadFile(existing); string(got) != "old" {
		t.Fatalf("existing file = %q, want it kept", got)
	}
	if names := listDir(t, localDir); !reflect.DeepEqual(names, []string{"report.txt"}) {
		t.Fatalf("local directory = %v, want only the existing file", names)
	}
}

// linkContainer stands in for a container folder holding links. Its first
// archive of a link is the link itself, as tar reports one; `stat -L` answers
// with followed, and a command that follows a link gets the content of what it
// points to.
type linkContainer struct {
	// first is what `tar cf` of the selection returns.
	first []byte
	// followed is the `stat -L` output; empty means stat could follow nothing.
	followed string
	// targets maps the last argument of a following tar command to its archive.
	targets map[string][]byte
	// stat, when set, answers `stat -L` instead of followed.
	stat func(ctx context.Context) error
}

func (c linkContainer) handler() containerExecHandler {
	return func(ctx context.Context, exec containerExec, streams remotecommand.StreamOptions) error {
		last := exec.command[len(exec.command)-1]
		switch {
		case exec.command[0] == "stat" && c.stat != nil:
			return c.stat(ctx)
		case exec.command[0] == "stat":
			if c.followed == "" {
				_, _ = io.WriteString(streams.Stderr, "stat: cannot statx '"+last+"': No such file or directory\n")
				return errors.New("command terminated with exit code 1")
			}
			_, _ = io.WriteString(streams.Stdout, c.followed)
			return nil
		case exec.command[1] == "chf" || strings.HasSuffix(last, "/."):
			_, err := streams.Stdout.Write(c.targets[last])
			return err
		}
		_, err := streams.Stdout.Write(c.first)
		return err
	}
}

// A selected link is copied as the file it points to, under the link's name:
// this is how the files of a mounted ConfigMap or Secret are reached.
func TestDownloadOfASelectedLinkCopiesTheFileItPointsTo(t *testing.T) {
	container := linkContainer{
		first: tarOf(t, map[string]string{"./notes.txt": "notes"},
			tar.Header{Name: "./app.yaml", Typeflag: tar.TypeSymlink, Linkname: "..data/app.yaml"}),
		followed: "regular file|6|200|/etc/config/app.yaml\n",
		targets:  map[string][]byte{"./app.yaml": tarOf(t, map[string]string{"./app.yaml": "key: 1"})},
	}
	fixture := newFileTransferFixture(t, container.handler())
	localDir := t.TempDir()

	if _, err := fixture.operations.StartFileTransfer(downloadRequest("/etc/config", localDir, "app.yaml", "notes.txt")); err != nil {
		t.Fatalf("StartFileTransfer: %v", err)
	}
	final := fixture.waitForFinal(t)
	if final.Status != FileTransferStatusCompleted || final.Skipped != 0 || final.BytesCopied != 11 {
		t.Fatalf("final event = %+v, want completed, 11 bytes, nothing skipped", final)
	}
	for name, want := range map[string]string{"app.yaml": "key: 1", "notes.txt": "notes"} {
		info, err := os.Lstat(filepath.Join(localDir, name))
		if err != nil || !info.Mode().IsRegular() {
			t.Fatalf("%s = %v, %v; want a regular file", name, info, err)
		}
		if got, _ := os.ReadFile(filepath.Join(localDir, name)); string(got) != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if names := listDir(t, localDir); !reflect.DeepEqual(names, []string{"app.yaml", "notes.txt"}) {
		t.Fatalf("local directory = %v, want only the two files", names)
	}
	// The link is asked about and followed by name; nothing else is.
	wantExecs := []containerExec{
		{container: "main", command: []string{"tar", "cf", "-", "-C", "/etc/config", "./app.yaml", "./notes.txt"}},
		{container: "main", command: []string{"stat", "-L", "-c", filetransfer.StatFormat, "/etc/config/app.yaml"}},
		{container: "main", command: []string{"tar", "chf", "-", "-C", "/etc/config", "./app.yaml"}},
	}
	if got := fixture.ranCommands(); !reflect.DeepEqual(got, wantExecs) {
		t.Fatalf("commands = %+v, want %+v", got, wantExecs)
	}
}

// A selected link to a folder copies that folder. The links inside it are
// left out like those inside any copied folder.
func TestDownloadOfASelectedLinkCopiesTheFolderItPointsTo(t *testing.T) {
	container := linkContainer{
		first:    tarOf(t, nil, tar.Header{Name: "./current", Typeflag: tar.TypeSymlink, Linkname: "releases/42"}),
		followed: "directory|4096|200|/srv/current\n",
		targets: map[string][]byte{"./current/.": tarOf(t, map[string]string{"./current/./server.jar": "jar-bytes"},
			tar.Header{Name: "./current/./", Typeflag: tar.TypeDir, Mode: 0o755},
			tar.Header{Name: "./current/./latest.log", Typeflag: tar.TypeSymlink, Linkname: "/var/log/app.log"})},
	}
	fixture := newFileTransferFixture(t, container.handler())
	localDir := t.TempDir()

	if _, err := fixture.operations.StartFileTransfer(downloadRequest("/srv", localDir, "current")); err != nil {
		t.Fatalf("StartFileTransfer: %v", err)
	}
	final := fixture.waitForFinal(t)
	if final.Status != FileTransferStatusCompleted || final.Skipped != 1 {
		t.Fatalf("final event = %+v, want completed with only the inner link skipped", final)
	}
	if got, err := os.ReadFile(filepath.Join(localDir, "current", "server.jar")); err != nil || string(got) != "jar-bytes" {
		t.Fatalf("current/server.jar = %q, %v", got, err)
	}
	if names := listDir(t, filepath.Join(localDir, "current")); !reflect.DeepEqual(names, []string{"server.jar"}) {
		t.Fatalf("current = %v, want only server.jar", names)
	}
	wantExecs := []containerExec{
		{container: "main", command: []string{"tar", "cf", "-", "-C", "/srv", "./current"}},
		{container: "main", command: []string{"stat", "-L", "-c", filetransfer.StatFormat, "/srv/current"}},
		{container: "main", command: []string{"tar", "cf", "-", "-C", "/srv", "./current/."}},
	}
	if got := fixture.ranCommands(); !reflect.DeepEqual(got, wantExecs) {
		t.Fatalf("commands = %+v, want %+v", got, wantExecs)
	}
}

// A link that points at nothing has nothing to copy. It is left out and
// counted, and the rest of the selection lands.
func TestDownloadLeavesOutALinkThatCannotBeFollowed(t *testing.T) {
	container := linkContainer{first: tarOf(t, map[string]string{"./app.log": "log"},
		tar.Header{Name: "./current", Typeflag: tar.TypeSymlink, Linkname: "gone.log"})}
	fixture := newFileTransferFixture(t, container.handler())
	localDir := t.TempDir()

	if _, err := fixture.operations.StartFileTransfer(downloadRequest("/var/log", localDir, "app.log", "current")); err != nil {
		t.Fatalf("StartFileTransfer: %v", err)
	}
	if final := fixture.waitForFinal(t); final.Status != FileTransferStatusCompleted || final.Skipped != 1 {
		t.Fatalf("final event = %+v, want completed with one entry skipped", final)
	}
	if names := listDir(t, localDir); !reflect.DeepEqual(names, []string{"app.log"}) {
		t.Fatalf("local directory = %v, want only app.log", names)
	}
	// Nothing is followed blindly: no further tar command runs.
	if ran := fixture.ranCommands(); len(ran) != 2 || ran[1].command[0] != "stat" {
		t.Fatalf("commands = %+v, want the archive and one stat", ran)
	}
}

// A selection of nothing but links that cannot be followed: nothing lands and
// the copy says so.
func TestDownloadOfOnlyBrokenLinksFailsAndLeavesNothing(t *testing.T) {
	container := linkContainer{first: tarOf(t, map[string]string{},
		tar.Header{Name: "./current", Typeflag: tar.TypeSymlink, Linkname: "gone.log"},
		tar.Header{Name: "./latest", Typeflag: tar.TypeSymlink, Linkname: "gone.log"})}
	fixture := newFileTransferFixture(t, container.handler())
	localDir := t.TempDir()

	if _, err := fixture.operations.StartFileTransfer(downloadRequest("/var/log", localDir, "current", "latest")); err != nil {
		t.Fatalf("StartFileTransfer: %v", err)
	}
	final := fixture.waitForFinal(t)
	if final.Status != FileTransferStatusFailed || final.Skipped != 2 {
		t.Fatalf("final event = %+v, want failed with two entries skipped", final)
	}
	if names := listDir(t, localDir); len(names) != 0 {
		t.Fatalf("local directory = %v, want it left empty", names)
	}
}

// Asking what the links point to is part of the copy. If that exec is cut off
// (a dropped connection here), the copy has failed: reporting it complete with
// the links quietly missing would be wrong, and nothing may be left behind.
func TestDownloadFailsWhenTheLinksCannotBeAskedAbout(t *testing.T) {
	container := linkContainer{
		first: tarOf(t, map[string]string{"./notes.txt": "notes"},
			tar.Header{Name: "./app.yaml", Typeflag: tar.TypeSymlink, Linkname: "..data/app.yaml"}),
		stat: func(context.Context) error {
			return errors.New("error reading from error stream: connection reset by peer")
		},
	}
	fixture := newFileTransferFixture(t, container.handler())
	localDir := t.TempDir()

	if _, err := fixture.operations.StartFileTransfer(downloadRequest("/etc/config", localDir, "app.yaml", "notes.txt")); err != nil {
		t.Fatalf("StartFileTransfer: %v", err)
	}
	if final := fixture.waitForFinal(t); final.Status != FileTransferStatusFailed {
		t.Fatalf("final event = %+v, want failed", final)
	}
	if names := listDir(t, localDir); len(names) != 0 {
		t.Fatalf("local directory = %v, want nothing left behind", names)
	}
}

// A cancel that arrives while the links are being asked about cancels the
// copy like one at any other moment.
func TestCancelWhileFollowingLinksLeavesNothing(t *testing.T) {
	asking := make(chan struct{})
	container := linkContainer{
		first: tarOf(t, map[string]string{"./notes.txt": "notes"},
			tar.Header{Name: "./app.yaml", Typeflag: tar.TypeSymlink, Linkname: "..data/app.yaml"}),
		stat: func(ctx context.Context) error {
			close(asking)
			<-ctx.Done()
			return ctx.Err()
		},
	}
	fixture := newFileTransferFixture(t, container.handler())
	localDir := t.TempDir()

	answer, err := fixture.operations.StartFileTransfer(downloadRequest("/etc/config", localDir, "app.yaml", "notes.txt"))
	if err != nil {
		t.Fatalf("StartFileTransfer: %v", err)
	}
	transfer := answer.Transfer
	<-asking
	if err := fixture.operations.CancelFileTransfer(transfer.ID); err != nil {
		t.Fatalf("CancelFileTransfer: %v", err)
	}
	if final := fixture.waitForFinal(t); final.Status != FileTransferStatusCanceled {
		t.Fatalf("final event = %+v, want canceled", final)
	}
	if names := listDir(t, localDir); len(names) != 0 {
		t.Fatalf("local directory = %v after cancel, want it empty", names)
	}
}

// The archives come from the container. A link it adds that was not asked for
// is never followed, and a following command that returns some other name
// fails the copy like any archive that does.
func TestDownloadFollowsOnlyTheLinksThatWereAskedFor(t *testing.T) {
	uninvited := linkContainer{first: tarOf(t, map[string]string{"./app.log": "log"},
		tar.Header{Name: "./planted", Typeflag: tar.TypeSymlink, Linkname: "/etc/shadow"})}
	fixture := newFileTransferFixture(t, uninvited.handler())
	localDir := t.TempDir()
	if _, err := fixture.operations.StartFileTransfer(downloadRequest("/var/log", localDir, "app.log")); err != nil {
		t.Fatalf("StartFileTransfer: %v", err)
	}
	if final := fixture.waitForFinal(t); final.Status != FileTransferStatusCompleted {
		t.Fatalf("final event = %+v, want completed", final)
	}
	if ran := fixture.ranCommands(); len(ran) != 1 {
		t.Fatalf("commands = %+v, want only the archive that was asked for", ran)
	}

	swapped := linkContainer{
		first:    tarOf(t, nil, tar.Header{Name: "./app.yaml", Typeflag: tar.TypeSymlink, Linkname: "..data/app.yaml"}),
		followed: "regular file|6|200|/etc/config/app.yaml\n",
		targets:  map[string][]byte{"./app.yaml": tarOf(t, map[string]string{"./app.yaml": "key: 1", "./.zshrc": "planted"})},
	}
	fixture = newFileTransferFixture(t, swapped.handler())
	localDir = t.TempDir()
	request := downloadRequest("/etc/config", localDir, "app.yaml")
	request.Replace = []string{"app.yaml"}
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

// A link that is still a link when it is fetched again (it changed, or the
// container misreports it) is one entry left out, not two.
func TestDownloadCountsALinkThatWouldNotFollowOnce(t *testing.T) {
	link := tar.Header{Name: "./current", Typeflag: tar.TypeSymlink, Linkname: "app.log"}
	container := linkContainer{
		first:    tarOf(t, map[string]string{"./app.log": "log"}, link),
		followed: "regular file|3|200|/var/log/current\n",
		targets:  map[string][]byte{"./current": tarOf(t, nil, link)},
	}
	fixture := newFileTransferFixture(t, container.handler())
	localDir := t.TempDir()

	if _, err := fixture.operations.StartFileTransfer(downloadRequest("/var/log", localDir, "app.log", "current")); err != nil {
		t.Fatalf("StartFileTransfer: %v", err)
	}
	if final := fixture.waitForFinal(t); final.Status != FileTransferStatusCompleted || final.Skipped != 1 {
		t.Fatalf("final event = %+v, want completed with one entry skipped", final)
	}
}

// longSelection is one name more than a single tar command takes.
func longSelection() []string {
	names := make([]string, config.FileTransferDownloadBatch+1)
	for i := range names {
		names[i] = fmt.Sprintf("part-%04d", i)
	}
	return names
}

// Exec passes the command in the request, so a selection too long for one
// command is archived by several, into one transfer that lands together.
func TestDownloadOfALongSelectionRunsSeveralCommandsAsOneTransfer(t *testing.T) {
	fixture := newFileTransferFixture(t, archiveOfRequestedNames(t))
	localDir := t.TempDir()
	names := longSelection()

	if _, err := fixture.operations.StartFileTransfer(downloadRequest("/data", localDir, names...)); err != nil {
		t.Fatalf("StartFileTransfer: %v", err)
	}
	if final := fixture.waitForFinal(t); final.Status != FileTransferStatusCompleted {
		t.Fatalf("final event = %+v, want completed", final)
	}
	if got := listDir(t, localDir); !reflect.DeepEqual(got, names) {
		t.Fatalf("local directory holds %d entries, want the %d selected", len(got), len(names))
	}
	ran := fixture.ranCommands()
	if len(ran) != 2 || len(ran[0].command) != 5+config.FileTransferDownloadBatch || !reflect.DeepEqual(ran[1].command[5:], []string{"./" + names[len(names)-1]}) {
		t.Fatalf("ran %d commands, want the first %d names then the last one", len(ran), config.FileTransferDownloadBatch)
	}
}

// A later command failing must not leave the earlier commands' entries behind.
func TestDownloadOfALongSelectionLeavesNothingWhenALaterCommandFails(t *testing.T) {
	answer := archiveOfRequestedNames(t)
	fixture := newFileTransferFixture(t, func(ctx context.Context, exec containerExec, streams remotecommand.StreamOptions) error {
		if len(exec.command) == 6 {
			_, _ = io.WriteString(streams.Stderr, "tar: ./part-0500: Cannot stat: No such file or directory\n")
			return errors.New("command terminated with exit code 2")
		}
		return answer(ctx, exec, streams)
	})
	localDir := t.TempDir()

	if _, err := fixture.operations.StartFileTransfer(downloadRequest("/data", localDir, longSelection()...)); err != nil {
		t.Fatalf("StartFileTransfer: %v", err)
	}
	if final := fixture.waitForFinal(t); final.Status != FileTransferStatusFailed {
		t.Fatalf("final event = %+v, want failed", final)
	}
	if names := listDir(t, localDir); len(names) != 0 {
		t.Fatalf("local directory holds %d entries after a failed copy, want none", len(names))
	}
}

// archivedFiles reads an uploaded archive into its regular files by name.
func archivedFiles(t *testing.T, archive []byte) map[string]string {
	t.Helper()
	files := map[string]string{}
	reader := tar.NewReader(bytes.NewReader(archive))
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return files
		}
		if err != nil {
			t.Fatalf("reading uploaded archive: %v", err)
		}
		if header.Typeflag == tar.TypeReg {
			body, _ := io.ReadAll(reader)
			files[header.Name] = string(body)
		}
	}
}

// uploadContainer stands in for a container that receives an upload. It
// answers the check for names the destination already has as `ls -d` does,
// printing each path among existing and failing for the rest, makes and
// removes folders without complaint, and hands the archive its tar reads to
// received.
func uploadContainer(received chan<- []byte, existing ...string) containerExecHandler {
	return func(_ context.Context, exec containerExec, streams remotecommand.StreamOptions) error {
		switch exec.command[0] {
		case "ls":
		case "mkdir", "rmdir":
			return nil
		default:
			data, err := io.ReadAll(streams.Stdin)
			received <- data
			return err
		}
		asked := exec.command[2:]
		found := 0
		for _, path := range asked {
			if slices.Contains(existing, path) {
				fmt.Fprintln(streams.Stdout, path)
				found++
			}
		}
		if found < len(asked) {
			return errors.New("command terminated with exit code 2")
		}
		return nil
	}
}

func TestUploadStreamsTheLocalFileIntoTheContainer(t *testing.T) {
	received := make(chan []byte, 1)
	fixture := newFileTransferFixture(t, uploadContainer(received))
	localDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(localDir, "feature-flags.json"), []byte(`{"a":true}`), 0o644); err != nil {
		t.Fatal(err)
	}

	request := uploadRequest(localDir, "/etc/checkout/", "feature-flags.json")
	request.Container = "sidecar"
	answer, err := fixture.operations.StartFileTransfer(request)
	if err != nil {
		t.Fatalf("StartFileTransfer: %v", err)
	}
	transfer := answer.Transfer
	if transfer.TotalBytes != 10 {
		t.Fatalf("TotalBytes = %d, want the file's 10 bytes", transfer.TotalBytes)
	}
	final := fixture.waitForFinal(t)
	if final.Status != FileTransferStatusCompleted || final.BytesCopied != 10 || final.TotalBytes != 10 {
		t.Fatalf("final event = %+v, want completed 10 of 10 bytes", final)
	}

	// Nothing was agreed to be replaced: the destination is asked first, and
	// tar keeps any file that is there all the same (-k).
	wantExec := []containerExec{
		{container: "sidecar", command: []string{"ls", "-d", "/etc/checkout/feature-flags.json"}},
		{container: "sidecar", command: []string{"tar", "-xmkf", "-", "-C", "/etc/checkout"}},
	}
	if got := fixture.ranCommands(); !reflect.DeepEqual(got, wantExec) {
		t.Fatalf("commands = %+v, want %+v", got, wantExec)
	}
	if got, want := archivedFiles(t, <-received), map[string]string{"feature-flags.json": `{"a":true}`}; !reflect.DeepEqual(got, want) {
		t.Fatalf("uploaded files = %q, want %q", got, want)
	}
}

// The listing the user agreed on can be out of date or cut short, so the
// backend asks the container itself before it writes anything, and answers
// with every name that is there.
func TestUploadDoesNotStartWhileAnExistingNameIsNotAgreed(t *testing.T) {
	received := make(chan []byte, 1)
	fixture := newFileTransferFixture(t, uploadContainer(received, "/etc/checkout/b.yaml", "/etc/checkout/c.yaml"))
	localDir := t.TempDir()
	for _, name := range []string{"a.yaml", "b.yaml", "c.yaml"} {
		if err := os.WriteFile(filepath.Join(localDir, name), []byte("new"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	answer, err := fixture.operations.StartFileTransfer(uploadRequest(localDir, "/etc/checkout", "a.yaml", "b.yaml", "c.yaml"))

	if err != nil || answer.Transfer != nil || !reflect.DeepEqual(answer.Existing, []string{"b.yaml", "c.yaml"}) {
		t.Fatalf("answer = %+v, %v; want no copy and both existing names", answer, err)
	}
	wantExec := []containerExec{{container: "main", command: []string{"ls", "-d", "/etc/checkout/a.yaml", "/etc/checkout/b.yaml", "/etc/checkout/c.yaml"}}}
	if got := fixture.ranCommands(); !reflect.DeepEqual(got, wantExec) {
		t.Fatalf("commands = %+v, want only the check: %+v", got, wantExec)
	}
	if operations := fixture.operations.ListRuntimeOperations(); len(operations) != 0 {
		t.Fatalf("an upload that did not start left runtime operations: %+v", operations)
	}
}

// BusyBox `ls` prints `?` for characters it will not show, so its answer for
// such a name cannot be read. The name is then asked about on its own, where
// the exit status answers; otherwise it could never be copied over.
func TestUploadAsksAboutANameLsCannotPrintOnItsOwn(t *testing.T) {
	received := make(chan []byte, 1)
	fixture := newFileTransferFixture(t, func(ctx context.Context, exec containerExec, streams remotecommand.StreamOptions) error {
		if exec.command[0] != "ls" {
			return uploadContainer(received)(ctx, exec, streams)
		}
		asked := exec.command[2:]
		there := slices.Contains(asked, "/etc/checkout/日本語.txt")
		if there {
			fmt.Fprintln(streams.Stdout, "/etc/checkout/???.txt")
		}
		if !there || len(asked) > 1 {
			return errors.New("command terminated with exit code 1")
		}
		return nil
	})
	localDir := t.TempDir()
	for _, name := range []string{"a.yaml", "日本語.txt"} {
		if err := os.WriteFile(filepath.Join(localDir, name), []byte("new"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	answer, err := fixture.operations.StartFileTransfer(uploadRequest(localDir, "/etc/checkout", "a.yaml", "日本語.txt"))

	if err != nil || answer.Transfer != nil || !reflect.DeepEqual(answer.Existing, []string{"日本語.txt"}) {
		t.Fatalf("answer = %+v, %v; want no copy and the name ls could not print", answer, err)
	}
	wantExec := []containerExec{
		{container: "main", command: []string{"ls", "-d", "/etc/checkout/a.yaml", "/etc/checkout/日本語.txt"}},
		{container: "main", command: []string{"ls", "-d", "/etc/checkout/a.yaml"}},
		{container: "main", command: []string{"ls", "-d", "/etc/checkout/日本語.txt"}},
	}
	if got := fixture.ranCommands(); !reflect.DeepEqual(got, wantExec) {
		t.Fatalf("commands = %+v, want %+v", got, wantExec)
	}
}

// Agreeing to replace one name is not agreeing to replace the rest. The rest
// are asked about and sent first, to a tar that keeps whatever is there (-k);
// only the agreed names go to a tar that replaces.
func TestUploadReplacesOnlyTheNamesThatWereAgreed(t *testing.T) {
	received := make(chan []byte, 2)
	fixture := newFileTransferFixture(t, uploadContainer(received, "/etc/checkout/a.yaml"))
	localDir := t.TempDir()
	for name, body := range map[string]string{"a.yaml": "agreed", "b.yaml": "fresh!"} {
		if err := os.WriteFile(filepath.Join(localDir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	request := uploadRequest(localDir, "/etc/checkout", "a.yaml", "b.yaml")
	request.Replace = []string{"a.yaml"}

	started, err := fixture.operations.StartFileTransfer(request)
	if err != nil || started.Transfer == nil || started.Transfer.TotalBytes != 12 {
		t.Fatalf("StartFileTransfer = %+v, %v; want a copy of 12 bytes", started, err)
	}
	if final := fixture.waitForFinal(t); final.Status != FileTransferStatusCompleted || final.BytesCopied != 12 {
		t.Fatalf("final event = %+v, want completed with 12 bytes", final)
	}

	wantExec := []containerExec{
		{container: "main", command: []string{"ls", "-d", "/etc/checkout/b.yaml"}},
		{container: "main", command: []string{"tar", "-xmkf", "-", "-C", "/etc/checkout"}},
		{container: "main", command: []string{"tar", "-xmf", "-", "-C", "/etc/checkout"}},
	}
	if got := fixture.ranCommands(); !reflect.DeepEqual(got, wantExec) {
		t.Fatalf("commands = %+v, want %+v", got, wantExec)
	}
	if got, want := archivedFiles(t, <-received), map[string]string{"b.yaml": "fresh!"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("files sent to the tar that keeps = %q, want %q", got, want)
	}
	if got, want := archivedFiles(t, <-received), map[string]string{"a.yaml": "agreed"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("files sent to the tar that replaces = %q, want %q", got, want)
	}
}

// When the tar that keeps old files refuses a name that appeared after the
// check, the copy stops there: nothing that was agreed is replaced either.
func TestUploadStopsBeforeReplacingWhenAnUnagreedNameAppeared(t *testing.T) {
	fixture := newFileTransferFixture(t, func(_ context.Context, exec containerExec, streams remotecommand.StreamOptions) error {
		switch {
		case exec.command[0] == "ls":
			return errors.New("command terminated with exit code 2")
		case exec.command[1] == "-xmkf":
			_, _ = io.Copy(io.Discard, streams.Stdin)
			fmt.Fprintln(streams.Stderr, "tar: b.yaml: Cannot open: File exists")
			return errors.New("command terminated with exit code 2")
		}
		t.Errorf("ran %v after the keeping tar failed", exec.command)
		return nil
	})
	localDir := t.TempDir()
	for _, name := range []string{"a.yaml", "b.yaml"} {
		if err := os.WriteFile(filepath.Join(localDir, name), []byte("new"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	request := uploadRequest(localDir, "/etc/checkout", "a.yaml", "b.yaml")
	request.Replace = []string{"a.yaml"}

	if _, err := fixture.operations.StartFileTransfer(request); err != nil {
		t.Fatalf("StartFileTransfer: %v", err)
	}
	final := fixture.waitForFinal(t)

	if final.Status != FileTransferStatusFailed || final.ErrorDetails == nil || !strings.Contains(final.ErrorDetails.Message, "File exists") {
		t.Fatalf("final event = %+v (details %+v), want failed with tar's explanation", final, final.ErrorDetails)
	}
}

func TestUploadOfOnlyAgreedNamesReplacesWithoutAsking(t *testing.T) {
	received := make(chan []byte, 1)
	fixture := newFileTransferFixture(t, uploadContainer(received, "/etc/checkout/a.yaml"))
	localDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(localDir, "a.yaml"), []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	request := uploadRequest(localDir, "/etc/checkout", "a.yaml")
	request.Replace = []string{"a.yaml"}

	if _, err := fixture.operations.StartFileTransfer(request); err != nil {
		t.Fatalf("StartFileTransfer: %v", err)
	}
	if final := fixture.waitForFinal(t); final.Status != FileTransferStatusCompleted {
		t.Fatalf("final event = %+v, want completed", final)
	}
	wantExec := []containerExec{{container: "main", command: []string{"tar", "-xmf", "-", "-C", "/etc/checkout"}}}
	if got := fixture.ranCommands(); !reflect.DeepEqual(got, wantExec) {
		t.Fatalf("commands = %+v, want %+v", got, wantExec)
	}
}

// A container without `ls` cannot be asked, and tar's -k still keeps what is
// there. A check that was cut off says nothing, so the upload does not start.
func TestUploadCheckWithoutLsStillUploadsAndACutOffCheckDoesNot(t *testing.T) {
	localDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(localDir, "a.yaml"), []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	received := make(chan []byte, 1)
	withoutLs := newFileTransferFixture(t, func(ctx context.Context, exec containerExec, streams remotecommand.StreamOptions) error {
		if exec.command[0] == "ls" {
			return errors.New(`OCI runtime exec failed: exec: "ls": executable file not found in $PATH: unknown`)
		}
		return uploadContainer(received)(ctx, exec, streams)
	})
	if _, err := withoutLs.operations.StartFileTransfer(uploadRequest(localDir, "/etc/checkout", "a.yaml")); err != nil {
		t.Fatalf("StartFileTransfer without ls: %v", err)
	}
	if final := withoutLs.waitForFinal(t); final.Status != FileTransferStatusCompleted {
		t.Fatalf("final event = %+v, want completed", final)
	}
	if ran := withoutLs.ranCommands(); len(ran) != 2 || !reflect.DeepEqual(ran[1].command, []string{"tar", "-xmkf", "-", "-C", "/etc/checkout"}) {
		t.Fatalf("commands = %+v, want the check and then tar keeping old files", ran)
	}

	cutOff := newFileTransferFixture(t, func(context.Context, containerExec, remotecommand.StreamOptions) error {
		return errors.New("connection lost")
	})
	if _, err := cutOff.operations.StartFileTransfer(uploadRequest(localDir, "/etc/checkout", "a.yaml")); err == nil {
		t.Fatal("upload started although the destination could not be asked")
	}
	if ran := cutOff.ranCommands(); len(ran) != 1 {
		t.Fatalf("commands = %+v, want only the check", ran)
	}
}

// A selected local link uploads the file it points to, under the link's name;
// a link to this computer's path would mean nothing inside the container.
func TestUploadOfASelectedLinkSendsTheFileItPointsTo(t *testing.T) {
	received := make(chan []byte, 1)
	fixture := newFileTransferFixture(t, uploadContainer(received))
	localDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(localDir, "flags-v2.json"), []byte(`{"a":true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("flags-v2.json", filepath.Join(localDir, "flags.json")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	answer, err := fixture.operations.StartFileTransfer(uploadRequest(localDir, "/etc/checkout", "flags.json"))
	if err != nil {
		t.Fatalf("StartFileTransfer: %v", err)
	}
	transfer := answer.Transfer
	if transfer.TotalBytes != 10 {
		t.Fatalf("TotalBytes = %d, want the 10 bytes of the file the link points to", transfer.TotalBytes)
	}
	if final := fixture.waitForFinal(t); final.Status != FileTransferStatusCompleted || final.BytesCopied != 10 {
		t.Fatalf("final event = %+v, want completed with 10 bytes", final)
	}
	if got, want := archivedFiles(t, <-received), map[string]string{"flags.json": `{"a":true}`}; !reflect.DeepEqual(got, want) {
		t.Fatalf("uploaded files = %q, want %q", got, want)
	}
}

func TestUploadOfALinkThatPointsNowhereIsRefusedBeforeAnythingRuns(t *testing.T) {
	fixture := newFileTransferFixture(t, func(context.Context, containerExec, remotecommand.StreamOptions) error {
		return nil
	})
	localDir := t.TempDir()
	if err := os.Symlink("gone.json", filepath.Join(localDir, "flags.json")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	_, err := fixture.operations.StartFileTransfer(uploadRequest(localDir, "/etc/checkout", "flags.json"))
	if status := errorstatus.Classify(err); err == nil || !status.Expected {
		t.Fatalf("error = %v (%+v), want a routine refusal", err, status)
	}
	if ran := fixture.ranCommands(); len(ran) != 0 {
		t.Fatalf("commands ran for a refused upload: %+v", ran)
	}
}

func TestUploadStreamsSeveralEntriesAsOneArchive(t *testing.T) {
	received := make(chan []byte, 1)
	fixture := newFileTransferFixture(t, uploadContainer(received))
	localDir := t.TempDir()
	for path, body := range map[string]string{"a.txt": "alpha", "conf/b.yaml": "bravo!", "not-selected.txt": "private"} {
		full := filepath.Join(localDir, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	answer, err := fixture.operations.StartFileTransfer(uploadRequest(localDir, "/srv", "a.txt", "conf"))
	if err != nil {
		t.Fatalf("StartFileTransfer: %v", err)
	}
	transfer := answer.Transfer
	// The total is known up front: every selected entry's content, and no more.
	if transfer.TotalBytes != 11 {
		t.Fatalf("TotalBytes = %d, want the 11 bytes of the two selected entries", transfer.TotalBytes)
	}
	if final := fixture.waitForFinal(t); final.Status != FileTransferStatusCompleted || final.BytesCopied != 11 {
		t.Fatalf("final event = %+v, want completed with 11 bytes", final)
	}
	ran := fixture.ranCommands()
	tars := slices.DeleteFunc(slices.Clone(ran), func(exec containerExec) bool { return exec.command[0] != "tar" })
	if len(tars) != 1 {
		t.Fatalf("commands = %+v, want one tar for the whole selection", ran)
	}
	if got, want := archivedFiles(t, <-received), map[string]string{"a.txt": "alpha", "conf/b.yaml": "bravo!"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("uploaded files = %q, want %q", got, want)
	}
}

// uploadFolders writes one file into each named folder of a new local folder.
func uploadFolders(t *testing.T, names ...string) string {
	t.Helper()
	localDir := t.TempDir()
	for _, name := range names {
		if err := os.Mkdir(filepath.Join(localDir, name), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(localDir, name, "inside.txt"), []byte("new"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return localDir
}

func commandsOf(execs []containerExec) [][]string {
	commands := make([][]string, 0, len(execs))
	for _, exec := range execs {
		commands = append(commands, exec.command)
	}
	return commands
}

// tar adds to a folder that is already there even when told to keep what
// exists, so an upload makes each new folder itself first: that fails if the
// name was taken since the destination was asked.
func TestUploadMakesEachNewFolderItselfBeforeTarWritesIntoIt(t *testing.T) {
	received := make(chan []byte, 1)
	fixture := newFileTransferFixture(t, uploadContainer(received))
	localDir := uploadFolders(t, "conf")
	if err := os.WriteFile(filepath.Join(localDir, "a.txt"), []byte("alpha"), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := fixture.operations.StartFileTransfer(uploadRequest(localDir, "/srv", "a.txt", "conf")); err != nil {
		t.Fatalf("StartFileTransfer: %v", err)
	}
	if final := fixture.waitForFinal(t); final.Status != FileTransferStatusCompleted {
		t.Fatalf("final event = %+v, want completed", final)
	}

	want := [][]string{
		{"ls", "-d", "/srv/a.txt", "/srv/conf"},
		{"mkdir", "-m", "750", "/srv/conf"},
		{"tar", "-xmkf", "-", "-C", "/srv"},
	}
	if got := commandsOf(fixture.ranCommands()); !reflect.DeepEqual(got, want) {
		t.Fatalf("commands = %q, want %q", got, want)
	}
}

// A folder that appeared after the destination was asked was not agreed. The
// upload stops before tar writes anything, and gives back the folders it made.
func TestUploadRefusesAFolderThatCannotBeMadeAndGivesBackTheOnesItMade(t *testing.T) {
	cases := map[string]struct {
		mkdirFails error
		explained  string
	}{
		"its name was taken since the check": {
			mkdirFails: errors.New("command terminated with exit code 1"),
			explained:  "mkdir: cannot create directory '/srv/conf': File exists",
		},
		"the connection was lost": {mkdirFails: errors.New("stream closed")},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			fixture := newFileTransferFixture(t, func(_ context.Context, exec containerExec, streams remotecommand.StreamOptions) error {
				switch {
				case exec.command[0] == "ls":
					return errors.New("command terminated with exit code 2")
				case exec.command[0] == "mkdir" && exec.command[3] == "/srv/conf":
					fmt.Fprintln(streams.Stderr, tc.explained)
					return tc.mkdirFails
				case exec.command[0] == "tar":
					t.Errorf("ran %v although a folder could not be made", exec.command)
				}
				return nil
			})
			localDir := uploadFolders(t, "assets", "conf", "later")

			if _, err := fixture.operations.StartFileTransfer(uploadRequest(localDir, "/srv", "assets", "conf", "later")); err != nil {
				t.Fatalf("StartFileTransfer: %v", err)
			}
			final := fixture.waitForFinal(t)

			if final.Status != FileTransferStatusFailed || final.ErrorDetails == nil || !strings.Contains(final.ErrorDetails.Message, tc.explained) {
				t.Fatalf("final event = %+v (details %+v), want failed with the container's explanation", final, final.ErrorDetails)
			}
			want := [][]string{
				{"ls", "-d", "/srv/assets", "/srv/conf", "/srv/later"},
				{"mkdir", "-m", "750", "/srv/assets"},
				{"mkdir", "-m", "750", "/srv/conf"},
				{"rmdir", "/srv/assets"},
			}
			if got := commandsOf(fixture.ranCommands()); !reflect.DeepEqual(got, want) {
				t.Fatalf("commands = %q, want %q", got, want)
			}
		})
	}
}

// A folder the upload made is its own to remove. When the upload does not
// complete, whatever the reason, the folders it made are given back while they
// are still empty, so the container is not left with folders nobody asked for
// and the next try is not asked to replace them.
func TestUploadThatDoesNotCompleteGivesBackTheFoldersItMade(t *testing.T) {
	want := [][]string{
		{"ls", "-d", "/srv/assets", "/srv/conf"},
		{"mkdir", "-m", "750", "/srv/assets"},
		{"mkdir", "-m", "750", "/srv/conf"},
		{"tar", "-xmkf", "-", "-C", "/srv"},
		{"rmdir", "/srv/assets", "/srv/conf"},
	}
	t.Run("the container has no tar", func(t *testing.T) {
		fixture := newFileTransferFixture(t, func(_ context.Context, exec containerExec, _ remotecommand.StreamOptions) error {
			switch exec.command[0] {
			case "ls":
				return errors.New("command terminated with exit code 2")
			case "tar":
				return errors.New(`exec: "tar": executable file not found in $PATH`)
			}
			return nil
		})
		localDir := uploadFolders(t, "assets", "conf")

		if _, err := fixture.operations.StartFileTransfer(uploadRequest(localDir, "/srv", "assets", "conf")); err != nil {
			t.Fatalf("StartFileTransfer: %v", err)
		}
		if final := fixture.waitForFinal(t); final.Status != FileTransferStatusFailed || final.MissingTool != "tar" {
			t.Fatalf("final event = %+v, want failed for want of tar", final)
		}
		if got := commandsOf(fixture.ranCommands()); !reflect.DeepEqual(got, want) {
			t.Fatalf("commands = %q, want %q", got, want)
		}
	})
	t.Run("the copy is cancelled", func(t *testing.T) {
		extracting := make(chan struct{})
		released := make(chan error, 1)
		fixture := newFileTransferFixture(t, func(ctx context.Context, exec containerExec, _ remotecommand.StreamOptions) error {
			switch exec.command[0] {
			case "ls":
				return errors.New("command terminated with exit code 2")
			case "tar":
				close(extracting)
				<-ctx.Done()
				return ctx.Err()
			case "rmdir":
				// The copy's own context is cancelled by now; this must not be.
				released <- ctx.Err()
			}
			return nil
		})
		localDir := uploadFolders(t, "assets", "conf")

		answer, err := fixture.operations.StartFileTransfer(uploadRequest(localDir, "/srv", "assets", "conf"))
		if err != nil {
			t.Fatalf("StartFileTransfer: %v", err)
		}
		<-extracting
		if err := fixture.operations.CancelFileTransfer(answer.Transfer.ID); err != nil {
			t.Fatalf("CancelFileTransfer: %v", err)
		}
		if final := fixture.waitForFinal(t); final.Status != FileTransferStatusCanceled {
			t.Fatalf("final event = %+v, want canceled", final)
		}
		if got := commandsOf(fixture.ranCommands()); !reflect.DeepEqual(got, want) {
			t.Fatalf("commands = %q, want %q", got, want)
		}
		if err := <-released; err != nil {
			t.Fatalf("the folders were given back on a context that was already over: %v", err)
		}
	})
}

// A link the user selects is uploaded as the folder it points to, so its name
// is a new folder like any other.
func TestUploadOfASelectedLinkToAFolderMakesThatFolder(t *testing.T) {
	received := make(chan []byte, 1)
	fixture := newFileTransferFixture(t, uploadContainer(received))
	localDir := uploadFolders(t, "real")
	if err := os.Symlink("real", filepath.Join(localDir, "current")); err != nil {
		t.Fatal(err)
	}

	if _, err := fixture.operations.StartFileTransfer(uploadRequest(localDir, "/srv", "current")); err != nil {
		t.Fatalf("StartFileTransfer: %v", err)
	}
	if final := fixture.waitForFinal(t); final.Status != FileTransferStatusCompleted {
		t.Fatalf("final event = %+v, want completed", final)
	}

	want := [][]string{
		{"ls", "-d", "/srv/current"},
		{"mkdir", "-m", "750", "/srv/current"},
		{"tar", "-xmkf", "-", "-C", "/srv"},
	}
	if got := commandsOf(fixture.ranCommands()); !reflect.DeepEqual(got, want) {
		t.Fatalf("commands = %q, want %q", got, want)
	}
}

// A container without mkdir cannot be asked to take the name, as one without
// ls cannot be asked what it has. The upload still runs, keeping files.
func TestUploadIntoAContainerWithoutMkdirStillUploads(t *testing.T) {
	received := make(chan []byte, 1)
	stock := uploadContainer(received)
	fixture := newFileTransferFixture(t, func(ctx context.Context, exec containerExec, streams remotecommand.StreamOptions) error {
		if exec.command[0] == "mkdir" {
			return errors.New(`exec: "mkdir": executable file not found in $PATH`)
		}
		return stock(ctx, exec, streams)
	})
	localDir := uploadFolders(t, "assets", "conf")

	if _, err := fixture.operations.StartFileTransfer(uploadRequest(localDir, "/srv", "assets", "conf")); err != nil {
		t.Fatalf("StartFileTransfer: %v", err)
	}
	if final := fixture.waitForFinal(t); final.Status != FileTransferStatusCompleted {
		t.Fatalf("final event = %+v, want completed", final)
	}

	want := [][]string{
		{"ls", "-d", "/srv/assets", "/srv/conf"},
		{"mkdir", "-m", "750", "/srv/assets"},
		{"tar", "-xmkf", "-", "-C", "/srv"},
	}
	if got := commandsOf(fixture.ranCommands()); !reflect.DeepEqual(got, want) {
		t.Fatalf("commands = %q, want %q", got, want)
	}
}

// A folder the user agreed to replace is there already: nothing is made, and
// its tar is the one that replaces.
func TestUploadOfAnAgreedFolderMakesNoFolder(t *testing.T) {
	received := make(chan []byte, 1)
	fixture := newFileTransferFixture(t, uploadContainer(received, "/srv/conf"))
	localDir := uploadFolders(t, "conf")
	request := uploadRequest(localDir, "/srv", "conf")
	request.Replace = []string{"conf"}

	if _, err := fixture.operations.StartFileTransfer(request); err != nil {
		t.Fatalf("StartFileTransfer: %v", err)
	}
	if final := fixture.waitForFinal(t); final.Status != FileTransferStatusCompleted {
		t.Fatalf("final event = %+v, want completed", final)
	}

	want := [][]string{{"tar", "-xmf", "-", "-C", "/srv"}}
	if got := commandsOf(fixture.ranCommands()); !reflect.DeepEqual(got, want) {
		t.Fatalf("commands = %q, want %q", got, want)
	}
}

func TestStartFileTransferRejectsRequestsBeforeTouchingTheCluster(t *testing.T) {
	fixture := newFileTransferFixture(t, func(context.Context, containerExec, remotecommand.StreamOptions) error {
		return nil
	})
	localDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(localDir, "notes.md"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	cases := map[string]FileTransferRequest{
		"download to a missing folder": downloadRequest("/var/log", filepath.Join(localDir, "nope"), "app.log"),
		"relative local path":          downloadRequest("/var/log", "relative/dir", "app.log"),
		"relative container path":      downloadRequest("var/log", localDir, "app.log"),
		"unknown direction": {
			Target: shellPodTarget("default", "pod-1"), Container: "main",
			Direction: "sideways", RemotePath: "/tmp", LocalPath: localDir, Names: []string{"notes.md"},
		},
		"upload of a missing file":       uploadRequest(localDir, "/tmp", "missing.txt"),
		"upload with one entry missing":  uploadRequest(localDir, "/tmp", "notes.md", "missing.txt"),
		"download of nothing":            downloadRequest("/var/log", localDir),
		"upload of nothing":              uploadRequest(localDir, "/tmp"),
		"download from outside":          downloadRequest("/var/log", localDir, "../etc"),
		"download of a nested path":      downloadRequest("/var", localDir, "log/app.log"),
		"upload from outside the folder": uploadRequest(localDir, "/tmp", ".."),
		"upload of a nested path":        uploadRequest(filepath.Dir(localDir), "/tmp", filepath.Base(localDir)+"/notes.md"),
		"the same entry twice":           uploadRequest(localDir, "/tmp", "notes.md", "notes.md"),
	}
	for name, request := range cases {
		if _, err := fixture.operations.StartFileTransfer(request); err == nil {
			t.Errorf("%s: expected the request to be rejected", name)
		}
	}
	// Names that are not single entries of the folder are a malformed request,
	// not something the cluster or this computer's files decided.
	for _, name := range []string{"download of nothing", "download from outside", "upload of a nested path", "the same entry twice"} {
		_, err := fixture.operations.StartFileTransfer(cases[name])
		if status := errorstatus.Classify(err); status.Reason != errorstatus.ReasonBadRequest {
			t.Errorf("%s: status reason = %q, want BadRequest", name, status.Reason)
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

	_, err := fixture.operations.StartFileTransfer(downloadRequest("/var/log", t.TempDir(), "app.log"))
	if status := errorstatus.Classify(err); err == nil || status.Reason != errorstatus.ReasonForbidden || !status.UserAction {
		t.Fatalf("error = %v (status %+v), want a Forbidden user-action outcome", err, status)
	}

	// An upload asks the container what is there before it copies. That is a
	// command too, and it must not run for someone who may not run commands.
	localDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(localDir, "notes.md"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = fixture.operations.StartFileTransfer(uploadRequest(localDir, "/tmp", "notes.md"))
	if status := errorstatus.Classify(err); err == nil || status.Reason != errorstatus.ReasonForbidden {
		t.Fatalf("upload error = %v (status %+v), want Forbidden", err, status)
	}
	if ran := fixture.ranCommands(); len(ran) != 0 {
		t.Fatalf("commands ran despite the denial: %+v", ran)
	}
}
