package backend

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"k8s.io/klog/v2"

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
	onNamespaceSnapshot func(clusterID string, source *system.Subsystem, readiness snapshot.NamespaceWorkloadReadiness)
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
	snapshotData, source, err := s.buildOnCurrentService(ctx, domain, target, scoped)
	if stoppedByClusterChange(ctx, err) {
		snapshotData, source, err = s.buildOnCurrentService(ctx, domain, target, scoped)
	}
	if stoppedByClusterChange(ctx, err) {
		return nil, errorstatus.ClusterNotReady(errors.New("the cluster is changing"))
	}
	if err != nil {
		// A permission-denied namespaces domain is a SETTLED answer to "is the
		// cluster's data loaded" — there is no namespace list this user may
		// load. The Ready transition only ever fires from the namespaces
		// domain, so without this signal a restricted-RBAC cluster wedges in
		// "loading" forever. The error still propagates: the client renders
		// the permission message instead of a namespace list.
		if domain == "namespaces" && errorstatus.IsPermissionDenied(err) {
			s.notifyNamespaceSnapshot(target, source, snapshot.NamespaceWorkloadReady)
		}
		return nil, err
	}

	// Notify the lifecycle module only once workload startup is settled. Deadline settlement
	// produces Degraded (usable but incomplete); actual sync or an explicit permission skip
	// produces Ready. Pending snapshots still serve the fast namespace paint without claiming
	// either settled state. Later builds carry Degraded -> Ready recovery through the same callback.
	if domain == "namespaces" {
		readiness := namespaceSnapshotWorkloadReadiness(snapshotData)
		if readiness != snapshot.NamespaceWorkloadPending {
			s.notifyNamespaceSnapshot(target, source, readiness)
		}
	}
	return snapshotData, nil
}

// buildOnCurrentService reads from the service that serves the cluster now.
func (s *aggregateSnapshotService) buildOnCurrentService(
	ctx context.Context,
	domain, target, scoped string,
) (*refresh.Snapshot, *system.Subsystem, error) {
	services := s.snapshotConfig()
	if err := requireActiveTarget(domain, target, services); err != nil {
		return nil, nil, err
	}
	source := services[target]
	if source == nil || source.SnapshotService == nil {
		return nil, nil, errorstatus.ClusterNotReady(errors.New("the snapshot service is unavailable for the cluster"))
	}
	data, err := source.SnapshotService.Build(ctx, domain, scoped)
	return data, source, err
}

// stoppedByClusterChange reports a read that was cancelled although its caller still
// waits: pausing, resuming, or closing a cluster cancels the reads its service is running.
func stoppedByClusterChange(ctx context.Context, err error) bool {
	return errors.Is(err, context.Canceled) && ctx.Err() == nil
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

// notifyNamespaceSnapshot fires the lifecycle callback for a successful namespace snapshot.
func (s *aggregateSnapshotService) notifyNamespaceSnapshot(clusterID string, source *system.Subsystem, readiness snapshot.NamespaceWorkloadReadiness) {
	if s.onNamespaceSnapshot == nil {
		return
	}
	s.onNamespaceSnapshot(clusterID, source, readiness)
}

// runNamespacesReadinessSelfBuild closes the cluster workload-readiness loop server-side.
// Settled and Ready transitions only ever fire from a namespaces snapshot build
// (Build → notifyNamespaceSnapshot above), and historically that build was
// requested by the FRONTEND — a chain of lifecycle-event relays, scope
// derivation, and fetch machinery whose failure wedged clusters in
// loading/loading_slow with no retry (observed in the field: app opened on
// the Overview view, zero namespaces requests, status stuck until a view
// switch). The namespaces doorbell notifier re-arms until a post-settle
// build lands, so self-building here on each pending/degraded doorbell converges
// without frontend involvement — and pre-warms the cache the doorbell just
// invalidated. In steady state (ready) it is a no-op.
func runNamespacesReadinessSelfBuild(
	lifecycle *clusterLifecycle,
	aggregate *aggregateSnapshotService,
	clusterID string,
) {
	if lifecycle == nil || aggregate == nil || clusterID == "" {
		return
	}
	state := lifecycle.GetState(clusterID)
	if state != ClusterStateLoading && state != ClusterStateLoadingSlow && state != ClusterStateDegraded {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := aggregate.Build(ctx, "namespaces", refresh.JoinClusterScope(clusterID, "")); err != nil {
		// The doorbell re-arms until a settled build lands; the next ring
		// retries. Permission-denied namespaces flip readiness via the
		// error path inside Build.
		klog.V(2).Infof("namespaces readiness self-build for %s: %v", clusterID, err)
	}
}
