package backend

import "strings"

func (s *clusterSessions) revision() uint64 {
	return s.workspaceRevision.Load()
}

func (s *clusterSessions) markWorkspaceChanged() {
	s.workspaceRevision.Add(1)
}

// A heartbeat can outlive a client's kubeconfig, close or rebuild. Only
// publish health for the same client set that sent the request.
func (s *clusterSessions) acceptHealth(clusterID string, source *clusterClients, health ClusterHealthState) bool {
	if strings.TrimSpace(clusterID) == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	session := s.byID[clusterID]
	if s.closed || session.clients != source {
		return false
	}
	if session.workspace.health != health {
		session.workspace.health = health
		s.putLocked(clusterID, session)
		s.workspaceRevision.Add(1)
	}
	return true
}

func (s *clusterSessions) incrementClusterScopeRevision(clusterID string) {
	if strings.TrimSpace(clusterID) == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	session := s.byID[clusterID]
	session.workspace.scopeRevision++
	s.putLocked(clusterID, session)
	s.workspaceRevision.Add(1)
}

// setClusterPausedAt records when a cluster's data stopped updating, or 0 once it is live,
// and reports whether that changed. A cluster that is already paused keeps its first time,
// because its data has not been updated since.
func (s *clusterSessions) setClusterPausedAt(clusterID string, pausedAt int64) bool {
	if strings.TrimSpace(clusterID) == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	session := s.byID[clusterID]
	if (session.workspace.pausedAt != 0) == (pausedAt != 0) {
		return false
	}
	session.workspace.pausedAt = pausedAt
	s.putLocked(clusterID, session)
	s.workspaceRevision.Add(1)
	return true
}

func (s *clusterSessions) clusterWorkspaceRuntimeState() (map[string]ClusterHealthState, map[string]uint64, map[string]int64) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	health := make(map[string]ClusterHealthState)
	revisions := make(map[string]uint64)
	paused := make(map[string]int64)
	for id, session := range s.byID {
		state := session.workspace
		if state.health != "" {
			health[id] = state.health
		}
		if state.scopeRevision != 0 {
			revisions[id] = state.scopeRevision
		}
		if state.pausedAt != 0 {
			paused[id] = state.pausedAt
		}
	}
	return health, revisions, paused
}
