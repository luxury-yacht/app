package backend

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/luxury-yacht/app/backend/internal/errorstatus"
	"github.com/luxury-yacht/app/backend/refresh/system"
	"github.com/stretchr/testify/require"
	cgofake "k8s.io/client-go/kubernetes/fake"
)

// gateDataServices holds up or fails the data services of single clusters, as a
// cluster does that accepts connections but answers slowly or not at all.
type dataServiceGate struct {
	mu      sync.Mutex
	hold    map[string]chan struct{}
	fail    map[string]error
	started chan string
}

func (f *kubeconfigRecoveryFixture) gateDataServices() *dataServiceGate {
	f.t.Helper()
	gate := &dataServiceGate{hold: map[string]chan struct{}{}, fail: map[string]error{}, started: make(chan string, 64)}
	build := newRefreshSubsystemWithServices
	newRefreshSubsystemWithServices = func(ctx context.Context, cfg system.Config) (*system.Subsystem, error) {
		gate.mu.Lock()
		hold, fail := gate.hold[cfg.ClusterName], gate.fail[cfg.ClusterName]
		gate.mu.Unlock()
		gate.started <- cfg.ClusterName
		if hold != nil {
			select {
			case <-hold:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		if fail != nil {
			return nil, fail
		}
		return build(ctx, cfg)
	}
	f.t.Cleanup(func() { newRefreshSubsystemWithServices = build })
	return gate
}

func (g *dataServiceGate) setFailure(name string, err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.fail[name] = err
}

func (g *dataServiceGate) setHold(name string, hold chan struct{}) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.hold[name] = hold
}

// answeringServer is an API server that refuses every request until it answers.
type answeringServer struct {
	*httptest.Server
	answers atomic.Bool
}

func newAnsweringServer(t *testing.T, refusal int) *answeringServer {
	t.Helper()
	server := &answeringServer{}
	server.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case !server.answers.Load():
			w.WriteHeader(refusal)
			return
		case strings.HasSuffix(r.URL.Path, "/version"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"major":"1","minor":"34","gitVersion":"v1.34.0"}`)
		case strings.HasSuffix(r.URL.Path, "/selfsubjectaccessreviews"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"kind":"SelfSubjectAccessReview","apiVersion":"authorization.k8s.io/v1"}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

// reconnectAttempts returns one pass of the reconnect loop.
func (f *kubeconfigRecoveryFixture) reconnectAttempts() (attempt func()) {
	reconnector := newClusterReconnector(f.Refresh)
	return func() {
		reconnector.attempt(context.Background())
		reconnector.attempts.Wait()
	}
}

func (f *kubeconfigRecoveryFixture) requireServed(name string) {
	f.t.Helper()
	f.requireConnected(name)
	require.Equal(f.t, http.StatusOK, namespacePublicationResponse(f.Refresh, clusterIDOf(f.tab(name))).Code,
		"%s must serve its data", name)
}

// A cluster shows its data as soon as it has answered, whatever the others do.
func TestQuickClusterLoadsWhileAnotherIsSlow(t *testing.T) {
	for stage, slowDown := range map[string]func(*kubeconfigRecoveryFixture, chan struct{}){
		"connecting": func(f *kubeconfigRecoveryFixture, gate chan struct{}) { f.runtime.setGate("slow", gate) },
		"starting its data services": func(f *kubeconfigRecoveryFixture, gate chan struct{}) {
			f.gateDataServices().setHold("slow", gate)
		},
	} {
		for entry, connect := range map[string]func(*kubeconfigRecoveryFixture){
			"opened together": func(f *kubeconfigRecoveryFixture) { require.Nil(f.t, f.open("slow", "quick")) },
			"restored at startup": func(f *kubeconfigRecoveryFixture) {
				ctx, done := f.restoreAtStartup("slow", "quick"), make(chan struct{})
				go func() { defer close(done); _ = f.Workspace.connectSelectedClustersAtStartup(ctx) }()
				f.t.Cleanup(func() { <-done })
			},
			"opened beside a served cluster": func(f *kubeconfigRecoveryFixture) {
				require.Nil(f.t, f.open("served"))
				f.requireServed("served")
				require.Nil(f.t, f.open("served", "slow", "quick"))
			},
		} {
			t.Run(stage+"/"+entry, func(t *testing.T) {
				f := newKubeconfigRecoveryFixture(t, "slow", "quick", "served")
				gate := make(chan struct{})
				release := sync.OnceFunc(func() { close(gate) })
				slowDown(f, gate)
				connect(f)
				t.Cleanup(release)

				f.requireServed("quick")
				require.NotEqual(t, ClusterStateReady, f.state("slow"))
				release()
				f.requireServed("slow")
				f.settle()
				f.requireServed("quick")
			})
		}
	}
}

// A failure to start one cluster's data services belongs to that cluster.
func TestFailedDataServicesDoNotStopOtherClusters(t *testing.T) {
	f := newKubeconfigRecoveryFixture(t, "failed", "quick")
	f.gateDataServices().setFailure("failed", errors.New("the cluster did not answer"))
	require.Nil(t, f.open("failed", "quick"))
	f.settle()
	f.requireServed("quick")
	require.Equal(t, ClusterStateReconnecting, f.state("failed"), "a cluster without data is not connected")
}

// Closing a tab ends its connection at any stage: it must not come back.
func TestTabClosedWhileStartingItsDataServicesStaysClosed(t *testing.T) {
	f := newKubeconfigRecoveryFixture(t, "slow", "quick")
	services := f.gateDataServices()
	hold := make(chan struct{})
	services.setHold("slow", hold)
	require.Nil(t, f.open("quick", "slow"))
	f.requireServed("quick")
	require.Eventually(t, func() bool { return f.state("slow") == ClusterStateConnected }, 2*time.Second, time.Millisecond)

	require.NoError(t, f.Workspace.CloseClusterView("app-a", clusterIDOf(f.tab("slow"))))
	close(hold)
	f.settle()
	require.Nil(t, f.Refresh.getRefreshSubsystem(clusterIDOf(f.tab("slow"))))
	require.Nil(t, f.ClusterRuntime.clusterClientsForID(clusterIDOf(f.tab("slow"))))
	require.Empty(t, f.state("slow"))
	f.requireServed("quick")
}

// Opening the same tabs again retries the one that failed, with its data.
func TestReopenedSelectionServesAClusterThatFailedBefore(t *testing.T) {
	f := newKubeconfigRecoveryFixture(t, "failed", "quick")
	f.runtime.setBroken("failed", true)
	require.Nil(t, f.open("failed", "quick"))
	f.settle()
	require.Equal(t, ClusterStateDisconnected, f.state("failed"))
	f.runtime.setBroken("failed", false)
	require.NoError(t, f.Workspace.SetSelectedKubeconfigs([]string{f.tab("failed"), f.tab("quick")}))
	f.settle()
	f.requireServed("failed")
}

// A server that is switched off refuses every check of a real build. That must
// not look like a cluster that answered and gives no access.
func TestSwitchedOffClusterReconnects(t *testing.T) {
	f := newKubeconfigRecoveryFixture(t, "down")
	stub := newRefreshSubsystemWithServices
	newRefreshSubsystemWithServices = system.NewSubsystemWithServices
	t.Cleanup(func() { newRefreshSubsystemWithServices = stub })
	server := newAnsweringServer(t, 0)
	f.pointAt("down", server.Server)
	server.Close()
	require.Nil(t, f.open("down"))
	require.Eventually(t, func() bool { return f.state("down") == ClusterStateReconnecting }, 20*time.Second, 10*time.Millisecond)
	t.Cleanup(f.clients("down").authManager.Shutdown)
	require.Nil(t, f.Refresh.getRefreshSubsystem(clusterIDOf(f.tab("down"))))
	require.NotNil(t, f.Refresh.currentRefreshRuntimeContext(), "the reconnect loop must be running")
	for _, entry := range f.AppLogs.Logger().GetEntries() {
		require.NotEqual(t, "ERROR", entry.Level, entry.Message)
	}
}

// An unreachable cluster is not connected, whatever its credentials say. It
// connects by itself once it answers, to the server its kubeconfig names.
func TestUnreachableClusterConnectsOnceItAnswers(t *testing.T) {
	server := newAnsweringServer(t, http.StatusServiceUnavailable)
	f := newKubeconfigRecoveryFixture(t, "down", "quick")
	f.pointAt("down", server.Server)
	services := f.gateDataServices()
	services.setFailure("down", errorstatus.ClusterNotReady(errors.New("the cluster did not answer")))
	require.Nil(t, f.open("down", "quick"))
	f.settle()
	f.requireServed("quick")
	require.Equal(t, ClusterStateReconnecting, f.state("down"))

	down := clusterIDOf(f.tab("down"))
	moved := newAnsweringServer(t, http.StatusServiceUnavailable)
	attempt := f.reconnectAttempts()
	server.answers.Store(true)
	f.pointAt("down", moved.Server)
	// An attempt is skipped while the app's own one is still busy with the cluster.
	require.Eventually(t, func() bool {
		attempt()
		return f.clients("down").restConfig.Host == moved.URL
	}, 5*time.Second, time.Millisecond, "the next attempts must ask the server the kubeconfig names now")
	attempt()
	attempt()
	require.Equal(t, ClusterStateReconnecting, f.state("down"))
	requireClusterLogNames(t, f.AppLogs.Logger(), down, "Failed to rebuild", 1, "down")

	moved.answers.Store(true)
	services.setFailure("down", nil)
	attempt()
	f.requireServed("down")
	f.requireServed("quick")
}

// openExpired opens a cluster whose credentials the server rejects. The returned
// login makes them valid and asks the app to try again.
func (f *kubeconfigRecoveryFixture) openExpired(name string) (login func()) {
	f.t.Helper()
	server := newAnsweringServer(f.t, http.StatusUnauthorized)
	f.pointAt(name, server.Server)
	ctx, cancel := context.WithCancel(context.Background())
	f.t.Cleanup(cancel)
	go f.ClusterRuntime.consumeIntents(ctx, f.Workspace.consumeClusterRuntimeIntent)
	require.Nil(f.t, f.open(name))
	f.settle()
	require.NotNil(f.t, f.clients(name))
	f.t.Cleanup(f.clients(name).authManager.Shutdown)
	require.False(f.t, f.clients(name).authManager.IsValid())
	return func() {
		server.answers.Store(true)
		f.ClusterRuntime.RetryClusterAuth(clusterIDOf(f.tab(name)))
	}
}

// Logging in must be enough, also when no other cluster was open before.
func TestClusterLoadsAfterALogin(t *testing.T) {
	t.Run("after every tab was closed", func(t *testing.T) {
		f := newKubeconfigRecoveryFixture(t, "first", "expired")
		require.Nil(t, f.open("first"))
		f.requireServed("first")
		require.NoError(t, f.Workspace.CloseClusterView("app-a", clusterIDOf(f.tab("first"))))
		f.settle()
		login := f.openExpired("expired")
		login()
		f.requireServed("expired")
	})
	t.Run("when it stops answering right after", func(t *testing.T) {
		f := newKubeconfigRecoveryFixture(t, "expired")
		services := f.gateDataServices()
		services.setFailure("expired", errorstatus.ClusterNotReady(errors.New("the cluster did not answer")))
		login := f.openExpired("expired")
		login()
		require.Eventually(t, func() bool { return f.state("expired") == ClusterStateReconnecting }, 5*time.Second, 5*time.Millisecond)
		require.NotNil(t, f.Refresh.currentRefreshRuntimeContext(), "the reconnect loop must be running")
		services.setFailure("expired", nil)
		f.settle()
		f.reconnectAttempts()()
		f.requireServed("expired")
	})
}

// Only a login helps a cluster that rejected the credentials. Trying to connect
// meanwhile would run its credential helper and log a failure on every pass.
func TestReconnectWaitsForTheLogin(t *testing.T) {
	f := newKubeconfigRecoveryFixture(t, "down")
	server := newAnsweringServer(t, http.StatusUnauthorized)
	server.answers.Store(true)
	f.pointAt("down", server.Server)
	f.gateDataServices().setFailure("down", errorstatus.ClusterNotReady(errors.New("the cluster did not answer")))
	require.Nil(t, f.open("down"))
	f.settle()
	require.Equal(t, ClusterStateReconnecting, f.state("down"))
	t.Cleanup(f.clients("down").authManager.Shutdown)

	server.answers.Store(false)
	reportTestAuthFailure(f.clients("down").authManager, "token expired")
	f.settle()
	attempt := f.reconnectAttempts()
	attempt()
	attempt()
	requireClusterLogNames(t, f.AppLogs.Logger(), clusterIDOf(f.tab("down")), "Pre-flight check", 1, "down")
}

// The user edits the kubeconfig to name another server while the cluster still
// connects to the old one, which answers in the end.
func TestEditedKubeconfigWinsOverARunningConnection(t *testing.T) {
	for stage, connect := range map[string]func(*kubeconfigRecoveryFixture, *dataServiceGate) (wait func()){
		"opening": func(f *kubeconfigRecoveryFixture, _ *dataServiceGate) func() {
			require.Nil(f.t, f.open("moved"))
			return f.settle
		},
		"restoring at startup": func(f *kubeconfigRecoveryFixture, _ *dataServiceGate) func() {
			ctx, done := f.restoreAtStartup("moved"), make(chan struct{})
			go func() { defer close(done); _ = f.Workspace.connectSelectedClustersAtStartup(ctx) }()
			return func() { <-done }
		},
		"reconnecting": func(f *kubeconfigRecoveryFixture, services *dataServiceGate) func() {
			services.setFailure("moved", errorstatus.ClusterNotReady(errors.New("the cluster did not answer")))
			require.Nil(f.t, f.open("moved"))
			f.settle()
			require.Equal(f.t, ClusterStateReconnecting, f.state("moved"))
			<-services.started
			services.setFailure("moved", nil)
			reconnector := newClusterReconnector(f.Refresh)
			reconnector.attempt(context.Background())
			return reconnector.attempts.Wait
		},
	} {
		t.Run(stage, func(t *testing.T) {
			before, after := newAnsweringServer(t, 0), newAnsweringServer(t, 0)
			before.answers.Store(true)
			after.answers.Store(true)
			f := newKubeconfigRecoveryFixture(t, "moved")
			f.pointAt("moved", before.Server)
			release := f.holdDataServicesOf(before.URL)
			services := f.gateDataServices()
			wait := connect(f, services)
			<-services.started

			f.pointAt("moved", after.Server)
			f.Workspace.handleKubeconfigChange([]string{f.path("moved")})
			require.Eventually(t, func() bool {
				clients := f.clients("moved")
				return f.state("moved") == ClusterStateReady && clients != nil && clients.restConfig.Host == after.URL
			}, 5*time.Second, 5*time.Millisecond, "the new server must be used without waiting for the old one")
			release()
			wait()
			f.settle()
			f.requireServed("moved")
			require.Equal(t, after.URL, f.clients("moved").restConfig.Host)
		})
	}
}

// holdDataServicesOf keeps data services for one server from being built, even
// when their caller no longer wants them, until the returned release.
func (f *kubeconfigRecoveryFixture) holdDataServicesOf(host string) (release func()) {
	hold := make(chan struct{})
	build := newRefreshSubsystemWithServices
	newRefreshSubsystemWithServices = func(ctx context.Context, cfg system.Config) (*system.Subsystem, error) {
		if cfg.RestConfig != nil && cfg.RestConfig.Host == host {
			select {
			case <-hold:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return build(ctx, cfg)
	}
	release = sync.OnceFunc(func() { close(hold) })
	f.t.Cleanup(func() { release(); newRefreshSubsystemWithServices = build })
	return release
}

// One kubeconfig often holds many clusters, so an edit reconnects them together.
func TestEditedKubeconfigReloadsQuickClustersFirst(t *testing.T) {
	f := newKubeconfigRecoveryFixture(t, "quick-a", "slow", "quick-b")
	services := f.gateDataServices()
	names := []string{"quick-a", "slow", "quick-b"}
	require.Nil(t, f.open(names...))
	before := make(map[string]*clusterClients)
	for _, name := range names {
		f.requireServed(name)
		before[name] = f.clients(name)
	}
	hold := make(chan struct{})
	services.setHold("slow", hold)
	f.edit(names...)
	for _, name := range []string{"quick-a", "quick-b"} {
		require.Eventually(t, func() bool { return f.clients(name) != before[name] }, 5*time.Second, 5*time.Millisecond, name)
		f.requireServed(name)
	}
	close(hold)
	f.settle()
	f.requireServed("slow")
}

// closingRuntime closes a tab at one exact point of its connection, once armed.
type closingRuntime struct {
	refreshClusterRuntime
	armed    atomic.Bool
	closeTab func()
}

func (r *closingRuntime) replaceClusterClient(id string, previous, clients *clusterClients) bool {
	if r.armed.Load() {
		r.closeTab()
	}
	return r.refreshClusterRuntime.replaceClusterClient(id, previous, clients)
}

func TestTabClosedWhileItsResultIsInstalledStaysClosed(t *testing.T) {
	for stage, answers := range map[string]bool{"its data services are ready": true, "it did not answer": false} {
		t.Run(stage, func(t *testing.T) {
			f := newKubeconfigRecoveryFixture(t, "down", "other")
			server := newAnsweringServer(t, 0)
			server.answers.Store(true)
			f.pointAt("down", server.Server)
			services := f.gateDataServices()
			services.setFailure("down", errorstatus.ClusterNotReady(errors.New("the cluster did not answer")))
			closed := make(chan struct{})
			runtime := &closingRuntime{
				refreshClusterRuntime: f.Refresh.clusterRuntime,
				closeTab: sync.OnceFunc(func() {
					go func() {
						defer close(closed)
						_ = f.Workspace.CloseClusterView("app-a", clusterIDOf(f.tab("down")))
						f.settle()
					}()
					require.Eventually(t, func() bool { return f.clients("down") == nil }, 5*time.Second, time.Millisecond)
				}),
			}
			// The app tries by itself too, so this is in place before anything starts.
			f.Refresh.clusterRuntime = runtime
			require.Nil(t, f.open("down", "other"))
			f.settle()
			require.Equal(t, ClusterStateReconnecting, f.state("down"))
			if answers {
				services.setFailure("down", nil)
			}
			runtime.armed.Store(true)
			f.reconnectAttempts()()
			<-closed
			require.Nil(t, f.clients("down"))
			require.Nil(t, f.Refresh.getRefreshSubsystem(clusterIDOf(f.tab("down"))))
			require.Nil(t, f.Refresh.objectCatalogServiceForCluster(clusterIDOf(f.tab("down"))))
			require.Empty(t, f.state("down"))
			f.requireServed("other")
		})
	}
}

// A cluster that answers too slowly to start is not a failure of the app.
func TestDataServicesThatRunOutOfTimeAreAClusterOutcome(t *testing.T) {
	f := newKubeconfigRecoveryFixture(t, "slow")
	f.gateDataServices().setHold("slow", make(chan struct{}))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	_, err := f.Refresh.buildRefreshSubsystemForSelection(ctx, &clusterClients{}, ClusterMeta{ID: "slow", Name: "slow"})
	status := errorstatus.Classify(err)
	require.Equal(t, errorstatus.ReasonClusterNotReady, status.Reason)
	require.True(t, status.Expected)
}

// lateRuntime holds the first connection between its client build and its data
// services.
type lateRuntime struct {
	refreshClusterRuntime
	clusterID string
	holdFirst func()
}

func (r *lateRuntime) runWaitingClusterOperation(ctx context.Context, id string, fn func(context.Context) error) error {
	if id == r.clusterID {
		r.holdFirst()
	}
	return r.refreshClusterRuntime.runWaitingClusterOperation(ctx, id, fn)
}

// The edit is newer than the connection, also when the connection reaches its
// next step while the edited cluster is being rebuilt.
func TestEditedKubeconfigSurvivesTheNextStepOfAnOlderConnection(t *testing.T) {
	before, after := newAnsweringServer(t, 0), newAnsweringServer(t, 0)
	before.answers.Store(true)
	after.answers.Store(true)
	f := newKubeconfigRecoveryFixture(t, "moved")
	f.pointAt("moved", before.Server)
	release := f.holdDataServicesOf(after.URL)
	services := f.gateDataServices()
	arrived, proceed := make(chan struct{}), make(chan struct{})
	f.Refresh.clusterRuntime = &lateRuntime{
		refreshClusterRuntime: f.Refresh.clusterRuntime,
		clusterID:             clusterIDOf(f.tab("moved")),
		holdFirst:             sync.OnceFunc(func() { close(arrived); <-proceed }),
	}
	ctx, started := f.restoreAtStartup("moved"), make(chan struct{})
	go func() { defer close(started); _ = f.Workspace.connectSelectedClustersAtStartup(ctx) }()
	<-arrived

	f.pointAt("moved", after.Server)
	f.Workspace.handleKubeconfigChange([]string{f.path("moved")})
	<-services.started
	close(proceed)
	require.Never(t, func() bool { return doneClosed(started) }, 100*time.Millisecond, 5*time.Millisecond,
		"the connection must wait for the edited cluster")
	release()
	<-started
	f.settle()
	f.requireServed("moved")
	require.Equal(t, after.URL, f.clients("moved").restConfig.Host)
}

// Opening a tab concerns only its own cluster. The others keep the work that is
// under way for them, and the new tab does not wait for it.
func TestOpeningATabLeavesWorkOnOtherClustersAlone(t *testing.T) {
	for state, answers := range map[ClusterLifecycleState]bool{ClusterStateReady: true, ClusterStateReconnecting: false} {
		t.Run(string(state), func(t *testing.T) {
			f := newKubeconfigRecoveryFixture(t, "busy", "new")
			services := f.gateDataServices()
			if !answers {
				services.setFailure("busy", errorstatus.ClusterNotReady(errors.New("the cluster did not answer")))
			}
			require.Nil(t, f.open("busy"))
			require.Eventually(t, func() bool { return f.state("busy") == state }, 5*time.Second, 5*time.Millisecond)
			f.settle()

			// The readiness event can precede release of the connection's work
			// slot. Wait for that handoff so the operation is actually running
			// and can be cancelled if the new tab interferes with this cluster.
			working, finish, result := make(chan struct{}), make(chan struct{}), make(chan error, 1)
			release := sync.OnceFunc(func() { close(finish) })
			defer release()
			go func() {
				err := f.ClusterRuntime.runWaitingClusterOperation(t.Context(), clusterIDOf(f.tab("busy")), func(ctx context.Context) error {
					close(working)
					<-finish
					result <- ctx.Err()
					return nil
				})
				if err != nil {
					result <- err
				}
				close(result)
			}()
			select {
			case <-working:
			case err := <-result:
				t.Fatalf("work ended before it acquired the cluster slot: %v", err)
			case <-time.After(5 * time.Second):
				t.Fatal("work did not acquire the cluster slot")
			}
			require.Nil(t, f.open("busy", "new"))
			f.settle()
			f.requireServed("new")
			release()
			require.NoError(t, <-result)
		})
	}
}

// requirePrompt fails when the command waits for a cluster that is held up.
func requirePrompt(t *testing.T, name string, command func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); command() }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Errorf("%s must not wait for the slow cluster", name)
		t.Cleanup(func() { <-done })
	}
}

// Whatever a silent cluster is busy with, the user can open and close tabs.
func TestTabsOpenAndCloseWhileAnotherClusterIsRebuilt(t *testing.T) {
	for name, rebuild := range map[string]func(*kubeconfigRecoveryFixture){
		"its connections are renewed": func(f *kubeconfigRecoveryFixture) {
			f.Workspace.runClusterTransportRebuild(f.ClusterRuntime.seedTransportIntent(clusterIDOf(f.tab("silent"))))
		},
		"its namespace scope changes": func(f *kubeconfigRecoveryFixture) {
			f.Workspace.requestClusterScopeRebuild(clusterIDOf(f.tab("silent")))
		},
		"its kubeconfig changes": func(f *kubeconfigRecoveryFixture) {
			f.edit("silent")
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newKubeconfigRecoveryFixture(t, "silent", "new")
			services := f.gateDataServices()
			require.Nil(t, f.open("silent"))
			f.requireServed("silent")
			<-services.started
			hold := make(chan struct{})
			services.setHold("silent", hold)
			rebuild(f)
			require.Equal(t, "silent", <-services.started)

			requirePrompt(t, "opening a tab", func() { require.Nil(t, f.open("silent", "new")) })
			f.requireServed("new")
			requirePrompt(t, "closing the tab", func() {
				require.NoError(t, f.Workspace.CloseClusterView("app-a", clusterIDOf(f.tab("silent"))))
			})
			f.settle()
			require.Nil(t, f.clients("silent"))
			require.Nil(t, f.Refresh.getRefreshSubsystem(clusterIDOf(f.tab("silent"))))
			require.Empty(t, f.state("silent"))
			f.requireServed("new")

			services.setHold("silent", nil)
			require.Nil(t, f.open("new", "silent"))
			f.requireServed("silent")
			for len(services.started) > 0 {
				<-services.started
			}
			rebuild(f)
			require.Equal(t, "silent", <-services.started, "a later change must still take effect")
			f.settle()
			f.requireServed("silent")
		})
	}
}

// A login that recovers while its cluster is slow holds up no tab either.
func TestTabsOpenWhileARecoveredLoginLoads(t *testing.T) {
	f := newKubeconfigRecoveryFixture(t, "expired", "new")
	services := f.gateDataServices()
	hold := make(chan struct{})
	services.setHold("expired", hold)
	login := f.openExpired("expired")
	login()
	require.Equal(t, "expired", <-services.started)
	requirePrompt(t, "opening a tab", func() { require.Nil(t, f.open("expired", "new")) })
	f.requireServed("new")
	close(hold)
	f.requireServed("expired")
}

// A credential helper can wait minutes for a login in the browser, and
// client-go does not stop waiting for it.
func TestTabsOpenAndCloseWhileALoginIsPending(t *testing.T) {
	f := newKubeconfigRecoveryFixture(t, "login", "new")
	pending := make(chan struct{})
	f.runtime.setGate("login", pending)
	f.runtime.helper["login"] = true
	require.Nil(t, f.open("login"))
	require.Equal(t, "login", <-f.runtime.started)
	requirePrompt(t, "opening a tab", func() { require.Nil(t, f.open("login", "new")) })
	f.requireServed("new")
	requirePrompt(t, "closing every tab", func() { require.NoError(t, f.Workspace.SetSelectedKubeconfigs(nil)) })
	close(pending)
	f.settle()
	require.Nil(t, f.clients("login"))
	require.Empty(t, f.state("login"), "a closed tab must not come back once its login ends")
}

// A pending login whose tab stays open is used when it succeeds.
func TestPendingLoginIsUsedAfterAnotherTabOpened(t *testing.T) {
	f := newKubeconfigRecoveryFixture(t, "login", "new")
	pending := make(chan struct{})
	f.runtime.setGate("login", pending)
	f.runtime.helper["login"] = true
	require.Nil(t, f.open("login"))
	require.Equal(t, "login", <-f.runtime.started)
	require.Nil(t, f.open("login", "new"))
	f.requireServed("new")
	close(pending)
	f.settle()
	f.requireServed("login")
}

// Work on tabs that are open already must not wait for that login either. The login
// goes on, so the user does not have to log in again.
func TestOpenTabsAreManagedWhileALoginIsPending(t *testing.T) {
	for name, act := range map[string]func(*kubeconfigRecoveryFixture){
		"a second window shows an open cluster": func(f *kubeconfigRecoveryFixture) {
			require.Nil(f.t, f.Workspace.ApplyClusterWorkspace(ClusterWorkspaceCommand{
				WindowID: "app-b", UpdateSelectedKubeconfigs: true, SelectedKubeconfigs: []string{f.tab("served")},
			}).Error)
			require.NoError(f.t, f.Workspace.CloseClusterView("app-b", clusterIDOf(f.tab("served"))))
			require.Len(f.t, f.runtime.started, 0, "the login must go on")
		},
		"a failed tab is repaired": func(f *kubeconfigRecoveryFixture) {
			f.runtime.setBroken("failed", false)
			f.edit("failed")
			f.requireServed("failed")
		},
		"a kubeconfig is removed": func(f *kubeconfigRecoveryFixture) {
			require.NoError(f.t, os.Remove(f.path("removed")))
			f.Workspace.handleKubeconfigChange([]string{f.path("removed")})
			require.Eventually(f.t, func() bool {
				return !slices.Contains(f.Workspace.GetSelectedKubeconfigs(), f.tab("removed"))
			}, 2*time.Second, time.Millisecond)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newKubeconfigRecoveryFixture(t, "login", "served", "failed", "removed")
			f.keepLive(9)
			f.runtime.setBroken("failed", true)
			require.Nil(t, f.open("served", "failed", "removed"))
			f.requireServed("served")
			f.requireServed("removed")
			f.settle()
			require.Equal(t, ClusterStateDisconnected, f.state("failed"))
			pending := make(chan struct{})
			f.runtime.setGate("login", pending)
			f.runtime.helper["login"] = true
			require.Nil(t, f.open("served", "failed", "removed", "login"))
			release := sync.OnceFunc(func() { close(pending) })
			t.Cleanup(release)
			starts := make(map[string]int)
			require.Eventually(t, func() bool {
				f.countStarts(starts)
				return starts["login"] == 1 && starts["failed"] == 2 && f.state("failed") == ClusterStateDisconnected
			}, 2*time.Second, time.Millisecond)

			requirePrompt(t, name, func() { act(f) })
			release()
			f.requireServed("login")
			f.settle()
			f.requireServed("served")
		})
	}
}

// Requests of a tab that was closed can still fail once it is opened again. The
// rebuild they ask for must not end the new connection, which nothing would repeat.
func TestTransportRebuildLeavesAConnectingTabAlone(t *testing.T) {
	f := newKubeconfigRecoveryFixture(t, "flaky")
	answer := make(chan struct{})
	f.runtime.setGate("flaky", answer)
	require.Nil(t, f.open("flaky"))
	require.Equal(t, "flaky", <-f.runtime.started)
	id := clusterIDOf(f.tab("flaky"))
	require.NoError(t, f.Workspace.rebuildClusterTransport(f.ClusterRuntime.seedTransportIntent(id)))
	require.Zero(t, f.ClusterRuntime.transportSnapshot(id).lastRebuild, "the next failures must not wait for a rebuild that never ran")
	close(answer)
	f.requireServed("flaky")
}

// Only the connection that reads the edited kubeconfig starts again.
func TestKubeconfigEditDoesNotRestartOtherConnections(t *testing.T) {
	for name, connect := range map[string]func(*kubeconfigRecoveryFixture, *dataServiceGate) (release func()){
		"while its data services start": func(f *kubeconfigRecoveryFixture, services *dataServiceGate) func() {
			hold := make(chan struct{})
			services.setHold("edited", hold)
			return func() { close(hold) }
		},
		"while it waits for a login": func(f *kubeconfigRecoveryFixture, _ *dataServiceGate) func() {
			f.pointAt("edited", newAnsweringServer(f.t, http.StatusUnauthorized).Server)
			return func() { f.clients("edited").authManager.Shutdown() }
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newKubeconfigRecoveryFixture(t, "edited", "other")
			release := connect(f, f.gateDataServices())
			answer := make(chan struct{})
			f.runtime.setGate("other", answer)
			require.Nil(t, f.open("edited", "other"))
			require.Eventually(t, func() bool { return f.state("edited") == ClusterStateConnected }, 5*time.Second, time.Millisecond)
			require.ElementsMatch(t, []string{"edited", "other"}, []string{<-f.runtime.started, <-f.runtime.started})

			f.edit("edited")
			require.Never(t, func() bool { return len(f.runtime.started) > 0 }, 200*time.Millisecond, 5*time.Millisecond,
				"the other connection must go on")
			close(answer)
			f.requireServed("other")
			release()
			f.settle()
		})
	}
}

// A server that accepts connections and never answers uses up the time limit.
// Like every cluster that does not answer, it must load once it does.
func TestClusterThatNeverAnsweredItsClientsReconnects(t *testing.T) {
	f := newKubeconfigRecoveryFixture(t, "silent")
	selection, err := parseKubeconfigSelection(f.tab("silent"))
	require.NoError(t, err)
	limited, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	task := clusterClientCreateTask{selection: selection, meta: clusterMetaForSelection(selection)}
	require.NoError(t, f.ClusterRuntime.createClusterClient(limited, task, func(ctx context.Context, _ kubeconfigReading, meta ClusterMeta) (*clusterClients, error) {
		<-ctx.Done()
		return &clusterClients{meta: meta, client: cgofake.NewClientset()}, nil
	}))
	require.NotNil(t, f.clients("silent"))

	services := f.gateDataServices()
	require.Error(t, f.Refresh.startClusterSubsystem(context.Background(), selection))
	require.Equal(t, ClusterStateReconnecting, f.state("silent"))
	require.NotNil(t, f.Refresh.currentRefreshRuntimeContext(), "the reconnect loop must be running")
	require.Empty(t, services.started, "it must not take as long again to say so")
}

// coolForTest leaves the cluster as the governor does under memory pressure: it
// serves what it had, without following its cluster.
func (f *kubeconfigRecoveryFixture) coolForTest(name, visible string) *system.Subsystem {
	f.Refresh.SetWindowVisibleCluster("app-a", clusterIDOf(f.tab(visible)))
	cooled := f.Refresh.getRefreshSubsystem(clusterIDOf(f.tab(name)))
	require.NotNil(f.t, cooled)
	cooled.Cooled.Store(true)
	f.Refresh.governorMu.Lock()
	defer f.Refresh.governorMu.Unlock()
	f.Refresh.governorApplied[clusterIDOf(f.tab(name))] = system.TierCold
	return cooled
}

// The user returns to a tab whose data was moved out of memory while its cluster
// is away. It keeps showing that data, and follows the cluster again later.
func TestCooledClusterReloadsOnceItAnswers(t *testing.T) {
	f := newKubeconfigRecoveryFixture(t, "cooled", "other")
	server := newAnsweringServer(t, http.StatusServiceUnavailable)
	server.answers.Store(true)
	f.pointAt("cooled", server.Server)
	require.Nil(t, f.open("cooled", "other"))
	f.requireServed("cooled")
	f.requireServed("other")
	f.settle()
	t.Cleanup(f.clients("cooled").authManager.Shutdown)
	cooled := f.coolForTest("cooled", "other")

	server.answers.Store(false)
	f.Refresh.SetWindowVisibleCluster("app-a", clusterIDOf(f.tab("cooled")))
	attempt := f.reconnectAttempts()
	attempt()
	require.Same(t, cooled, f.Refresh.getRefreshSubsystem(clusterIDOf(f.tab("cooled"))))
	require.Equal(t, http.StatusOK, namespacePublicationResponse(f.Refresh, clusterIDOf(f.tab("cooled"))).Code)

	server.answers.Store(true)
	require.Eventually(t, func() bool { attempt(); return f.Refresh.clusterIsLive(clusterIDOf(f.tab("cooled"))) }, 5*time.Second, 5*time.Millisecond)
	f.requireServed("cooled")
}

// The same while a tool renews the client certificate, which is no edit.
func TestCooledClusterKeepsItsDataAlthoughItsCertificateIsRenewed(t *testing.T) {
	f := newKubeconfigRecoveryFixture(t, "cooled", "other")
	server := newAnsweringServer(t, http.StatusServiceUnavailable)
	renew := f.nameClientCertificate("cooled")
	f.pointAt("cooled", server.Server)
	f.runtime.real["cooled"] = false
	services := f.gateDataServices()
	require.Nil(t, f.open("cooled", "other"))
	f.requireServed("cooled")
	f.requireServed("other")
	f.settle()
	cooled := f.coolForTest("cooled", "other")
	services.setFailure("cooled", errors.New("the server is too busy"))
	renew()
	f.Refresh.SetWindowVisibleCluster("app-a", clusterIDOf(f.tab("cooled")))
	f.reconnectAttempts()()
	require.Same(t, cooled, f.Refresh.getRefreshSubsystem(clusterIDOf(f.tab("cooled"))))
}

// A login helper can write new credentials each time clients are built. While its
// cluster is away, the reconnect loop must not run it on every turn.
func TestReconnectLoopDoesNotBuildClientsForASilentClusterAgain(t *testing.T) {
	f := newKubeconfigRecoveryFixture(t, "away")
	server := newAnsweringServer(t, http.StatusServiceUnavailable)
	server.answers.Store(true)
	f.pointAt("away", server.Server)
	services := f.gateDataServices()
	require.Nil(t, f.open("away"))
	f.requireServed("away")
	f.settle()
	t.Cleanup(f.clients("away").authManager.Shutdown)
	server.answers.Store(false)
	services.setFailure("away", errorstatus.ClusterNotReady(errors.New("no answer")))
	f.edit("away")
	f.settle()
	require.Equal(t, ClusterStateReconnecting, f.state("away"))
	built := f.clients("away")
	attempt := f.reconnectAttempts()
	for range 3 {
		f.replaceCredentials("away")
		attempt()
	}
	require.Same(t, built, f.clients("away"))
}

// The user returns to a tab whose data was moved out of memory. It follows its cluster
// again at once, not only when the reconnect loop has its next turn.
func TestCooledClusterReloadsWhenTheUserReturns(t *testing.T) {
	f := newKubeconfigRecoveryFixture(t, "cooled", "other")
	server := newAnsweringServer(t, http.StatusServiceUnavailable)
	server.answers.Store(true)
	f.pointAt("cooled", server.Server)
	require.Nil(t, f.open("cooled", "other"))
	f.requireServed("cooled")
	f.requireServed("other")
	f.settle()
	f.coolForTest("cooled", "other")

	f.Refresh.SetWindowVisibleCluster("app-a", clusterIDOf(f.tab("cooled")))
	require.Eventually(t, func() bool { return f.Refresh.clusterIsLive(clusterIDOf(f.tab("cooled"))) }, 3*time.Second, time.Millisecond)
	f.requireServed("cooled")
}

// Bringing a tab's data back into memory takes as long as its cluster does. The
// user goes on working with the other tabs meanwhile.
func TestTabCommandsDoNotWaitForACooledCluster(t *testing.T) {
	for _, silent := range []bool{true, false} {
		t.Run(map[bool]string{true: "that never answers", false: "that loads slowly"}[silent], func(t *testing.T) {
			f := newKubeconfigRecoveryFixture(t, "cooled", "other", "new")
			f.keepLive(9)
			answering := newAnsweringServer(t, http.StatusServiceUnavailable)
			answering.answers.Store(true)
			var hangs atomic.Bool
			hold := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if hangs.Load() {
					<-hold
				}
				answering.Config.Handler.ServeHTTP(w, r)
			}))
			t.Cleanup(server.Close)
			release := sync.OnceFunc(func() { close(hold) })
			defer release()
			f.pointAt("cooled", server)
			services := f.gateDataServices()
			require.Nil(t, f.open("cooled", "other"))
			f.requireServed("cooled")
			f.requireServed("other")
			f.settle()
			cooled := f.coolForTest("cooled", "other")
			if silent {
				hangs.Store(true)
			} else {
				services.setHold("cooled", hold)
			}

			show := func(name string) func() {
				return func() { f.Refresh.SetWindowVisibleCluster("app-a", clusterIDOf(f.tab(name))) }
			}
			requirePrompt(t, "switching to the tab", show("cooled"))
			require.Same(t, cooled, f.Refresh.getRefreshSubsystem(clusterIDOf(f.tab("cooled"))), "it shows what it had")
			requirePrompt(t, "switching to another tab", show("other"))
			requirePrompt(t, "opening a tab", func() { require.Nil(t, f.open("cooled", "other", "new")) })
			f.requireServed("new")
			requirePrompt(t, "closing a tab", func() {
				require.NoError(t, f.Workspace.CloseClusterView("app-a", clusterIDOf(f.tab("other"))))
			})

			release()
			attempt := f.reconnectAttempts()
			require.Eventually(t, func() bool { attempt(); return f.Refresh.clusterIsLive(clusterIDOf(f.tab("cooled"))) },
				10*time.Second, 10*time.Millisecond, "it must follow its cluster again")
			f.settle()
		})
	}
}

// Other work can bring a cooled cluster back first, such as a kubeconfig edit. It must
// not be loaded once more, and must still make room when memory runs short.
func TestCooledClusterThatIsLiveAgainIsLeftAlone(t *testing.T) {
	f := newKubeconfigRecoveryFixture(t, "cooled", "other")
	server := newAnsweringServer(t, http.StatusServiceUnavailable)
	server.answers.Store(true)
	f.pointAt("cooled", server.Server)
	require.Nil(t, f.open("cooled", "other"))
	f.requireServed("cooled")
	f.requireServed("other")
	f.settle()
	id := clusterIDOf(f.tab("cooled"))
	f.coolForTest("cooled", "other")
	server.answers.Store(false)
	f.Refresh.SetWindowVisibleCluster("app-a", id)
	attempt := f.reconnectAttempts()
	attempt()
	server.answers.Store(true)
	f.edit("cooled")
	// The reconnect loop may read the edit first and apply it.
	require.Eventually(t, func() bool { return f.Refresh.clusterIsLive(id) }, 5*time.Second, time.Millisecond)
	require.Eventually(t, f.ClusterRuntime.clusterOps.idle, 5*time.Second, time.Millisecond)
	live := f.Refresh.getRefreshSubsystem(id)

	attempt()
	require.Same(t, live, f.Refresh.getRefreshSubsystem(id))
	executor := newRecordingGovernorExecutor()
	f.Refresh.governorMu.Lock()
	f.Refresh.governorPausedForMemory[id] = true
	f.Refresh.governorWindows["app-a"] = clusterIDOf(f.tab("other"))
	f.Refresh.governorMu.Unlock()
	f.Refresh.reconcileGovernorWith(executor)
	require.Contains(t, executor.tornDown, id)
}

// A login helper can take minutes, so switching tabs must not run one for a
// cluster that waits for its login. Its own recovery does that.
func TestSwitchingTabsDoesNotRetryAnExpiredLogin(t *testing.T) {
	f := newKubeconfigRecoveryFixture(t, "expired", "other")
	f.openExpired("expired")
	require.Nil(t, f.open("expired", "other"))
	f.requireServed("other")
	f.ClusterRuntime.setClusterLifecycleState(clusterIDOf(f.tab("expired")), ClusterStateAuthFailed)
	for _, name := range []string{"other", "expired"} {
		f.Refresh.SetWindowVisibleCluster("app-a", clusterIDOf(f.tab(name)))
	}
	requireClusterLogNames(t, f.AppLogs.Logger(), clusterIDOf(f.tab("expired")), "Rebuilding subsystem", 0, "expired")
}

// Without the loop, a cluster that is reconnecting would never load.
func TestReconnectingClusterAlwaysHasTheLoop(t *testing.T) {
	f := newKubeconfigRecoveryFixture(t, "first", "down")
	// The first reconnect loop can still be exiting after its tab closes.
	// Set up the second cluster's delay before starting either loop.
	f.gateDataServices().setFailure("down", errorstatus.ClusterNotReady(errors.New("the cluster did not answer")))
	arrived, proceed := make(chan struct{}), make(chan struct{})
	f.Refresh.clusterRuntime = &lateRuntime{
		refreshClusterRuntime: f.Refresh.clusterRuntime,
		clusterID:             clusterIDOf(f.tab("down")),
		holdFirst:             sync.OnceFunc(func() { close(arrived); <-proceed }),
	}
	require.Nil(t, f.open("first"))
	f.requireServed("first")
	require.NoError(t, f.Workspace.CloseClusterView("app-a", clusterIDOf(f.tab("first"))))
	f.settle()
	require.Nil(t, f.Refresh.currentRefreshRuntimeContext())

	require.Nil(t, f.open("down"))
	<-arrived
	f.edit("down")
	require.Eventually(t, func() bool { return f.state("down") == ClusterStateReconnecting }, 5*time.Second, time.Millisecond)
	require.NotNil(t, f.Refresh.currentRefreshRuntimeContext())
	close(proceed)
	f.settle()
	require.NotNil(t, f.Refresh.currentRefreshRuntimeContext())
}

// Startup connects while the user can already close a tab.
func TestTabClosedBeforeStartupConnectsItStaysClosed(t *testing.T) {
	f := newKubeconfigRecoveryFixture(t, "closed", "kept")
	ctx, done := f.restoreAtStartup("closed", "kept"), make(chan struct{})
	f.Workspace.selectionMutationMu.Lock()
	go func() { defer close(done); _ = f.Workspace.connectSelectedClustersAtStartup(ctx) }()
	time.Sleep(20 * time.Millisecond)
	f.Workspace.kubeconfigsMu.Lock()
	f.Workspace.setSelectedKubeconfigsLocked([]string{f.tab("kept")})
	f.Workspace.kubeconfigsMu.Unlock()
	f.Workspace.selectionMutationMu.Unlock()
	<-done
	f.requireServed("kept")
	require.Nil(t, f.clients("closed"))
	require.Empty(t, f.state("closed"))
}

// The loop ends with the last tab. A tab opened right after must not have to wait
// for the next regular look at the clusters.
func TestReconnectRequestOutlivesALoopThatEnds(t *testing.T) {
	f := newKubeconfigRecoveryFixture(t)
	ended, end := context.WithCancel(context.Background())
	end()
	for range 100 {
		f.Refresh.reconnectSoon()
		newClusterReconnector(f.Refresh).run(ended)
		require.Len(t, f.Refresh.reconnectNow, 1)
	}
}
