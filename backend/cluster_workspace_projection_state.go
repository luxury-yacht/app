package backend

// markClusterWorkspaceChanged commits a mutation that can affect the aggregate
// workspace snapshot. Callers invoke it while still holding the lock that owns
// the changed source so a reader cannot observe the new value under the old
// revision.
func (p *ClusterWorkspaceProjection) markClusterWorkspaceChanged() {
	if p != nil {
		p.sessions.markWorkspaceChanged()
	}
}

func (p *ClusterWorkspaceProjection) incrementClusterScopeRevision(id string) {
	if p != nil {
		p.sessions.incrementClusterScopeRevision(id)
	}
}

func (p *ClusterWorkspaceProjection) setClusterPausedAt(id string, pausedAt int64) bool {
	return p != nil && p.sessions.setClusterPausedAt(id, pausedAt)
}

func (p *ClusterWorkspaceProjection) clusterWorkspaceRuntimeState() (map[string]ClusterHealthState, map[string]uint64, map[string]int64) {
	return p.sessions.clusterWorkspaceRuntimeState()
}
