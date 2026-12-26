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
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/luxury-yacht/app/backend/refresh/domain"
	"github.com/luxury-yacht/app/backend/refresh/system"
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
		build := newRefreshSubsystemWithServices
		newRefreshSubsystemWithServices = func(ctx context.Context, cfg system.Config) (*system.Subsystem, error) {
			subsystem, err := build(ctx, cfg)
			subsystem.Registry = domain.New()
			return subsystem, err
		}
		t.Cleanup(func() { newRefreshSubsystemWithServices = build })
		f.Refresh.spillRoot = t.TempDir()
		f.Refresh.governorPolicy = system.GovernorPolicy{KeepWarm: 0}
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

// rebuildWork is work that can be the first to read a changed kubeconfig.
var rebuildWork = map[string]func(*kubeconfigRecoveryFixture, string){
	"transport rebuild": func(f *kubeconfigRecoveryFixture, id string) {
		assert.NoError(f.t, f.Workspace.rebuildClusterTransport(id, "timeout", nil))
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
// that work, unless the user has replaced what they use.
func TestFailedRebuildKeepsTheDataServices(t *testing.T) {
	changes := map[string]func(f *kubeconfigRecoveryFixture, renew func()){
		"nothing changed":            func(*kubeconfigRecoveryFixture, func()) {},
		"client certificate renewed": func(_ *kubeconfigRecoveryFixture, renew func()) { renew() },
		"kubeconfig half written": func(f *kubeconfigRecoveryFixture, _ func()) {
			require.NoError(f.t, os.WriteFile(f.path("open"), []byte("apiVersion: v1\nclusters: ["), 0o600))
		},
		"kubeconfig written up to a file name": func(f *kubeconfigRecoveryFixture, _ func()) {
			f.rewrite("open", func(content *clientcmdapi.Config) { content.AuthInfos["test-user"].ClientCertificate += "t" })
		},
	}
	for name, work := range rebuildWork {
		for change, apply := range changes {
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
				apply(f, renew)
				work(f, id)
				require.Same(t, serving, f.Refresh.getRefreshSubsystem(id))
				f.requireServed("open")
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
		AuthInfos: map[string]*clientcmdapi.AuthInfo{"own": {Token: "own", ClientCertificate: "own.crt"}, "other": {Token: "other"}},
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
		"its context is gone":       {change: func(c *clientcmdapi.Config) { delete(c.Contexts, "own") }},
		"its file is missing":       {change: func(*clientcmdapi.Config) { require.NoError(t, os.Remove(certificate)) }},
	} {
		t.Run(strings.ReplaceAll(name, " ", "-"), func(t *testing.T) {
			require.NoError(t, os.WriteFile(certificate, []byte("old"), 0o600))
			require.NoError(t, os.WriteFile(clientCertificate, []byte("old"), 0o600))
			require.NoError(t, clientcmd.WriteToFile(original, path))
			runtime := &ClusterRuntimeManager{}
			runtime.recordKubeconfigEntries(selection)
			require.True(t, runtime.kubeconfigEntriesUnchanged(selection))
			changed := original.DeepCopy()
			test.change(changed)
			require.NoError(t, clientcmd.WriteToFile(*changed, path))
			require.Equal(t, test.same, runtime.kubeconfigEntriesUnchanged(selection))
		})
	}
}
