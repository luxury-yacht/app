package backend

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/system"
	"github.com/stretchr/testify/require"
	clocktesting "k8s.io/utils/clock/testing"
)

func TestTeardownRefreshSubsystem(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)

	cancelled := false
	app.Refresh.refreshCancel = func() { cancelled = true }

	setRefreshServiceReadyForTest(app.Refresh)

	app.Refresh.teardownRefreshSubsystem()

	require.True(t, cancelled)
	require.Nil(t, app.Refresh.refreshService.Load())
}

func TestStopRefreshGenerationCancelsPartialGenerationWithoutManager(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	subsystem := &system.Subsystem{}
	preparationCtx, started := subsystem.BeginColdPreparation(context.Background(), time.Now())
	require.True(t, started)

	app.Refresh.stopRefreshGeneration("cluster-a", subsystem)

	require.ErrorIs(t, preparationCtx.Err(), context.Canceled,
		"global teardown must cancel work owned by a partially built subsystem generation")
}

func TestTeardownRefreshSubsystemUnpublishesBeforeManagerShutdown(t *testing.T) {
	const clusterID = "cluster-a"
	app := newWorkspaceCoordinatorTestFixture(t)
	setRefreshServiceReadyForTest(app.Refresh)
	app.Refresh.refreshAggregates.Store(&refreshAggregateHandlers{})

	hub := &blockingShutdownFeedHub{
		shutdownStarted: make(chan struct{}),
		releaseShutdown: make(chan struct{}),
	}
	t.Cleanup(hub.release)
	manager := refresh.NewManager(nil, hub, nil, nil, nil)
	require.NoError(t, manager.Start(context.Background()))
	app.Refresh.setRefreshSubsystem(clusterID, &system.Subsystem{Manager: manager})
	var runtimeCanceled atomic.Bool
	app.Refresh.refreshCancel = func() { runtimeCanceled.Store(true) }

	done := make(chan struct{})
	go func() {
		app.Refresh.teardownRefreshSubsystem()
		close(done)
	}()

	select {
	case <-hub.shutdownStarted:
	case <-time.After(time.Second):
		t.Fatal("refresh manager shutdown did not start")
	}
	require.Nil(t, app.Refresh.refreshService.Load())
	require.Nil(t, app.Refresh.refreshAggregates.Load())
	require.Nil(t, app.Refresh.getRefreshSubsystem(clusterID))
	require.False(t, runtimeCanceled.Load(),
		"the shared parent must remain live until generation resources and managers stop")

	hub.release()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("refresh teardown did not finish")
	}
	require.True(t, runtimeCanceled.Load())
}

func TestTeardownRefreshSubsystemBlocksRuntimeResurrectionUntilSetup(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	setTestAppRuntimeReady(t, app.Lifecycle, context.Background())
	require.NotNil(t, app.Refresh.ensureRefreshRuntimeContext())

	app.Refresh.teardownRefreshSubsystem()
	require.Nil(t, app.Refresh.ensureRefreshRuntimeContext(),
		"a late auth or governor rebuild must not resurrect the process refresh runtime after teardown")

	require.NotNil(t, app.Refresh.beginRefreshRuntimeContext(),
		"a new selection setup must explicitly reopen the process refresh runtime")
	require.NotNil(t, app.Refresh.ensureRefreshRuntimeContext())
	app.Refresh.teardownRefreshSubsystem()
}

func TestTeardownRefreshSubsystemCoordinatesWithConcurrentRuntimeEnsure(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	setTestAppRuntimeReady(t, app.Lifecycle, context.Background())
	require.NotNil(t, app.Refresh.ensureRefreshRuntimeContext())

	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		app.Workspace.selectionMutationMu.Lock()
		defer app.Workspace.selectionMutationMu.Unlock()
		<-start
		app.Refresh.teardownRefreshSubsystem()
	}()
	go func() {
		defer wg.Done()
		app.Refresh.governorReconcileMu.Lock()
		defer app.Refresh.governorReconcileMu.Unlock()
		<-start
		app.Refresh.ensureRefreshRuntimeContext()
	}()
	close(start)
	wg.Wait()

	require.Nil(t, app.Refresh.ensureRefreshRuntimeContext(),
		"teardown must remain authoritative over a concurrent late runtime ensure")
}

func TestRefreshCoordinatorResetRuntimeStateUnpublishesAndClearsCache(t *testing.T) {
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)
	setRefreshServiceReadyForTest(app.Refresh)
	cacheRoot, err := app.Preferences.cacheDirPath()
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Join(cacheRoot, "spill"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(cacheRoot, "spill", "cached"), []byte("x"), 0o600))

	require.NoError(t, app.Refresh.ResetRuntimeState())
	require.Nil(t, app.Refresh.refreshService.Load())
	require.NoDirExists(t, cacheRoot)

	require.NoError(t, app.Refresh.ResetRuntimeState(), "reset must be repeatable")
}

// TestHandlePermissionIssuesLogsWarning verifies that permission issues are logged
// without triggering global auth recovery (per-cluster recovery is now used).
func TestHandlePermissionIssuesLogsWarning(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)

	issues := []system.PermissionIssue{{Domain: "namespace", Resource: "pods", Err: errors.New("forbidden")}}
	app.Refresh.handlePermissionIssues(issues)

	entries := app.AppLogs.logger.GetEntries()
	require.NotEmpty(t, entries)
	require.Contains(t, entries[len(entries)-1].Message, "Refresh domain namespace unavailable (pods)")
}

// TestHandlePermissionIssuesSkipsNilErrors verifies that permission issues
// with nil errors are skipped without logging.
func TestHandlePermissionIssuesSkipsNilErrors(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)

	issues := []system.PermissionIssue{{Domain: "namespace", Resource: "pods", Err: nil}}
	app.Refresh.handlePermissionIssues(issues)

	entries := app.AppLogs.logger.GetEntries()
	require.Empty(t, entries)
}

// TestPerClusterTransportFailure verifies that transport failure tracking is
// isolated per cluster. Failures in one cluster should not affect another.
func TestPerClusterTransportFailure(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)

	// Record failures for cluster A
	app.ClusterRuntime.testTransportFailure("cluster-a")
	app.ClusterRuntime.testTransportFailure("cluster-a")

	// Cluster B should be unaffected
	stateA := app.ClusterRuntime.transportSnapshot("cluster-a")
	stateB := app.ClusterRuntime.transportSnapshot("cluster-b")

	require.Equal(t, 2, stateA.failureCount)
	require.Equal(t, 0, stateB.failureCount)
}

// TestPerClusterTransportSuccessResets verifies that recording a success for
// one cluster resets its failure count without affecting other clusters.
func TestPerClusterTransportSuccessResets(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)

	// Record failures for both clusters
	app.ClusterRuntime.testTransportFailure("cluster-a")
	app.ClusterRuntime.testTransportFailure("cluster-a")
	app.ClusterRuntime.testTransportFailure("cluster-b")

	// Reset cluster A
	app.ClusterRuntime.sessions.transportSucceeded("cluster-a", app.ClusterRuntime.sessions.client("cluster-a").client)

	stateA := app.ClusterRuntime.transportSnapshot("cluster-a")
	stateB := app.ClusterRuntime.transportSnapshot("cluster-b")

	require.Equal(t, 0, stateA.failureCount)
	require.Equal(t, 1, stateB.failureCount)
}

func TestPerClusterTransportWindowReset(t *testing.T) {
	m := newWorkspaceCoordinatorTestFixture(t).ClusterRuntime
	clock := clocktesting.NewFakeClock(time.Now())
	m.sessions.clock = clock
	m.testTransportFailure("cluster-a")
	clock.Step(31 * time.Second)
	m.testTransportFailure("cluster-a")
	require.Equal(t, 1, m.transportSnapshot("cluster-a").failureCount)
	require.Empty(t, m.intents.Drain())
}

func TestPerClusterTransportRebuildTriggersAtThreshold(t *testing.T) {
	m := newWorkspaceCoordinatorTestFixture(t).ClusterRuntime
	for range 2 {
		m.testTransportFailure("cluster-a")
	}
	require.Empty(t, m.intents.Drain())
	m.testTransportFailure("cluster-a")
	queued := m.intents.Drain()
	require.Len(t, queued, 1)
	require.True(t, m.ownsTransportRebuild(queued[0]))
}

func TestPerClusterTransportRebuildCooldown(t *testing.T) {
	m := newWorkspaceCoordinatorTestFixture(t).ClusterRuntime
	m.testTransportFailure("cluster-a")
	intent := m.seedTransportIntent("cluster-a")
	m.finishTransportRebuild(intent, true)
	for range 3 {
		m.testTransportFailure("cluster-a")
	}
	require.Empty(t, m.intents.Drain())
	require.Equal(t, 3, m.transportSnapshot("cluster-a").failureCount)
}
