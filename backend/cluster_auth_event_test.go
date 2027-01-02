package backend

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/luxury-yacht/app/backend/internal/authstate"
	"github.com/luxury-yacht/app/backend/refresh/system"
	"github.com/stretchr/testify/require"
)

func reportTestAuthFailure(m *authstate.Manager, reason string) {
	m.NewClientTransport().ReportRequestFailure(errors.New(reason), authstate.FailureDiagnostic{Reason: reason})
}

// TestHandleClusterAuthStateChange_InvalidEmitsAuthFailed verifies that calling
// handleClusterAuthStateChange with StateInvalid causes a "cluster:auth:failed"
// event to be emitted with the correct cluster ID and reason. This is a safety
// net for the code path that notifies the frontend of permanent auth failures.
func TestHandleClusterAuthStateChange_InvalidEmitsAuthFailed(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	reporter := &recordingErrorReporter{}
	app.AppLogs = NewAppLogService(NewLogger(100, reporter))
	app.ClusterRuntime.logger = app.AppLogs.Logger()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	setTestAppRuntimeReady(t, app.signals, ctx)

	// Capture emitted events.
	var emittedEvents []struct {
		name string
		data ClusterAuthEvent
	}
	var mu sync.Mutex
	app.ClusterRuntime.emitEvent = func(name string, args ...interface{}) {
		mu.Lock()
		defer mu.Unlock()
		var data ClusterAuthEvent
		if len(args) > 0 {
			if d, ok := args[0].(ClusterAuthEvent); ok {
				data = d
			}
		}
		emittedEvents = append(emittedEvents, struct {
			name string
			data ClusterAuthEvent
		}{name: name, data: data})
	}

	// Set up a cluster so the handler can look up the cluster name.
	app.ClusterRuntime.sessions.seedClients(map[string]*clusterClients{
		"test-cluster": {
			meta:   ClusterMeta{ID: "test-cluster", Name: "Test Cluster"},
			client: createHealthyClient(),
		},
	})

	// Trigger the StateInvalid handler with a typed diagnostic (missing exec helper).
	app.ClusterRuntime.handleClusterAuthStateChange("test-cluster", nil, authstate.StateInvalid, authstate.FailureDiagnostic{
		Reason:      "token expired",
		Kind:        "missing-helper",
		Summary:     "The kubeconfig's credential helper could not be found.",
		ExecCommand: "gke-gcloud-auth-plugin",
	})

	// Verify the event was emitted.
	mu.Lock()
	defer mu.Unlock()

	var authFailedEvents []ClusterAuthEvent
	for _, evt := range emittedEvents {
		if evt.name == "cluster:auth:failed" {
			authFailedEvents = append(authFailedEvents, evt.data)
		}
	}

	require.Len(t, authFailedEvents, 1, "should emit exactly one cluster:auth:failed event")
	require.Equal(t, "test-cluster", authFailedEvents[0].ClusterID)
	require.Equal(t, "Test Cluster", authFailedEvents[0].ClusterName)
	require.Equal(t, "token expired", authFailedEvents[0].Reason)
	require.Equal(t, "missing-helper", authFailedEvents[0].Kind)
	require.Equal(t, "gke-gcloud-auth-plugin", authFailedEvents[0].ExecCommand)
	require.Equal(t, "The kubeconfig's credential helper could not be found.", authFailedEvents[0].Summary)
	entries := app.AppLogs.logger.GetEntries()
	require.Len(t, entries, 1)
	require.Equal(t, "WARN", entries[0].Level)
	require.Equal(t, "Cluster Test Cluster: auth failed - token expired", entries[0].Message)
	reporter.mu.Lock()
	require.Empty(t, reporter.messages)
	require.Empty(t, reporter.exceptions)
	reporter.mu.Unlock()
}

// TestHandleClusterAuthStateChange_RecoveringEmitsEvent verifies that
// handleClusterAuthStateChange with StateRecovering emits "cluster:auth:recovering".
func TestHandleClusterAuthStateChange_RecoveringEmitsEvent(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	setTestAppRuntimeReady(t, app.signals, ctx)

	var emittedEvents []struct {
		name string
		data ClusterAuthEvent
	}
	var mu sync.Mutex
	app.ClusterRuntime.emitEvent = func(name string, args ...interface{}) {
		mu.Lock()
		defer mu.Unlock()
		var data ClusterAuthEvent
		if len(args) > 0 {
			if d, ok := args[0].(ClusterAuthEvent); ok {
				data = d
			}
		}
		emittedEvents = append(emittedEvents, struct {
			name string
			data ClusterAuthEvent
		}{name: name, data: data})
	}

	app.ClusterRuntime.sessions.seedClients(map[string]*clusterClients{
		"cluster-r": {
			meta:   ClusterMeta{ID: "cluster-r", Name: "Recovering Cluster"},
			client: createHealthyClient(),
		},
	})

	app.ClusterRuntime.handleClusterAuthStateChange("cluster-r", nil, authstate.StateRecovering, authstate.FailureDiagnostic{
		Reason:      "401 unauthorized",
		ExecCommand: "aws",
	})

	mu.Lock()
	defer mu.Unlock()

	var recoveringEvents []ClusterAuthEvent
	for _, evt := range emittedEvents {
		if evt.name == "cluster:auth:recovering" {
			recoveringEvents = append(recoveringEvents, evt.data)
		}
	}

	require.Len(t, recoveringEvents, 1, "should emit exactly one cluster:auth:recovering event")
	require.Equal(t, "cluster-r", recoveringEvents[0].ClusterID)
	require.Equal(t, "Recovering Cluster", recoveringEvents[0].ClusterName)
	require.Equal(t, "401 unauthorized", recoveringEvents[0].Reason)
	require.Equal(t, "aws", recoveringEvents[0].ExecCommand)
}

// TestHandleClusterAuthStateChange_ValidEmitsRecoveredEvent verifies that
// handleClusterAuthStateChange with StateValid emits "cluster:auth:recovered".
// The handler also triggers an async subsystem rebuild, but we only verify the event here.
func TestHandleClusterAuthStateChange_ValidEmitsRecoveredEvent(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	setTestAppRuntimeReady(t, app.signals, ctx)

	var emittedEvents []struct {
		name string
		data ClusterAuthEvent
	}
	var mu sync.Mutex
	app.ClusterRuntime.emitEvent = func(name string, args ...interface{}) {
		mu.Lock()
		defer mu.Unlock()
		var data ClusterAuthEvent
		if len(args) > 0 {
			if d, ok := args[0].(ClusterAuthEvent); ok {
				data = d
			}
		}
		emittedEvents = append(emittedEvents, struct {
			name string
			data ClusterAuthEvent
		}{name: name, data: data})
	}

	app.ClusterRuntime.sessions.seedClients(map[string]*clusterClients{
		"cluster-v": {
			meta:   ClusterMeta{ID: "cluster-v", Name: "Valid Cluster"},
			client: createHealthyClient(),
		},
	})

	app.ClusterRuntime.handleClusterAuthStateChange("cluster-v", nil, authstate.StateValid, authstate.FailureDiagnostic{})

	mu.Lock()
	defer mu.Unlock()

	var recoveredEvents []ClusterAuthEvent
	for _, evt := range emittedEvents {
		if evt.name == "cluster:auth:recovered" {
			recoveredEvents = append(recoveredEvents, evt.data)
		}
	}

	require.Len(t, recoveredEvents, 1, "should emit exactly one cluster:auth:recovered event")
	require.Equal(t, "cluster-v", recoveredEvents[0].ClusterID)
	require.Equal(t, "Valid Cluster", recoveredEvents[0].ClusterName)
}

func TestHandleClusterAuthStateChange_InvalidWithoutCauseIsolatesBackgroundCluster(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	reporter := &recordingErrorReporter{}
	app.AppLogs = NewAppLogService(NewLogger(100, reporter))
	app.ClusterRuntime.logger = app.AppLogs.Logger()
	setTestAppRuntimeReady(t, app.signals, context.Background())
	app.Refresh.governorVisible = "cluster-foreground"
	app.ClusterRuntime.clusterLifecycle = newSessionLifecycle(app.ClusterRuntime.sessions, nil)
	app.ClusterRuntime.clusterLifecycle.SetState("cluster-foreground", ClusterStateReady)
	app.ClusterRuntime.clusterLifecycle.SetState("cluster-background", ClusterStateReady)
	app.ClusterRuntime.sessions.seedClients(map[string]*clusterClients{
		"cluster-foreground": {meta: ClusterMeta{ID: "cluster-foreground", Name: "Foreground"}},
		"cluster-background": {meta: ClusterMeta{ID: "cluster-background", Name: "Background"}},
	})

	var failedPayload ClusterAuthEvent
	app.ClusterRuntime.emitEvent = func(name string, args ...interface{}) {
		if name == "cluster:auth:failed" && len(args) == 1 {
			failedPayload, _ = args[0].(ClusterAuthEvent)
		}
	}

	app.ClusterRuntime.handleClusterAuthStateChange("cluster-background", nil, authstate.StateInvalid, authstate.FailureDiagnostic{
		Reason:  "credentials rejected",
		Class:   "auth",
		Kind:    "unauthorized",
		Summary: "The cluster rejected these credentials.",
	})

	require.Equal(t, "cluster-background", failedPayload.ClusterID)
	require.Equal(t, "Background", failedPayload.ClusterName)
	require.Equal(t, "credentials rejected", failedPayload.Reason)
	require.Equal(t, "auth", failedPayload.Class)
	require.Equal(t, "unauthorized", failedPayload.Kind)
	require.Equal(t, "The cluster rejected these credentials.", failedPayload.Summary)
	require.Empty(t, failedPayload.ExecCommand)
	require.Equal(t, ClusterStateReady, app.ClusterRuntime.clusterLifecycle.GetState("cluster-foreground"))
	require.Equal(t, ClusterStateAuthFailed, app.ClusterRuntime.clusterLifecycle.GetState("cluster-background"))

	entries := app.AppLogs.logger.GetEntries()
	require.Len(t, entries, 1)
	require.Equal(t, "WARN", entries[0].Level)
	require.Equal(t, "Cluster Background: auth failed - credentials rejected", entries[0].Message)
	require.Equal(t, "cluster-background", entries[0].ClusterID)
	require.Equal(t, "Background", entries[0].ClusterName)
	reporter.mu.Lock()
	require.Empty(t, reporter.messages)
	require.Empty(t, reporter.exceptions)
	reporter.mu.Unlock()
}

func TestAuthFailureObserverCanCloseAndReopenTheCluster(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	runtime := app.ClusterRuntime
	runtime.initializeClusterLifecycle()
	const id = "alpha"
	runtime.sessions.seedClient(id, &clusterClients{})
	runtime.setClusterLifecycleState(id, ClusterStateReady)
	var observed ClusterLifecycleState
	runtime.emitEvent = func(name string, _ ...interface{}) {
		if name == clusterAuthFailedEventName {
			observed = app.Workspace.GetClusterWorkspaceState().Clusters[id].Lifecycle
			app.Workspace.cleanupRemovedClusterClients(runtime.removeUndesiredClusterClients(nil))
			runtime.sessions.seedClient(id, &clusterClients{})
			runtime.setClusterLifecycleState(id, ClusterStateConnecting)
		}
	}
	runtime.handleClusterAuthStateChange(id, nil, authstate.StateInvalid, authstate.FailureDiagnostic{})
	require.Equal(t, ClusterStateConnecting, runtime.clusterLifecycleState(id))
	require.Equal(t, ClusterStateAuthFailed, observed)
}

func TestReopeningFromLifecycleEventDoesNotDeliverOldAuthFailure(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	runtime := app.ClusterRuntime
	runtime.initializeClusterLifecycle()
	const id = "alpha"
	var old *authstate.Manager
	old = authstate.New(authstate.Config{
		OnStateChange: func(state authstate.State, diagnostic authstate.FailureDiagnostic) {
			runtime.handleClusterAuthStateChange(id, old, state, diagnostic)
		},
	})
	defer old.Shutdown()
	runtime.sessions.seedClient(id, &clusterClients{authManager: old})
	runtime.setClusterLifecycleState(id, ClusterStateReady)
	var failed []ClusterAuthEvent
	runtime.emitEvent = func(name string, args ...any) {
		switch name {
		case clusterLifecycleEventName:
			if args[0].(ClusterLifecycleEvent).State == ClusterStateAuthFailed {
				app.Workspace.cleanupRemovedClusterClients(runtime.removeUndesiredClusterClients(nil))
				runtime.setClusterLifecycleState(id, ClusterStateConnecting)
				next := runtime.createClusterAuthManager(ClusterMeta{ID: id})
				t.Cleanup(next.Shutdown)
				runtime.sessions.seedClient(id, &clusterClients{authManager: next})
			}
		case clusterAuthFailedEventName:
			failed = append(failed, args[0].(ClusterAuthEvent))
		}
	}
	reportTestAuthFailure(old, "expired")
	require.Equal(t, ClusterStateConnecting, runtime.clusterLifecycleState(id))
	require.Empty(t, failed)
}

func TestLateRecoveryCannotReplaceTheReopenedTabsLoginFailure(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	runtime := app.ClusterRuntime
	runtime.initializeClusterLifecycle()
	const id = "alpha"
	old := runtime.createClusterAuthManager(ClusterMeta{ID: id})
	runtime.sessions.seedClient(id, &clusterClients{authManager: old})
	app.Workspace.cleanupRemovedClusterClients(runtime.removeUndesiredClusterClients(nil))
	runtime.setClusterLifecycleState(id, ClusterStateConnecting)
	current := runtime.createClusterAuthManager(ClusterMeta{ID: id})
	defer current.Shutdown()
	var events []string
	runtime.emitEvent = func(name string, _ ...any) { events = append(events, name) }
	runtime.handleClusterAuthStateChange(id, current, authstate.StateRecovering, authstate.FailureDiagnostic{Reason: "expired"})
	runtime.handleClusterAuthStateChange(id, old, authstate.StateRecovering, authstate.FailureDiagnostic{})
	runtime.handleClusterAuthStateChange(id, old, authstate.StateValid, authstate.FailureDiagnostic{})
	require.Equal(t, []string{clusterAuthRecoveringEventName}, events)
	pending := runtime.intents.Drain()
	require.Len(t, pending, 1)
	require.Same(t, current, pending[0].authManager)
	require.Equal(t, authstate.StateRecovering, pending[0].AuthState)
}

func TestRetiredPreflightCannotPublishRetryProgressForANewLogin(t *testing.T) {
	runtime := newWorkspaceCoordinatorTestFixture(t).ClusterRuntime
	runtime.initializeClusterLifecycle()
	const id = "alpha"
	runtime.setClusterLifecycleState(id, ClusterStateConnecting)
	old := runtime.createClusterAuthManager(ClusterMeta{ID: id})
	defer old.Shutdown()
	// A preflight can still be in its login helper when the tab is removed.
	// The old manager is not in the installed clients yet.
	runtime.retireClusterSession(id)
	runtime.setClusterLifecycleState(id, ClusterStateConnecting)
	current := runtime.createClusterAuthManager(ClusterMeta{ID: id})
	defer current.Shutdown()
	progress := make(chan struct{}, 1)
	runtime.emitEvent = func(name string, _ ...any) {
		if name == clusterAuthProgressEventName {
			select {
			case progress <- struct{}{}:
			default:
			}
		}
	}
	probe := make(chan struct{})
	old.SetRecoveryTest(func() error {
		close(probe)
		return nil
	})
	reportTestAuthFailure(old, "expired")
	select {
	case <-probe:
		// The first progress callback runs before the probe.
	case <-time.After(time.Second):
		t.Fatal("the preflight did not start its recovery probe")
	}
	require.Empty(t, progress)
}

func TestHandleClusterAuthStateChange_QueuesRecoveringMutationOutsideManagerLock(t *testing.T) {
	const clusterID = "cluster-background"
	app := newWorkspaceCoordinatorTestFixture(t)
	setTestAppRuntimeReady(t, app.signals, context.Background())
	consumerCtx, cancelConsumer := context.WithCancel(context.Background())
	t.Cleanup(cancelConsumer)
	go app.ClusterRuntime.intents.Consume(consumerCtx, app.Workspace.consumeClusterRuntimeIntent)
	app.Refresh.setRefreshSubsystem(clusterID, &system.Subsystem{})

	busy, release := make(chan struct{}), make(chan struct{})
	go func() {
		_ = app.ClusterRuntime.runClusterOperation(context.Background(), clusterID, func(context.Context) error {
			close(busy)
			<-release
			return nil
		})
	}()
	<-busy
	manager := app.ClusterRuntime.createClusterAuthManager(ClusterMeta{ID: clusterID})
	manager.SetRecoveryTest(func() error { return context.DeadlineExceeded })
	app.ClusterRuntime.sessions.seedClient(clusterID, &clusterClients{authManager: manager})
	defer manager.Shutdown()

	reported := make(chan struct{})
	go func() {
		reportTestAuthFailure(manager, "credentials rejected")
		close(reported)
	}()
	select {
	case <-reported:
	case <-time.After(time.Second):
		t.Error("auth state callback blocked on the cluster's other work")
	}
	close(release)
	<-reported
	require.Eventually(t, func() bool { return app.Refresh.getRefreshSubsystem(clusterID) == nil }, time.Second, 10*time.Millisecond)
	require.True(t, app.Workspace.waitForSelectionMutationIdle(time.Second))
}

func TestHandleClusterAuthStateChange_UnknownStateNoOp(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	setTestAppRuntimeReady(t, app.signals, context.Background())
	app.ClusterRuntime.emitEvent = func(string, ...interface{}) {
		require.Fail(t, "unknown auth state emitted an event")
	}

	app.ClusterRuntime.handleClusterAuthStateChange("cluster-a", nil, authstate.State(99), authstate.FailureDiagnostic{})

	require.Empty(t, app.AppLogs.logger.GetEntries())
	require.Zero(t, app.Workspace.selectionGeneration.Load())
}

func TestExecuteClusterAuthMutationRejectsCancelledAndUnknownCommands(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()

	err := app.Workspace.executeClusterAuthMutation(cancelled, clusterAuthStateCommand{mutation: clusterAuthMutationRebuild})
	require.ErrorIs(t, err, context.Canceled)

	err = app.Workspace.executeClusterAuthMutation(context.Background(), clusterAuthStateCommand{})
	require.EqualError(t, err, `unsupported cluster auth mutation ""`)
}

// TestHandleClusterAuthStateChange_NilAppNoOp verifies the nil-receiver guard.
func TestHandleClusterAuthStateChange_NilAppNoOp(t *testing.T) {
	var manager *ClusterRuntimeManager
	// Should not panic.
	manager.handleClusterAuthStateChange("any-cluster", nil, authstate.StateInvalid, authstate.FailureDiagnostic{Reason: "reason"})
}

// TestHandleClusterAuthStateChange_EmptyClusterIDNoOp verifies the empty clusterID guard.
func TestHandleClusterAuthStateChange_EmptyClusterIDNoOp(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	setTestAppRuntimeReady(t, app.signals, ctx)

	eventCalled := false
	app.ClusterRuntime.emitEvent = func(string, ...interface{}) {
		eventCalled = true
	}

	app.ClusterRuntime.handleClusterAuthStateChange("", nil, authstate.StateInvalid, authstate.FailureDiagnostic{Reason: "reason"})
	require.False(t, eventCalled, "no event should be emitted for empty clusterID")
}

// TestHandleClusterAuthRecoveryProgress_CarriesErrorClass verifies that
// recovery progress events expose the latest probe verdict so the frontend
// can distinguish "cluster unreachable, waiting" from a confirmed
// credential failure.
func TestHandleClusterAuthRecoveryProgress_CarriesErrorClass(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	setTestAppRuntimeReady(t, app.signals, ctx)

	var progressEvents []ClusterAuthProgressEvent
	var mu sync.Mutex
	app.signals.eventEmitter = func(_ context.Context, name string, args ...interface{}) {
		if name != "cluster:auth:progress" || len(args) == 0 {
			return
		}
		data, ok := args[0].(ClusterAuthProgressEvent)
		if !ok {
			return
		}
		mu.Lock()
		progressEvents = append(progressEvents, data)
		mu.Unlock()
	}

	manager := app.ClusterRuntime.createClusterAuthManager(ClusterMeta{ID: "cluster-p"})
	defer manager.Shutdown()
	app.ClusterRuntime.sessions.seedClient("cluster-p", &clusterClients{authManager: manager})
	app.ClusterRuntime.handleClusterAuthRecoveryProgress("cluster-p", manager, authstate.RecoveryProgress{
		SecondsUntilRetry: 10,
		ErrorClass:        authstate.ErrorClassConnectivity,
	})

	mu.Lock()
	defer mu.Unlock()
	require.Len(t, progressEvents, 1)
	require.Equal(t, "connectivity", progressEvents[0].ErrorClass)
}

// TestHandleClusterAuthRecoveryProgress_CarriesExecCommand verifies that the
// progress event surfaces the stored credential diagnostic (read from the
// manager) so a late-subscribing UI can render exec-helper copy.
func TestHandleClusterAuthRecoveryProgress_CarriesExecCommand(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	setTestAppRuntimeReady(t, app.signals, ctx)

	mgr := authstate.New(authstate.Config{MaxAttempts: 0})
	defer mgr.Shutdown()
	mgr.NewClientTransport().ReportRequestFailure(errors.New("exec plugin missing"), authstate.FailureDiagnostic{
		Reason:      "exec: executable gke-gcloud-auth-plugin not found",
		Kind:        "missing-helper",
		ExecCommand: "gke-gcloud-auth-plugin",
	})

	app.ClusterRuntime.sessions.seedClients(map[string]*clusterClients{
		"cluster-p": {meta: ClusterMeta{ID: "cluster-p", Name: "P"}, authManager: mgr},
	})

	var progressEvents []ClusterAuthProgressEvent
	var mu sync.Mutex
	app.signals.eventEmitter = func(_ context.Context, name string, args ...interface{}) {
		if name != "cluster:auth:progress" || len(args) == 0 {
			return
		}
		if data, ok := args[0].(ClusterAuthProgressEvent); ok {
			mu.Lock()
			progressEvents = append(progressEvents, data)
			mu.Unlock()
		}
	}

	app.ClusterRuntime.handleClusterAuthRecoveryProgress("cluster-p", mgr, authstate.RecoveryProgress{
		SecondsUntilRetry: 5,
		ErrorClass:        authstate.ErrorClassAuth,
	})

	mu.Lock()
	defer mu.Unlock()
	require.Len(t, progressEvents, 1)
	require.Equal(t, "gke-gcloud-auth-plugin", progressEvents[0].ExecCommand)
	require.Equal(t, "missing-helper", progressEvents[0].Kind)
	require.Equal(t, 5, progressEvents[0].SecondsUntilRetry)
}

func TestClusterWorkspaceStateIncludesExecCommand(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)

	mgr := authstate.New(authstate.Config{MaxAttempts: 0})
	defer mgr.Shutdown()
	mgr.NewClientTransport().ReportRequestFailure(errors.New("exec plugin missing"), authstate.FailureDiagnostic{
		Reason:      "exec: executable aws not found",
		Kind:        "missing-helper",
		ExecCommand: "aws",
	})

	app.ClusterRuntime.sessions.seedClients(map[string]*clusterClients{
		"cluster-x": {meta: ClusterMeta{ID: "cluster-x", Name: "X"}, authManager: mgr},
	})

	state := app.Workspace.GetClusterWorkspaceState().Clusters["cluster-x"].Auth
	require.Equal(t, "invalid", state.State)
	require.Equal(t, "aws", state.ExecCommand)
	require.Equal(t, "missing-helper", state.DiagnosticKind)
}

func TestClusterWorkspaceStateIncludesErrorClass(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	setTestAppRuntimeReady(t, app.signals, ctx)

	gate := make(chan struct{})
	probeStarted := make(chan struct{}, 8)
	mgr := authstate.New(authstate.Config{
		MaxAttempts:               4,
		BackoffSchedule:           []time.Duration{0, 0, 0, 0},
		ConnectivityRetryInterval: 200 * time.Millisecond,
		ClassifyError: func(error) authstate.ErrorClass {
			return authstate.ErrorClassConnectivity
		},
		RecoveryTest: func() error {
			select {
			case probeStarted <- struct{}{}:
			default:
			}
			select {
			case <-gate:
			default:
			}
			return context.DeadlineExceeded
		},
	})
	defer mgr.Shutdown()
	defer close(gate)

	app.ClusterRuntime.sessions.seedClients(map[string]*clusterClients{
		"cluster-s": {
			meta:        ClusterMeta{ID: "cluster-s", Name: "Stuck Cluster"},
			authManager: mgr,
		},
	})

	reportTestAuthFailure(mgr, "401 Unauthorized")
	<-probeStarted

	require.Eventually(t, func() bool {
		state, ok := app.Workspace.GetClusterWorkspaceState().Clusters["cluster-s"]
		if !ok {
			return false
		}
		return state.Auth.State == "recovering" && state.Auth.ErrorClass == "connectivity"
	}, time.Second, 10*time.Millisecond,
		"workspace state must expose the recovery verdict")
}

func TestRetiredAuthCallbackCannotRecreateOrFailAReopenedCluster(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	runtime := app.ClusterRuntime
	runtime.initializeClusterLifecycle()
	const id = "alpha"
	old := runtime.createClusterAuthManager(ClusterMeta{ID: id})
	runtime.sessions.seedClients(map[string]*clusterClients{
		id:        {authManager: old},
		"healthy": {meta: ClusterMeta{ID: "healthy"}},
	})
	runtime.setClusterLifecycleState(id, ClusterStateReady)
	runtime.setClusterLifecycleState("healthy", ClusterStateReady)
	app.Workspace.cleanupRemovedClusterClients(runtime.removeUndesiredClusterClients(map[string]kubeconfigSelection{"healthy": {}}))

	var failed []string
	runtime.emitEvent = func(name string, _ ...interface{}) {
		if name == clusterAuthFailedEventName {
			failed = append(failed, name)
		}
	}
	late := func() {
		runtime.handleClusterAuthStateChange(id, old, authstate.StateInvalid, authstate.FailureDiagnostic{Reason: "expired"})
	}
	late()
	require.NotContains(t, app.Workspace.GetClusterWorkspaceState().Clusters, id)
	next := runtime.createClusterAuthManager(ClusterMeta{ID: id})
	defer next.Shutdown()
	runtime.sessions.seedClient(id, &clusterClients{authManager: next})
	runtime.setClusterLifecycleState(id, ClusterStateConnecting)
	late()
	require.Equal(t, ClusterStateConnecting, runtime.clusterLifecycleState(id))
	require.Equal(t, ClusterStateReady, runtime.clusterLifecycleState("healthy"))
	require.Empty(t, failed)
}

func TestOnlyTheConnectingManagerCanFailATabDuringPreflight(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	runtime := app.ClusterRuntime
	runtime.initializeClusterLifecycle()
	const id = "alpha"
	runtime.setClusterLifecycleState(id, ClusterStateConnecting)
	old := runtime.createClusterAuthManager(ClusterMeta{ID: id})
	defer old.Shutdown()
	runtime.retireClusterSession(id)
	runtime.setClusterLifecycleState(id, ClusterStateConnecting)
	current := runtime.createClusterAuthManager(ClusterMeta{ID: id})
	defer current.Shutdown()
	runtime.handleClusterAuthStateChange(id, old, authstate.StateInvalid, authstate.FailureDiagnostic{Reason: "expired"})
	require.Equal(t, ClusterStateConnecting, runtime.clusterLifecycleState(id))
	runtime.handleClusterAuthStateChange(id, current, authstate.StateInvalid, authstate.FailureDiagnostic{Reason: "expired"})
	require.Equal(t, ClusterStateAuthFailed, runtime.clusterLifecycleState(id))
}
