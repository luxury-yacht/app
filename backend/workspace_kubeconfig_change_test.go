package backend

import (
	"context"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/luxury-yacht/app/backend/internal/config"
	"github.com/luxury-yacht/app/backend/internal/errorstatus"
	"github.com/luxury-yacht/app/backend/nodemaintenance"
	"github.com/luxury-yacht/app/backend/refresh/system"
	restypes "github.com/luxury-yacht/app/backend/resources/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

func (f *kubeconfigRecoveryFixture) rewrite(name string, change func(*clientcmdapi.Config)) {
	f.t.Helper()
	content, err := clientcmd.LoadFromFile(f.path(name))
	require.NoError(f.t, err)
	change(content)
	require.NoError(f.t, clientcmd.WriteToFile(*content, f.path(name)))
}

func (f *kubeconfigRecoveryFixture) replaceCredentials(name string) {
	f.t.Helper()
	f.rewrite(name, func(content *clientcmdapi.Config) { content.AuthInfos["test-user"].Token += "x" })
}

// edit gives the clusters other credentials and reports it, as the watcher would.
func (f *kubeconfigRecoveryFixture) edit(names ...string) {
	f.t.Helper()
	paths := make([]string, 0, len(names))
	for _, name := range names {
		f.replaceCredentials(name)
		paths = append(paths, f.path(name))
	}
	f.Workspace.handleKubeconfigChange(paths)
}

func (f *kubeconfigRecoveryFixture) countStarts(starts map[string]int) map[string]int {
	for len(f.runtime.started) > 0 {
		starts[<-f.runtime.started]++
	}
	return starts
}

// A login helper may write its kubeconfig each time it runs, and other programs add
// contexts to a shared one. Neither changes how the app reaches an open cluster.
func TestKubeconfigWriteThatChangesNoOpenClusterRestartsNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newKubeconfigRecoveryFixture(t, "written", "login")
		login := make(chan struct{})
		f.runtime.setGate("login", login)
		services := f.gateDataServices()
		load := make(chan struct{})
		services.setHold("written", load)
		require.Nil(t, f.open("written", "login"))
		// A write before the app has read the file is an edit, and connects again.
		synctest.Wait()
		write := func() {
			f.rewrite("written", func(content *clientcmdapi.Config) {
				content.CurrentContext = "another"
				content.Contexts["another"] = &clientcmdapi.Context{Cluster: "test-cluster", AuthInfo: "test-user"}
			})
			f.Workspace.handleKubeconfigChange([]string{f.path("written")})
		}
		for range 40 {
			write()
			time.Sleep(time.Second)
		}
		close(load)
		f.requireServed("written")
		for range 40 {
			write()
			time.Sleep(time.Second)
		}
		require.Len(t, services.started, 1, "the cluster must load once")
		close(login)
		f.requireServed("login")
		require.Equal(t, map[string]int{"written": 1, "login": 1}, f.countStarts(map[string]int{}))
	})
}

// Saving the file again is how the user asks for another try, whatever was wrong.
func TestSavingTheKubeconfigAgainRetriesAFailedTab(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newKubeconfigRecoveryFixture(t, "failed")
		f.runtime.setBroken("failed", true)
		require.Nil(t, f.open("failed"))
		f.settle()
		require.Equal(t, ClusterStateDisconnected, f.state("failed"))
		f.runtime.setBroken("failed", false)
		f.Workspace.handleKubeconfigChange([]string{f.path("failed")})
		f.requireServed("failed")
	})
}

// Each cluster logs in on its own, so an edit of one leaves the logins of others.
func TestKubeconfigEditLeavesOtherLoginsAlone(t *testing.T) {
	for name, edited := range map[string]string{"of a connecting cluster": "connecting", "that repairs a cluster": "broken"} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newKubeconfigRecoveryFixture(t, "login", "connecting", "broken")
				login := make(chan struct{})
				f.runtime.setGate("login", login)
				f.runtime.setGate("connecting", login)
				f.runtime.setBroken("broken", true)
				require.Nil(t, f.open("login", "connecting", "broken"))
				synctest.Wait()

				f.runtime.setGate(edited, nil)
				f.runtime.setBroken("broken", false)
				f.edit(edited)
				f.requireServed(edited)
				close(login)
				f.requireServed("login")
				starts := f.countStarts(map[string]int{})
				require.Equal(t, 1, starts["login"], "the user would have to log in again")
				require.Equal(t, 2, starts[edited])
			})
		})
	}
}

// The edited kubeconfig can name a server that never answers. The app has left the old
// one by then, so it must not go on saying that the cluster is ready.
func TestEditedClusterIsNotReadyUntilItLoads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newKubeconfigRecoveryFixture(t, "edited")
		services := f.gateDataServices()
		require.Nil(t, f.open("edited"))
		f.requireServed("edited")
		answer := make(chan struct{})
		services.setHold("edited", answer)
		f.edit("edited")
		synctest.Wait()
		require.Equal(t, ClusterStateReconnecting, f.state("edited"))
		close(answer)
		f.requireServed("edited")
	})
}

// A login helper cannot be interrupted, so what follows it can come late. By then the
// next connection may wait for another login.
func TestLateEndOfACancelledLoginLeavesTheNextOneAlone(t *testing.T) {
	f := newKubeconfigRecoveryFixture(t, "helper", "login")
	helper, login := make(chan struct{}), make(chan struct{})
	f.runtime.setGate("helper", helper)
	f.runtime.helper["helper"] = true
	f.runtime.setGate("login", login)
	require.Nil(t, f.open("helper"))
	require.Equal(t, "helper", <-f.runtime.started)
	f.edit("helper")
	require.Nil(t, f.open("helper", "login"))
	require.Equal(t, "login", <-f.runtime.started)
	require.Nil(t, f.Workspace.ApplyClusterWorkspace(ClusterWorkspaceCommand{
		WindowID: "app-b", UpdateSelectedKubeconfigs: true, SelectedKubeconfigs: []string{f.tab("login")},
	}).Error)

	close(helper)
	f.requireServed("helper")
	require.Never(t, func() bool { return f.countStarts(map[string]int{})["login"] > 0 }, 200*time.Millisecond, 5*time.Millisecond,
		"the user would have to log in again")
	close(login)
	f.requireServed("login")
	f.settle()
}

// Credentials that really change at each load must not keep a slow cluster from
// ever finishing one.
func TestSlowClusterLoadsAlthoughItsCredentialsKeepChanging(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newKubeconfigRecoveryFixture(t, "slow")
		build := newRefreshSubsystemWithServices
		newRefreshSubsystemWithServices = func(ctx context.Context, cfg system.Config) (*system.Subsystem, error) {
			f.edit("slow")
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(25 * time.Second):
				return build(ctx, cfg)
			}
		}
		t.Cleanup(func() { newRefreshSubsystemWithServices = build })
		require.Nil(t, f.open("slow"))
		require.Eventually(t, func() bool { return f.Refresh.getRefreshSubsystem(clusterIDOf(f.tab("slow"))) != nil },
			2*time.Minute, time.Second)
	})
}

// An opaque token can switch accounts under the same user name. A helper that
// keeps changing it must still give the cluster time to finish loading.
func TestActionsWaitForTheLatestOpaqueToken(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newKubeconfigRecoveryFixture(t, "edited", "other")
		require.Nil(t, f.open("edited", "other"))
		f.settle()
		setToken := func(token string) {
			f.rewrite("edited", func(c *clientcmdapi.Config) { c.AuthInfos["test-user"].Token = token })
			f.Workspace.handleKubeconfigChange([]string{f.path("edited")})
		}
		setToken("first")
		f.settle()
		f.requireServed("edited")
		before := f.clients("edited")

		setToken("second")
		synctest.Wait()
		f.requireActionsWait("edited")
		require.Same(t, before, f.clients("edited"), "repeated edits must respect the reconnect interval")
		_, err := f.actionServer("other")
		require.NoError(t, err)

		setToken("first")
		_, err = f.actionServer("edited")
		require.NoError(t, err, "undoing the edit should release actions immediately")

		setToken("third")
		f.requireActionsWait("edited")
		time.Sleep(config.KubeconfigChangeInterval)
		synctest.Wait()
		f.settle()
		deps, _, err := f.ClusterRuntime.ResolveClusterDependencies(clusterIDOf(f.tab("edited")))
		require.NoError(t, err)
		require.Equal(t, "third", deps.RestConfig.BearerToken)
	})
}

// An edit connects its cluster apart from the tab commands, so one of them can close
// the tab meanwhile.
func TestEditedClusterWhoseTabClosedIsNotKept(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newKubeconfigRecoveryFixture(t, "closed", "kept")
		f.runtime.setBroken("closed", true)
		require.Nil(t, f.open("closed", "kept"))
		f.settle()
		answer := make(chan struct{})
		f.runtime.setGate("closed", answer)
		f.runtime.setBroken("closed", false)
		f.edit("closed")
		synctest.Wait()
		// The command has made the older work obsolete before the edit was handled.
		f.Workspace.kubeconfigsMu.Lock()
		f.Workspace.setSelectedKubeconfigsLocked([]string{f.tab("kept")})
		f.Workspace.kubeconfigsMu.Unlock()
		close(answer)
		f.settle()
		require.Nil(t, f.clients("closed"))
		require.Empty(t, f.state("closed"))
		f.requireServed("kept")
	})
}

// A kubeconfig edit loads a cluster that the governor had moved out of memory. It
// has to go out of memory again when nobody looks at it.
func TestEditedBackgroundClusterLeavesMemoryAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newKubeconfigRecoveryFixture(t, "visible", "background")
		f.allowPausing()
		f.keepLive(0)
		id := clusterIDOf(f.tab("background"))
		require.Nil(t, f.open("visible", "background"))
		f.Refresh.SetWindowVisibleCluster("app-a", clusterIDOf(f.tab("visible")))
		cooled := func() bool { return !f.Refresh.clusterIsLive(id) }
		f.requireServed("visible")
		require.Eventually(t, cooled, time.Minute, time.Second)
		before := f.clients("background")

		f.edit("background")
		require.Eventually(t, func() bool { return f.clients("background") != before }, time.Minute, time.Second)
		require.Eventually(t, cooled, time.Minute, time.Second)
	})
}

// Closing a tab makes room for another cluster, even if the tab was not in view or its
// cluster never loaded.
func TestClosingABackgroundTabMakesRoomForAPausedCluster(t *testing.T) {
	for name, failure := range map[string]error{
		"live":         nil,
		"reconnecting": errorstatus.ClusterNotReady(errors.New("the cluster does not answer")),
	} {
		t.Run(name, func(t *testing.T) {
			f := newKubeconfigRecoveryFixture(t, "visible", "background", "paused")
			server := newAnsweringServer(t, http.StatusServiceUnavailable)
			server.answers.Store(true)
			f.pointAt("paused", server.Server)
			f.allowPausing()
			f.gateDataServices().setFailure("background", failure)
			require.Nil(t, f.open("visible", "background", "paused"))
			f.requireServed("paused")
			f.settle()
			t.Cleanup(f.clients("paused").authManager.Shutdown)
			for _, name := range []string{"paused", "background", "visible"} {
				f.Refresh.SetWindowVisibleCluster("app-a", clusterIDOf(f.tab(name)))
			}
			live := func(name string) bool { return f.Refresh.clusterIsLive(clusterIDOf(f.tab(name))) }
			require.Equal(t, failure == nil, live("background"))
			// A lower limit while the clusters open could pause any of them.
			f.keepLive(2)
			require.Eventually(t, func() bool { return !live("paused") }, 5*time.Second, time.Millisecond)
			f.settle()

			require.NoError(t, f.Workspace.closeTestView("app-a", clusterIDOf(f.tab("background"))))
			require.Eventually(t, func() bool { return live("paused") }, 5*time.Second, time.Millisecond)
		})
	}
}

// A panel window shows its cluster whatever tab is in view. A docked panel shows only
// together with its tab.
func TestClusterStaysLiveWhileItsPanelWindowIsOpen(t *testing.T) {
	f := newKubeconfigRecoveryFixture(t, "visible", "windowed", "docked")
	f.allowPausing()
	f.keepLive(0)
	require.Nil(t, f.open("visible", "windowed", "docked"))
	for _, name := range []string{"visible", "windowed", "docked"} {
		f.requireServed(name)
	}
	f.settle()
	windowed, docked := clusterIDOf(f.tab("windowed")), clusterIDOf(f.tab("docked"))
	paused := func(clusterID string) func() bool {
		return func() bool { return !f.Refresh.clusterIsLive(clusterID) }
	}

	require.NoError(t, f.Workspace.RetainPanelCluster("panel-workspace:"+docked, docked))
	require.NoError(t, f.Workspace.RetainPanelCluster("panel-1", windowed))
	f.Refresh.SetWindowVisibleCluster("app-a", clusterIDOf(f.tab("visible")))
	require.Eventually(t, paused(docked), 5*time.Second, time.Millisecond)
	// The governor plans every cluster before it pauses one, and a pause can take a while.
	f.Refresh.governorMu.Lock()
	plan := f.Refresh.governorPlanned[windowed]
	f.Refresh.governorMu.Unlock()
	require.Equal(t, system.TierForeground, plan)

	require.NoError(t, f.Workspace.ReleasePanelCluster("panel-1"))
	require.Empty(t, f.Refresh.visibleClusterForWindow("panel-1"))
	require.Eventually(t, paused(windowed), 5*time.Second, time.Millisecond)
}

// The cluster a closing window showed was viewed last, but it closes with its tab. It must
// not take the place of a cluster that another window keeps.
func TestClosingAWindowPausesNoClusterForOneThatCloses(t *testing.T) {
	f := newKubeconfigRecoveryFixture(t, "visible", "background", "closing")
	f.allowPausing()
	f.keepLive(3)
	require.Nil(t, f.open("visible", "background"))
	require.Nil(t, f.Workspace.ApplyClusterWorkspace(ClusterWorkspaceCommand{
		WindowID: "app-b", UpdateSelectedKubeconfigs: true, SelectedKubeconfigs: []string{f.tab("closing")},
		VisibleClusterID: clusterIDOf(f.tab("closing")),
	}).Error)
	for _, name := range []string{"visible", "background", "closing"} {
		f.requireServed(name)
	}
	for _, name := range []string{"background", "visible"} {
		f.Refresh.SetWindowVisibleCluster("app-a", clusterIDOf(f.tab(name)))
	}
	f.settle()
	pausing := func() bool {
		f.Refresh.governorMu.Lock()
		defer f.Refresh.governorMu.Unlock()
		return f.Refresh.governorPlanned[clusterIDOf(f.tab("background"))] == system.TierCold
	}
	require.False(t, pausing())

	// The tabs of the closed window wait behind other work.
	busy, release, closed := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		_ = f.Workspace.runOrderedSelectionMutation("other-work", func(*selectionMutation) error {
			close(busy)
			<-release
			return nil
		})
	}()
	<-busy
	go func() {
		defer close(closed)
		f.Workspace.ReleaseWorkspaceWindow("app-b")
	}()
	require.Eventually(t, func() bool { return f.Refresh.visibleClusterForWindow("app-b") == "" }, 2*time.Second, time.Millisecond)
	require.Never(t, pausing, 100*time.Millisecond, time.Millisecond)
	close(release)
	<-closed
	require.Eventually(t, func() bool { return f.clients("closing") == nil }, 2*time.Second, time.Millisecond)
	require.Never(t, pausing, 100*time.Millisecond, time.Millisecond)
}

// Windows show when a paused cluster's data stopped updating, whether they learn it from
// the workspace state or from the event.
func TestWindowsLearnWhenAClusterIsPausedAndLiveAgain(t *testing.T) {
	f := newKubeconfigRecoveryFixture(t, "visible", "background")
	server := newAnsweringServer(t, http.StatusServiceUnavailable)
	server.answers.Store(true)
	f.pointAt("background", server.Server)
	f.allowPausing()
	var mu sync.Mutex
	var reported []int64
	background := clusterIDOf(f.tab("background"))
	emit := f.Refresh.emitEventFn
	f.Refresh.emitEventFn = func(name string, args ...any) {
		if name == clusterPauseChangedEventName {
			event := args[0].(ClusterPauseChangedEvent)
			if event.ClusterID == background {
				mu.Lock()
				reported = append(reported, event.PausedAt)
				mu.Unlock()
			}
		}
		emit(name, args...)
	}
	reports := func() []int64 {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(reported)
	}
	pausedAt := func() int64 { return f.Workspace.GetClusterWorkspaceState().Clusters[background].PausedAt }

	require.Nil(t, f.open("visible", "background"))
	f.requireServed("visible")
	f.requireServed("background")
	f.settle()
	t.Cleanup(f.clients("background").authManager.Shutdown)
	// Opening shows no cluster yet, so a lower limit before this could pause both.
	f.Refresh.SetWindowVisibleCluster("app-a", background)
	f.keepLive(0)
	require.Zero(t, pausedAt())
	require.Empty(t, reports())

	before := time.Now().UnixMilli()
	f.Refresh.SetWindowVisibleCluster("app-a", clusterIDOf(f.tab("visible")))
	require.Eventually(t, func() bool { return len(reports()) == 1 }, 5*time.Second, time.Millisecond)
	since := reports()[0]
	require.GreaterOrEqual(t, since, before)
	require.LessOrEqual(t, since, time.Now().UnixMilli())
	require.Equal(t, since, pausedAt())

	f.Refresh.SetWindowVisibleCluster("app-a", background)
	require.Eventually(t, func() bool { return len(reports()) == 2 }, 5*time.Second, time.Millisecond)
	require.Equal(t, []int64{since, 0}, reports())
	require.Zero(t, pausedAt())
}

// rebuildWork is work that can be the first to read a changed kubeconfig.
var rebuildWork = map[string]func(*kubeconfigRecoveryFixture, string){
	"transport rebuild": func(f *kubeconfigRecoveryFixture, id string) {
		assert.NoError(f.t, f.Workspace.rebuildClusterTransport(f.ClusterRuntime.seedTransportIntent(id)))
	},
	"permission change": func(f *kubeconfigRecoveryFixture, id string) {
		f.Refresh.replaceOutdatedGeneration(f.t.Context(), id, f.Refresh.getRefreshSubsystem(id), &clusterRebuildFailures{})
	},
}

// nameClientCertificate makes the kubeconfig name a client certificate and its key.
func (f *kubeconfigRecoveryFixture) nameClientCertificate(name string) (renew func()) {
	f.t.Helper()
	certificate, key := filepath.Join(f.dir, name+".crt"), filepath.Join(f.dir, name+".key")
	renew = func() {
		require.NoError(f.t, os.WriteFile(certificate, testCertificate(f.t), 0o600))
		require.NoError(f.t, os.WriteFile(key, []byte(time.Now().String()), 0o600))
	}
	renew()
	f.rewrite(name, func(content *clientcmdapi.Config) {
		content.AuthInfos["test-user"].ClientCertificate, content.AuthInfos["test-user"].ClientKey = certificate, key
	})
	return renew
}

func testCertificate(t *testing.T) []byte {
	server := httptest.NewUnstartedServer(nil)
	server.StartTLS()
	defer server.Close()
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
}

// A rebuild that fails, as during a network problem, must not take away data services
// that work, unless the user has replaced what they use. Only actions wait for a kubeconfig
// that cannot be used, because they could reach what it named before.
func TestFailedRebuildKeepsTheDataServices(t *testing.T) {
	changes := map[string]struct {
		apply       func(f *kubeconfigRecoveryFixture, renew func())
		actionsWait bool
	}{
		"nothing changed":            {apply: func(*kubeconfigRecoveryFixture, func()) {}},
		"client certificate renewed": {apply: func(_ *kubeconfigRecoveryFixture, renew func()) { renew() }},
		"kubeconfig half written": {actionsWait: true, apply: func(f *kubeconfigRecoveryFixture, _ func()) {
			require.NoError(f.t, os.WriteFile(f.path("open"), []byte("apiVersion: v1\nclusters: ["), 0o600))
		}},
		"kubeconfig written up to a file name": {actionsWait: true, apply: func(f *kubeconfigRecoveryFixture, _ func()) {
			f.rewrite("open", func(content *clientcmdapi.Config) { content.AuthInfos["test-user"].ClientCertificate += "t" })
		}},
	}
	for name, work := range rebuildWork {
		for change, test := range changes {
			t.Run(name+"/"+change, func(t *testing.T) {
				f := newKubeconfigRecoveryFixture(t, "open")
				renew := f.nameClientCertificate("open")
				services := f.gateDataServices()
				require.Nil(t, f.open("open"))
				f.requireServed("open")
				f.settle()
				id := clusterIDOf(f.tab("open"))
				serving := f.Refresh.getRefreshSubsystem(id)
				services.setFailure("open", errors.New("the server is too busy"))
				test.apply(f, renew)
				work(f, id)
				require.Same(t, serving, f.Refresh.getRefreshSubsystem(id))
				f.requireServed("open")
				if test.actionsWait {
					f.requireActionsWait("open")
					return
				}
				_, err := f.actionServer("open")
				require.NoError(t, err)
			})
		}
	}
}

// A rebuild reads the served Gateway API kinds again. When it cannot, it goes on with
// the kinds in use, or every Gateway view that works would go away. An edited
// kubeconfig can name another server, whose kinds are its own.
func TestRebuildThatCannotReadTheGatewayKindsKeepsThoseInUse(t *testing.T) {
	const httpRoute = "HTTPRoute"
	newServer := func(unreadable *atomic.Bool) *httptest.Server {
		answers := map[string]string{
			"/version":                           `{"major":"1","minor":"34","gitVersion":"v1.34.0"}`,
			"/api":                               `{"kind":"APIVersions","versions":["v1"]}`,
			"/api/v1":                            `{"kind":"APIResourceList","groupVersion":"v1","resources":[]}`,
			"/apis":                              `{"kind":"APIGroupList","apiVersion":"v1","groups":[{"name":"gateway.networking.k8s.io","versions":[{"groupVersion":"gateway.networking.k8s.io/v1","version":"v1"}]}]}`,
			"/apis/gateway.networking.k8s.io/v1": `{"kind":"APIResourceList","groupVersion":"gateway.networking.k8s.io/v1","resources":[{"name":"httproutes","kind":"HTTPRoute","namespaced":true,"verbs":["list"]}]}`,
		}
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			answer, known := answers[r.URL.Path]
			if !known || unreadable.Load() && strings.Contains(r.URL.Path, "gateway") {
				http.Error(w, "unavailable", http.StatusServiceUnavailable)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, answer)
		}))
		t.Cleanup(server.Close)
		return server
	}
	for name, work := range rebuildWork {
		for change, kept := range map[string]bool{"same server": true, "kubeconfig names another server": false} {
			t.Run(name+"/"+change, func(t *testing.T) {
				var unreadable atomic.Bool
				f := newKubeconfigRecoveryFixture(t, "open")
				f.pointAt("open", newServer(&unreadable))
				require.Nil(t, f.open("open"))
				f.requireServed("open")
				f.settle()
				id := clusterIDOf(f.tab("open"))
				serving := f.Refresh.getRefreshSubsystem(id)
				require.True(t, f.clients("open").gatewayAPIPresence.Has(httpRoute))

				unreadable.Store(true)
				if !kept {
					f.pointAt("open", newServer(&unreadable))
				}
				work(f, id)
				require.NotNil(t, f.Refresh.getRefreshSubsystem(id))
				require.NotSame(t, serving, f.Refresh.getRefreshSubsystem(id))
				require.Equal(t, kept, f.clients("open").gatewayAPIPresence.Has(httpRoute))
				require.NotNil(t, f.clients("open").gatewayClient)
			})
		}
	}
}

// Quitting and newer work cancel a rebuild. It must leave the data services to them.
func TestCancelledRebuildEndsNoDataServices(t *testing.T) {
	f := newKubeconfigRecoveryFixture(t, "open")
	require.Nil(t, f.open("open"))
	f.requireServed("open")
	f.settle()
	id := clusterIDOf(f.tab("open"))
	serving := f.Refresh.getRefreshSubsystem(id)
	f.gateDataServices().setFailure("open", context.Canceled)
	f.replaceCredentials("open")
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	require.False(t, f.Refresh.rebuildClusterSubsystem(cancelled, id))
	require.Same(t, serving, f.Refresh.getRefreshSubsystem(id))
}

// Other work can read an edited kubeconfig before the edit is reported, or while it is.
// If that work fails, the cluster must not go on with what the user has replaced.
func TestEditReadByAFailedRebuildIsApplied(t *testing.T) {
	for name, work := range rebuildWork {
		for when, reportedMeanwhile := range map[string]bool{"reported afterwards": false, "reported meanwhile": true} {
			t.Run(name+"/"+when, func(t *testing.T) {
				f := newKubeconfigRecoveryFixture(t, "edited")
				old, next := newAnsweringServer(t, http.StatusServiceUnavailable), newAnsweringServer(t, http.StatusServiceUnavailable)
				old.answers.Store(true)
				next.answers.Store(true)
				f.pointAt("edited", old.Server)
				services := f.gateDataServices()
				require.Nil(t, f.open("edited"))
				f.requireServed("edited")
				t.Cleanup(f.clients("edited").authManager.Shutdown)
				require.Equal(t, "edited", <-services.started)

				services.setFailure("edited", errors.New("the server is too busy"))
				hold, ended := make(chan struct{}), make(chan struct{})
				services.setHold("edited", hold)
				f.rewrite("edited", func(content *clientcmdapi.Config) { content.Clusters["test-cluster"].Server = next.URL })
				go func() { defer close(ended); work(f, clusterIDOf(f.tab("edited"))) }()
				require.Equal(t, "edited", <-services.started)
				services.setFailure("edited", nil)
				services.setHold("edited", nil)
				if reportedMeanwhile {
					f.Workspace.handleKubeconfigChange([]string{f.path("edited")})
				}
				close(hold)
				<-ended
				if !reportedMeanwhile {
					f.Workspace.handleKubeconfigChange([]string{f.path("edited")})
				}
				f.settle()
				f.reconnectAttempts()()
				f.requireServed("edited")
				require.Equal(t, next.URL, f.clients("edited").restConfig.Host)
			})
		}
	}
}

// Moving a cluster out of memory cancels its rebuild, which may have read an edit by
// then. When the user returns to the tab, it must not wait for the server they replaced.
func TestEditReadByACancelledRebuildIsAppliedOnReturn(t *testing.T) {
	f := newKubeconfigRecoveryFixture(t, "edited", "other")
	f.Refresh.spillRoot = t.TempDir()
	old, next := newAnsweringServer(t, http.StatusServiceUnavailable), newAnsweringServer(t, http.StatusServiceUnavailable)
	old.answers.Store(true)
	next.answers.Store(true)
	f.pointAt("edited", old.Server)
	services := f.gateDataServices()
	require.Nil(t, f.open("other", "edited"))
	f.requireServed("edited")
	f.requireServed("other")
	f.settle()
	t.Cleanup(f.clients("edited").authManager.Shutdown)
	for len(services.started) > 0 {
		<-services.started
	}

	id := clusterIDOf(f.tab("edited"))
	services.setHold("edited", make(chan struct{}))
	f.rewrite("edited", func(content *clientcmdapi.Config) { content.Clusters["test-cluster"].Server = next.URL })
	rebuild, cancel := context.WithCancel(t.Context())
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		f.Refresh.replaceOutdatedGeneration(rebuild, id, f.Refresh.getRefreshSubsystem(id), &clusterRebuildFailures{})
	}()
	require.Equal(t, "edited", <-services.started)
	f.coolForTest("edited", "other")
	cancel()
	<-ended
	services.setHold("edited", nil)
	f.Workspace.handleKubeconfigChange([]string{f.path("edited")})
	f.settle()

	old.answers.Store(false)
	f.Refresh.SetWindowVisibleCluster("app-a", id)
	f.reconnectAttempts()()
	require.Eventually(t, func() bool {
		return f.Refresh.clusterIsLive(id) && f.clients("edited").restConfig.Host == next.URL
	}, 5*time.Second, time.Millisecond)
	f.settle()
}

// The edit can name another server before its certificate is in place. The old server
// is gone by then, so its silence must not keep the app from using the new one.
func TestEditWhoseCertificateComesLaterLoadsByItself(t *testing.T) {
	f := newKubeconfigRecoveryFixture(t, "moved")
	old, next := newAnsweringServer(t, http.StatusServiceUnavailable), newAnsweringServer(t, http.StatusServiceUnavailable)
	old.answers.Store(true)
	next.answers.Store(true)
	f.pointAt("moved", old.Server)
	require.Nil(t, f.open("moved"))
	f.requireServed("moved")
	t.Cleanup(f.clients("moved").authManager.Shutdown)

	old.answers.Store(false)
	f.rewrite("moved", func(content *clientcmdapi.Config) {
		cluster := content.Clusters["test-cluster"]
		cluster.Server, cluster.InsecureSkipTLSVerify, cluster.CertificateAuthority = next.URL, false, "ca.crt"
	})
	f.Workspace.handleKubeconfigChange([]string{f.path("moved")})
	f.settle()
	require.Equal(t, ClusterStateReconnecting, f.state("moved"))

	require.NoError(t, os.WriteFile(filepath.Join(f.dir, "ca.crt"), testCertificate(t), 0o600))
	f.reconnectAttempts()()
	f.requireServed("moved")
	require.Equal(t, next.URL, f.clients("moved").restConfig.Host)
}

// Two identical CA files can rotate independently. The connection must follow
// the file the user selected, even before its contents change.
func TestActionsFollowTheNewCAFile(t *testing.T) {
	f := newKubeconfigRecoveryFixture(t, "edited")
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"major":"1","minor":"34"}`)
	}))
	t.Cleanup(server.Close)
	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	for _, file := range []string{"old.crt", "new.crt"} {
		require.NoError(t, os.WriteFile(f.path(file), cert, 0o600))
	}
	f.pointAt("edited", server)
	f.rewrite("edited", func(c *clientcmdapi.Config) {
		cluster := c.Clusters["test-cluster"]
		cluster.InsecureSkipTLSVerify, cluster.CertificateAuthority = false, "old.crt"
	})
	require.Nil(t, f.open("edited"))
	f.settle()
	f.requireServed("edited")
	t.Cleanup(f.clients("edited").authManager.Shutdown)

	f.pointAtServer("edited", server.URL, "new.crt")
	f.settle()
	f.requireServed("edited")
	deps, _, err := f.ClusterRuntime.ResolveClusterDependencies(clusterIDOf(f.tab("edited")))
	require.NoError(t, err)
	require.Equal(t, f.path("new.crt"), deps.RestConfig.CAFile)
	require.Empty(t, deps.RestConfig.CAData, "the transport must still reload the file")

	// The next edit is delayed, but it changes which file the client trusts.
	f.pointAtServer("edited", server.URL, "old.crt")
	f.requireActionsWait("edited")
}

// startAfter holds up the first work that ends older work of one cluster.
type startAfter struct {
	workspaceClusterRuntime
	clusterID        string
	once             sync.Once
	reached, proceed chan struct{}
}

func (r *startAfter) runClusterOperation(ctx context.Context, clusterID string, fn func(context.Context) error) error {
	if clusterID == r.clusterID {
		r.once.Do(func() { close(r.reached); <-r.proceed })
	}
	return r.workspaceClusterRuntime.runClusterOperation(ctx, clusterID, fn)
}

// A command can connect the edited tab just before the edit ends that work.
func TestEditThatEndsANewerConnectionConnectsTheTab(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newKubeconfigRecoveryFixture(t, "edited", "added")
		f.runtime.setBroken("edited", true)
		require.Nil(t, f.open("edited"))
		f.settle()
		f.runtime.setBroken("edited", false)
		late := &startAfter{workspaceClusterRuntime: f.runtime, clusterID: clusterIDOf(f.tab("edited")), reached: make(chan struct{}), proceed: make(chan struct{})}
		f.Workspace.clusterRuntime = late
		login := make(chan struct{})
		f.runtime.setGate("edited", login)
		f.edit("edited")
		<-late.reached
		require.Nil(t, f.open("edited", "added"))
		synctest.Wait()
		close(late.proceed)
		synctest.Wait()
		close(login)
		f.requireServed("edited")
	})
}

// Closing a tab whose context is gone ends the connections of the other tabs. They have
// to go on, one that an edit has started too.
func TestEditedClusterConnectsAlthoughAnotherContextGoesAway(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newKubeconfigRecoveryFixture(t, "edited", "removed")
		f.runtime.setBroken("edited", true)
		require.Nil(t, f.open("edited", "removed"))
		f.settle()
		f.runtime.setBroken("edited", false)
		login := make(chan struct{})
		f.runtime.setGate("edited", login)
		f.edit("edited")
		synctest.Wait()
		require.Equal(t, ClusterStateConnecting, f.state("edited"))
		require.NoError(t, os.Remove(f.path("removed")))
		f.Workspace.handleKubeconfigChange([]string{f.path("removed")})
		synctest.Wait()
		require.Empty(t, f.state("removed"))
		close(login)
		f.requireServed("edited")
	})
}

// The kubeconfig decides whether an edit concerns a cluster.
func TestKubeconfigEntriesOfACluster(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config")
	certificate, clientCertificate := filepath.Join(filepath.Dir(path), "ca.crt"), filepath.Join(filepath.Dir(path), "own.crt")
	original := clientcmdapi.Config{
		CurrentContext: "own",
		Contexts: map[string]*clientcmdapi.Context{
			"own": {Cluster: "own", AuthInfo: "own"}, "other": {Cluster: "other", AuthInfo: "other"},
		},
		Clusters: map[string]*clientcmdapi.Cluster{
			"own": {Server: "https://own", CertificateAuthority: "ca.crt"}, "other": {Server: "https://other"},
		},
		AuthInfos: map[string]*clientcmdapi.AuthInfo{"own": {Token: "own", ClientCertificate: "own.crt", ClientKey: "own.crt"}, "other": {Token: "other"}},
	}
	selection := kubeconfigSelection{Path: path, Context: "own"}
	for name, test := range map[string]struct {
		change func(*clientcmdapi.Config)
		same   bool
	}{
		"written again":   {change: func(*clientcmdapi.Config) {}, same: true},
		"another context": {change: func(c *clientcmdapi.Config) { c.CurrentContext = "other" }, same: true},
		"another cluster": {change: func(c *clientcmdapi.Config) { c.Clusters["other"].Server = "https://moved" }, same: true},
		"another user":    {change: func(c *clientcmdapi.Config) { delete(c.AuthInfos, "other"); delete(c.Contexts, "other") }, same: true},
		"its renewed client certificate": {change: func(*clientcmdapi.Config) {
			require.NoError(t, os.WriteFile(clientCertificate, []byte("renewed"), 0o600))
		}, same: true},
		"its server":                {change: func(c *clientcmdapi.Config) { c.Clusters["own"].Server = "https://moved" }},
		"its credentials":           {change: func(c *clientcmdapi.Config) { c.AuthInfos["own"].Token = "new" }},
		"its user":                  {change: func(c *clientcmdapi.Config) { c.Contexts["own"].AuthInfo = "other" }},
		"its certificate authority": {change: func(*clientcmdapi.Config) { require.NoError(t, os.WriteFile(certificate, []byte("new"), 0o600)) }},
		"the same CA file by absolute path": {change: func(c *clientcmdapi.Config) {
			c.Clusters["own"].CertificateAuthority = certificate
		}, same: true},
		"the same CA embedded in the kubeconfig": {change: func(c *clientcmdapi.Config) {
			c.Clusters["own"].CertificateAuthority = ""
			c.Clusters["own"].CertificateAuthorityData = []byte("old")
		}},
		"its context is gone": {change: func(c *clientcmdapi.Config) { delete(c.Contexts, "own") }},
		"its file is missing": {change: func(*clientcmdapi.Config) { require.NoError(t, os.Remove(certificate)) }},
	} {
		t.Run(strings.ReplaceAll(name, " ", "-"), func(t *testing.T) {
			require.NoError(t, os.WriteFile(certificate, []byte("old"), 0o600))
			require.NoError(t, os.WriteFile(clientCertificate, []byte("old"), 0o600))
			require.NoError(t, clientcmd.WriteToFile(original, path))
			runtime := newClusterRuntimeTestFixture(t).ClusterRuntime
			runtime.readKubeconfigForClients(selection)
			require.False(t, runtime.compareKubeconfig(selection).edited)
			changed := original.DeepCopy()
			test.change(changed)
			require.NoError(t, clientcmd.WriteToFile(*changed, path))
			require.Equal(t, test.same, !runtime.compareKubeconfig(selection).edited)
		})
	}
}

// actionServer returns the server that an action on the cluster would reach. Clients
// built without a server have none.
func (f *kubeconfigRecoveryFixture) actionServer(name string) (string, error) {
	deps, _, err := f.ClusterRuntime.ResolveClusterDependencies(clusterIDOf(f.tab(name)))
	if err != nil {
		return "", err
	}
	if deps.RestConfig == nil {
		return "", nil
	}
	return deps.RestConfig.Host, nil
}

func (f *kubeconfigRecoveryFixture) requireActionsWait(name string) {
	f.t.Helper()
	_, err := f.actionServer(name)
	require.Error(f.t, err, "an action would reach the server that the user replaced")
	require.Equal(f.t, errorstatus.ReasonClusterNotReady, errorstatus.Classify(err).Reason)
	// transientPermissionErrors.ts knows by these words that this denies nothing.
	require.Regexp(f.t, `\bcluster\b.*\bnot active\b`, err.Error())
}

// The user has replaced the server, so a save from an open editor, or any other action,
// must not reach the old one, however long the new one takes to be usable.
func TestActionsNeverReachTheServerThatAnEditReplaced(t *testing.T) {
	for name, needsCertificate := range map[string]bool{"while the new one loads": false, "while the new one cannot be used": true} {
		t.Run(name, func(t *testing.T) {
			f := newKubeconfigRecoveryFixture(t, "edited")
			old, next := newAnsweringServer(t, http.StatusServiceUnavailable), newAnsweringServer(t, http.StatusServiceUnavailable)
			old.answers.Store(true)
			next.answers.Store(true)
			f.pointAt("edited", old.Server)
			services := f.gateDataServices()
			require.Nil(t, f.open("edited"))
			f.requireServed("edited")
			f.settle()
			t.Cleanup(f.clients("edited").authManager.Shutdown)
			server, err := f.actionServer("edited")
			require.NoError(t, err)
			require.Equal(t, old.URL, server)
			require.Equal(t, "edited", <-services.started)

			hold := make(chan struct{})
			load := sync.OnceFunc(func() { close(hold) })
			t.Cleanup(load)
			services.setHold("edited", hold)
			f.rewrite("edited", func(content *clientcmdapi.Config) {
				cluster := content.Clusters["test-cluster"]
				cluster.Server = next.URL
				if needsCertificate {
					cluster.InsecureSkipTLSVerify, cluster.CertificateAuthority = false, "ca.crt"
				}
			})
			f.Workspace.handleKubeconfigChange([]string{f.path("edited")})
			if needsCertificate {
				f.settle()
				f.reconnectAttempts()()
				f.requireActionsWait("edited")
				require.NoError(t, os.WriteFile(filepath.Join(f.dir, "ca.crt"), testCertificate(t), 0o600))
				load()
				f.reconnectAttempts()()
			} else {
				require.Equal(t, "edited", <-services.started)
				f.requireActionsWait("edited")
				load()
			}

			f.requireServed("edited")
			server, err = f.actionServer("edited")
			require.NoError(t, err)
			require.Equal(t, next.URL, server)
			f.settle()
		})
	}
}

// pointAtServer edits the server, and the file with its certificate authority if it
// names one, and reports the edit.
func (f *kubeconfigRecoveryFixture) pointAtServer(name, server, authority string) {
	f.t.Helper()
	f.rewrite(name, func(content *clientcmdapi.Config) {
		cluster := content.Clusters["test-cluster"]
		cluster.Server, cluster.InsecureSkipTLSVerify, cluster.CertificateAuthority = server, authority == "", authority
	})
	f.Workspace.handleKubeconfigChange([]string{f.path(name)})
}

// openOnServer opens a cluster whose data services the test controls.
func (f *kubeconfigRecoveryFixture) openOnServer(name string) (*dataServiceGate, *answeringServer) {
	f.t.Helper()
	server := newAnsweringServer(f.t, http.StatusServiceUnavailable)
	server.answers.Store(true)
	f.pointAt(name, server.Server)
	services := f.gateDataServices()
	require.Nil(f.t, f.open(name))
	f.requireServed(name)
	f.settle()
	f.t.Cleanup(f.clients(name).authManager.Shutdown)
	require.Equal(f.t, name, <-services.started)
	return services, server
}

// Other work for the cluster can end after an edit and connect to the server it read
// before. Actions must not reach that one either.
func TestActionsWaitForAnEditThatOtherWorkHasNotRead(t *testing.T) {
	for name, begin := range map[string]func(f *kubeconfigRecoveryFixture, id string){
		"an earlier edit loads": func(f *kubeconfigRecoveryFixture, _ string) {
			server := newAnsweringServer(f.t, http.StatusServiceUnavailable)
			server.answers.Store(true)
			f.pointAtServer("edited", server.URL, "")
			// As long after that edit as a user needs for the next one.
			f.Workspace.kubeconfigChangesMu.Lock()
			defer f.Workspace.kubeconfigChangesMu.Unlock()
			f.Workspace.kubeconfigChanges = nil
		},
		"the namespaces change": func(f *kubeconfigRecoveryFixture, id string) { f.Workspace.requestClusterScopeRebuild(id) },
		"it reconnects": func(f *kubeconfigRecoveryFixture, id string) {
			f.Refresh.teardownClusterSubsystem(id)
			f.ClusterRuntime.setClusterLifecycleState(id, ClusterStateReconnecting)
			attempt := f.reconnectAttempts()
			var attempts sync.WaitGroup
			attempts.Go(attempt)
			f.t.Cleanup(attempts.Wait)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newKubeconfigRecoveryFixture(t, "edited")
			services, _ := f.openOnServer("edited")
			hold := make(chan struct{})
			load := sync.OnceFunc(func() { close(hold) })
			t.Cleanup(load)
			services.setHold("edited", hold)
			begin(f, clusterIDOf(f.tab("edited")))
			require.Equal(t, "edited", <-services.started)

			next := newAnsweringServer(t, http.StatusServiceUnavailable)
			next.answers.Store(true)
			f.pointAtServer("edited", next.URL, "ca.crt")
			load()
			f.settle()
			for range 2 {
				f.requireActionsWait("edited")
				f.reconnectAttempts()()
			}

			require.NoError(t, os.WriteFile(filepath.Join(f.dir, "ca.crt"), testCertificate(t), 0o600))
			f.reconnectAttempts()()
			f.requireServed("edited")
			server, err := f.actionServer("edited")
			require.NoError(t, err)
			require.Equal(t, next.URL, server)
			f.settle()
		})
	}
}

// Edits that follow each other closely are applied later, but the user has replaced the
// server already.
func TestActionsWaitForAnEditThatIsAppliedLater(t *testing.T) {
	f := newKubeconfigRecoveryFixture(t, "edited")
	f.openOnServer("edited")
	second := newAnsweringServer(t, http.StatusServiceUnavailable)
	second.answers.Store(true)
	f.pointAtServer("edited", second.URL, "")
	f.settle()
	f.requireServed("edited")

	f.pointAtServer("edited", "https://third.invalid", "")
	f.requireActionsWait("edited")

	// Undoing it needs no new connection.
	f.pointAtServer("edited", second.URL, "")
	server, err := f.actionServer("edited")
	require.NoError(t, err)
	require.Equal(t, second.URL, server)
	f.settle()
}

// A drain keeps evicting pods on the server where it began, so it must be possible to
// stop it whatever has become of the kubeconfig.
func TestRunningDrainCanBeCancelledWhileActionsWait(t *testing.T) {
	f := newKubeconfigRecoveryFixture(t, "edited")
	require.Nil(t, f.open("edited"))
	f.requireServed("edited")
	f.settle()
	id, drains := clusterIDOf(f.tab("edited")), nodemaintenance.NewStore(5)
	operations := newApplicationOperationsCoordinator(f.ClusterRuntime, nil, drains, context.Background, nil, nil)
	job := drains.StartDrainForCluster("node-1", restypes.DrainNodeOptions{}, id, "edited")
	stopped := false
	drains.RegisterCancel(job.ID, func() { stopped = true })
	f.pointAtServer("edited", "https://next.invalid", "missing.crt")
	f.settle()
	f.requireActionsWait("edited")

	require.NoError(t, operations.CancelDrainNodeJob(id, job.ID))
	require.True(t, stopped)
}

// The new connection can take longer than a broken port forward keeps trying.
func TestPortForwardWaitsForAnEditedCluster(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newKubeconfigRecoveryFixture(t, "edited")
		require.Nil(t, f.open("edited"))
		f.settle()
		f.requireServed("edited")
		f.pointAtServer("edited", "https://next.invalid", "missing.crt")
		f.settle()
		f.requireActionsWait("edited")

		id := clusterIDOf(f.tab("edited"))
		operations := newApplicationOperationsCoordinator(f.ClusterRuntime, nil, nodemaintenance.NewStore(5), context.Background, nil, nil)
		session := &portForwardSessionInternal{
			PortForwardSession: PortForwardSession{
				ID: "forward", ClusterID: id, Target: *runtimeOperationTarget(id, "apps", "v1", "Deployment", "default", "web"), Status: PortForwardStatusActive,
			},
			stopChan: make(chan struct{}), readyChan: make(chan error, 1),
		}
		operations.portForwardSessions = map[string]*portForwardSessionInternal{session.ID: session}
		go operations.runPortForwarder(t.Context(), session)
		time.Sleep(10 * time.Minute)
		synctest.Wait()
		require.Equal(t, PortForwardStatusReconnecting, session.snapshot().Status)
		close(session.stopChan)
		synctest.Wait()
	})
}

// A user who undoes an edit that did not work gets back what they had.
func TestActionsWorkAgainOnceAnEditIsUndone(t *testing.T) {
	f := newKubeconfigRecoveryFixture(t, "edited")
	server := newAnsweringServer(t, http.StatusServiceUnavailable)
	server.answers.Store(true)
	f.pointAt("edited", server.Server)
	require.Nil(t, f.open("edited"))
	f.requireServed("edited")
	f.settle()
	t.Cleanup(f.clients("edited").authManager.Shutdown)
	content, err := os.ReadFile(f.path("edited"))
	require.NoError(t, err)
	f.rewrite("edited", func(content *clientcmdapi.Config) {
		cluster := content.Clusters["test-cluster"]
		cluster.InsecureSkipTLSVerify, cluster.CertificateAuthority = false, "missing.crt"
	})
	f.Workspace.handleKubeconfigChange([]string{f.path("edited")})
	f.settle()
	f.requireActionsWait("edited")

	require.NoError(t, os.WriteFile(f.path("edited"), content, 0o600))
	f.Workspace.applyScheduledKubeconfigChange(kubeconfigChangeKey{path: f.path("edited"), replaced: true})
	f.reconnectAttempts()()
	f.settle()
	f.requireServed("edited")
	_, err = f.actionServer("edited")
	require.NoError(t, err)
}

// Work that is under way when the edit is reported can take a while to end.
func TestActionsWaitAlreadyWhileAnEditWaitsForOtherWork(t *testing.T) {
	f := newKubeconfigRecoveryFixture(t, "edited")
	require.Nil(t, f.open("edited"))
	f.requireServed("edited")
	f.settle()
	started, work := make(chan struct{}), make(chan struct{})
	finish := sync.OnceFunc(func() { close(work) })
	t.Cleanup(finish)
	go func() {
		_ = f.ClusterRuntime.runBackgroundClusterOperation(context.Background(), clusterIDOf(f.tab("edited")), func(context.Context) error {
			close(started)
			<-work
			return nil
		})
	}()
	<-started

	f.edit("edited")
	f.requireActionsWait("edited")

	finish()
	f.settle()
	f.requireServed("edited")
	_, err := f.actionServer("edited")
	require.NoError(t, err)
}

// The window dropped every list the old account could not read, and asks for one again
// only when it hears that the permissions changed.
func TestEditedCredentialsAnnounceTheirPermissions(t *testing.T) {
	announcements := func(f *kubeconfigRecoveryFixture) *atomic.Int32 {
		var count atomic.Int32
		emit := f.Refresh.emitEventFn
		f.Refresh.emitEventFn = func(name string, args ...interface{}) {
			if name == clusterPermissionsChangedEventName {
				assert.Equal(f.t, []interface{}{ClusterPermissionsChangedEvent{ClusterID: clusterIDOf(f.tab("edited"))}}, args)
				count.Add(1)
			}
			if emit != nil {
				emit(name, args...)
			}
		}
		return &count
	}
	open := func(t *testing.T) (*kubeconfigRecoveryFixture, *dataServiceGate, *atomic.Int32) {
		f := newKubeconfigRecoveryFixture(t, "edited")
		services := f.gateDataServices()
		count := announcements(f)
		require.Nil(t, f.open("edited"))
		f.requireServed("edited")
		f.settle()
		return f, services, count
	}
	t.Run("once they are in use", func(t *testing.T) {
		f, _, count := open(t)
		id, gateway := clusterIDOf(f.tab("edited")), f.Refresh.resources.(*ResourceGateway)
		gateway.responseCacheStore(id, "details", "as the old account saw them", gateway.responseCacheGeneration())
		_, cached := gateway.responseCacheLookup(id, "details")
		require.True(t, cached)
		f.edit("edited")
		f.settle()
		f.requireServed("edited")
		require.EqualValues(t, 1, count.Load())
		_, cached = gateway.responseCacheLookup(id, "details")
		require.False(t, cached)
	})
	t.Run("once a later attempt succeeds", func(t *testing.T) {
		f := newKubeconfigRecoveryFixture(t, "edited")
		server := newAnsweringServer(t, http.StatusServiceUnavailable)
		server.answers.Store(true)
		f.pointAt("edited", server.Server)
		services, count := f.gateDataServices(), announcements(f)
		require.Nil(t, f.open("edited"))
		f.requireServed("edited")
		f.settle()
		t.Cleanup(f.clients("edited").authManager.Shutdown)
		services.setFailure("edited", errors.New("the server is too busy"))
		f.edit("edited")
		f.settle()
		require.Zero(t, count.Load())
		services.setFailure("edited", nil)
		f.reconnectAttempts()()
		f.requireServed("edited")
		require.EqualValues(t, 1, count.Load())
	})
	// What was asked while actions waited got no answer, and no reconnect follows.
	t.Run("once an edit is undone before it was applied", func(t *testing.T) {
		f := newKubeconfigRecoveryFixture(t, "edited")
		f.openOnServer("edited")
		second := newAnsweringServer(t, http.StatusServiceUnavailable)
		second.answers.Store(true)
		f.pointAtServer("edited", second.URL, "")
		f.settle()
		f.requireServed("edited")
		count := announcements(f)

		f.pointAtServer("edited", "https://third.invalid", "")
		f.requireActionsWait("edited")
		require.Zero(t, count.Load())
		f.pointAtServer("edited", second.URL, "")
		_, err := f.actionServer("edited")
		require.NoError(t, err)
		require.EqualValues(t, 1, count.Load())
		f.settle()
	})
	// The sidebar starts over on this event, so it must not follow every rebuild.
	t.Run("but not when nothing was edited", func(t *testing.T) {
		f, _, count := open(t)
		require.NoError(t, f.Workspace.rebuildClusterTransport(f.ClusterRuntime.seedTransportIntent(clusterIDOf(f.tab("edited")))))
		f.requireServed("edited")
		require.Zero(t, count.Load())
	})
}

// A login helper cannot be interrupted, so it can outlast the time its connection has.
// If its tab closes only after that, nobody would ever end what it connects.
func TestLoginThatEndsAfterItsTimeAndItsTabConnectsNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newKubeconfigRecoveryFixture(t, "slow", "kept")
		login := make(chan struct{})
		f.runtime.setGate("slow", login)
		f.runtime.helper["slow"] = true
		require.Nil(t, f.open("kept", "slow"))
		synctest.Wait()
		time.Sleep(config.ClusterOperationTimeout + time.Second)
		require.Nil(t, f.open("kept"))
		synctest.Wait()

		close(login)
		f.settle()
		synctest.Wait()
		require.Nil(t, f.clients("slow"))
		require.Empty(t, f.state("slow"))
		f.requireServed("kept")
	})
}

// Without a closed tab the same login still connects.
func TestLoginThatEndsAfterItsTimeStillConnectsAnOpenTab(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newKubeconfigRecoveryFixture(t, "slow")
		login := make(chan struct{})
		f.runtime.setGate("slow", login)
		f.runtime.helper["slow"] = true
		require.Nil(t, f.open("slow"))
		synctest.Wait()
		time.Sleep(config.ClusterOperationTimeout + time.Second)
		close(login)
		f.settle()
		require.NotNil(t, f.clients("slow"))
	})
}
