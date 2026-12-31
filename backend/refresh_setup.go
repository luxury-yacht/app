package backend

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/luxury-yacht/app/backend/internal/errorstatus"
	"github.com/luxury-yacht/app/backend/internal/lifecycle"
	"github.com/luxury-yacht/app/backend/internal/logsources"
	"github.com/luxury-yacht/app/backend/internal/preferenceschema"
	"github.com/luxury-yacht/app/backend/objectcatalog"
	"github.com/luxury-yacht/app/backend/refresh/containerlogsstream"
	"github.com/luxury-yacht/app/backend/refresh/snapshot"
	"github.com/luxury-yacht/app/backend/refresh/system"
	"github.com/luxury-yacht/app/backend/refresh/telemetry"
	"github.com/luxury-yacht/app/backend/resourcemodel"
)

var newRefreshSubsystemWithServices = system.NewSubsystemWithServices

func (r *RefreshCoordinator) resolveMetricsInterval() time.Duration {
	if r == nil {
		return time.Duration(preferenceschema.DefaultMetricsRefreshIntervalMs) * time.Millisecond
	}
	r.metricsIntervalMu.RLock()
	defer r.metricsIntervalMu.RUnlock()
	return r.metricsInterval
}

// beginRefreshRuntimeContext explicitly opens the process refresh lifetime for a
// cluster that connects, or that waits for the reconnect loop. It is the only path
// that may reopen a deliberately stopped runtime after global teardown.
func (a *RefreshCoordinator) beginRefreshRuntimeContext() context.Context {
	return a.refreshRuntimeContext(true)
}

// ensureRefreshRuntimeContext establishes the process-level lifetime shared by
// refresh managers and the cluster heartbeat when it has never started. A late
// recovery/governor callback may not reopen one that global teardown deliberately
// stopped (beginRefreshRuntimeContext does).
func (a *RefreshCoordinator) ensureRefreshRuntimeContext() context.Context {
	return a.refreshRuntimeContext(false)
}

func (a *RefreshCoordinator) refreshRuntimeContext(reopen bool) context.Context {
	if a == nil || !a.runtimeAvailable() {
		return nil
	}
	a.refreshRuntimeMu.Lock()
	if reopen {
		a.refreshRuntimeStopped = false
	} else if a.refreshRuntimeStopped {
		a.refreshRuntimeMu.Unlock()
		return nil
	}
	if a.refreshDone != nil && !doneClosed(a.refreshDone) {
		ctx := lifecycle.Context(a.refreshDone)
		a.refreshRuntimeMu.Unlock()
		return ctx
	}
	ctx, cancel := context.WithCancel(a.CtxOrBackground())
	a.refreshDone = ctx.Done()
	a.refreshCancel = cancel
	a.refreshRuntimeMu.Unlock()

	// These must exist even when the runtime is first established by auth recovery
	// or by a cluster that cannot start its data services yet.
	go a.clusterRuntime.startHeartbeatLoop(ctx)
	go a.startGovernorPressureLoop(ctx)
	go newClusterReconnector(a).run(ctx)
	return ctx
}

func (a *RefreshCoordinator) currentRefreshRuntimeContext() context.Context {
	if a == nil {
		return nil
	}
	a.refreshRuntimeMu.Lock()
	defer a.refreshRuntimeMu.Unlock()
	if a.refreshRuntimeStopped || a.refreshDone == nil || doneClosed(a.refreshDone) {
		return nil
	}
	return lifecycle.Context(a.refreshDone)
}

// detachRefreshRuntimeContext closes the refresh lifetime to new work. The caller
// runs the returned cancel once everything started in it has stopped.
func (a *RefreshCoordinator) detachRefreshRuntimeContext() context.CancelFunc {
	a.refreshRuntimeMu.Lock()
	defer a.refreshRuntimeMu.Unlock()
	cancel := a.refreshCancel
	a.refreshCancel = nil
	a.refreshDone = nil
	a.refreshRuntimeStopped = true
	if cancel == nil {
		return func() {
			// The refresh lifetime never started, or was already detached.
		}
	}
	return cancel
}

func doneClosed(done <-chan struct{}) bool {
	select {
	case <-done:
		return true
	default:
		return false
	}
}

func (a *RefreshCoordinator) clusterClientsAllowRefresh(clients *clusterClients, meta ClusterMeta) bool {
	if clients.authFailedOnInit {
		a.logger.Warn(fmt.Sprintf("Skipping subsystem for cluster %s: auth failed during initialization", meta.Name), logsources.Refresh, meta.ID, meta.Name)
		return false
	}
	if clients.authManager == nil {
		return true
	}
	state, reason := clients.authManager.State()
	a.logger.Info(fmt.Sprintf("Auth state for cluster %s: %s (reason: %s)", meta.Name, state.String(), reason), logsources.Refresh, meta.ID, meta.Name)
	if clients.authManager.IsValid() {
		return true
	}
	a.logger.Warn(fmt.Sprintf("Skipping subsystem for cluster %s: auth not valid (state=%s)", meta.Name, state.String()), logsources.Refresh, meta.ID, meta.Name)
	return false
}

func (a *RefreshCoordinator) buildRefreshSubsystemForSelection(
	buildCtx context.Context,
	clients *clusterClients,
	clusterMeta ClusterMeta,
) (*system.Subsystem, error) {
	cfg := system.Config{
		KubernetesClient:           clients.client,
		MetricsClient:              clients.metrics(),
		RestConfig:                 clients.restConfig,
		MetricsInterval:            a.resolveMetricsInterval(),
		APIExtensionsClient:        clients.apiextensionsClient,
		GatewayClient:              clients.gatewayClient,
		GatewayAPIPresence:         clients.gatewayAPIPresence,
		DynamicClient:              clients.dynamicClient,
		ObjectDetailsProvider:      a.resources.objectDetailProvider(),
		Logger:                     a.logger,
		ContainerLogsTargetLimiter: a.sharedContainerLogsTargetLimiter(),
		ContainerLogsPerScopeLimit: a.containerLogsPolicy,
		NodeMaintenanceStore:       a.nodeMaintenanceStore,
		ClusterID:                  clusterMeta.ID,
		ClusterName:                clusterMeta.Name,
		AllowedNamespaces:          a.refreshAllowedNamespaces(clusterMeta.ID),
		AttentionIgnoreRules:       a.attention.attentionIgnoreRulesForCluster(clusterMeta.ID),
		AttentionIgnoredObjectPruner: func(ref resourcemodel.ResourceRef) {
			if err := a.attention.pruneClusterAttentionIgnoredObject(clusterMeta.ID, ref); err != nil {
				a.logger.Warn(fmt.Sprintf("Could not prune obsolete Attention ignore for cluster %s: %v", clusterMeta.Name, err), logsources.Settings, clusterMeta.ID, clusterMeta.Name)
			}
		},
	}

	cfg.ObjectCatalogService = func() *objectcatalog.Service {
		return a.objectCatalogServiceForCluster(clusterMeta.ID)
	}
	cfg.ObjectCatalogNamespaces = a.catalogNamespaceGroups

	subsystem, err := a.buildRefreshSubsystem(buildCtx, cfg)
	if err != nil {
		if errors.Is(buildCtx.Err(), context.DeadlineExceeded) {
			err = errorstatus.ClusterNotReady(fmt.Errorf("%w: %w", errClusterTimedOut, err))
		}
		return nil, err
	}
	subsystem.APIServer = apiServerIdentity(clients.restConfig)

	// Evict cached detail/YAML/helm responses on ingest changes,
	// then ring the object-details doorbell.
	a.registerResponseCacheInvalidation(subsystem, clusterMeta.ID)

	// Cluster-Ready self-build rides the namespaces doorbell; wired here so
	// selector-opened and auth-recovery subsystems get it too.
	a.wireNamespacesReadinessObserver(clusterMeta.ID, subsystem)

	// Warm-paint the freshly-built stores from this cluster's last spill BEFORE the manager
	// starts feeding (cross-restart cold-start, Tier 2.5 stage 2). Shared by every build
	// path — initial start, selection update, and auth/governor re-warm. The start paths call
	// ReconcileMaintainedStores after Manager.Start returns.
	if err := a.restoreClusterSpill(buildCtx, clusterMeta.ID, subsystem); err != nil {
		a.stopRefreshGeneration(clusterMeta.ID, subsystem)
		return nil, err
	}
	return subsystem, nil
}

// sharedContainerLogsTargetLimiter lazily creates the process-wide container-logs
// target limiter. containerLogsTargetLimiterMu is a LEAF lock: nothing else may be
// locked or loaded while it is held. Preferences dispatches the configured value to
// this owner only after releasing settingsMu, so reading settings here would reverse
// that settingsMu-to-limiter direction and permit a cross-goroutine ABBA deadlock.
// The limiter therefore starts at the default limit; successful settings load/update
// pushes the configured value through SetLimit afterwards.
func (r *RefreshCoordinator) sharedContainerLogsTargetLimiter() *containerlogsstream.GlobalTargetLimiter {
	if r == nil {
		return nil
	}
	// Guard the lazy init: per-cluster subsystem builds call this concurrently.
	r.containerLogsTargetLimiterMu.Lock()
	defer r.containerLogsTargetLimiterMu.Unlock()
	if r.containerLogsTargetLimiter == nil {
		r.containerLogsTargetLimiter = containerlogsstream.NewGlobalTargetLimiter(preferenceschema.DefaultObjPanelLogsTargetGlobalLimit)
	}
	return r.containerLogsTargetLimiter
}

// buildRefreshMux wires the aggregate refresh routes on top of the core API endpoints.
// All clusters are treated equally - telemetry and registry are taken from
// the first available cluster, but no single cluster is "special".
func (a *RefreshCoordinator) buildRefreshMux(
	subsystems map[string]*system.Subsystem,
	clusterOrder []string,
) (*http.ServeMux, *refreshAggregateHandlers, error) {
	if len(subsystems) == 0 {
		return nil, nil, errors.New("no subsystems available for mux")
	}

	// Use first available subsystem for shared telemetry (aggregate diagnostics).
	var sharedTelemetry *telemetry.Recorder
	for _, id := range clusterOrder {
		if sub := subsystems[id]; sub != nil && sub.Telemetry != nil {
			sharedTelemetry = sub.Telemetry
			break
		}
	}

	// Wrap the base refresh API with aggregate services for multi-cluster domains.
	aggregateService := newAggregateSnapshotService(subsystems)

	// Wire the workload lifecycle transition: deadline-settled data becomes
	// operational-but-degraded; a later authoritative sync becomes ready.
	aggregateService.onNamespaceSnapshot = func(clusterID string, readiness snapshot.NamespaceWorkloadReadiness) {
		state := a.clusterRuntime.clusterLifecycleState(clusterID)
		next := namespaceLifecycleStateForWorkloadReadiness(state, readiness)
		if next != state {
			a.clusterRuntime.setClusterLifecycleState(clusterID, next)
		}
	}
	aggregateQueue := newAggregateManualQueue(subsystems)
	aggregateContainerLogs := newAggregateContainerLogsStreamHandler(subsystems)
	aggregateResources, err := newAggregateResourceStreamHandler(subsystems, a.logger, sharedTelemetry)
	if err != nil {
		return nil, nil, err
	}

	// Diagnostics telemetry must be multi-cluster aware: aggregate every active
	// cluster's recorder (each stamps its own clusterId) instead of reporting one
	// picked cluster's counters. Re-scoped on cluster open/close via Update below.
	aggregateTelemetryHandler := newAggregateTelemetry(clusterOrder, subsystems)
	aggregateMetrics := newAggregateMetricsController(subsystems)

	mux := system.BuildRefreshMux(system.MuxConfig{
		SnapshotService: aggregateService,
		ManualQueue:     aggregateQueue,
		Telemetry:       aggregateTelemetryHandler,
		Metrics:         aggregateMetrics,
	})
	aggregates := &refreshAggregateHandlers{
		snapshot:      aggregateService,
		manual:        aggregateQueue,
		containerLogs: aggregateContainerLogs,
		resources:     aggregateResources,
		telemetry:     aggregateTelemetryHandler,
		metrics:       aggregateMetrics,
	}
	return mux, aggregates, nil
}

func namespaceLifecycleStateForWorkloadReadiness(
	current ClusterLifecycleState,
	readiness snapshot.NamespaceWorkloadReadiness,
) ClusterLifecycleState {
	switch readiness {
	case snapshot.NamespaceWorkloadReady:
		if current == ClusterStateLoading || current == ClusterStateLoadingSlow || current == ClusterStateDegraded {
			return ClusterStateReady
		}
	case snapshot.NamespaceWorkloadDegraded:
		if current == ClusterStateLoading || current == ClusterStateLoadingSlow {
			return ClusterStateDegraded
		}
	}
	return current
}

// refreshAggregateHandlers stores aggregate endpoints that need live cluster updates.
type refreshAggregateHandlers struct {
	snapshot      *aggregateSnapshotService
	manual        *aggregateManualQueue
	containerLogs *aggregateContainerLogsStreamHandler
	resources     *aggregateResourceStreamHandler
	telemetry     *aggregateTelemetry
	metrics       *aggregateMetricsController
}

// Update refreshes aggregate endpoint wiring without replacing the service route.
func (h *refreshAggregateHandlers) Update(clusterOrder []string, subsystems map[string]*system.Subsystem) error {
	if h == nil {
		return nil
	}
	if h.telemetry != nil {
		// Re-scope diagnostics telemetry to the new active cluster set so a
		// closed cluster's counters stop being reported.
		h.telemetry.Update(clusterOrder, subsystems)
	}
	if h.metrics != nil {
		h.metrics.Update(subsystems)
	}
	if h.resources != nil {
		if err := h.resources.Update(subsystems); err != nil {
			return err
		}
	}
	if h.snapshot != nil {
		h.snapshot.Update(subsystems)
	}
	if h.manual != nil {
		h.manual.UpdateConfig(subsystems)
	}
	if h.containerLogs != nil {
		h.containerLogs.Update(subsystems)
	}
	return nil
}

// transitionClusterToLoading marks a freshly published cluster as loading —
// EXCEPT when the cluster is already READY. The governor re-warms Cold
// clusters through this same chokepoint on tab switches, and re-warm serving
// is CONTINUOUS (the cooled mmap stores serve until the aggregate re-routes;
// the fresh stores are warm-painted from spill before the manager starts), so
// demoting a ready cluster painted "Starting data services" over data that
// never left the screen. Readiness is re-verified anyway: the rebuilt
// subsystem's namespaces notifier re-arms until its stores resettle, and the
// readiness self-build no-ops on an already-ready cluster.
func (a *RefreshCoordinator) transitionClusterToLoading(clusterID string) {
	if a == nil || clusterID == "" {
		return
	}
	if a.clusterRuntime.clusterLifecycleState(clusterID) == ClusterStateReady {
		return
	}
	a.clusterRuntime.setClusterLifecycleState(clusterID, ClusterStateLoading)
}

// wireNamespacesReadinessObserver closes the cluster-Ready loop server-side
// for ONE cluster: on each namespaces doorbell, while the cluster is still
// loading, self-build the namespaces snapshot (the exact build the
// loading→ready transition rides). Readiness must never depend on the
// frontend's fetch machinery asking first. This is wired at the per-cluster
// subsystem chokepoint — NOT in a one-shot loop at aggregate construction —
// because the notifier's post-readiness doorbell is ONE-SHOT and subsystems
// built later (selector-opened clusters, auth-recovery rebuilds) would drop
// it on an empty observer slot and wedge in loading until visited. The
// aggregate service is resolved at ring time: it is (re)built after
// subsystems exist.
func (a *RefreshCoordinator) wireNamespacesReadinessObserver(clusterID string, subsystem *system.Subsystem) {
	if a == nil || subsystem == nil || subsystem.NamespacesDoorbell == nil || clusterID == "" {
		return
	}
	subsystem.NamespacesDoorbell.Set(func(_, _ string) {
		go a.namespacesReadinessSelfBuild(clusterID)
	})
}

func (a *RefreshCoordinator) namespacesReadinessSelfBuild(clusterID string) {
	// Atomic load: this runs on doorbell goroutines while setup/teardown
	// (re)assign the aggregates.
	aggregates := a.refreshAggregates.Load()
	if aggregates == nil {
		return
	}
	a.clusterRuntime.buildNamespacesReadiness(aggregates.snapshot, clusterID)
}

// Publication, rather than construction, admits frontend refresh requests. Each
// committed generation also heals any settle ring lost before its route existed,
// including selector opens and recovery while another cluster is already serving.
func (a *RefreshCoordinator) startPublishedClusterReadiness(clusterID string) {
	a.transitionClusterToLoading(clusterID)
	go a.namespacesReadinessSelfBuild(clusterID)
}

// buildRefreshSubsystem constructs a refresh subsystem and stores permission cache state.
func (a *RefreshCoordinator) buildRefreshSubsystem(buildCtx context.Context, cfg system.Config) (*system.Subsystem, error) {
	subsystem, err := newRefreshSubsystemWithServices(buildCtx, cfg)
	if err != nil {
		return nil, err
	}

	if len(subsystem.PermissionIssues) > 0 {
		a.handlePermissionIssues(subsystem.PermissionIssues)
	}
	return subsystem, nil
}
