package backend

import (
	"context"
	"sort"
	"time"
)

// Register before discovery sends its first request. Retirement may already
// have cleared the connection while the builder was reading the kubeconfig.
func (r *clusterSessions) metricsFor(ctx context.Context, meta ClusterMeta, qps int, burst int) *kubernetesAPIMetrics {
	r.mu.Lock()
	if r.closed || meta.ID == "" || clusterOperationCancelled(ctx) {
		r.mu.Unlock()
		return nil
	}
	session := r.byID[meta.ID]
	metrics := session.metrics
	if metrics == nil {
		metrics = &kubernetesAPIMetrics{clusterID: meta.ID, clusterName: meta.Name}
		session.metrics = metrics
		r.putLocked(meta.ID, session)
	}
	r.mu.Unlock()
	metrics.setLimits(qps, burst)
	return metrics
}

func (r *clusterSessions) clientMetrics(client *clusterClients) *kubernetesAPIMetrics {
	r.mu.RLock()
	defer r.mu.RUnlock()
	session := r.byID[client.meta.ID]
	if session.clients != client {
		return nil
	}
	return session.metrics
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
