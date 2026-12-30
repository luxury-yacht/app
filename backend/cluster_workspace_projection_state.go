package backend

import (
	"maps"
	"strings"
)

// markClusterWorkspaceChanged commits a mutation that can affect the aggregate
// workspace snapshot. Callers invoke it while still holding the lock that owns
// the changed source so a reader cannot observe the new value under the old
// revision.
func (p *ClusterWorkspaceProjection) markClusterWorkspaceChanged() {
	if p != nil {
		p.clusterWorkspaceRevision.Add(1)
	}
}

func (p *ClusterWorkspaceProjection) setClusterHealth(clusterID string, health ClusterHealthState) {
	if p == nil || strings.TrimSpace(clusterID) == "" {
		return
	}
	p.clusterWorkspaceMu.Lock()
	if p.clusterHealth == nil {
		p.clusterHealth = make(map[string]ClusterHealthState)
	}
	if p.clusterHealth[clusterID] != health {
		p.clusterHealth[clusterID] = health
		p.markClusterWorkspaceChanged()
	}
	p.clusterWorkspaceMu.Unlock()
}

func (p *ClusterWorkspaceProjection) incrementClusterScopeRevision(clusterID string) {
	if p == nil || strings.TrimSpace(clusterID) == "" {
		return
	}
	p.clusterWorkspaceMu.Lock()
	if p.clusterScopeRevisions == nil {
		p.clusterScopeRevisions = make(map[string]uint64)
	}
	p.clusterScopeRevisions[clusterID]++
	p.markClusterWorkspaceChanged()
	p.clusterWorkspaceMu.Unlock()
}

// setClusterPausedAt records when a cluster's data stopped updating, or 0 once it is live,
// and reports whether that changed. A cluster that is already paused keeps its first time,
// because its data has not been updated since.
func (p *ClusterWorkspaceProjection) setClusterPausedAt(clusterID string, pausedAt int64) bool {
	if p == nil || strings.TrimSpace(clusterID) == "" {
		return false
	}
	p.clusterWorkspaceMu.Lock()
	defer p.clusterWorkspaceMu.Unlock()
	_, wasPaused := p.clusterPausedAt[clusterID]
	if wasPaused == (pausedAt != 0) {
		return false
	}
	if pausedAt == 0 {
		delete(p.clusterPausedAt, clusterID)
	} else {
		p.clusterPausedAt[clusterID] = pausedAt
	}
	p.markClusterWorkspaceChanged()
	return true
}

func (p *ClusterWorkspaceProjection) removeClusterWorkspaceRuntimeState(clusterID string) {
	if p == nil || clusterID == "" {
		return
	}
	p.clusterWorkspaceMu.Lock()
	_, hadHealth := p.clusterHealth[clusterID]
	_, hadScopeRevision := p.clusterScopeRevisions[clusterID]
	_, wasPaused := p.clusterPausedAt[clusterID]
	delete(p.clusterHealth, clusterID)
	delete(p.clusterScopeRevisions, clusterID)
	delete(p.clusterPausedAt, clusterID)
	if hadHealth || hadScopeRevision || wasPaused {
		p.markClusterWorkspaceChanged()
	}
	p.clusterWorkspaceMu.Unlock()
}

func (p *ClusterWorkspaceProjection) clusterWorkspaceRuntimeState() (map[string]ClusterHealthState, map[string]uint64, map[string]int64) {
	p.clusterWorkspaceMu.RLock()
	defer p.clusterWorkspaceMu.RUnlock()
	return maps.Clone(p.clusterHealth), maps.Clone(p.clusterScopeRevisions), maps.Clone(p.clusterPausedAt)
}
