package backend

import (
	"sort"
	"time"
)

func (r *clusterSessions) metricsFor(meta ClusterMeta, qps int, burst int) *kubernetesAPIMetrics {
	if r == nil || meta.ID == "" {
		return nil
	}
	r.mu.Lock()
	session := r.byID[meta.ID]
	metrics := session.metrics
	if metrics == nil {
		metrics = &kubernetesAPIMetrics{clusterID: meta.ID}
		session.metrics = metrics
		r.putLocked(meta.ID, session)
	}
	r.mu.Unlock()
	metrics.mu.Lock()
	defer metrics.mu.Unlock()
	metrics.clusterName = meta.Name
	metrics.configuredQPS = qps
	metrics.configuredBurst = burst
	return metrics
}

func (r *clusterSessions) snapshotMetrics(now time.Time) []KubernetesAPIClientDiagnostics {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	active := make([]*kubernetesAPIMetrics, 0, len(r.byID))
	for _, session := range r.byID {
		if session.metrics != nil {
			active = append(active, session.metrics)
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
