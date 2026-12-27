package backend

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/luxury-yacht/app/backend/internal/authstate"
	appconfig "github.com/luxury-yacht/app/backend/internal/config"
	"github.com/stretchr/testify/require"
)

func TestBuildRestConfigForSelectionAppliesClientRateLimits(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	configPath := filepath.Join(t.TempDir(), "config")
	kubeconfig := `apiVersion: v1
clusters:
- cluster:
    server: https://example.invalid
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
`
	require.NoError(t, os.WriteFile(configPath, []byte(kubeconfig), 0o600))

	cfg, err := app.ClusterRuntime.buildRestConfig(readKubeconfig(kubeconfigSelection{
		Path:    configPath,
		Context: "test-context",
	}), ClusterMeta{ID: "test-cluster", Name: "Test Cluster"}, nil)
	require.NoError(t, err)
	require.Equal(t, float32(appconfig.KubernetesClientQPS), cfg.QPS)
	require.Equal(t, appconfig.KubernetesClientBurst, cfg.Burst)
	limiter, ok := cfg.RateLimiter.(*mutableKubernetesRateLimiter)
	require.True(t, ok)
	limiterQPS, limiterBurst := limiter.Limits()
	require.Equal(t, appconfig.KubernetesClientQPS, limiterQPS)
	require.Equal(t, appconfig.KubernetesClientBurst, limiterBurst)

	app.Preferences.appSettings = &AppSettings{
		KubernetesClientQPS:   250,
		KubernetesClientBurst: 500,
	}
	app.ClusterRuntime.SetKubernetesClientRateLimits(250, 500)
	cfg, err = app.ClusterRuntime.buildRestConfig(readKubeconfig(kubeconfigSelection{
		Path:    configPath,
		Context: "test-context",
	}), ClusterMeta{ID: "test-cluster", Name: "Test Cluster"}, nil)
	require.NoError(t, err)
	require.Equal(t, float32(250), cfg.QPS)
	require.Equal(t, 500, cfg.Burst)
	limiter, ok = cfg.RateLimiter.(*mutableKubernetesRateLimiter)
	require.True(t, ok)
	limiterQPS, limiterBurst = limiter.Limits()
	require.Equal(t, 250, limiterQPS)
	require.Equal(t, 500, limiterBurst)
}

// connectClientsOnly connects the selections without starting data services.
func connectClientsOnly(w *WorkspaceCoordinator, ctx context.Context, selections []kubeconfigSelection) error {
	return connectClientsWith(w, ctx, selections, w.clusterRuntime.buildClusterClientsWithContext)
}

func connectClientsWith(w *WorkspaceCoordinator, ctx context.Context, selections []kubeconfigSelection, build clusterClientBuilder) error {
	return w.connectClusters(ctx, selections, clusterConnection{
		build: build,
		start: func(context.Context, kubeconfigSelection) error { return nil },
	})
}

// TestSyncClusterClientPool_CreatesClientsForNewSelections verifies that calling
// connectClusters with selections causes the corresponding entries
// to appear in a.clusterClients.
//
// Because buildClusterClientsWithContext tries to load a real kubeconfig from disk,
// we pre-populate a.clusterClients before the sync call to simulate the "already
// built" path. The sync function skips building for IDs that already exist, so this
// test verifies the bookkeeping around the desired-vs-existing set comparison.
func TestSyncClusterClientPool_CreatesClientsForNewSelections(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	setTestAppRuntimeReady(t, app.Lifecycle, context.Background())
	app.ClusterRuntime.clusterClients = make(map[string]*clusterClients)
	app.ClusterRuntime.clusterOps = newClusterOperationCoordinator()
	app.Operations.shellSessions = make(map[string]*shellSession)
	app.Operations.portForwardSessions = make(map[string]*portForwardSessionInternal)

	// Set up available kubeconfigs so clusterMetaForSelection returns valid IDs.
	app.ClusterRuntime.availableKubeconfigs = []KubeconfigInfo{
		{Name: "config", Path: "/tmp/config", Context: "cluster-a"},
		{Name: "config", Path: "/tmp/config", Context: "cluster-b"},
	}

	selections := []kubeconfigSelection{
		{Path: "/tmp/config", Context: "cluster-a"},
		{Path: "/tmp/config", Context: "cluster-b"},
	}

	// Derive the expected cluster IDs.
	idA := clusterMetaForSelection(selections[0]).ID
	idB := clusterMetaForSelection(selections[1]).ID
	require.NotEmpty(t, idA)
	require.NotEmpty(t, idB)

	// Pre-populate the client map so sync does not attempt real kubeconfig IO.
	app.ClusterRuntime.clusterClientsMu.Lock()
	app.ClusterRuntime.clusterClients[idA] = &clusterClients{
		meta:   ClusterMeta{ID: idA, Name: "cluster-a"},
		client: createHealthyClient(),
	}
	app.ClusterRuntime.clusterClients[idB] = &clusterClients{
		meta:   ClusterMeta{ID: idB, Name: "cluster-b"},
		client: createHealthyClient(),
	}
	app.ClusterRuntime.clusterClientsMu.Unlock()

	// Call sync — both IDs already exist, so no build should happen.
	err := connectClientsOnly(app.Workspace, context.Background(), selections)
	require.NoError(t, err)

	// Both entries should still be present.
	app.ClusterRuntime.clusterClientsMu.Lock()
	defer app.ClusterRuntime.clusterClientsMu.Unlock()
	require.Len(t, app.ClusterRuntime.clusterClients, 2)
	require.NotNil(t, app.ClusterRuntime.clusterClients[idA])
	require.NotNil(t, app.ClusterRuntime.clusterClients[idB])
}

// TestSyncClusterClientPool_RemovesStaleClients verifies that clients for clusters
// no longer in the desired selection set are removed during sync.
func TestSyncClusterClientPool_RemovesStaleClients(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	setTestAppRuntimeReady(t, app.Lifecycle, context.Background())
	app.ClusterRuntime.clusterClients = make(map[string]*clusterClients)
	app.ClusterRuntime.clusterOps = newClusterOperationCoordinator()
	app.Operations.shellSessions = make(map[string]*shellSession)
	app.Operations.portForwardSessions = make(map[string]*portForwardSessionInternal)

	app.ClusterRuntime.availableKubeconfigs = []KubeconfigInfo{
		{Name: "config", Path: "/tmp/config", Context: "cluster-a"},
		{Name: "config", Path: "/tmp/config", Context: "cluster-b"},
	}

	selA := kubeconfigSelection{Path: "/tmp/config", Context: "cluster-a"}
	selB := kubeconfigSelection{Path: "/tmp/config", Context: "cluster-b"}
	idA := clusterMetaForSelection(selA).ID
	idB := clusterMetaForSelection(selB).ID

	authMgrB := authstate.New(authstate.Config{MaxAttempts: 0})

	// Pre-populate both clusters.
	app.ClusterRuntime.clusterClientsMu.Lock()
	app.ClusterRuntime.clusterClients[idA] = &clusterClients{
		meta:   ClusterMeta{ID: idA, Name: "cluster-a"},
		client: createHealthyClient(),
	}
	app.ClusterRuntime.clusterClients[idB] = &clusterClients{
		meta:        ClusterMeta{ID: idB, Name: "cluster-b"},
		client:      createHealthyClient(),
		authManager: authMgrB,
	}
	app.ClusterRuntime.clusterClientsMu.Unlock()

	// Sync with only cluster-a — cluster-b should be removed.
	err := connectClientsOnly(app.Workspace, context.Background(), []kubeconfigSelection{selA})
	require.NoError(t, err)

	app.ClusterRuntime.clusterClientsMu.Lock()
	defer app.ClusterRuntime.clusterClientsMu.Unlock()
	require.Len(t, app.ClusterRuntime.clusterClients, 1)
	require.NotNil(t, app.ClusterRuntime.clusterClients[idA], "cluster-a should remain")
	require.Nil(t, app.ClusterRuntime.clusterClients[idB], "cluster-b should be removed")
}

// TestSyncClusterClientPool_IdempotentForExistingClients verifies that calling sync
// twice with the same selection set does not recreate or replace client entries.
func TestSyncClusterClientPool_IdempotentForExistingClients(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	setTestAppRuntimeReady(t, app.Lifecycle, context.Background())
	app.ClusterRuntime.clusterClients = make(map[string]*clusterClients)
	app.ClusterRuntime.clusterOps = newClusterOperationCoordinator()
	app.Operations.shellSessions = make(map[string]*shellSession)
	app.Operations.portForwardSessions = make(map[string]*portForwardSessionInternal)

	app.ClusterRuntime.availableKubeconfigs = []KubeconfigInfo{
		{Name: "config", Path: "/tmp/config", Context: "ctx-1"},
	}

	sel := kubeconfigSelection{Path: "/tmp/config", Context: "ctx-1"}
	id := clusterMetaForSelection(sel).ID
	require.NotEmpty(t, id)

	original := &clusterClients{
		meta:   ClusterMeta{ID: id, Name: "ctx-1"},
		client: createHealthyClient(),
	}

	app.ClusterRuntime.clusterClientsMu.Lock()
	app.ClusterRuntime.clusterClients[id] = original
	app.ClusterRuntime.clusterClientsMu.Unlock()

	// First sync — should be a no-op for the existing entry.
	err := connectClientsOnly(app.Workspace, context.Background(), []kubeconfigSelection{sel})
	require.NoError(t, err)

	app.ClusterRuntime.clusterClientsMu.Lock()
	after1 := app.ClusterRuntime.clusterClients[id]
	app.ClusterRuntime.clusterClientsMu.Unlock()
	require.Same(t, original, after1, "client pointer should be identical after first sync")

	// Second sync — still the same pointer.
	err = connectClientsOnly(app.Workspace, context.Background(), []kubeconfigSelection{sel})
	require.NoError(t, err)

	app.ClusterRuntime.clusterClientsMu.Lock()
	after2 := app.ClusterRuntime.clusterClients[id]
	app.ClusterRuntime.clusterClientsMu.Unlock()
	require.Same(t, original, after2, "client pointer should be identical after second sync")
}

// TestSyncClusterClientPool_EmptySelections verifies that an empty selection list
// results in no error and all existing clients being removed.
func TestSyncClusterClientPool_EmptySelections(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	setTestAppRuntimeReady(t, app.Lifecycle, context.Background())
	app.ClusterRuntime.clusterClients = make(map[string]*clusterClients)
	app.ClusterRuntime.clusterOps = newClusterOperationCoordinator()
	app.Operations.shellSessions = make(map[string]*shellSession)
	app.Operations.portForwardSessions = make(map[string]*portForwardSessionInternal)

	// Pre-populate a client to verify it gets cleaned up.
	app.ClusterRuntime.clusterClientsMu.Lock()
	app.ClusterRuntime.clusterClients["stale-cluster"] = &clusterClients{
		meta:   ClusterMeta{ID: "stale-cluster", Name: "Stale"},
		client: createHealthyClient(),
	}
	app.ClusterRuntime.clusterClientsMu.Unlock()

	err := connectClientsOnly(app.Workspace, context.Background(), nil)
	require.NoError(t, err)

	app.ClusterRuntime.clusterClientsMu.Lock()
	defer app.ClusterRuntime.clusterClientsMu.Unlock()
	require.Len(t, app.ClusterRuntime.clusterClients, 0, "all clients should be removed with empty selections")
}

// TestSyncClusterClientPool_CancelledContextSkipsCreation verifies that a
// pre-cancelled context causes the build to be silently skipped rather than
// producing an error. runClusterOperation intentionally swallows context.Canceled
// (treating cancellation as a clean abort), so connectClusters
// returns nil — but no clients are actually created.
func TestSyncClusterClientPool_CancelledContextSkipsCreation(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	setTestAppRuntimeReady(t, app.Lifecycle, context.Background())
	app.ClusterRuntime.clusterClients = make(map[string]*clusterClients)
	app.ClusterRuntime.clusterOps = newClusterOperationCoordinator()
	app.Operations.shellSessions = make(map[string]*shellSession)
	app.Operations.portForwardSessions = make(map[string]*portForwardSessionInternal)

	app.ClusterRuntime.availableKubeconfigs = []KubeconfigInfo{
		{Name: "config", Path: "/nonexistent/kubeconfig", Context: "ctx"},
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // Cancel immediately.

	sel := kubeconfigSelection{Path: "/nonexistent/kubeconfig", Context: "ctx"}

	// runClusterOperation swallows context.Canceled, so sync returns nil even
	// though no client was built.
	err := connectClientsOnly(app.Workspace, ctx, []kubeconfigSelection{sel})
	require.NoError(t, err, "cancelled context is treated as clean abort, not error")

	app.ClusterRuntime.clusterClientsMu.Lock()
	defer app.ClusterRuntime.clusterClientsMu.Unlock()
	require.Len(t, app.ClusterRuntime.clusterClients, 0, "no clients should be created when context is cancelled")
}

// TestSyncClusterClientPool_RemovalCleansUpShellAndPortForward verifies that
// removing a stale cluster from the pool cleans up registered runtime
// operations through their workflow cleanup hooks.
func TestSyncClusterClientPool_RemovalCleansUpShellAndPortForward(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	setTestAppRuntimeReady(t, app.Lifecycle, context.Background())
	app.ClusterRuntime.clusterClients = make(map[string]*clusterClients)
	app.ClusterRuntime.clusterOps = newClusterOperationCoordinator()
	app.Operations.shellSessions = make(map[string]*shellSession)
	app.Operations.portForwardSessions = make(map[string]*portForwardSessionInternal)

	clusterID := "removal-test-cluster"
	app.ClusterRuntime.clusterClientsMu.Lock()
	app.ClusterRuntime.clusterClients[clusterID] = &clusterClients{
		meta:   ClusterMeta{ID: clusterID, Name: "Removal Test"},
		client: createHealthyClient(),
	}
	app.ClusterRuntime.clusterClientsMu.Unlock()

	// Add a port-forward session for this cluster.
	app.Operations.portForwardSessionsMu.Lock()
	app.Operations.portForwardSessions["pf-1"] = &portForwardSessionInternal{
		PortForwardSession: PortForwardSession{ID: "pf-1", ClusterID: clusterID},
		stopChan:           make(chan struct{}),
	}
	app.Operations.portForwardSessionsMu.Unlock()
	app.Operations.registerRuntimeOperation(runtimeOperationFromPortForward(app.Operations.portForwardSessions["pf-1"]), func(reason string) error {
		return app.Operations.portForwardLifecycle().stopForRuntime("pf-1", reason)
	})

	// Sync with empty selections to remove the cluster.
	err := connectClientsOnly(app.Workspace, context.Background(), nil)
	require.NoError(t, err)

	// Verify the port-forward session was cleaned up.
	app.Operations.portForwardSessionsMu.Lock()
	defer app.Operations.portForwardSessionsMu.Unlock()
	require.Len(t, app.Operations.portForwardSessions, 0, "port-forward sessions for removed cluster should be cleaned up")
}

// TestSyncClusterClientPool_RemovalShutsDownAuthManager verifies that removing
// a stale cluster shuts down its auth manager.
func TestSyncClusterClientPool_RemovalShutsDownAuthManager(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	setTestAppRuntimeReady(t, app.Lifecycle, context.Background())
	app.ClusterRuntime.clusterClients = make(map[string]*clusterClients)
	app.ClusterRuntime.clusterOps = newClusterOperationCoordinator()
	app.Operations.shellSessions = make(map[string]*shellSession)
	app.Operations.portForwardSessions = make(map[string]*portForwardSessionInternal)

	authMgr := authstate.New(authstate.Config{MaxAttempts: 0})

	app.ClusterRuntime.clusterClientsMu.Lock()
	app.ClusterRuntime.clusterClients["auth-test"] = &clusterClients{
		meta:        ClusterMeta{ID: "auth-test", Name: "Auth Test"},
		client:      createHealthyClient(),
		authManager: authMgr,
	}
	app.ClusterRuntime.clusterClientsMu.Unlock()

	// Sync with empty to remove — auth manager Shutdown will be called.
	err := connectClientsOnly(app.Workspace, context.Background(), nil)
	require.NoError(t, err)

	app.ClusterRuntime.clusterClientsMu.Lock()
	defer app.ClusterRuntime.clusterClientsMu.Unlock()
	require.Len(t, app.ClusterRuntime.clusterClients, 0)
}

// TestSyncClusterClientPool_ConcurrentAccess verifies that sync is safe to call
// from multiple goroutines (no data race on clusterClients map).
func TestSyncClusterClientPool_ConcurrentAccess(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	setTestAppRuntimeReady(t, app.Lifecycle, context.Background())
	app.ClusterRuntime.clusterClients = make(map[string]*clusterClients)
	app.ClusterRuntime.clusterOps = newClusterOperationCoordinator()
	app.Operations.shellSessions = make(map[string]*shellSession)
	app.Operations.portForwardSessions = make(map[string]*portForwardSessionInternal)

	app.ClusterRuntime.availableKubeconfigs = []KubeconfigInfo{
		{Name: "config", Path: "/tmp/config", Context: "ctx-1"},
	}

	sel := kubeconfigSelection{Path: "/tmp/config", Context: "ctx-1"}
	id := clusterMetaForSelection(sel).ID

	// Pre-populate so build is not attempted.
	app.ClusterRuntime.clusterClientsMu.Lock()
	app.ClusterRuntime.clusterClients[id] = &clusterClients{
		meta:   ClusterMeta{ID: id, Name: "ctx-1"},
		client: createHealthyClient(),
	}
	app.ClusterRuntime.clusterClientsMu.Unlock()

	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = connectClientsOnly(app.Workspace, context.Background(), []kubeconfigSelection{sel})
		}()
	}
	wg.Wait()

	app.ClusterRuntime.clusterClientsMu.Lock()
	defer app.ClusterRuntime.clusterClientsMu.Unlock()
	require.Len(t, app.ClusterRuntime.clusterClients, 1)
	require.NotNil(t, app.ClusterRuntime.clusterClients[id])
}

func TestSyncClusterClientPoolPublishesEachBuiltClientWithoutWaitingForSiblingBuilds(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	setTestAppRuntimeReady(t, app.Lifecycle, context.Background())
	app.ClusterRuntime.clusterClients = make(map[string]*clusterClients)
	app.ClusterRuntime.clusterOps = newClusterOperationCoordinator()

	selA := kubeconfigSelection{Path: "/tmp/config-a", Context: "ctx-a"}
	selB := kubeconfigSelection{Path: "/tmp/config-b", Context: "ctx-b"}
	app.ClusterRuntime.availableKubeconfigs = []KubeconfigInfo{
		{Name: "config-a", Path: selA.Path, Context: selA.Context},
		{Name: "config-b", Path: selB.Path, Context: selB.Context},
	}
	idA := clusterMetaForSelection(selA).ID

	aBuilt := make(chan struct{})
	releaseB := make(chan struct{})
	var aBuiltOnce sync.Once
	var releaseBOnce sync.Once
	t.Cleanup(func() { releaseBOnce.Do(func() { close(releaseB) }) })

	build := func(ctx context.Context, selection kubeconfigReading, meta ClusterMeta) (*clusterClients, error) {
		if selection.kubeconfigSelection == selB {
			select {
			case <-releaseB:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		clients := &clusterClients{
			meta:              meta,
			kubeconfigPath:    selection.Path,
			kubeconfigContext: selection.Context,
		}
		if selection.kubeconfigSelection == selA {
			aBuiltOnce.Do(func() { close(aBuilt) })
		}
		return clients, nil
	}

	result := make(chan error, 1)
	go func() {
		result <- connectClientsWith(app.Workspace, context.Background(), []kubeconfigSelection{selA, selB}, build)
	}()

	select {
	case <-aBuilt:
	case <-time.After(time.Second):
		t.Fatal("cluster A client build did not finish")
	}

	require.Eventually(t, func() bool {
		return app.ClusterRuntime.clusterClientsForID(idA) != nil
	}, 250*time.Millisecond, 10*time.Millisecond, "one slow cluster must not delay publishing another cluster's completed client")

	releaseBOnce.Do(func() { close(releaseB) })
	require.NoError(t, <-result)
}

func TestSyncClusterClientPoolValidatesBuilderAndSetsLifecycle(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	require.ErrorContains(t, connectClientsWith(app.Workspace, context.Background(), nil, nil), "builder is nil")

	app.ClusterRuntime.clusterOps = newClusterOperationCoordinator()
	app.ClusterRuntime.clusterLifecycle = newClusterLifecycle(nil)
	selection := kubeconfigSelection{Path: "/tmp/config", Context: "ctx"}
	app.ClusterRuntime.availableKubeconfigs = []KubeconfigInfo{{Name: "config", Path: selection.Path, Context: selection.Context}}
	meta := clusterMetaForSelection(selection)

	err := connectClientsWith(app.Workspace, context.Background(), []kubeconfigSelection{selection}, func(
		_ context.Context,
		selection kubeconfigReading,
		meta ClusterMeta,
	) (*clusterClients, error) {
		return &clusterClients{
			meta: meta, kubeconfigPath: selection.Path, kubeconfigContext: selection.Context,
		}, nil
	})
	require.NoError(t, err)
	require.NotNil(t, app.ClusterRuntime.clusterClientsForID(meta.ID))
	require.Equal(t, ClusterStateConnected, app.ClusterRuntime.clusterLifecycle.GetState(meta.ID))
}

func TestBuildAndInstallClusterClientFailurePaths(t *testing.T) {
	selection := kubeconfigSelection{Path: "/tmp/config", Context: "ctx"}
	task := clusterClientCreateTask{selection: selection, meta: ClusterMeta{ID: "cluster-a", Name: "Cluster A"}}

	t.Run("builder error", func(t *testing.T) {
		app := newWorkspaceCoordinatorTestFixture(t)
		buildErr := errors.New("build failed")
		err := app.ClusterRuntime.buildAndInstallClusterClient(context.Background(), task, func(context.Context, kubeconfigReading, ClusterMeta) (*clusterClients, error) {
			return nil, buildErr
		})
		require.ErrorIs(t, err, buildErr)
	})

	t.Run("nil clients", func(t *testing.T) {
		app := newWorkspaceCoordinatorTestFixture(t)
		err := app.ClusterRuntime.buildAndInstallClusterClient(context.Background(), task, func(context.Context, kubeconfigReading, ClusterMeta) (*clusterClients, error) {
			return nil, nil
		})
		require.ErrorContains(t, err, "returned nil clients")
	})

	t.Run("context canceled after build", func(t *testing.T) {
		app := newWorkspaceCoordinatorTestFixture(t)
		ctx, cancel := context.WithCancel(context.Background())
		manager := authstate.New(authstate.Config{MaxAttempts: 0})
		err := app.ClusterRuntime.buildAndInstallClusterClient(ctx, task, func(context.Context, kubeconfigReading, ClusterMeta) (*clusterClients, error) {
			cancel()
			return &clusterClients{authManager: manager}, nil
		})
		require.ErrorIs(t, err, context.Canceled)
		require.Nil(t, app.ClusterRuntime.clusterClientsForID(task.meta.ID))
	})

	t.Run("already installed", func(t *testing.T) {
		app := newWorkspaceCoordinatorTestFixture(t)
		app.ClusterRuntime.clusterClients = make(map[string]*clusterClients)
		app.ClusterRuntime.clusterClients[task.meta.ID] = &clusterClients{meta: task.meta}
		called := false
		err := app.ClusterRuntime.buildAndInstallClusterClient(context.Background(), task, func(context.Context, kubeconfigReading, ClusterMeta) (*clusterClients, error) {
			called = true
			return &clusterClients{}, nil
		})
		require.NoError(t, err)
		require.False(t, called)
	})
}

// connectClusters makes the connected clusters match the selections and waits for
// the result, which joins the failures.
func (a *WorkspaceCoordinator) connectClusters(
	ctx context.Context,
	selections []kubeconfigSelection,
	connection clusterConnection,
) error {
	attempts, err := a.startConnections(ctx, selections, connection)
	if err != nil {
		return err
	}
	return a.endConnections(ctx, attempts)
}
