package backend

import (
	"context"
	"sort"
	"time"
)

// Register the limiter and counters together before discovery. A settings
// change during preflight then reaches both connecting and installed clients.
func (r *clusterSessions) apiUsageFor(ctx context.Context, meta ClusterMeta) *clusterAPIUsage {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || meta.ID == "" || clusterOperationCancelled(ctx) {
		return nil
	}
	session := r.byID[meta.ID]
	if session.apiUsage == nil {
		session.apiUsage = &clusterAPIUsage{
			clusterID: meta.ID, clusterName: meta.Name,
			limiter: newMutableKubernetesRateLimiter(r.qps, r.burst),
		}
		r.putLocked(meta.ID, session)
	}
	return session.apiUsage
}

func (r *clusterSessions) setRateLimits(qps, burst int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.qps, r.burst = qps, burst
	for _, session := range r.byID {
		if usage := session.apiUsage; usage != nil {
			usage.limiter.Set(qps, burst)
		}
	}
}

func (r *clusterSessions) snapshotMetrics(now time.Time) []KubernetesAPIClientDiagnostics {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	active := make([]*clusterAPIUsage, 0, len(r.byID))
	for _, session := range r.byID {
		if session.apiUsage != nil {
			active = append(active, session.apiUsage)
		}
	}
	r.mu.RUnlock()
	rows := make([]KubernetesAPIClientDiagnostics, 0, len(active))
	for _, metrics := range active {
		rows = append(rows, metrics.snapshot(now))
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].ClusterName == rows[j].ClusterName {
			return rows[i].ClusterID < rows[j].ClusterID
		}
		return rows[i].ClusterName < rows[j].ClusterName
	})
	return rows
}
