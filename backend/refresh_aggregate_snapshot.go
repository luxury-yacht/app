package backend

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"k8s.io/klog/v2"

	"github.com/luxury-yacht/app/backend/internal/config"
	"github.com/luxury-yacht/app/backend/internal/errorstatus"
	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/snapshot"
	"github.com/luxury-yacht/app/backend/refresh/system"
)

// aggregateSnapshotService routes cluster-scoped snapshot builds to per-cluster services.
type aggregateSnapshotService struct {
	services map[string]*system.Subsystem
	mu       sync.RWMutex

	// onNamespaceSnapshot is called when a namespace snapshot reaches a settled workload state.
	// Used by the lifecycle module to transition loading -> degraded -> ready.
	onNamespaceSnapshot namespaceSettlement
}

// newAggregateSnapshotService builds an aggregator for the provided cluster snapshot services.
func newAggregateSnapshotService(subsystems map[string]*system.Subsystem) *aggregateSnapshotService {
	services := make(map[string]*system.Subsystem)
	for id, subsystem := range subsystems {
		if subsystem == nil || subsystem.SnapshotService == nil {
			continue
		}
		services[id] = subsystem
	}

	return &aggregateSnapshotService{services: services}
}

// Build routes one cluster-scoped snapshot request to the owning per-cluster service.
func (s *aggregateSnapshotService) Build(ctx context.Context, domain, scope string) (*refresh.Snapshot, error) {
	target, scopeValue := refresh.SplitClusterScope(scope)
	scoped := refresh.JoinClusterScope(target, scopeValue)
	return refresh.ReadAcrossClusterChange(ctx, func() (*refresh.Snapshot, error) {
		services := s.snapshotConfig()
		if err := requireActiveTarget(domain, target, services); err != nil {
			return nil, err
		}
		return generationSnapshotBuilder{target, services[target], s.onNamespaceSnapshot}.Build(ctx, domain, scoped)
	})
}

type namespaceSettlement func(clusterID string, source *system.Subsystem, readiness snapshot.NamespaceWorkloadReadiness)

// Both watched pages and finite reads can be the first settled answer after
// a timeout. Keep the issuing generation attached through the lifecycle update.
type generationSnapshotBuilder struct {
	clusterID string
	source    *system.Subsystem
	settle    namespaceSettlement
}

func (b generationSnapshotBuilder) Build(ctx context.Context, domain, scope string) (*refresh.Snapshot, error) {
	if b.source == nil || b.source.SnapshotService == nil {
		return nil, errorstatus.ClusterNotReady(errors.New("the snapshot service is unavailable for the cluster"))
	}
	data, err := b.source.SnapshotService.Build(ctx, domain, scope)
	if domain == "namespaces" && b.settle != nil {
		b.settleNamespaces(data, err)
	}
	return data, err
}

func (b generationSnapshotBuilder) settleNamespaces(data *refresh.Snapshot, err error) {
	// A denied list is settled, but its error must still reach the reader.
	if errorstatus.IsPermissionDenied(err) {
		b.settle(b.clusterID, b.source, snapshot.NamespaceWorkloadReady)
		return
	}
	if ready := namespaceSnapshotWorkloadReadiness(data); err == nil && ready != snapshot.NamespaceWorkloadPending {
		b.settle(b.clusterID, b.source, ready)
	}
}

// namespaceSnapshotWorkloadReadiness reads the typed backend-only workload startup state. A
// non-namespace payload is defensively treated as pending.
func namespaceSnapshotWorkloadReadiness(snap *refresh.Snapshot) snapshot.NamespaceWorkloadReadiness {
	if snap == nil {
		return snapshot.NamespaceWorkloadPending
	}
	payload, ok := snap.Payload.(snapshot.NamespaceSnapshot)
	if !ok {
		return snapshot.NamespaceWorkloadPending
	}
	return payload.WorkloadReadiness
}

// requireActiveTarget checks that the scope names a cluster with an active
// service. A missing cluster is the caller's mistake; an inactive one may
// still be starting.
func requireActiveTarget[T any](domain, target string, active map[string]T) error {
	if target == "" {
		return errorstatus.BadRequest(fmt.Errorf("cluster scope is required for domain %s", domain))
	}
	if _, ok := active[target]; !ok {
		return errorstatus.ClusterNotReady(errors.New("the cluster is not active"))
	}
	return nil
}

func (s *aggregateSnapshotService) snapshotConfig() map[string]*system.Subsystem {
	s.mu.RLock()
	defer s.mu.RUnlock()
	// Updates replace the entire map, so a read keeps its original route.
	return s.services
}

// Update refreshes the aggregate snapshot configuration after selection changes.
func (s *aggregateSnapshotService) Update(subsystems map[string]*system.Subsystem) {
	if s == nil {
		return
	}
	next := newAggregateSnapshotService(subsystems)
	s.mu.Lock()
	s.services = next.services
	s.mu.Unlock()
}

func (s *aggregateSnapshotService) generation(id string) generationSnapshotBuilder {
	return generationSnapshotBuilder{id, s.snapshotConfig()[id], s.onNamespaceSnapshot}
}

// The backend settles startup even when no window requests namespace rows.
// The notifier stops ringing once its sources settle, so a failed last read
// needs a retry of its own. Pending and degraded answers still follow the notifier.
func runNamespacesReadinessSelfBuild(state ClusterLifecycleState, builder generationSnapshotBuilder) {
	clusterID := builder.clusterID
	if state != ClusterStateLoading && state != ClusterStateLoadingSlow && state != ClusterStateDegraded {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), config.RefreshSyncTimeout)
	defer cancel()
	_, err := builder.Build(ctx, "namespaces", refresh.JoinClusterScope(clusterID, ""))
	if err != nil && !errorstatus.IsPermissionDenied(err) {
		klog.V(2).Infof("namespaces readiness self-build for %s: %v", clusterID, err)
		builder.source.RetryNamespaceReadiness()
	}
}
