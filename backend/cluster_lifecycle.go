package backend

import (
	"time"

	"github.com/luxury-yacht/app/backend/internal/config"
	"github.com/luxury-yacht/app/backend/refresh/snapshot"
	"github.com/luxury-yacht/app/backend/refresh/system"
)

// ClusterLifecycleState represents the current lifecycle phase of a cluster connection.
type ClusterLifecycleState string

const (
	ClusterStateConnecting   ClusterLifecycleState = "connecting"
	ClusterStateAuthFailed   ClusterLifecycleState = "auth_failed"
	ClusterStateConnected    ClusterLifecycleState = "connected"
	ClusterStateLoading      ClusterLifecycleState = "loading"
	ClusterStateLoadingSlow  ClusterLifecycleState = "loading_slow"
	ClusterStateDegraded     ClusterLifecycleState = "degraded"
	ClusterStateReady        ClusterLifecycleState = "ready"
	ClusterStateDisconnected ClusterLifecycleState = "disconnected"
	ClusterStateReconnecting ClusterLifecycleState = "reconnecting"
)

// clusterLifecycle is a thread-safe per-cluster state machine that tracks lifecycle
// phases and emits events on transitions. When a cluster enters the Loading state,
// a timer is started; if the cluster is still Loading after the threshold, the state
// automatically transitions to LoadingSlow.
type clusterLifecycle struct {
	sessions      *clusterSessions
	emitter       func(clusterId string, state, previousState ClusterLifecycleState)
	slowThreshold time.Duration
}

func newSessionLifecycle(sessions *clusterSessions, emitter func(string, ClusterLifecycleState, ClusterLifecycleState)) *clusterLifecycle {
	return &clusterLifecycle{sessions: sessions, emitter: emitter, slowThreshold: config.ClusterLifecycleSlowLoadingThreshold}
}

// SetState transitions a cluster to the given state. It cancels any pending slow timer,
// starts a new one if entering Loading, and invokes the emitter callback.
func (cl *clusterLifecycle) SetState(clusterId string, state ClusterLifecycleState) {
	if previous, changed := cl.sessions.transition(clusterId, state, cl.slowThreshold, cl.emitter); changed && cl.emitter != nil {
		cl.emitter(clusterId, state, previous)
	}
}

func (m *ClusterRuntimeManager) applyNamespaceReadiness(id string, source *system.Subsystem, readiness snapshot.NamespaceWorkloadReadiness) {
	if m == nil || m.clusterLifecycle == nil {
		return
	}
	cl := m.clusterLifecycle
	previous, next := cl.sessions.settleNamespaces(id, source, readiness)
	if previous != next && cl.emitter != nil {
		cl.emitter(id, next, previous)
	}
}

func isClientInitializationState(state ClusterLifecycleState) bool {
	return state == ClusterStateConnecting || state == ClusterStateConnected
}

func isRefreshServingState(state ClusterLifecycleState) bool {
	return state == ClusterStateLoading || state == ClusterStateLoadingSlow || state == ClusterStateDegraded || state == ClusterStateReady
}

// GetState returns the current lifecycle state for a cluster.
// Returns an empty string if the cluster is not tracked.
func (cl *clusterLifecycle) GetState(clusterId string) ClusterLifecycleState {
	return cl.sessions.lifecycleState(clusterId)
}

func (cl *clusterLifecycle) GetAllStates() map[string]ClusterLifecycleState {
	return cl.sessions.lifecycleStates()
}

// Replay emits the cluster's current authoritative state without changing the
// state machine or restarting its slow-loading timer. Foreground activation uses
// this after governor reconciliation so a frontend that missed an earlier edge
// converges even when the backend state itself did not change.
func (cl *clusterLifecycle) Replay(clusterId string) {
	if state := cl.GetState(clusterId); state != "" && cl.emitter != nil {
		cl.emitter(clusterId, state, state)
	}
}
