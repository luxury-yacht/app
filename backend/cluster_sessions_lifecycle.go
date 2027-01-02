package backend

import (
	"time"

	"github.com/luxury-yacht/app/backend/internal/authstate"
	"github.com/luxury-yacht/app/backend/refresh/snapshot"
	"github.com/luxury-yacht/app/backend/refresh/system"
	"k8s.io/utils/clock"
)

// Each transition creates a fresh token. The old timer may be about to run,
// even if Stop was called on it before the replacement started loading.
type clusterLifecycleEntry struct {
	state     ClusterLifecycleState
	slowTimer clock.Timer
	// Preflight can reject credentials before the clients are installed.
	connectingAuth *authstate.Manager
}

func (entry *clusterLifecycleEntry) stopTimer() {
	if entry != nil && entry.slowTimer != nil {
		entry.slowTimer.Stop()
	}
}

type lifecycleEmitter func(string, ClusterLifecycleState, ClusterLifecycleState)

func (s *clusterSessions) transition(id string, next ClusterLifecycleState, threshold time.Duration, emit lifecycleEmitter) (ClusterLifecycleState, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.transitionLocked(id, next, threshold, emit)
}

func (s *clusterSessions) beginAuthentication(id string, manager *authstate.Manager) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if entry := s.byID[id].lifecycle; entry != nil && entry.state == ClusterStateConnecting {
		entry.connectingAuth = manager
	}
}

func (session clusterSession) ownsAuthentication(manager *authstate.Manager) bool {
	if session.clients != nil {
		return session.clients.authManager == manager
	}
	return manager != nil && session.lifecycle != nil && session.lifecycle.connectingAuth == manager
}

func (s *clusterSessions) ownsAuthentication(id string, manager *authstate.Manager) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.byID[id].ownsAuthentication(manager)
}

// A late verdict can arrive after this tab closed or the same ID reopened.
// Check the issuing manager and commit the failure in the same transition.
func (s *clusterSessions) interruptAuthentication(id string, manager *authstate.Manager, state authstate.State) (previous, next ClusterLifecycleState) {
	s.mu.Lock()
	defer s.mu.Unlock()
	session := s.byID[id]
	if !session.ownsAuthentication(manager) {
		return "", ""
	}
	next = ClusterStateAuthFailed
	if state == authstate.StateRecovering {
		// Recovery withdraws the routes. Even a successful first probe must
		// wait for publication before a serving cluster admits reads again.
		if session.lifecycle == nil || !isRefreshServingState(session.lifecycle.state) {
			return "", ""
		}
		next = ClusterStateReconnecting
	}
	previous, changed := s.transitionLocked(id, next, 0, nil)
	if !changed {
		return "", ""
	}
	if session.clients == nil {
		// Even recovery can arrive before preflight installs the clients.
		s.byID[id].lifecycle.connectingAuth = manager
	}
	return previous, next
}

// A namespaces read can finish after its tab closes and reopens under the same
// ID. Check its generation and commit readiness in one session transition.
func (s *clusterSessions) settleNamespaces(id string, source *system.Subsystem, readiness snapshot.NamespaceWorkloadReadiness) (previous, next ClusterLifecycleState) {
	s.mu.Lock()
	defer s.mu.Unlock()
	session := s.byID[id]
	if source == nil || session.refresh != source || session.lifecycle == nil {
		return "", ""
	}
	previous = session.lifecycle.state
	next = namespaceLifecycleStateForWorkloadReadiness(previous, readiness)
	if next != previous {
		s.transitionLocked(id, next, 0, nil)
	}
	return previous, next
}

func namespaceLifecycleStateForWorkloadReadiness(
	current ClusterLifecycleState,
	readiness snapshot.NamespaceWorkloadReadiness,
) ClusterLifecycleState {
	switch readiness {
	case snapshot.NamespaceWorkloadReady:
		if current == ClusterStateLoading || current == ClusterStateLoadingSlow || current == ClusterStateDegraded {
			return ClusterStateReady
		}
	case snapshot.NamespaceWorkloadDegraded:
		if current == ClusterStateLoading || current == ClusterStateLoadingSlow {
			return ClusterStateDegraded
		}
	}
	return current
}

func (s *clusterSessions) transitionLocked(id string, next ClusterLifecycleState, threshold time.Duration, emit lifecycleEmitter) (ClusterLifecycleState, bool) {
	if s.closed || id == "" {
		return "", false
	}
	session := s.byID[id]
	// A starting manager can reject credentials before publication finishes.
	// Its queued teardown must not leave a loading cluster without a route.
	if next == ClusterStateLoading && session.clients != nil && clusterClientsAuthInvalid(session.clients) {
		return "", false
	}
	var previous ClusterLifecycleState
	if old := session.lifecycle; old != nil {
		previous = old.state
		// Late client initialization cannot demote a serving cluster, nor
		// may an older degraded snapshot displace a latched ready state.
		if rejectsLateTransition(previous, next) {
			return previous, false
		}
		old.stopTimer()
	}
	entry := &clusterLifecycleEntry{state: next}
	session.lifecycle = entry
	s.putLocked(id, session)
	s.workspaceRevision.Add(1)
	if next == ClusterStateLoading {
		entry.slowTimer = s.timeSource().AfterFunc(threshold, func() {
			if s.markSlow(id, entry) && emit != nil {
				emit(id, ClusterStateLoadingSlow, ClusterStateLoading)
			}
		})
	}
	return previous, true
}

func rejectsLateTransition(previous, next ClusterLifecycleState) bool {
	return (isRefreshServingState(previous) && isClientInitializationState(next)) || (previous == ClusterStateReady && next == ClusterStateDegraded)
}

func (s *clusterSessions) markSlow(id string, expected *clusterLifecycleEntry) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.byID[id].lifecycle != expected || expected.state != ClusterStateLoading {
		return false
	}
	expected.state = ClusterStateLoadingSlow
	expected.slowTimer = nil
	s.workspaceRevision.Add(1)
	return true
}

func (s *clusterSessions) lifecycleState(id string) ClusterLifecycleState {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if entry := s.byID[id].lifecycle; entry != nil {
		return entry.state
	}
	return ""
}

func (s *clusterSessions) lifecycleStates() map[string]ClusterLifecycleState {
	s.mu.RLock()
	defer s.mu.RUnlock()
	result := make(map[string]ClusterLifecycleState, len(s.byID))
	for id, session := range s.byID {
		if session.lifecycle != nil {
			result[id] = session.lifecycle.state
		}
	}
	return result
}
