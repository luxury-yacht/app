package backend

// ClusterWorkspaceProjection is the leaf owner of replayable per-cluster
// health, pause, and namespace-scope revision state. Source owners write through
// its narrow methods; it never owns clients, selections, or refresh subsystems.
type ClusterWorkspaceProjection struct {
	sessions *clusterSessions
}

func (p *ClusterWorkspaceProjection) revision() uint64 {
	if p == nil {
		return 0
	}
	return p.sessions.revision()
}

type clusterWorkspaceRuntime struct {
	health        ClusterHealthState
	scopeRevision uint64
	pausedAt      int64
}

func newClusterWorkspaceProjection(sessions *clusterSessions) *ClusterWorkspaceProjection {
	return &ClusterWorkspaceProjection{sessions: sessions}
}
