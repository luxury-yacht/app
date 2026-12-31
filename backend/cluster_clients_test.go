package backend

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/luxury-yacht/app/backend/internal/authstate"
	"github.com/luxury-yacht/app/backend/internal/lifecycle"
	"github.com/luxury-yacht/app/backend/kind/streamrows"
	"github.com/luxury-yacht/app/backend/refresh/ingest"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/rest"
)

// A selection's signal closes before Go necessarily gets to run the goroutine
// that propagates its cancellation to a child operation.
type heldSelectionCancellation struct {
	context.Context
	release <-chan struct{}
}

func (c heldSelectionCancellation) AfterFunc(f func()) func() bool {
	return context.AfterFunc(c.Context, func() {
		<-c.release
		f()
	})
}

func TestRemovedSelectionCannotInstallBeforeCancellationReachesClientBuilder(t *testing.T) {
	runtime := newClusterRuntimeTestFixture(t).ClusterRuntime
	selection := kubeconfigSelection{Path: writeTestKubeconfig(t, "http://127.0.0.1"), Context: "test-context"}
	task := clusterClientCreateTask{selection: selection, meta: clusterMetaForSelection(selection)}
	done, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	parent := heldSelectionCancellation{Context: lifecycle.Context(done), release: release}
	err := runtime.createClusterClient(parent, task, func(opCtx context.Context, _ kubeconfigReading, meta ClusterMeta) (*clusterClients, error) {
		close(done)
		require.ErrorIs(t, parent.Err(), context.Canceled)
		require.NoError(t, opCtx.Err())
		return &clusterClients{meta: meta}, nil
	})
	require.NoError(t, err)
	require.Nil(t, runtime.clusterClientsForID(task.meta.ID))
}

func TestClosingDuringClientSetupCannotRestoreDiagnostics(t *testing.T) {
	runtime := newClusterRuntimeTestFixture(t).ClusterRuntime
	selection := kubeconfigSelection{Path: writeTestKubeconfig(t, "http://127.0.0.1:1"), Context: "test-context"}
	task := clusterClientCreateTask{selection: selection, meta: clusterMetaForSelection(selection)}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	err := runtime.createClusterClient(ctx, task, func(opCtx context.Context, reading kubeconfigReading, meta ClusterMeta) (*clusterClients, error) {
		// Retirement can finish while a kubeconfig read is still in progress.
		cancel()
		runtime.retireClusterSession(meta.ID)
		return runtime.buildClusterClientsWithContext(opCtx, reading, meta)
	})
	require.NoError(t, err)
	diagnostics, err := runtime.GetKubernetesAPIClientDiagnostics()
	require.NoError(t, err)
	require.Empty(t, diagnostics)
	require.Nil(t, runtime.clusterClientsForID(task.meta.ID))
}

func TestRateLimitsChangedDuringPreflightReachTheConnectingClient(t *testing.T) {
	runtime := newClusterRuntimeTestFixture(t).ClusterRuntime
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/version" {
			runtime.SetKubernetesClientRateLimits(111, 333)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"major":"1","minor":"30"}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()
	selection := kubeconfigSelection{Path: writeTestKubeconfig(t, server.URL), Context: "test-context"}
	task := clusterClientCreateTask{selection: selection, meta: clusterMetaForSelection(selection)}
	require.NoError(t, runtime.createClusterClient(t.Context(), task, runtime.buildClusterClientsWithContext))
	defer runtime.stopAuthRecovery()

	deps, ok := runtime.resourceDependenciesForClusterID(task.meta.ID)
	require.True(t, ok)
	require.Equal(t, float32(111), deps.RestConfig.RateLimiter.QPS())
	rows, err := runtime.GetKubernetesAPIClientDiagnostics()
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, 111, rows[0].ConfiguredQPS)
	require.Equal(t, 333, rows[0].ConfiguredBurst)

	// A consumer can still be copying the config as a preference changes.
	runtime.SetKubernetesClientRateLimits(222, 444)
	require.Equal(t, float32(111), deps.RestConfig.QPS)
	require.Equal(t, 333, deps.RestConfig.Burst)
	require.Equal(t, float32(222), deps.RestConfig.RateLimiter.QPS())
}

func TestAuthFailureDuringGatewayDiscoveryUsesSelectedKubeconfigProbe(t *testing.T) {
	runtime := newClusterRuntimeTestFixture(t).ClusterRuntime
	settled := make(chan authstate.State, 1)
	manager := authstate.New(authstate.Config{
		MaxAttempts:     1,
		BackoffSchedule: []time.Duration{0},
		OnStateChange: func(state authstate.State, _ authstate.FailureDiagnostic) {
			if state == authstate.StateInvalid || state == authstate.StateValid {
				settled <- state
			}
		},
	})
	defer manager.Shutdown()

	// A concurrent request can fail while the replacement clients are still
	// discovering resources. Hold discovery open until the first probe settles.
	observed := make(chan authstate.State, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api" {
			reportTestAuthFailure(manager, "expired credentials")
			select {
			case verdict := <-settled:
				observed <- verdict
			case <-time.After(2 * time.Second):
				t.Error("recovery did not settle during discovery")
			}
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()
	selection := kubeconfigSelection{Path: writeTestKubeconfig(t, server.URL), Context: "test-context"}
	_, err := runtime.buildClusterClientsWithManager(context.Background(), readKubeconfig(selection), clusterMetaForSelection(selection), manager)
	require.NoError(t, err)
	require.Len(t, observed, 1)
	require.Equal(t, authstate.StateInvalid, <-observed)
}

// writeTestKubeconfig writes a kubeconfig pointing at the given server URL and
// returns its path. The context is named "test-context".
func writeTestKubeconfig(t *testing.T, serverURL string) string {
	t.Helper()
	configPath := filepath.Join(t.TempDir(), "config")
	kubeconfig := fmt.Sprintf(`apiVersion: v1
clusters:
- cluster:
    server: %s
  name: test-cluster
contexts:
- context:
    cluster: test-cluster
    user: test-user
  name: test-context
current-context: test-context
kind: Config
preferences: {}
users:
- name: test-user
  user:
    token: test-token
`, serverURL)
	require.NoError(t, os.WriteFile(configPath, []byte(kubeconfig), 0o600))
	return configPath
}

// TestBuildClusterClientsWithManagerWiresTransportToProvidedManager pins the
// rebuild contract: when an existing auth manager is supplied, the built
// clients' HTTP transports must report auth failures to THAT manager — not to
// a manager that is created internally and then discarded. A 401 seen by the
// transport must therefore transition the provided manager.
func TestBuildClusterClientsWithManagerWiresTransportToProvidedManager(t *testing.T) {
	var unauthorized bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if unauthorized {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"major":"1","minor":"30"}`))
	}))
	defer server.Close()

	app := newClusterRuntimeTestFixture(t)
	configPath := writeTestKubeconfig(t, server.URL)

	mgr := authstate.New(authstate.Config{MaxAttempts: 0})
	defer mgr.Shutdown()

	clients, err := app.ClusterRuntime.buildClusterClientsWithManager(
		context.Background(),
		readKubeconfig(kubeconfigSelection{Path: configPath, Context: "test-context"}),
		ClusterMeta{ID: "test-cluster", Name: "Test Cluster"},
		mgr,
	)
	require.NoError(t, err)
	require.Same(t, mgr, clients.authManager, "built clients must track the provided manager")
	require.True(t, mgr.IsValid(), "healthy preflight must leave the provided manager valid")

	// A 401 through the built clientset must be reported to the provided manager.
	unauthorized = true
	_, err = clients.client.Discovery().RESTClient().Get().AbsPath("/version").DoRaw(context.Background())
	require.Error(t, err)

	state, _ := mgr.State()
	require.Equal(t, authstate.StateInvalid, state,
		"transport must report the 401 to the provided manager")
}

func TestRetiredClientsCannotReportAuthFailureOnTheReplacement(t *testing.T) {
	runtime := newClusterRuntimeTestFixture(t).ClusterRuntime
	manager := authstate.New(authstate.Config{MaxAttempts: 0})
	defer manager.Shutdown()
	started, release := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow" {
			close(started)
			<-release
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"major":"1","minor":"30"}`))
	}))
	defer server.Close()
	selection := kubeconfigSelection{Path: writeTestKubeconfig(t, server.URL), Context: "test-context"}
	meta := clusterMetaForSelection(selection)
	build := func() *clusterClients {
		clients, err := runtime.buildClusterClientsWithManager(t.Context(), readKubeconfig(selection), meta, manager)
		require.NoError(t, err)
		return clients
	}
	old := build()
	runtime.sessions.seedClient(meta.ID, old)
	current := build()
	result := make(chan error, 1)
	go func() {
		_, err := old.client.Discovery().RESTClient().Get().AbsPath("/slow").DoRaw(t.Context())
		result <- err
	}()
	<-started
	replaced := runtime.replaceClusterClient(meta.ID, old, current)
	close(release)
	require.True(t, replaced)
	require.Error(t, <-result)
	_, err := current.client.Discovery().RESTClient().Get().AbsPath("/version").DoRaw(t.Context())
	require.NoError(t, err)
	require.True(t, manager.IsValid())
}

// TestBuildClusterClientsWithManagerLeavesReusedManagerRunningOnError pins the
// error-path contract: a build failure must not shut down a manager it does
// not own — the previous clients still reference it.
func TestBuildClusterClientsWithManagerLeavesReusedManagerRunningOnError(t *testing.T) {
	app := newClusterRuntimeTestFixture(t)

	mgr := authstate.New(authstate.Config{
		MaxAttempts:     1,
		BackoffSchedule: []time.Duration{0},
		RecoveryTest:    func() error { return nil },
	})
	defer mgr.Shutdown()

	_, err := app.ClusterRuntime.buildClusterClientsWithManager(
		context.Background(),
		readKubeconfig(kubeconfigSelection{Path: filepath.Join(t.TempDir(), "missing"), Context: "nope"}),
		ClusterMeta{ID: "test-cluster", Name: "Test Cluster"},
		mgr,
	)
	require.Error(t, err)

	// The manager's recovery machinery must still be alive: a failure must
	// recover to valid via the always-succeeding RecoveryTest. A shut-down
	// manager would stay stuck in recovering.
	reportTestAuthFailure(mgr, "test failure")
	require.Eventually(t, func() bool {
		return mgr.IsValid()
	}, time.Second, 5*time.Millisecond, "reused manager must not be shut down by a failed build")
}

// TestProtobufRestConfigNegotiatesProtobufWithJSONFallback pins the content-type
// contract for the built-in typed clients: request Protobuf (smaller + cheaper to
// decode than JSON for the initial-sync window), but ACCEPT JSON so any endpoint that
// cannot serve protobuf (CRDs, third-party metrics adapters) degrades to exactly the
// old behavior. The helper must copy, never mutate, the shared base config — the
// dynamic and gateway clients keep using the base and must stay JSON.
func TestProtobufRestConfigNegotiatesProtobufWithJSONFallback(t *testing.T) {
	base := &rest.Config{Host: "https://cluster.example"}

	cfg := protobufRestConfig(base)

	if cfg == base {
		t.Fatal("protobufRestConfig must return a copy, not the shared base config")
	}
	if base.ContentType != "" || base.AcceptContentTypes != "" {
		t.Fatalf("the shared base config must stay untouched (dynamic/gateway clients use it), got ContentType=%q AcceptContentTypes=%q",
			base.ContentType, base.AcceptContentTypes)
	}
	if cfg.ContentType != "application/vnd.kubernetes.protobuf" {
		t.Fatalf("ContentType = %q, want protobuf", cfg.ContentType)
	}
	if cfg.AcceptContentTypes != "application/vnd.kubernetes.protobuf,application/json" {
		t.Fatalf("AcceptContentTypes = %q, want protobuf with a JSON fallback", cfg.AcceptContentTypes)
	}
	if cfg.Host != base.Host {
		t.Fatalf("the copy must retain the base config's fields, Host = %q", cfg.Host)
	}
}

// Owned reflectors list through the cluster clientset's typed RESTClients
// (ingest.IngestManager.restClientFor), which, unlike generated typed clients,
// do not ask for protobuf on their own. If that clientset were built from the
// base config, every reflector would silently decode JSON, several times slower
// than protobuf at intake. A production reflector's LIST must ask for protobuf.
func TestOwnedReflectorListsNegotiateProtobuf(t *testing.T) {
	listAccept := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/api/v1/configmaps" {
			_, _ = w.Write([]byte(`{"major":"1","minor":"30"}`))
			return
		}
		if r.URL.Query().Get("watch") == "true" {
			// Hold the watch open until the reflector stops.
			w.WriteHeader(http.StatusOK)
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			return
		}
		select {
		case listAccept <- r.Header.Get("Accept"):
		default:
		}
		_, _ = w.Write([]byte(`{"kind":"ConfigMapList","apiVersion":"v1","metadata":{"resourceVersion":"1"},"items":[]}`))
	}))
	defer server.Close()

	app := newClusterRuntimeTestFixture(t)
	clients, err := app.ClusterRuntime.buildClusterClientsWithManager(
		context.Background(),
		readKubeconfig(kubeconfigSelection{Path: writeTestKubeconfig(t, server.URL), Context: "test-context"}),
		ClusterMeta{ID: "test-cluster", Name: "Test Cluster"},
		nil,
	)
	require.NoError(t, err)
	defer clients.authManager.Shutdown()

	// The production hand-off: the refresh subsystem disables WatchList and gives
	// clients.client to the ingest manager.
	require.NoError(t, ingest.DisableWatchList())
	manager := ingest.NewIngestManager(streamrows.ClusterMeta{ClusterID: "test-cluster", ClusterName: "Test Cluster"}, clients.client, nil, nil)
	manager.SetPermissionFilter(func(_ context.Context, group, resource, _ string) ingest.PartitionAccess {
		if group == "" && resource == "configmaps" {
			return ingest.PartitionAllowed
		}
		return ingest.PartitionDenied
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	manager.Start(ctx)
	defer manager.Stop()

	select {
	case accept := <-listAccept:
		require.True(t, strings.HasPrefix(accept, "application/vnd.kubernetes.protobuf"),
			"reflector LIST Accept = %q, want protobuf first", accept)
	case <-time.After(5 * time.Second):
		t.Fatal("the configmaps reflector never listed")
	}
}
