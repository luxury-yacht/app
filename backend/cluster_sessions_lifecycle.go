package backend

import (
	"time"

	"k8s.io/utils/clock"
)

// Each transition creates a fresh token. The old timer may be about to run,
// even if Stop was called on it before the replacement started loading.
type clusterLifecycleEntry struct {
	state     ClusterLifecycleState
	slowTimer clock.Timer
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
	if s.closed || id == "" {
		return "", false
	}
	session := s.byID[id]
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
