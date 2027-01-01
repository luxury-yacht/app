package backend

import (
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"testing"
	"time"

	"github.com/luxury-yacht/app/backend/internal/config"
	"github.com/luxury-yacht/app/backend/internal/errorstatus"
	"github.com/luxury-yacht/app/backend/internal/preferenceschema"
	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/domain"
	"github.com/luxury-yacht/app/backend/refresh/snapshot"
	"github.com/luxury-yacht/app/backend/refresh/system"
	"github.com/stretchr/testify/require"
	cgofake "k8s.io/client-go/kubernetes/fake"
)

// gatedClusterRuntime builds clients without a cluster. A gated context waits
// for its release or for cancellation, as a slow API server would; a broken one
// fails until it is repaired. A real one asks the server its kubeconfig names. A
// login helper waits for its gate even after cancellation, as client-go's does.
type gatedClusterRuntime struct {
	workspaceClusterRuntime
	mu      sync.Mutex
	gates   map[string]chan struct{}
	broken  map[string]bool
	real    map[string]bool
	helper  map[string]bool
	started chan string
}

func (r *gatedClusterRuntime) buildClusterClientsWithContext(ctx context.Context, selection kubeconfigReading, meta ClusterMeta) (*clusterClients, error) {
	r.mu.Lock()
	gate, broken, real := r.gates[selection.Context], r.broken[selection.Context], r.real[selection.Context]
	if r.helper[selection.Context] {
		ctx = context.WithoutCancel(ctx)
	}
	r.mu.Unlock()
	r.started <- selection.Context
	if real {
		return r.workspaceClusterRuntime.buildClusterClientsWithContext(ctx, selection, meta)
	}
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if broken {
		return nil, errors.New("cluster client construction failed")
	}
	return &clusterClients{
		meta: meta, kubeconfigPath: selection.Path, kubeconfigContext: selection.Context,
		client: cgofake.NewClientset(),
	}, nil
}

func (r *gatedClusterRuntime) setGate(contextName string, gate chan struct{}) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.gates[contextName] = gate
}

func (r *gatedClusterRuntime) setBroken(contextName string, broken bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.broken[contextName] = broken
}

type kubeconfigRecoveryFixture struct {
	*workspaceCoordinatorTestFixture
	t       *testing.T
	dir     string
	runtime *gatedClusterRuntime
}

func TestAddingSearchPathKeepsTemporarilyUnreadableCluster(t *testing.T) {
	f := newKubeconfigRecoveryFixture(t, "broken")
	require.Nil(t, f.open("broken"))
	f.settle()
	require.NoError(t, os.WriteFile(f.path("broken"), []byte("invalid"), 0o600))
	require.NoError(t, f.Workspace.SetKubeconfigSearchPath(t.TempDir(), true))
	require.Equal(t, []string{f.tab("broken")}, f.Workspace.GetSelectedKubeconfigs())
}

func newKubeconfigRecoveryFixture(t *testing.T, contexts ...string) *kubeconfigRecoveryFixture {
	t.Helper()
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)
	running, quit := context.WithCancel(context.Background())
	setTestAppRuntimeReady(t, app.Lifecycle, running)
	app.ClusterRuntime.clusterLifecycle = newSessionLifecycle(app.ClusterRuntime.sessions, nil)
	original := newRefreshSubsystemWithServices
	newRefreshSubsystemWithServices = func(_ context.Context, cfg system.Config) (*system.Subsystem, error) {
		return &system.Subsystem{
			Manager: refresh.NewManager(nil, nil, nil, nil, nil),
			SnapshotService: stubSnapshotService{build: func(_ context.Context, domain, scope string) (*refresh.Snapshot, error) {
				return &refresh.Snapshot{Domain: domain, Scope: scope, Payload: snapshot.NamespaceSnapshot{
					WorkloadReadiness: snapshot.NamespaceWorkloadReady,
				}}, nil
			}},
			ClusterMeta:        snapshot.ClusterMeta{ClusterID: cfg.ClusterID, ClusterName: cfg.ClusterName},
			NamespacesDoorbell: &system.NamespacesDoorbellObserver{},
		}, nil
	}
	t.Cleanup(func() { newRefreshSubsystemWithServices = original })
	t.Cleanup(app.Refresh.teardownRefreshSubsystem)
	fixture := &kubeconfigRecoveryFixture{workspaceCoordinatorTestFixture: app, t: t, dir: t.TempDir()}
	for _, name := range contexts {
		fixture.write(name)
	}
	require.NoError(t, app.Workspace.SetKubeconfigSearchPaths([]string{fixture.dir}))
	fixture.runtime = &gatedClusterRuntime{
		workspaceClusterRuntime: app.Workspace.clusterRuntime,
		gates:                   map[string]chan struct{}{}, broken: map[string]bool{}, real: map[string]bool{}, helper: map[string]bool{},
		started: make(chan string, 64),
	}
	app.Workspace.clusterRuntime = fixture.runtime
	t.Cleanup(func() {
		quit()
		require.True(t, app.Workspace.waitForSelectionMutationIdle(5*time.Second), "no connection may outlive the app")
		require.Eventually(t, app.ClusterRuntime.clusterOps.idle, 5*time.Second, time.Millisecond, "no cluster work may outlive the app")
	})
	return fixture
}

// allowPausing gives the clusters what pausing one needs.
func (f *kubeconfigRecoveryFixture) allowPausing() {
	build := newRefreshSubsystemWithServices
	newRefreshSubsystemWithServices = func(ctx context.Context, cfg system.Config) (*system.Subsystem, error) {
		subsystem, err := build(ctx, cfg)
		subsystem.Registry = domain.New()
		return subsystem, err
	}
	f.t.Cleanup(func() { newRefreshSubsystemWithServices = build })
	f.Refresh.spillRoot = f.t.TempDir()
}

// keepLive sets how many background clusters stay live. Opening a cluster loads the
// settings, which would replace a limit set on the governor itself.
func (f *kubeconfigRecoveryFixture) keepLive(count int) {
	f.t.Helper()
	require.NoError(f.t, updatePreference(f.Preferences, preferenceschema.KeyLiveClusterLimit, count))
}

// Each kubeconfig file holds one context of the same name.
func (f *kubeconfigRecoveryFixture) path(name string) string { return filepath.Join(f.dir, name) }
func (f *kubeconfigRecoveryFixture) tab(name string) string  { return f.path(name) + ":" + name }
func (f *kubeconfigRecoveryFixture) write(name string) {
	writeMultiContextKubeconfig(f.t, f.path(name), []string{name})
}

// pointAt makes the kubeconfig name a server, which the clients then use.
func (f *kubeconfigRecoveryFixture) pointAt(name string, server *httptest.Server) {
	f.t.Helper()
	content, err := os.ReadFile(f.path(name))
	require.NoError(f.t, err)
	content = regexp.MustCompile(`server: \S+`).ReplaceAll(content, []byte("server: "+server.URL))
	require.NoError(f.t, os.WriteFile(f.path(name), content, 0o600))
	f.runtime.mu.Lock()
	defer f.runtime.mu.Unlock()
	f.runtime.real[name] = true
}

func (f *kubeconfigRecoveryFixture) clients(name string) *clusterClients {
	return f.ClusterRuntime.clusterClientsForID(clusterIDOf(f.tab(name)))
}

func (f *kubeconfigRecoveryFixture) open(names ...string) *errorstatus.Status {
	f.t.Helper()
	selections := make([]string, 0, len(names))
	for _, name := range names {
		selections = append(selections, f.tab(name))
	}
	return f.Workspace.ApplyClusterWorkspace(ClusterWorkspaceCommand{
		WindowID: "app-a", UpdateSelectedKubeconfigs: true, SelectedKubeconfigs: selections,
	}).Error
}

func (f *kubeconfigRecoveryFixture) settle() {
	f.t.Helper()
	require.True(f.t, f.Workspace.waitForSelectionMutationIdle(5*time.Second))
}

func (f *kubeconfigRecoveryFixture) state(name string) ClusterLifecycleState {
	return f.ClusterRuntime.clusterLifecycleState(clusterIDOf(f.tab(name)))
}

func (f *kubeconfigRecoveryFixture) requireConnected(name string) {
	f.t.Helper()
	require.Eventually(f.t, func() bool { return f.state(name) == ClusterStateReady }, 5*time.Second, 5*time.Millisecond,
		"%s must finish connecting", name)
	require.NotNil(f.t, f.ClusterRuntime.clusterClientsForID(clusterIDOf(f.tab(name))))
}

// A tab that is still connecting must connect whatever else happens meanwhile.
func TestConnectingClusterSurvivesOtherWork(t *testing.T) {
	for name, interrupt := range map[string]func(*kubeconfigRecoveryFixture){
		"another kubeconfig changes": func(f *kubeconfigRecoveryFixture) {
			f.write("other")
			f.edit("other")
		},
		"its own kubeconfig changes": func(f *kubeconfigRecoveryFixture) {
			f.edit("slow")
		},
		"another cluster's transport is rebuilt": func(f *kubeconfigRecoveryFixture) {
			f.Workspace.runClusterTransportRebuild(f.ClusterRuntime.seedTransportIntent("another-cluster"))
		},
		"the search paths are saved": func(f *kubeconfigRecoveryFixture) {
			require.NoError(f.t, f.Workspace.SetKubeconfigSearchPaths([]string{f.dir, f.t.TempDir()}))
		},
		"the search paths cannot be saved": func(f *kubeconfigRecoveryFixture) {
			require.Error(f.t, f.Workspace.SetKubeconfigSearchPaths(nil))
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newKubeconfigRecoveryFixture(t, "slow")
			gate := make(chan struct{})
			f.runtime.gates["slow"] = gate
			require.Nil(t, f.open("slow"))
			require.Equal(t, "slow", <-f.runtime.started)

			done := make(chan struct{})
			go func() { defer close(done); interrupt(f) }()
			time.Sleep(20 * time.Millisecond)
			close(gate)
			<-done
			f.settle()
			f.requireConnected("slow")
		})
	}
}

// New kubeconfig files are offered while a cluster is still connecting.
func TestNewKubeconfigIsListedDuringAConnection(t *testing.T) {
	f := newKubeconfigRecoveryFixture(t, "slow")
	gate := make(chan struct{})
	f.runtime.gates["slow"] = gate
	require.Nil(t, f.open("slow"))
	<-f.runtime.started
	f.write("added")
	done := make(chan struct{})
	go func() { defer close(done); f.Workspace.handleKubeconfigChange([]string{f.path("added")}) }()
	require.Eventually(t, func() bool { return f.ClusterRuntime.availableKubeconfigCount() == 2 }, 2*time.Second, 5*time.Millisecond)
	require.Equal(t, ClusterStateConnecting, f.state("slow"))
	close(gate)
	<-done
	f.requireConnected("slow")
}

// The events of every cluster arrive one after another.
func TestSlowConnectionHoldsUpNoClusterEvents(t *testing.T) {
	f := newKubeconfigRecoveryFixture(t, "slow", "open")
	require.Nil(t, f.open("open"))
	f.settle()
	gate := make(chan struct{})
	f.runtime.gates["slow"] = gate
	require.Nil(t, f.open("open", "slow"))
	require.Equal(t, "open", <-f.runtime.started)
	require.Equal(t, "slow", <-f.runtime.started)

	handled := make(chan struct{})
	go func() {
		defer close(handled)
		f.edit("open")
		f.Workspace.runClusterTransportRebuild(f.ClusterRuntime.seedTransportIntent("another-cluster"))
	}()
	select {
	case <-handled:
	case <-time.After(2 * time.Second):
		t.Error("a slow connection must not hold up the next event")
	}
	require.Equal(t, ClusterStateConnecting, f.state("slow"))
	close(gate)
	<-handled
	f.settle()
	f.requireConnected("slow")
	f.requireConnected("open")
}

// Opening or closing a tab cancels a slow connection, so it must not then wait
// for work that is queued behind that connection and would start it again.
func TestTabCommandsDoNotWaitForASlowConnection(t *testing.T) {
	for name, command := range map[string]func(*kubeconfigRecoveryFixture){
		"close the slow tab": func(f *kubeconfigRecoveryFixture) {
			require.NoError(f.t, f.Workspace.CloseClusterView("app-a", clusterIDOf(f.tab("slow"))))
		},
		"close another tab": func(f *kubeconfigRecoveryFixture) {
			require.NoError(f.t, f.Workspace.CloseClusterView("app-a", clusterIDOf(f.tab("open"))))
		},
		"open a tab": func(f *kubeconfigRecoveryFixture) { require.Nil(f.t, f.open("open", "slow", "added")) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newKubeconfigRecoveryFixture(t, "slow", "open", "added")
			require.Nil(t, f.open("open"))
			f.settle()
			require.Equal(t, "open", <-f.runtime.started)
			f.runtime.setGate("slow", make(chan struct{}))
			require.Nil(t, f.open("open", "slow"))
			require.Equal(t, "slow", <-f.runtime.started)
			f.edit("open")
			f.edit("slow", "open")

			done := make(chan struct{})
			go func() { defer close(done); command(f) }()
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Error("the command waited for the slow connection")
			}
		})
	}
}

// Saving settings cancels a connection at any stage, and it must then finish.
func TestConnectionCancelledDuringSetupFinishes(t *testing.T) {
	f := newKubeconfigRecoveryFixture(t, "slow")
	build, setup := newRefreshSubsystemWithServices, make(chan struct{}, 1)
	newRefreshSubsystemWithServices = func(ctx context.Context, cfg system.Config) (*system.Subsystem, error) {
		select {
		case setup <- struct{}{}:
			<-ctx.Done()
			return nil, ctx.Err()
		default:
			return build(ctx, cfg)
		}
	}
	require.Nil(t, f.open("slow"))
	require.Eventually(t, func() bool { return len(setup) == 1 }, 2*time.Second, time.Millisecond)
	require.NoError(t, f.Workspace.SetKubeconfigSearchPaths([]string{f.dir, t.TempDir()}))
	f.settle()
	require.NotNil(t, f.Refresh.getRefreshSubsystem(clusterIDOf(f.tab("slow"))), "a connected tab without data never fills")
}

func TestKubeconfigChangesWhileWaitingConnectOnce(t *testing.T) {
	f := newKubeconfigRecoveryFixture(t, "slow", "open", "failed")
	f.runtime.setBroken("failed", true)
	require.Nil(t, f.open("open", "failed"))
	f.settle()
	gate := make(chan struct{})
	f.runtime.setGate("slow", gate)
	require.Nil(t, f.open("open", "failed", "slow"))
	builds := map[string]int{}
	countBuilds := func() map[string]int {
		for len(f.runtime.started) > 0 {
			builds[<-f.runtime.started]++
		}
		return builds
	}
	require.Eventually(t, func() bool { return countBuilds()["failed"] == 2 && builds["slow"] == 1 }, 2*time.Second, time.Millisecond)

	for range 5 {
		f.edit("failed")
	}
	close(gate)
	f.settle()
	f.requireConnected("slow")
	require.Equal(t, 3, countBuilds()["failed"], "each attempt can run a login helper")

	clear(builds)
	f.edit("open")
	f.settle()
	require.Empty(t, countBuilds(), "an edit must not retry a tab that failed for another reason")
}

// Credentials that hang are often the reason to edit the file.
func TestEditedKubeconfigRestartsItsOwnConnection(t *testing.T) {
	f := newKubeconfigRecoveryFixture(t, "slow")
	f.runtime.setGate("slow", make(chan struct{}))
	require.Nil(t, f.open("slow"))
	<-f.runtime.started
	f.runtime.setGate("slow", nil)
	f.edit("slow")
	f.requireConnected("slow")
}

// A credential helper may write the kubeconfig each time a cluster connects.
func TestKubeconfigWrittenWhileConnectingStillConnects(t *testing.T) {
	f := newKubeconfigRecoveryFixture(t, "slow")
	gate := make(chan struct{})
	f.runtime.setGate("slow", gate)
	require.Nil(t, f.open("slow"))
	attempts := 0
	for quiet := false; !quiet && attempts < 10; {
		select {
		case <-f.runtime.started:
			attempts++
			f.edit("slow")
		case <-time.After(300 * time.Millisecond):
			quiet = true
		}
	}
	require.LessOrEqual(t, attempts, 2, "each write must not start the connection again")
	close(gate)
	f.settle()
	f.requireConnected("slow")
}

func TestSavingSettingsDoesNotRetryAFailedConnection(t *testing.T) {
	f := newKubeconfigRecoveryFixture(t, "failed")
	f.runtime.setBroken("failed", true)
	require.Nil(t, f.open("failed"))
	f.settle()
	<-f.runtime.started
	require.NoError(t, f.Workspace.SetKubeconfigSearchPaths([]string{f.dir, t.TempDir()}))
	f.settle()
	require.Empty(t, f.runtime.started)
	require.Equal(t, ClusterStateDisconnected, f.state("failed"))
}

func TestStartupConnectionSurvivesKubeconfigChange(t *testing.T) {
	f := newKubeconfigRecoveryFixture(t, "slow", "gone")
	gate := make(chan struct{})
	f.runtime.gates["slow"], f.runtime.gates["gone"] = gate, gate
	settings := defaultSettingsFile()
	settings.Kubeconfig.Selected = []string{f.tab("slow"), f.tab("gone")}
	settings.Kubeconfig.SearchPaths = []string{f.dir}
	require.NoError(t, f.Preferences.saveSettingsFile(settings))
	count, ctx, err := f.Workspace.initializeSelectedClustersAtStartup()
	require.NoError(t, err)
	require.Equal(t, 2, count)
	connected := make(chan struct{})
	go func() { defer close(connected); _ = f.Workspace.connectSelectedClustersAtStartup(ctx) }()
	<-f.runtime.started
	<-f.runtime.started

	require.NoError(t, os.Remove(f.path("gone")))
	changed := make(chan struct{})
	go func() { defer close(changed); f.Workspace.handleKubeconfigChange([]string{f.path("gone")}) }()
	require.Eventually(t, func() bool { return len(f.Workspace.GetSelectedKubeconfigs()) == 1 }, 2*time.Second, 5*time.Millisecond)
	close(gate)
	<-changed
	<-connected
	f.settle()
	f.requireConnected("slow")
	require.Equal(t, []string{f.tab("slow")}, f.Workspace.GetSelectedKubeconfigs())
	require.Empty(t, f.state("gone"), "a removed tab keeps no connection state")
}

func TestRepairedKubeconfigConnectsItsFailedTab(t *testing.T) {
	f := newKubeconfigRecoveryFixture(t, "repaired")
	f.runtime.setBroken("repaired", true)
	require.Nil(t, f.open("repaired"))
	f.settle()
	require.Equal(t, ClusterStateDisconnected, f.state("repaired"))

	f.runtime.setBroken("repaired", false)
	f.edit("repaired")
	f.requireConnected("repaired")
}

// Replacing a whole folder is reported as a change of the folder itself.
func TestReplacedKubeconfigFolderUpdatesItsOpenTabs(t *testing.T) {
	f := newKubeconfigRecoveryFixture(t, "kept", "gone")
	require.Nil(t, f.open("kept", "gone"))
	f.settle()
	before := f.ClusterRuntime.clusterClientsForID(clusterIDOf(f.tab("kept")))
	require.NotNil(t, before)

	require.NoError(t, os.Remove(f.path("gone")))
	f.replaceCredentials("kept")
	f.Workspace.handleKubeconfigChange([]string{f.dir})
	f.settle()
	require.Equal(t, []string{f.tab("kept")}, f.Workspace.GetSelectedKubeconfigs())
	require.NotSame(t, before, f.ClusterRuntime.clusterClientsForID(clusterIDOf(f.tab("kept"))),
		"an open tab must not keep the old credentials")
}

func TestTabWithoutKubeconfigDoesNotBlockOtherTabs(t *testing.T) {
	for name, spoil := range map[string]func(*kubeconfigRecoveryFixture){
		"unreadable": func(f *kubeconfigRecoveryFixture) {
			require.NoError(f.t, os.WriteFile(f.path("lost"), []byte("not: valid: ["), 0o600))
		},
		"missing": func(f *kubeconfigRecoveryFixture) { require.NoError(f.t, os.Remove(f.path("lost"))) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newKubeconfigRecoveryFixture(t, "lost", "b", "c")
			f.runtime.setBroken("lost", true)
			require.Nil(t, f.open("lost", "b"))
			f.settle()
			spoil(f)
			// The tab command can arrive before the watcher has handled the change.
			require.NoError(t, f.ClusterRuntime.discoverKubeconfigs())

			require.Nil(t, f.open("lost", "b", "c"))
			f.settle()
			f.requireConnected("c")
			require.Len(t, f.Workspace.catalogTargets(), 3, "one lost kubeconfig must not stop the catalog of every cluster")
			require.NoError(t, f.Workspace.CloseClusterView("app-a", clusterIDOf(f.tab("b"))))
			f.settle()
			require.Equal(t, []string{f.tab("lost"), f.tab("c")}, f.Workspace.GetSelectedKubeconfigs())
			require.NotNil(t, f.open("lost", "c", "never-existed"), "a tab that is not open yet still needs a kubeconfig")
		})
	}
}

func TestDeletedKubeconfigClosesATabThatNeverConnected(t *testing.T) {
	f := newKubeconfigRecoveryFixture(t, "dead", "failed", "b")
	f.runtime.setBroken("dead", true)
	f.runtime.setBroken("failed", true)
	require.Nil(t, f.open("dead", "failed", "b"))
	f.settle()
	require.NoError(t, os.Remove(f.path("dead")))
	f.Workspace.handleKubeconfigChange([]string{f.path("dead")})
	f.settle()
	require.Equal(t, []string{f.tab("failed"), f.tab("b")}, f.Workspace.GetSelectedKubeconfigs())
	require.Equal(t, []string{f.tab("failed"), f.tab("b")}, f.Workspace.GetClusterWorkspaceStateForWindow("app-a").SelectedKubeconfigs)
	f.requireConnected("b")
}

// Work queued behind a tab change must run once that change has finished.
func TestQueuedWorkRunsAfterATabChange(t *testing.T) {
	for name, tc := range map[string]struct {
		queue func(*kubeconfigRecoveryFixture)
		check func(*kubeconfigRecoveryFixture)
	}{
		"kubeconfig change": {
			queue: func(f *kubeconfigRecoveryFixture) {
				require.NoError(f.t, os.Remove(f.path("doomed")))
				f.Workspace.handleKubeconfigChange([]string{f.path("doomed")})
			},
			check: func(f *kubeconfigRecoveryFixture) {
				require.NotContains(f.t, f.Workspace.GetSelectedKubeconfigs(), f.tab("doomed"))
			},
		},
		"transport rebuild": {
			queue: func(f *kubeconfigRecoveryFixture) {
				f.Workspace.runClusterTransportRebuild(f.ClusterRuntime.seedTransportIntent("cluster-a"))
			},
			check: func(f *kubeconfigRecoveryFixture) {
				require.Zero(f.t, f.ClusterRuntime.transportSnapshot("cluster-a").pending,
					"a rebuild that never ran blocks every later rebuild of the cluster")
			},
		},
		"search paths": {
			queue: func(f *kubeconfigRecoveryFixture) {
				require.NoError(f.t, f.Workspace.SetKubeconfigSearchPaths([]string{f.dir, "/added/by/user"}))
			},
			check: func(f *kubeconfigRecoveryFixture) {
				paths, err := f.Preferences.KubeconfigSearchPaths()
				require.NoError(f.t, err)
				require.Contains(f.t, paths, "/added/by/user", "a save that reported success must be on disk")
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newKubeconfigRecoveryFixture(t, "doomed")
			f.runtime.setBroken("doomed", true)
			require.Nil(t, f.open("doomed"))
			f.settle()
			entered, release := make(chan struct{}), make(chan struct{})
			go func() {
				_ = f.Workspace.runOrderedSelectionMutation("tab-change", func(mutation *selectionMutation) error {
					close(entered)
					<-release
					f.Workspace.beginDeferredSelectionGeneration(mutation)
					return nil
				})
			}()
			<-entered
			queued := make(chan struct{})
			go func() { defer close(queued); tc.queue(f) }()
			time.Sleep(20 * time.Millisecond)
			close(release)
			<-queued
			f.settle()
			tc.check(f)
		})
	}
}

func TestPendingKubeconfigChangesKeepEveryPath(t *testing.T) {
	queue := newClusterRuntimeIntentQueue()
	for generation, paths := range [][]string{{"/k/a"}, {"/k/b", "/k/a"}, {"/k/c"}} {
		queue.Publish(ClusterRuntimeIntent{
			Kind: ClusterRuntimeIntentKubeconfigSourceChanged, Generation: uint64(generation + 1), Paths: paths,
		})
	}
	intents := queue.Drain()
	require.Len(t, intents, 1)
	require.Equal(t, uint64(3), intents[0].Generation)
	require.ElementsMatch(t, []string{"/k/a", "/k/b", "/k/c"}, intents[0].Paths)
}

// ~/.kube often appears after launch, and tools replace it wholesale.
func TestKubeconfigDirectoryCreatedAfterLaunchIsWatched(t *testing.T) {
	contextCount := func(app *workspaceCoordinatorTestFixture, want int) func() bool {
		return func() bool { return app.ClusterRuntime.availableKubeconfigCount() == want }
	}
	for name, replace := range map[string]func(t *testing.T, dir string){
		"created": func(*testing.T, string) {},
		"deleted and recreated": func(t *testing.T, dir string) {
			require.NoError(t, os.RemoveAll(dir))
			require.NoError(t, os.Mkdir(dir, 0o755))
		},
		"renamed and recreated": func(t *testing.T, dir string) {
			require.NoError(t, os.Rename(dir, dir+"-old"))
			require.NoError(t, os.Mkdir(dir, 0o755))
		},
	} {
		t.Run(name, func(t *testing.T) {
			setTestConfigEnv(t)
			app := newWorkspaceCoordinatorTestFixture(t)
			dir := filepath.Join(os.Getenv("HOME"), ".kube")
			require.NoError(t, app.ClusterRuntime.startKubeconfigWatcher())
			t.Cleanup(app.ClusterRuntime.stopKubeconfigWatcher)
			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			go app.ClusterRuntime.consumeIntents(ctx, app.Workspace.consumeClusterRuntimeIntent)

			require.NoError(t, os.Mkdir(dir, 0o755))
			writeMultiContextKubeconfig(t, filepath.Join(dir, "config"), []string{"first"})
			require.Eventually(t, contextCount(app, 1), 5*time.Second, 20*time.Millisecond)
			replace(t, dir)
			writeMultiContextKubeconfig(t, filepath.Join(dir, "config"), []string{"first", "second"})
			require.Eventually(t, contextCount(app, 2), 5*time.Second, 20*time.Millisecond, "the first edit must be seen")
			writeMultiContextKubeconfig(t, filepath.Join(dir, "config"), []string{"first", "second", "third"})
			require.Eventually(t, contextCount(app, 3), 5*time.Second, 20*time.Millisecond, "later edits must be seen")
		})
	}
}

// Waiting for another operation must not use up a queued one's time limit:
// expired work never runs, and a namespace-scope edit then never applies.
func TestQueuedClusterOperationGetsItsWholeTimeLimit(t *testing.T) {
	app := newClusterRuntimeTestFixture(t)
	busy, release := make(chan struct{}), make(chan struct{})
	go func() {
		_ = app.ClusterRuntime.runClusterOperation(context.Background(), "cluster-a", func(context.Context) error {
			close(busy)
			<-release
			return nil
		})
	}()
	<-busy
	const wait = 200 * time.Millisecond
	remaining := make(chan time.Duration, 1)
	started := time.Now()
	go func() {
		_ = app.ClusterRuntime.runQueuedClusterOperation(context.Background(), "cluster-a", func(ctx context.Context) error {
			deadline, _ := ctx.Deadline()
			remaining <- deadline.Sub(started)
			return nil
		})
	}()
	time.Sleep(wait)
	close(release)
	require.GreaterOrEqual(t, <-remaining, config.ClusterOperationTimeout+wait-20*time.Millisecond)
}

// restoreAtStartup makes the tabs the last launch's and returns what startup
// passes to its connection work, which runs outside the queue.
func (f *kubeconfigRecoveryFixture) restoreAtStartup(names ...string) context.Context {
	f.t.Helper()
	settings := defaultSettingsFile()
	for _, name := range names {
		settings.Kubeconfig.Selected = append(settings.Kubeconfig.Selected, f.tab(name))
	}
	settings.Kubeconfig.SearchPaths = []string{f.dir}
	require.NoError(f.t, f.Preferences.saveSettingsFile(settings))
	count, ctx, err := f.Workspace.initializeSelectedClustersAtStartup()
	require.NoError(f.t, err)
	require.Equal(f.t, len(names), count)
	return ctx
}

func TestTabRepairedDuringStartupConnects(t *testing.T) {
	f := newKubeconfigRecoveryFixture(t, "failed", "open", "slow")
	gate := make(chan struct{})
	f.runtime.setGate("slow", gate)
	f.runtime.setBroken("failed", true)
	ctx := f.restoreAtStartup("failed", "open", "slow")
	startup := make(chan struct{})
	go func() { defer close(startup); _ = f.Workspace.connectSelectedClustersAtStartup(ctx) }()
	require.Eventually(t, func() bool {
		return f.state("failed") == ClusterStateDisconnected && f.state("open") == ClusterStateReady
	}, 2*time.Second, time.Millisecond)

	// The slow tab connects while the queue still reconnects the open one, so
	// startup finishes right after the repaired tab was queued.
	build := newRefreshSubsystemWithServices
	reconnecting, finish := make(chan struct{}, 8), make(chan struct{})
	newRefreshSubsystemWithServices = func(ctx context.Context, cfg system.Config) (*system.Subsystem, error) {
		if cfg.ClusterID == clusterIDOf(f.tab("open")) {
			reconnecting <- struct{}{}
			<-finish
		}
		return build(ctx, cfg)
	}
	f.runtime.setBroken("failed", false)
	f.edit("failed", "open")
	<-reconnecting
	close(gate)
	f.requireConnected("slow")
	time.Sleep(20 * time.Millisecond) // Startup now waits for the queue.
	close(finish)
	<-startup
	f.settle()
	f.requireConnected("failed")
}

func TestRestoredTabConnectsAfterAnEarlyCommand(t *testing.T) {
	f := newKubeconfigRecoveryFixture(t, "restored")
	ctx := f.restoreAtStartup("restored")
	require.NoError(t, f.Workspace.SetKubeconfigSearchPaths([]string{f.dir, t.TempDir()}))
	_ = f.Workspace.connectSelectedClustersAtStartup(ctx)
	f.settle()
	f.requireConnected("restored")
}

// A command makes queued work obsolete just before it cancels it.
func TestObsoleteConnectionWorkIsContinued(t *testing.T) {
	f := newKubeconfigRecoveryFixture(t, "one")
	f.restoreAtStartup("one")
	require.NoError(t, f.Workspace.executeSelectionChangeWork(context.Background(), selectionChangeIntent{
		generation: f.Workspace.selectionGeneration.Load() - 1, normalizedSelections: f.Workspace.openSelections(),
	}, nil))
	f.settle()
	f.requireConnected("one")
}

func TestCommandsIssuedTogetherDoNotWaitForASlowConnection(t *testing.T) {
	for name, second := range map[string]func(*kubeconfigRecoveryFixture) error{
		"close another tab": func(f *kubeconfigRecoveryFixture) error {
			return f.Workspace.CloseClusterView("app-a", clusterIDOf(f.tab("b")))
		},
		"save the folders": func(f *kubeconfigRecoveryFixture) error {
			return f.Workspace.SetKubeconfigSearchPaths([]string{f.dir, f.t.TempDir()})
		},
		"release a window": func(f *kubeconfigRecoveryFixture) error {
			f.Workspace.ReleaseWorkspaceWindow("app-b")
			return nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newKubeconfigRecoveryFixture(t, "slow", "a", "b")
			require.Nil(t, f.open("a", "b"))
			f.settle()
			gate := make(chan struct{})
			f.runtime.setGate("slow", gate)
			require.Nil(t, f.open("a", "b", "slow"))
			require.Eventually(t, func() bool { return f.state("slow") == ClusterStateConnecting }, 2*time.Second, time.Millisecond)

			// Both commands wait behind another one, so neither cancels the other's connection.
			busy, release, holder := make(chan struct{}), make(chan struct{}), make(chan struct{})
			go func() {
				defer close(holder)
				_ = f.Workspace.runPreemptingSelectionMutation("holder", func(*selectionMutation) error {
					close(busy)
					<-release
					return nil
				})
			}()
			<-busy
			results := make(chan error, 2)
			requireWaiting := func(count int32) {
				require.Eventually(t, func() bool { return f.Workspace.selectionWaiting.Load() == count }, 2*time.Second, time.Millisecond)
			}
			requireWaiting(1) // The connection the holder cancelled.
			go func() { results <- f.Workspace.CloseClusterView("app-a", clusterIDOf(f.tab("a"))) }()
			requireWaiting(2)
			go func() { results <- second(f) }()
			requireWaiting(3)
			close(release)
			for range 2 {
				select {
				case err := <-results:
					require.NoError(t, err)
				case <-time.After(2 * time.Second):
					t.Fatal("a command waited for the slow connection")
				}
			}
			require.Eventually(t, func() bool {
				return f.ClusterRuntime.clusterClientsForID(clusterIDOf(f.tab("a"))) == nil
			}, 2*time.Second, time.Millisecond, "a closed tab keeps no connection")
			close(gate)
			<-holder
			f.settle()
			f.requireConnected("slow")
		})
	}
}

func TestEditingOneKubeconfigDoesNotHoldUpAnother(t *testing.T) {
	f := newKubeconfigRecoveryFixture(t, "first", "second")
	gate := make(chan struct{})
	defer close(gate)
	f.runtime.setGate("first", gate)
	f.runtime.setGate("second", gate)
	require.Nil(t, f.open("first", "second"))
	<-f.runtime.started
	<-f.runtime.started
	f.edit("first")
	<-f.runtime.started
	f.runtime.setGate("second", nil)
	f.edit("second")
	require.Eventually(t, func() bool {
		return f.ClusterRuntime.clusterClientsForID(clusterIDOf(f.tab("second"))) != nil
	}, 2*time.Second, time.Millisecond, "the corrected kubeconfig must be read at once")
}
