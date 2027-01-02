/*
 * backend/cluster_auth_test.go
 *
 * Tests for per-cluster auth subsystem rebuild wiring.
 */

package backend

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/luxury-yacht/app/backend/internal/authstate"
	"github.com/luxury-yacht/app/backend/objectcatalog"
	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/resourcestream"
	"github.com/luxury-yacht/app/backend/refresh/snapshot"
	"github.com/luxury-yacht/app/backend/refresh/system"
	"github.com/stretchr/testify/require"
)

type recoveryStartFeedHub struct {
	started chan struct{}
	once    sync.Once
}

type blockingShutdownFeedHub struct {
	shutdownStarted chan struct{}
	releaseShutdown chan struct{}
	startOnce       sync.Once
	releaseOnce     sync.Once
}

func (*blockingShutdownFeedHub) Start(context.Context) error { return nil }
func (*blockingShutdownFeedHub) HasSynced(context.Context) bool {
	return true
}
func (*blockingShutdownFeedHub) ResourcesSettled([]string) bool { return true }
func (h *blockingShutdownFeedHub) Shutdown() error {
	h.startOnce.Do(func() { close(h.shutdownStarted) })
	<-h.releaseShutdown
	return nil
}

func (h *blockingShutdownFeedHub) release() {
	h.releaseOnce.Do(func() { close(h.releaseShutdown) })
}

func (h *recoveryStartFeedHub) Start(context.Context) error {
	h.once.Do(func() { close(h.started) })
	return nil
}

func (*recoveryStartFeedHub) HasSynced(context.Context) bool { return true }
func (*recoveryStartFeedHub) ResourcesSettled([]string) bool { return true }
func (*recoveryStartFeedHub) Shutdown() error                { return nil }

func (h *recoveryStartFeedHub) isStarted() bool {
	select {
	case <-h.started:
		return true
	default:
		return false
	}
}

// TestRebuildClusterSubsystemPreservesAuthManagerWiring reproduces the
// "zombie manager" failure: rebuildClusterSubsystem used to build new clients
// around a freshly created auth manager, shut that manager down, and swap the
// old manager onto the struct — leaving every rebuilt transport reporting to
// a dead manager. A 401 after any rebuild then blocked all traffic forever
// while the tracked manager stayed valid, so RetryClusterAuth was a no-op.
//
// The contract: after a rebuild, the clients stored for the cluster must
// track the SAME manager as before, and auth failures seen by the rebuilt
// transports must transition that manager.
func TestRebuildClusterSubsystemPreservesAuthManagerWiring(t *testing.T) {
	// The server rejects everything with 401: the rebuild's preflight check
	// reports the credential failure through the transport under test and
	// rebuildClusterSubsystem stops before building a refresh subsystem.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()

	app := newWorkspaceCoordinatorTestFixture(t)
	setTestAppRuntimeReady(t, app.signals, context.Background())
	configPath := writeTestKubeconfig(t, server.URL)

	app.ClusterRuntime.availableKubeconfigs = []KubeconfigInfo{
		{Name: "config", Path: configPath, Context: "test-context"},
	}
	app.Workspace.selectedKubeconfigs = []string{configPath + ":test-context"}

	meta := clusterMetaForSelection(kubeconfigSelection{Path: configPath, Context: "test-context"})
	require.NotEmpty(t, meta.ID)

	originalMgr := authstate.New(authstate.Config{MaxAttempts: 0})
	defer originalMgr.Shutdown()

	originalClients := &clusterClients{
		meta:              meta,
		kubeconfigPath:    configPath,
		kubeconfigContext: "test-context",
		authManager:       originalMgr,
	}
	app.ClusterRuntime.sessions.seedClients(map[string]*clusterClients{meta.ID: originalClients})

	app.Refresh.rebuildClusterSubsystem(context.Background(), meta.ID)

	rebuilt := app.ClusterRuntime.clusterClientsForID(meta.ID)
	require.NotNil(t, rebuilt)
	require.Same(t, originalClients, rebuilt,
		"a rebuild rejected by auth validation must leave the previous client generation installed")
	require.Same(t, originalMgr, rebuilt.authManager,
		"rebuild must keep tracking the original auth manager")

	// The preflight 401 travelled through the rebuilt transport; it must have
	// reached the original manager, not a discarded internal one.
	state, _ := originalMgr.State()
	require.Equal(t, authstate.StateInvalid, state,
		"auth failures seen by rebuilt transports must transition the tracked manager")
}

func TestRebuildClusterSubsystemGuardsMissingInputs(t *testing.T) {
	var nilRefresh *RefreshCoordinator
	nilRefresh.rebuildClusterSubsystem(context.Background(), "cluster-a")

	app := newWorkspaceCoordinatorTestFixture(t)
	app.Refresh.rebuildClusterSubsystem(context.Background(), "")
	app.Refresh.rebuildClusterSubsystem(context.Background(), "missing")

	app.ClusterRuntime.sessions.seedClients(make(map[string]*clusterClients))
	app.ClusterRuntime.sessions.seedClient("cluster-a", &clusterClients{meta: ClusterMeta{ID: "cluster-a", Name: "Cluster A"}})
	app.Refresh.rebuildClusterSubsystem(context.Background(), "cluster-a")
}

func TestClusterSubsystemRebuildHelperPaths(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	rebuild := clusterSubsystemRebuild{
		refresh: app.Refresh, clusterID: "cluster-a", clusterName: "Cluster A",
		selection:  kubeconfigSelection{Path: "/missing/config", Context: "ctx"},
		oldClients: &clusterClients{meta: ClusterMeta{ID: "cluster-a", Name: "Cluster A"}},
	}

	clients, ok := rebuild.rebuildClients(context.Background())
	require.False(t, ok)
	require.Nil(t, clients)

	_, err := app.Refresh.startRefreshGeneration(context.Background(), "cluster-a", nil)
	require.Error(t, err)
	_, err = app.Refresh.startRefreshGeneration(context.Background(), "cluster-a", &system.Subsystem{})
	require.Error(t, err)

	subsystems, order := refreshSubsystemTopology(map[string]*system.Subsystem{
		"cluster-b": {},
		"cluster-a": {},
	})
	require.Len(t, subsystems, 2)
	require.ElementsMatch(t, []string{"cluster-a", "cluster-b"}, order)

	setRefreshServiceReadyForTest(app.Refresh)
	app.Refresh.refreshAggregates.Store(&refreshAggregateHandlers{})
	require.NoError(t, rebuild.updateRefreshRouting(subsystems, order))

	rebuild.startObjectCatalog(&clusterClients{meta: rebuild.oldClients.meta})
}

func TestClusterClientsAuthInvalid(t *testing.T) {
	require.False(t, clusterClientsAuthInvalid(&clusterClients{}))
	require.True(t, clusterClientsAuthInvalid(&clusterClients{authFailedOnInit: true}))

	manager := authstate.New(authstate.Config{MaxAttempts: 0})
	t.Cleanup(manager.Shutdown)
	reportTestAuthFailure(manager, "expired")
	require.True(t, clusterClientsAuthInvalid(&clusterClients{authManager: manager}))
}

func TestQuickLoginWaitsForTheReplacementRouteBeforeResumingReads(t *testing.T) {
	const id = "cluster-a"
	app := newWorkspaceCoordinatorTestFixture(t)
	setTestAppRuntimeReady(t, app.signals, context.Background())
	runtime := app.ClusterRuntime
	runtime.initializeClusterLifecycle()
	meta := ClusterMeta{ID: id, Name: "Cluster A"}
	manager := runtime.createClusterAuthManager(meta)
	defer manager.Shutdown()
	login, finishLogin := context.WithCancel(context.Background())
	defer finishLogin()
	manager.SetRecoveryTest(func() error {
		<-login.Done()
		return nil
	})
	clients := &clusterClients{meta: meta, authManager: manager}
	runtime.sessions.seedClient(id, clients)
	runtime.setClusterLifecycleState(id, ClusterStateReady)
	runtime.setClusterLifecycleState("other", ClusterStateReady)
	setRefreshServiceReadyForTest(app.Refresh)
	service := stubSnapshotService{build: func(context.Context, string, string) (*refresh.Snapshot, error) {
		return &refresh.Snapshot{Domain: "namespaces"}, nil
	}}
	old := &system.Subsystem{SnapshotService: service}
	app.Refresh.setRefreshSubsystem(id, old)
	aggregate := newAggregateSnapshotService(map[string]*system.Subsystem{id: old})
	app.Refresh.refreshAggregates.Store(&refreshAggregateHandlers{snapshot: aggregate})

	// The first probe succeeds, so no permanent failure or kubeconfig edit
	// will tell a window to try its previously denied reads again.
	recovered := make(chan ClusterLifecycleState, 1)
	var published *system.Subsystem
	runtime.emitEvent = func(name string, data ...any) {
		switch name {
		case clusterAuthRecoveredEventName:
			recovered <- runtime.clusterLifecycleState(id)
		case clusterLifecycleEventName:
			if data[0].(ClusterLifecycleEvent).State == ClusterStateLoading {
				published = aggregate.snapshotConfig()[id]
			}
		}
	}
	reportTestAuthFailure(manager, "token expired")
	require.Equal(t, ClusterStateReconnecting, runtime.clusterLifecycleState(id))
	// A manager can report the rejection as it starts, before that
	// generation finishes publishing and queued teardown gets its turn.
	app.Refresh.startPublishedClusterReadiness(id)
	pending := runtime.intents.Drain()
	require.Len(t, pending, 1)
	app.Workspace.consumeClusterRuntimeIntent(pending[0])
	require.True(t, app.Workspace.waitForSelectionMutationIdle(time.Second))
	require.NotContains(t, aggregate.snapshotConfig(), id)
	require.Nil(t, published)
	finishLogin()
	select {
	case state := <-recovered:
		require.Equal(t, ClusterStateReconnecting, state)
	case <-time.After(time.Second):
		t.Fatal("the automatic login did not finish")
	}
	require.Equal(t, ClusterStateReady, runtime.clusterLifecycleState("other"))
	require.Nil(t, published)

	next := &system.Subsystem{
		Manager:         refresh.NewManager(nil, nil, nil, nil, nil),
		SnapshotService: service,
	}
	rebuild := clusterSubsystemRebuild{refresh: app.Refresh, clusterID: id, clusterName: meta.Name, oldClients: clients}
	require.NoError(t, rebuild.activateSubsystem(&clusterClients{meta: meta, authManager: manager}, next))
	defer func() { app.Refresh.detachRefreshRuntimeContext()() }()
	defer app.Refresh.stopRefreshGeneration(id, next)
	require.Same(t, next, published)
}

// When the first selected cluster fails authentication, refresh setup never
// runs and the refresh lifetime remains absent. Recovery must create that runtime before it
// starts the rebuilt manager; otherwise the HTTP/catalog shell comes up around
// stopped reflectors and the cluster remains loading_slow forever.
func TestClusterSubsystemRebuildStartsMissingRefreshRuntimeBeforeReadiness(t *testing.T) {
	const clusterID = "cluster-a"
	app := newWorkspaceCoordinatorTestFixture(t)
	setTestAppRuntimeReady(t, app.signals, context.Background())
	t.Cleanup(func() {
		if app.Refresh.refreshCancel != nil {
			app.Refresh.refreshCancel()
		}
	})
	emitter, _ := collectingEmitter()
	app.ClusterRuntime.clusterLifecycle = newSessionLifecycle(app.ClusterRuntime.sessions, emitter)
	app.ClusterRuntime.clusterLifecycle.slowThreshold = time.Minute
	app.ClusterRuntime.clusterLifecycle.SetState(clusterID, ClusterStateLoading)
	require.Nil(t, app.Refresh.currentRefreshRuntimeContext(), "precondition: initial auth failure left refresh uninitialised")

	hub := &recoveryStartFeedHub{started: make(chan struct{})}
	service := stubSnapshotService{build: func(context.Context, string, string) (*refresh.Snapshot, error) {
		return &refresh.Snapshot{
			Domain:  "namespaces",
			Payload: snapshot.NamespaceSnapshot{WorkloadReadiness: map[bool]snapshot.NamespaceWorkloadReadiness{false: snapshot.NamespaceWorkloadPending, true: snapshot.NamespaceWorkloadReady}[hub.isStarted()]},
		}, nil
	}}
	aggregate := &aggregateSnapshotService{
		services: map[string]*system.Subsystem{clusterID: {SnapshotService: service}},
		onNamespaceSnapshot: func(id string, _ *system.Subsystem, readiness snapshot.NamespaceWorkloadReadiness) {
			if readiness != snapshot.NamespaceWorkloadReady {
				return
			}
			if app.ClusterRuntime.clusterLifecycle.GetState(id) == ClusterStateLoading {
				app.ClusterRuntime.clusterLifecycle.SetState(id, ClusterStateReady)
			}
		},
	}
	app.Refresh.refreshAggregates.Store(&refreshAggregateHandlers{snapshot: aggregate})
	subsystem := &system.Subsystem{
		Manager:            refresh.NewManager(nil, hub, nil, nil, nil),
		SnapshotService:    service,
		NamespacesDoorbell: &system.NamespacesDoorbellObserver{},
	}

	// The readiness gate must reject the invalid early snapshot.
	_, err := aggregate.Build(context.Background(), "namespaces", refresh.JoinClusterScope(clusterID, ""))
	require.NoError(t, err)
	require.Equal(t, ClusterStateLoading, app.ClusterRuntime.clusterLifecycle.GetState(clusterID))

	clients := openTestClusterTab(app.ClusterRuntime, clusterID)
	rebuild := clusterSubsystemRebuild{refresh: app.Refresh, clusterID: clusterID, clusterName: "Cluster A", oldClients: clients}
	require.NoError(t, rebuild.activateSubsystem(
		clients,
		subsystem,
	))
	require.Eventually(t, hub.isStarted, time.Second, 10*time.Millisecond,
		"auth recovery must start the rebuilt manager even when refresh setup never ran")
	require.NotNil(t, app.Refresh.currentRefreshRuntimeContext())

	app.Refresh.namespacesReadinessSelfBuild(clusterID)
	require.Eventually(t, func() bool {
		return app.ClusterRuntime.clusterLifecycle.GetState(clusterID) == ClusterStateReady
	}, time.Second, 10*time.Millisecond,
		"the started manager must allow the server-owned readiness build to reach Ready")
}

func openTestClusterTab(runtime *ClusterRuntimeManager, clusterID string) *clusterClients {
	clients := &clusterClients{meta: ClusterMeta{ID: clusterID, Name: "Cluster A"}}
	runtime.sessions.seedClient(clusterID, clients)
	return clients
}

func TestClusterSubsystemRebuildDoesNotPublishWhenRefreshRuntimeStopped(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	setTestAppRuntimeReady(t, app.signals, context.Background())
	require.NotNil(t, app.Refresh.ensureRefreshRuntimeContext())
	app.Refresh.detachRefreshRuntimeContext()()

	hub := &recoveryStartFeedHub{started: make(chan struct{})}
	subsystem := &system.Subsystem{Manager: refresh.NewManager(nil, hub, nil, nil, nil)}
	clients := openTestClusterTab(app.ClusterRuntime, "cluster-a")
	rebuild := clusterSubsystemRebuild{refresh: app.Refresh, clusterID: "cluster-a", clusterName: "Cluster A", oldClients: clients}
	err := rebuild.activateSubsystem(clients, subsystem)

	require.Error(t, err)
	require.NotErrorIs(t, err, errClusterClosed)
	require.Nil(t, app.Refresh.getRefreshSubsystem("cluster-a"),
		"a subsystem whose manager cannot start must not be published")
	require.Never(t, hub.isStarted, 100*time.Millisecond, 10*time.Millisecond,
		"a late auth rebuild must not restart producers after global refresh teardown")
}

func TestClusterSubsystemRebuildPublishesAfterManagerStartIsScheduled(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	previousClients := openTestClusterTab(app.ClusterRuntime, "cluster-a")
	setTestAppRuntimeReady(t, app.signals, context.Background())
	require.NotNil(t, app.Refresh.ensureRefreshRuntimeContext())
	setRefreshServiceReadyForTest(app.Refresh)
	app.Refresh.refreshAggregates.Store(&refreshAggregateHandlers{})

	hub := &recoveryStartFeedHub{started: make(chan struct{})}
	subsystem := &system.Subsystem{Manager: refresh.NewManager(nil, hub, nil, nil, nil)}
	clients := &clusterClients{meta: ClusterMeta{ID: "cluster-a", Name: "Cluster A"}}
	rebuild := clusterSubsystemRebuild{refresh: app.Refresh, clusterID: "cluster-a", clusterName: "Cluster A", oldClients: previousClients}

	require.NoError(t, rebuild.activateSubsystem(clients, subsystem))
	require.Same(t, subsystem, app.Refresh.getRefreshSubsystem("cluster-a"))
	require.Same(t, clients, app.ClusterRuntime.clusterClientsForID("cluster-a"),
		"client and subsystem replacements must be committed by the same successful activation")
	require.Eventually(t, hub.isStarted, time.Second, 10*time.Millisecond)

	app.Refresh.stopRefreshGeneration("cluster-a", subsystem)
	app.Refresh.detachRefreshRuntimeContext()()
}

func TestClusterSubsystemRebuildStartsPermissionRevalidation(t *testing.T) {
	const clusterID = "cluster-a"
	app := newWorkspaceCoordinatorTestFixture(t)
	setTestAppRuntimeReady(t, app.signals, context.Background())
	require.NotNil(t, app.Refresh.ensureRefreshRuntimeContext())
	setRefreshServiceReadyForTest(app.Refresh)
	app.Refresh.refreshAggregates.Store(&refreshAggregateHandlers{})

	subsystem := &system.Subsystem{
		Manager: refresh.NewManager(nil, nil, nil, nil, nil),
	}
	clients := openTestClusterTab(app.ClusterRuntime, clusterID)
	rebuild := clusterSubsystemRebuild{
		refresh: app.Refresh, clusterID: clusterID, clusterName: "Cluster A", oldClients: clients,
	}

	require.NoError(t, rebuild.activateSubsystem(clients, subsystem))
	require.Same(t, subsystem, permissionRevalidationOwner(app.Refresh, clusterID),
		"every published generation must own a permission-revalidation cancellation")

	app.Refresh.stopRefreshGeneration(clusterID, subsystem)
	app.Refresh.detachRefreshRuntimeContext()()
}

func TestClusterSubsystemRebuildRoutesReplacementBeforeStoppingPrevious(t *testing.T) {
	const clusterID = "cluster-a"
	app := newWorkspaceCoordinatorTestFixture(t)
	setTestAppRuntimeReady(t, app.signals, context.Background())
	require.NotNil(t, app.Refresh.ensureRefreshRuntimeContext())
	setRefreshServiceReadyForTest(app.Refresh)

	oldStream := resourcestream.NewManager(nil, nil, snapshot.ClusterMeta{ClusterID: clusterID}, nil)
	newStream := resourcestream.NewManager(nil, nil, snapshot.ClusterMeta{ClusterID: clusterID}, nil)
	resources, err := newAggregateResourceStreamHandler(map[string]*system.Subsystem{
		clusterID: {ResourceStream: oldStream},
	}, nil, nil)
	require.NoError(t, err)
	app.Refresh.refreshAggregates.Store(&refreshAggregateHandlers{resources: resources})

	oldHub := &blockingShutdownFeedHub{
		shutdownStarted: make(chan struct{}),
		releaseShutdown: make(chan struct{}),
	}
	t.Cleanup(oldHub.release)
	oldManager := refresh.NewManager(nil, oldHub, nil, nil, nil)
	require.NoError(t, oldManager.Start(context.Background()))
	app.Refresh.setRefreshSubsystem(clusterID, &system.Subsystem{
		Manager:        oldManager,
		ResourceStream: oldStream,
	})
	catalogStopped := make(chan struct{})
	app.Refresh.storeObjectCatalogEntry(clusterID, &objectCatalogEntry{
		service: &objectcatalog.Service{},
		owner:   app.Refresh.getRefreshSubsystem(clusterID),
		cancel:  func() { close(catalogStopped) },
		done:    catalogStopped,
	})

	newManager := refresh.NewManager(nil, nil, nil, nil, nil)
	next := &system.Subsystem{Manager: newManager, ResourceStream: newStream}
	clients := openTestClusterTab(app.ClusterRuntime, clusterID)
	rebuild := clusterSubsystemRebuild{refresh: app.Refresh, clusterID: clusterID, clusterName: "Cluster A", oldClients: clients}
	result := make(chan error, 1)
	go func() {
		result <- rebuild.activateSubsystem(clients, next)
	}()

	select {
	case <-oldHub.shutdownStarted:
	case <-time.After(time.Second):
		t.Fatal("previous subsystem shutdown did not start")
	}
	require.Same(t, newStream, resources.managerFor(clusterID),
		"aggregate routing must publish the replacement before old stream shutdown can trigger resubscription")
	select {
	case <-catalogStopped:
	default:
		t.Error("old feed shutdown started before its catalog stopped")
	}

	oldHub.release()
	require.NoError(t, <-result)
	require.Nil(t, app.Refresh.objectCatalogServiceForCluster(clusterID),
		"failed catalog startup for the replacement must not leave the previous catalog running")
	app.Refresh.stopRefreshGeneration(clusterID, next)
	app.Refresh.detachRefreshRuntimeContext()()
}
