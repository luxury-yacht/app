package backend

import (
	"time"

	"github.com/luxury-yacht/app/backend/internal/config"
	"k8s.io/client-go/kubernetes"
)

type transportFailureState struct {
	failureCount int
	windowStart  time.Time
	lastRebuild  time.Time
	pending      uint64
}

func (s *clusterSessions) transportFailed(id string, source kubernetes.Interface, generation uint64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	session := s.byID[id]
	if session.clients == nil || source == nil || session.clients.client != source {
		return false
	}
	now := s.timeSource().Now()
	state := &session.transport
	if state.windowStart.IsZero() || now.Sub(state.windowStart) > config.ClusterTransportFailureWindow {
		state.failureCount = 0
		state.windowStart = now
	}
	state.failureCount++
	shouldRebuild := state.failureCount >= config.ClusterTransportFailureThreshold &&
		state.pending == 0 && now.Sub(state.lastRebuild) >= config.ClusterTransportRebuildCooldown
	if shouldRebuild {
		state.pending = generation
	}
	s.putLocked(id, session)
	return shouldRebuild
}

func (s *clusterSessions) transportSucceeded(id string, source kubernetes.Interface) {
	s.mu.Lock()
	defer s.mu.Unlock()
	session := s.byID[id]
	if session.clients != nil && source != nil && session.clients.client == source {
		session.transport.failureCount = 0
		s.putLocked(id, session)
	}
}

func (s *clusterSessions) ownsTransportRebuild(intent ClusterRuntimeIntent) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return intent.Generation != 0 && s.byID[intent.ClusterID].transport.pending == intent.Generation
}

// Charge the cooldown only once the cluster slot has admitted this attempt.
func (s *clusterSessions) startTransportRebuild(intent ClusterRuntimeIntent) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	session := s.byID[intent.ClusterID]
	if intent.Generation == 0 || session.transport.pending != intent.Generation {
		return false
	}
	session.transport.lastRebuild = s.timeSource().Now()
	s.putLocked(intent.ClusterID, session)
	return true
}

// A queued recovery can run after a tab closes and reopens. Only the
// requesting generation can clear a failure window or consume its cooldown.
func (s *clusterSessions) finishTransportRebuild(intent ClusterRuntimeIntent, started bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	session := s.byID[intent.ClusterID]
	if intent.Generation == 0 || session.transport.pending != intent.Generation {
		return
	}
	if started {
		session.transport = transportFailureState{lastRebuild: session.transport.lastRebuild}
	} else {
		session.transport = transportFailureState{}
	}
	s.putLocked(intent.ClusterID, session)
}
