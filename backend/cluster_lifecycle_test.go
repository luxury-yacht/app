package backend

import (
	"sync"
	"testing"
	"time"

	"github.com/luxury-yacht/app/backend/internal/config"
	"github.com/stretchr/testify/require"
)

// emittedEvent records a single state-transition event for test assertions.
type emittedEvent struct {
	clusterId     string
	state         ClusterLifecycleState
	previousState ClusterLifecycleState
}

// collectingEmitter returns an emitter callback and a thread-safe accessor
// for the events it has collected.
func collectingEmitter() (
	func(string, ClusterLifecycleState, ClusterLifecycleState),
	func() []emittedEvent,
) {
	var mu sync.Mutex
	var events []emittedEvent
	emitter := func(clusterId string, state, previousState ClusterLifecycleState) {
		mu.Lock()
		events = append(events, emittedEvent{clusterId, state, previousState})
		mu.Unlock()
	}
	getter := func() []emittedEvent {
		mu.Lock()
		defer mu.Unlock()
		out := make([]emittedEvent, len(events))
		copy(out, events)
		return out
	}
	return emitter, getter
}

func TestClusterLifecycleFullTransitionSequence(t *testing.T) {
	emitter, getEvents := collectingEmitter()
	cl := newClusterLifecycleWithSlowThreshold(emitter, 50*time.Millisecond)

	cl.SetState("cluster-a", ClusterStateConnecting)
	cl.SetState("cluster-a", ClusterStateConnected)
	cl.SetState("cluster-a", ClusterStateLoading)
	cl.SetState("cluster-a", ClusterStateReady)

	require.Equal(t, ClusterStateReady, cl.GetState("cluster-a"))

	events := getEvents()
	require.Len(t, events, 4)
	require.Equal(t, emittedEvent{"cluster-a", "connecting", ""}, events[0])
	require.Equal(t, emittedEvent{"cluster-a", "connected", "connecting"}, events[1])
	require.Equal(t, emittedEvent{"cluster-a", "loading", "connected"}, events[2])
	require.Equal(t, emittedEvent{"cluster-a", "ready", "loading"}, events[3])
}

func TestClusterLifecycleMarksSnapshotChangeBeforeEmitting(t *testing.T) {
	sessions := &clusterSessions{}
	t.Cleanup(sessions.close)
	workspace := newClusterWorkspaceProjection(sessions)
	before := workspace.revision()
	cl := newSessionLifecycle(sessions, func(_ string, _ ClusterLifecycleState, _ ClusterLifecycleState) {
		require.Greater(t, workspace.revision(), before)
	})
	cl.SetState("cluster-a", ClusterStateLoading)
	require.Greater(t, workspace.revision(), before)
}

func TestClusterLifecycleRejectsLateClientPhaseAfterSubsystemStarted(t *testing.T) {
	emitter, getEvents := collectingEmitter()
	cl := newClusterLifecycleWithSlowThreshold(emitter, time.Minute)

	cl.SetState("cluster-a", ClusterStateConnecting)
	cl.SetState("cluster-a", ClusterStateConnected)
	cl.SetState("cluster-a", ClusterStateLoading)

	// A stale client initialization may complete after the refresh subsystem has
	// already started. It must not move the lifecycle back behind the serving gate.
	cl.SetState("cluster-a", ClusterStateConnecting)
	require.Equal(t, ClusterStateLoading, cl.GetState("cluster-a"))
	cl.SetState("cluster-a", ClusterStateConnected)
	require.Equal(t, ClusterStateLoading, cl.GetState("cluster-a"))

	cl.SetState("cluster-a", ClusterStateReady)
	cl.SetState("cluster-a", ClusterStateConnecting)
	require.Equal(t, ClusterStateReady, cl.GetState("cluster-a"))

	cl.SetState("cluster-b", ClusterStateDegraded)
	cl.SetState("cluster-b", ClusterStateConnecting)
	require.Equal(t, ClusterStateDegraded, cl.GetState("cluster-b"))
	cl.SetState("cluster-b", ClusterStateConnected)
	require.Equal(t, ClusterStateDegraded, cl.GetState("cluster-b"))
	require.True(t, isRefreshServingState(ClusterStateDegraded))
	cl.SetState("cluster-a", ClusterStateConnected)
	require.Equal(t, ClusterStateReady, cl.GetState("cluster-a"))

	require.Equal(t, []emittedEvent{
		{"cluster-a", ClusterStateConnecting, ""},
		{"cluster-a", ClusterStateConnected, ClusterStateConnecting},
		{"cluster-a", ClusterStateLoading, ClusterStateConnected},
		{"cluster-a", ClusterStateReady, ClusterStateLoading},
		{"cluster-b", ClusterStateDegraded, ""},
	}, getEvents())
}

func TestClusterLifecycleReadyDoesNotRegressToDegraded(t *testing.T) {
	emitter, getEvents := collectingEmitter()
	cl := newClusterLifecycleWithSlowThreshold(emitter, time.Minute)

	cl.SetState("cluster-a", ClusterStateLoading)
	cl.SetState("cluster-a", ClusterStateReady)
	cl.SetState("cluster-a", ClusterStateDegraded)

	require.Equal(t, ClusterStateReady, cl.GetState("cluster-a"))
	require.Equal(t, []emittedEvent{
		{"cluster-a", ClusterStateLoading, ""},
		{"cluster-a", ClusterStateReady, ClusterStateLoading},
	}, getEvents())
}

func TestClusterLifecycleSlowLoading(t *testing.T) {
	emitter, getEvents := collectingEmitter()
	threshold := 50 * time.Millisecond
	cl := newClusterLifecycleWithSlowThreshold(emitter, threshold)

	cl.SetState("cluster-a", ClusterStateLoading)

	// Wait long enough for the slow timer to fire.
	require.Eventually(t, func() bool {
		return cl.GetState("cluster-a") == ClusterStateLoadingSlow
	}, time.Second, 10*time.Millisecond)

	events := getEvents()
	// Should have the initial Loading event plus the auto-transition to LoadingSlow.
	require.Len(t, events, 2)
	require.Equal(t, emittedEvent{"cluster-a", "loading", ""}, events[0])
	require.Equal(t, emittedEvent{"cluster-a", "loading_slow", "loading"}, events[1])
}

func TestClusterLifecycleSlowTimerCancelledByReady(t *testing.T) {
	emitter, getEvents := collectingEmitter()
	threshold := 100 * time.Millisecond
	cl := newClusterLifecycleWithSlowThreshold(emitter, threshold)

	cl.SetState("cluster-a", ClusterStateLoading)
	// Transition to Ready before the slow threshold fires.
	cl.SetState("cluster-a", ClusterStateReady)

	// Wait past the threshold to confirm no slow event fires.
	time.Sleep(threshold + 50*time.Millisecond)

	require.Equal(t, ClusterStateReady, cl.GetState("cluster-a"))

	events := getEvents()
	require.Len(t, events, 2)
	require.Equal(t, emittedEvent{"cluster-a", "loading", ""}, events[0])
	require.Equal(t, emittedEvent{"cluster-a", "ready", "loading"}, events[1])
}

func TestClusterLifecycleGetAllStates(t *testing.T) {
	emitter, _ := collectingEmitter()
	cl := newClusterLifecycleWithSlowThreshold(emitter, time.Minute)

	cl.SetState("cluster-a", ClusterStateReady)
	cl.SetState("cluster-b", ClusterStateLoading)
	cl.SetState("cluster-c", ClusterStateDisconnected)

	states := cl.GetAllStates()
	require.Len(t, states, 3)
	require.Equal(t, ClusterStateReady, states["cluster-a"])
	require.Equal(t, ClusterStateLoading, states["cluster-b"])
	require.Equal(t, ClusterStateDisconnected, states["cluster-c"])
}

func TestClusterLifecycleRemove(t *testing.T) {
	emitter, _ := collectingEmitter()
	cl := newClusterLifecycleWithSlowThreshold(emitter, time.Minute)

	cl.SetState("cluster-a", ClusterStateLoading)
	cl.sessions.retireConnection("cluster-a")

	require.Equal(t, ClusterLifecycleState(""), cl.GetState("cluster-a"))
	require.Empty(t, cl.GetAllStates())
}

func TestClusterLifecycleUnknownClusterReturnsEmpty(t *testing.T) {
	emitter, _ := collectingEmitter()
	cl := newClusterLifecycleWithSlowThreshold(emitter, time.Minute)

	require.Equal(t, ClusterLifecycleState(""), cl.GetState("does-not-exist"))
}

func TestClusterLifecycleConcurrentAccess(t *testing.T) {
	emitter, _ := collectingEmitter()
	cl := newClusterLifecycleWithSlowThreshold(emitter, 20*time.Millisecond)

	var wg sync.WaitGroup
	clusterCount := 10
	transitionsPerCluster := 50

	for i := 0; i < clusterCount; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			clusterId := "cluster-" + string(rune('a'+id))
			states := []ClusterLifecycleState{
				ClusterStateConnecting,
				ClusterStateConnected,
				ClusterStateLoading,
				ClusterStateReady,
				ClusterStateDisconnected,
			}
			for j := 0; j < transitionsPerCluster; j++ {
				cl.SetState(clusterId, states[j%len(states)])
			}
		}(i)
	}

	// Concurrent reads while writes are happening.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			_ = cl.GetAllStates()
			_ = cl.GetState("cluster-a")
		}
	}()

	wg.Wait()

	// All clusters should still be tracked.
	states := cl.GetAllStates()
	require.Len(t, states, clusterCount)
}

func TestClusterWorkspaceStateIncludesLifecycle(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)

	require.Empty(t, app.Workspace.GetClusterWorkspaceState().Clusters)

	emitter, _ := collectingEmitter()
	app.ClusterRuntime.clusterLifecycle = newSessionLifecycle(app.ClusterRuntime.sessions, emitter)
	app.ClusterRuntime.clusterLifecycle.slowThreshold = time.Minute
	app.ClusterRuntime.clusterLifecycle.SetState("cluster-a", ClusterStateReady)

	states := app.Workspace.GetClusterWorkspaceState().Clusters
	require.Len(t, states, 1)
	require.Equal(t, ClusterStateReady, states["cluster-a"].Lifecycle)
}

func TestClusterLifecycleDefaultConstructor(t *testing.T) {
	emitter, _ := collectingEmitter()
	cl := newClusterLifecycle(emitter)

	require.Equal(t, config.ClusterLifecycleSlowLoadingThreshold, cl.slowThreshold)
}

func newClusterLifecycle(emitter func(string, ClusterLifecycleState, ClusterLifecycleState)) *clusterLifecycle {
	return newSessionLifecycle(&clusterSessions{}, emitter)
}

func newClusterLifecycleWithSlowThreshold(emitter func(string, ClusterLifecycleState, ClusterLifecycleState), threshold time.Duration) *clusterLifecycle {
	lifecycle := newClusterLifecycle(emitter)
	lifecycle.slowThreshold = threshold
	return lifecycle
}
