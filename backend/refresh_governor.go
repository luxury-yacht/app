package backend

import (
	"context"
	"fmt"
	"maps"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	"github.com/luxury-yacht/app/backend/internal/config"
	"github.com/luxury-yacht/app/backend/internal/logsources"
	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/snapshot"
	"github.com/luxury-yacht/app/backend/refresh/system"
)

// initGovernor seeds the process-wide resource governor. Its limits come from the
// settings (SetBackgroundClusterLimits). Called once during ApplicationRuntime composition.
func (a *RefreshCoordinator) initGovernor() {
	if a == nil {
		return
	}
	// Decide the spill's cross-restart fate once at startup: keep the previous session's
	// spill if its format matches this build (so cold-start re-paints from disk), else
	// discard it (first run or an upgrade that may have changed a row struct).
	a.resetSpillRootForFormat()
	a.governorMu.Lock()
	defer a.governorMu.Unlock()
	a.governorWindows = make(map[string]string)
	a.governorCompared = make(map[string][]string)
	a.governorPlanned = make(map[string]system.ResourceTier)
	a.governorApplied = make(map[string]system.ResourceTier)
	a.governorNow = time.Now
}

// ensureGovernorStateLocked lazily initializes governor state for coordinator
// fixtures built without the constructor, so the governor never assigns to a
// nil map. Callers must hold governorMu.
func (a *RefreshCoordinator) ensureGovernorStateLocked() {
	if a.governorWindows == nil {
		a.governorWindows = make(map[string]string)
	}
	if a.governorCompared == nil {
		a.governorCompared = make(map[string][]string)
	}
	if a.governorPlanned == nil {
		a.governorPlanned = make(map[string]system.ResourceTier)
	}
	if a.governorApplied == nil {
		a.governorApplied = make(map[string]system.ResourceTier)
	}
	if a.governorPausedForMemory == nil {
		a.governorPausedForMemory = make(map[string]bool)
	}
	if a.governorNow == nil {
		a.governorNow = time.Now
	}
}

func (a *RefreshCoordinator) governorTime() time.Time {
	if a == nil {
		return time.Now()
	}
	a.governorMu.Lock()
	now := a.governorNow
	a.governorMu.Unlock()
	if now == nil {
		return time.Now()
	}
	return now()
}

// governorKeepsClusterCold reports whether the latest serialized governor plan
// intentionally keeps clusterID without live producers. The plan is published
// before lifecycle work starts: cooling closes the catalog gate before feeds stop,
// while re-warming opens it before the fresh catalog starts. governorApplied is
// deliberately separate because it records only completed lifecycle work.
func (a *RefreshCoordinator) governorKeepsClusterCold(clusterID string) bool {
	if a == nil || clusterID == "" {
		return false
	}
	a.governorMu.Lock()
	defer a.governorMu.Unlock()
	tier, tracked := a.governorPlanned[clusterID]
	return tracked && tier == system.TierCold
}

// governorAwaitsRewarm reports whether the governor wants the cluster live and
// nothing has made it so.
func (a *RefreshCoordinator) governorAwaitsRewarm(clusterID string) bool {
	a.governorMu.Lock()
	planned, open := a.governorPlanned[clusterID]
	a.governorMu.Unlock()
	return open && planned != system.TierCold && !a.clusterIsLive(clusterID) && !a.startsWithItsConnection(clusterID)
}

func (a *RefreshCoordinator) clusterIsLive(clusterID string) bool {
	subsystem := a.getRefreshSubsystem(clusterID)
	return subsystem != nil && !subsystem.Cooled.Load()
}

// setGovernorVisibleLocked commits foreground intent and its workspace
// revision together. The caller must hold governorMu.
func (a *RefreshCoordinator) setGovernorVisibleLocked(clusterID string) {
	if a.governorVisible == clusterID {
		return
	}
	a.governorVisible = clusterID
	a.clusterWorkspace.markClusterWorkspaceChanged()
}

// SetVisibleCluster records the cluster the user is currently viewing and
// re-tiers the open clusters accordingly, for commands that name no window.
// Windows use SetWindowVisibleCluster.
//
// Moving the cluster to the front of the MRU keeps the most-recently-viewed
// clusters warm; the governor policy then decides which stay Background and
// which go Cold.
func (a *RefreshCoordinator) SetVisibleCluster(clusterID string) {
	if a == nil || clusterID == "" {
		return
	}
	a.governorMu.Lock()
	a.ensureGovernorStateLocked()
	a.setGovernorVisibleLocked(clusterID)
	a.governorMRU = moveToFront(a.governorMRU, clusterID)
	a.governorMu.Unlock()

	a.reconcileGovernor()
	a.clusterRuntime.replayClusterLifecycle(clusterID)
}

func (a *RefreshCoordinator) visibleClusterForWindow(windowID string) string {
	if a == nil {
		return ""
	}
	a.governorMu.Lock()
	defer a.governorMu.Unlock()
	if windowID != "" {
		return a.governorWindows[windowID]
	}
	return a.governorVisible
}

// Discovery can close the last tab without another report from the window.
// Retire its demand with the cluster. An empty window still counts as having
// reported, so opening another cluster cannot give it a default foreground.
func (a *RefreshCoordinator) retireClusterDemand(clusterID string) {
	a.governorMu.Lock()
	if a.governorVisible == clusterID {
		a.setGovernorVisibleLocked("")
	}
	for window, visible := range a.governorWindows {
		if visible == clusterID {
			a.governorWindows[window] = ""
			a.clusterWorkspace.markClusterWorkspaceChanged()
		}
	}
	for window, compared := range a.governorCompared {
		if slices.Contains(compared, clusterID) {
			remaining := slices.DeleteFunc(slices.Clone(compared), func(id string) bool { return id == clusterID })
			a.storeWindowComparedLocked(window, remaining)
		}
	}
	a.governorMu.Unlock()
	a.reconcileGovernorSoon()
}

// SetWindowVisibleCluster records one peer window's foreground demand. Multiple
// windows may therefore keep different clusters in the Foreground tier. A window that
// shows no cluster, such as one on Global, reports an empty ID. The compared clusters are
// in view too, in the window's open comparison. Each report replaces the last one.
func (a *RefreshCoordinator) SetWindowVisibleCluster(windowID, clusterID string, compared ...string) {
	windowID = strings.TrimSpace(windowID)
	clusterID = strings.TrimSpace(clusterID)
	if a == nil || windowID == "" {
		return
	}
	a.governorMu.Lock()
	a.ensureGovernorStateLocked()
	// The default stands in only until a window reports.
	a.setGovernorVisibleLocked("")
	if previous, reported := a.governorWindows[windowID]; !reported || previous != clusterID {
		a.leaveWindowClusterLocked(windowID)
		a.governorWindows[windowID] = clusterID
		a.clusterWorkspace.markClusterWorkspaceChanged()
	}
	a.setWindowComparedLocked(windowID, compared)
	if clusterID != "" {
		a.governorMRU = moveToFront(a.governorMRU, clusterID)
	}
	a.governorMu.Unlock()

	a.reconcileGovernor()
	if clusterID != "" {
		a.clusterRuntime.replayClusterLifecycle(clusterID)
	}
}

// setWindowComparedLocked replaces the clusters a window compares. Like the cluster it
// shows, a compared one was viewed until now. The caller holds governorMu.
func (a *RefreshCoordinator) setWindowComparedLocked(windowID string, compared []string) {
	for _, clusterID := range slices.Concat(a.governorCompared[windowID], compared) {
		a.governorMRU = moveToFront(a.governorMRU, clusterID)
	}
	a.storeWindowComparedLocked(windowID, compared)
}

// Retiring a cluster must not reorder the other clusters in the MRU.
func (a *RefreshCoordinator) storeWindowComparedLocked(windowID string, compared []string) {
	if len(compared) == 0 {
		delete(a.governorCompared, windowID)
		return
	}
	a.governorCompared[windowID] = compared
}

// leaveWindowClusterLocked ends a window's foreground demand. The window showed its
// cluster until now, however long ago it switched to it, so the cluster was viewed last.
// The caller holds governorMu.
func (a *RefreshCoordinator) leaveWindowClusterLocked(windowID string) {
	if clusterID := a.governorWindows[windowID]; clusterID != "" {
		a.governorMRU = moveToFront(a.governorMRU, clusterID)
		a.clusterWorkspace.markClusterWorkspaceChanged()
	}
	delete(a.governorWindows, windowID)
}

// releaseWorkspaceWindowForeground removes a closed window's foreground demand.
// Cluster-tab ownership is released by ReleaseWorkspaceWindow at the serialized
// selection boundary. The close does not wait for the cluster to pause.
func (a *RefreshCoordinator) releaseWorkspaceWindowForeground(windowID string) {
	windowID = strings.TrimSpace(windowID)
	if a == nil || windowID == "" {
		return
	}
	a.governorMu.Lock()
	a.ensureGovernorStateLocked()
	a.setWindowComparedLocked(windowID, nil)
	a.leaveWindowClusterLocked(windowID)
	a.governorMu.Unlock()
	a.reconcileGovernorSoon()
}

func (a *RefreshCoordinator) visibleClustersLocked() map[string]bool {
	visible := make(map[string]bool, len(a.governorWindows)+1)
	if a.governorVisible != "" {
		visible[a.governorVisible] = true
	}
	for _, clusterID := range a.governorWindows {
		if clusterID != "" {
			visible[clusterID] = true
		}
	}
	return visible
}

func (a *RefreshCoordinator) comparedClustersLocked() map[string]bool {
	compared := make(map[string]bool)
	for _, clusterIDs := range a.governorCompared {
		for _, clusterID := range clusterIDs {
			compared[clusterID] = true
		}
	}
	return compared
}

// moveToFront returns mru with id at the front, preserving the relative order of
// the remaining entries and de-duplicating id.
func moveToFront(mru []string, id string) []string {
	next := make([]string, 0, len(mru)+1)
	next = append(next, id)
	for _, existing := range mru {
		if existing != id {
			next = append(next, existing)
		}
	}
	return next
}

// governorExecutor applies a single tier transition. The production
// implementation reuses the existing per-cluster build/teardown; tests
// substitute a recorder so reconcile's dispatch decisions can be verified
// without standing up real subsystems.
type governorExecutor interface {
	// ensureRunning asks for the cluster's subsystem if it is not running, without
	// waiting for it. Metrics activity is owned independently by cluster-scoped
	// frontend leases. It reports whether the requested live tier was reached.
	ensureRunning(clusterID string) bool
	// teardown reaches Cold only after its retained serving baseline exists. It
	// reports false while that server-owned preparation is still running.
	teardown(clusterID string) bool
}

// reconcileGovernor computes the desired tier for every open cluster and applies
// the transitions needed to reach it. It is idempotent and safe to call
// repeatedly: clusters already at their desired tier produce no action.
func (a *RefreshCoordinator) reconcileGovernor() {
	a.reconcileGovernorWith(a.realGovernorExecutor())
}

// reconcileGovernorSoon has the memory loop reconcile, for a caller that must not wait
// for clusters to pause.
func (a *RefreshCoordinator) reconcileGovernorSoon() {
	select {
	case a.governorRecheck <- struct{}{}:
	default:
	}
}

// reconcileGovernorWith is the testable core: it reads the governor state under
// governorMu, computes transitions, then dispatches them through exec. Slow executor
// calls run outside governorMu so newer visibility and pressure intent can still be
// recorded; governorReconcileMu orders their application so executor calls cannot
// overlap on an intermediate subsystem state.
func (a *RefreshCoordinator) reconcileGovernorWith(exec governorExecutor) {
	if a == nil || exec == nil {
		return
	}
	// Applying a tier is a multi-step lifecycle operation: cooling stops feeds
	// before publishing the cooled subsystem, while warming replaces the entire
	// subsystem. Never let another reconcile act on that intermediate state.
	a.governorReconcileMu.Lock()
	defer a.governorReconcileMu.Unlock()

	open := a.openClusterIDs()

	a.governorMu.Lock()
	a.ensureGovernorStateLocked()
	// The visible cluster is always considered open: the frontend may signal it a
	// beat before its clients finish registering, and the user's active cluster
	// must never be dropped from the MRU as if it had closed.
	visible := a.visibleClustersLocked()
	for clusterID := range visible {
		open[clusterID] = true
	}
	// A compared cluster can close while its dialog is open. It then stays closed.
	compared := a.comparedClustersLocked()
	maps.DeleteFunc(compared, func(clusterID string, _ bool) bool { return !open[clusterID] })
	maps.Copy(visible, compared)
	// Restrict the MRU to clusters that are still open (closed clusters are torn
	// down by the connection lifecycle, not the governor) and drop their stale
	// tier so a later re-open re-tiers from scratch.
	mru := intersectOrdered(a.governorMRU, open)
	a.governorMRU = mru
	a.forgetOutdatedTiersLocked(open)
	a.releasePausedForMemoryLocked(open, visible)
	desired := a.governorPolicy.Assign(mru, visible, a.governorPausedForMemory)
	transitions := system.PlanGovernorTransitions(a.governorApplied, desired)
	// Catalog start/stop runs inside the lifecycle executor. Publish the plan
	// first so those nested operations see where the serialized transition is
	// going, while governorApplied continues to describe the state actually
	// reached (including deferred Cold preparation).
	a.governorPlanned = make(map[string]system.ResourceTier, len(desired))
	for id, tier := range desired {
		a.governorPlanned[id] = tier
	}
	a.governorMu.Unlock()

	for _, t := range transitions {
		applied := false
		switch {
		case t.Teardown:
			applied = exec.teardown(t.ClusterID)
		case t.EnsureRunning:
			applied = exec.ensureRunning(t.ClusterID)
		}
		if applied {
			// Record the tier only after the executor reaches it. A deferred Cold
			// transition remains at its live tier, so the retained-baseline callback
			// can reconcile it again instead of leaving it permanently misclassified.
			a.governorMu.Lock()
			a.governorApplied[t.ClusterID] = t.Tier
			a.governorMu.Unlock()
		}
	}
}

// releasePausedForMemoryLocked lets clusters that were paused to free memory return: one
// that is opened, and all of them once a cluster has closed. Nothing else brings them
// back, because the memory that pausing freed is what loading them would use again. The
// caller holds governorMu.
func (a *RefreshCoordinator) releasePausedForMemoryLocked(open, visible map[string]bool) {
	for id := range a.governorPlanned {
		if !open[id] {
			clear(a.governorPausedForMemory)
			return
		}
	}
	for id := range visible {
		delete(a.governorPausedForMemory, id)
	}
}

// forgetOutdatedTiersLocked drops the tiers of closed clusters, and of Cold ones that
// other work, such as a kubeconfig edit, has made live. The caller holds governorMu.
func (a *RefreshCoordinator) forgetOutdatedTiersLocked(open map[string]bool) {
	for id, tier := range a.governorApplied {
		if !open[id] || tier == system.TierCold && a.clusterIsLive(id) {
			delete(a.governorApplied, id)
		}
	}
}

// openClusterIDs returns the set of clusters that are currently open. A cluster
// is open if it has selected kubeconfig clients OR a live refresh subsystem (the
// latter covers clusters whose subsystem is up before the governor first runs).
func (a *RefreshCoordinator) openClusterIDs() map[string]bool {
	open := make(map[string]bool)
	for _, clusterID := range a.clusterRuntime.snapshotClusterIDs() {
		open[clusterID] = true
	}
	for id := range a.snapshotRefreshSubsystems() {
		open[id] = true
	}
	return open
}

// intersectOrdered keeps ids that are in the open set, preserving order, and
// appends any open ids missing from ids (e.g. clusters opened without ever being
// the visible one) to the back so they are still eligible for the warm budget.
func intersectOrdered(ids []string, open map[string]bool) []string {
	seen := make(map[string]bool, len(ids))
	out := make([]string, 0, len(open))
	for _, id := range ids {
		if open[id] && !seen[id] {
			out = append(out, id)
			seen[id] = true
		}
	}
	for id := range open {
		if !seen[id] {
			out = append(out, id)
			seen[id] = true
		}
	}
	return out
}

// realGovernorExecutor wires the governor's tier transitions to the existing
// per-cluster build/teardown APIs.
func (a *RefreshCoordinator) realGovernorExecutor() governorExecutor {
	return &refreshGovernorExecutor{refresh: a}
}

type refreshGovernorExecutor struct {
	refresh *RefreshCoordinator
}

// ensureRunning leaves a cluster that is not live to the reconnect loop. Loading it
// takes as long as the cluster does, and every other tier change and the tab
// commands wait for this one. A cooled cluster serves what it has until then. Metrics
// demand is routed separately by cluster ID.
func (e *refreshGovernorExecutor) ensureRunning(clusterID string) bool {
	a := e.refresh
	if a == nil {
		return false
	}
	if !a.clusterIsLive(clusterID) {
		a.reconnectSoon()
		return false
	}
	if err := a.ensureObjectCatalogForCluster(clusterID); err != nil {
		if a.logger != nil {
			a.logger.Warn(fmt.Sprintf("Governor could not complete live tier for cluster %s: %v", a.clusterRuntime.clusterLabelForID(clusterID), err), logsources.Refresh, clusterID, a.clusterRuntime.clusterNameForID(clusterID))
		}
		return false
	}
	return true
}

// teardown moves the cluster to the governor's Cold tier. It first attempts to COOL the
// cluster — stop its feeds and swap its maintained stores to off-heap mmap-backed columns,
// keeping the subsystem registered so it still serves Build queries — and only falls back to a
// full teardown (heap fully reclaimed, blank until re-warm) if cooling fails at any step. Either
// way the cluster's reflector/metrics heap is reclaimed.
func (e *refreshGovernorExecutor) teardown(clusterID string) bool {
	a := e.refresh
	if a == nil {
		return false
	}
	subsystem := a.getRefreshSubsystem(clusterID)
	if subsystem == nil {
		// A cluster that is still connecting is about to run, so it is not Cold yet.
		return !a.startsWithItsConnection(clusterID)
	}
	if !subsystem.ColdServingReady() {
		a.startColdPreparation(clusterID, subsystem)
		if pendingFor, heapInuse, force := a.shouldForceColdTeardown(subsystem); force {
			if a.logger != nil {
				a.logger.Warn(fmt.Sprintf(
					"Governor cold preparation for cluster %s remained unsettled for %s under sustained memory pressure; forcing full teardown (heap in use: %d bytes)",
					a.clusterRuntime.clusterLabelForID(clusterID),
					pendingFor.Round(time.Second),
					heapInuse,
				), logsources.Refresh, clusterID, a.clusterRuntime.clusterNameForID(clusterID))
			}
			// Use the normal full-teardown path so feeds stop, the generation-owned
			// preparation is canceled, and every available store is spilled before
			// heap is reclaimed. The catalog stops with the live producers.
			a.teardownSubsystem(clusterID, subsystem)
			a.reportPaused(clusterID)
			runtime.GC()
			debug.FreeOSMemory()
			return true
		}
		return false
	}
	a.coolClusterToMmapServing(clusterID, subsystem)
	a.reportPaused(clusterID)
	return !a.clusterIsLive(clusterID)
}

// reportPaused tells the windows that a cluster's data no longer updates. One that has
// closed or loaded again meanwhile is not paused.
func (a *RefreshCoordinator) reportPaused(clusterID string) {
	now := a.governorTime().UnixMilli()
	a.refreshTopologyMu.Lock()
	defer a.refreshTopologyMu.Unlock()
	if a.clusterRuntime.clusterClientsForID(clusterID) != nil && !a.clusterIsLive(clusterID) {
		a.reportPausedAtLocked(clusterID, now)
	}
}

// reportPausedAtLocked runs under refreshTopologyMu, which the caller holds, so that the
// windows hear of a pause and a return in the order in which they happened.
func (a *RefreshCoordinator) reportPausedAtLocked(clusterID string, pausedAt int64) {
	if a.clusterWorkspace.setClusterPausedAt(clusterID, pausedAt) && a.emitEventFn != nil {
		a.emitEventFn(clusterPauseChangedEventName, ClusterPauseChangedEvent{ClusterID: clusterID, PausedAt: pausedAt})
	}
}

const (
	coldPreparationRetryInterval = 250 * time.Millisecond
	// One complete cache-bypass overview attempt gets the same bound used by
	// buildColdPreparationSnapshot. Only sustained memory pressure may trade the
	// settled retained baseline for a full teardown after this grace expires.
	coldPreparationPressureGrace = config.RefreshSyncTimeout + 5*time.Second
)

func (a *RefreshCoordinator) shouldForceColdTeardown(subsystem *system.Subsystem) (time.Duration, uint64, bool) {
	if a == nil || subsystem == nil {
		return 0, 0, false
	}
	pendingFor, pending := subsystem.ColdPreparationAge(a.governorTime())
	if !pending || pendingFor < coldPreparationPressureGrace {
		return pendingFor, 0, false
	}
	a.governorMu.Lock()
	underPressure := a.governorPressure
	heapInuse := a.governorHeapInuse
	a.governorMu.Unlock()
	return pendingFor, heapInuse, underPressure
}

// startColdPreparation waits for and builds the retained snapshots needed by
// surfaces that remain visible while a cluster is Cold. The work is server-owned
// and independent of frontend leases: until it succeeds, the subsystem stays live.
func (a *RefreshCoordinator) startColdPreparation(clusterID string, subsystem *system.Subsystem) {
	if a == nil || clusterID == "" || subsystem == nil || subsystem.SnapshotService == nil {
		return
	}
	refreshCtx := a.currentRefreshRuntimeContext()
	if refreshCtx == nil {
		return
	}
	preparationCtx, started := subsystem.BeginColdPreparation(refreshCtx, a.governorTime())
	if !started {
		return
	}
	go func() {
		namespaceBaselineReady := func() bool {
			if a.clusterRuntime.clusterLifecycleState(clusterID) != ClusterStateReady {
				return false
			}
			// The aggregate lifecycle may still carry Ready from a subsystem this
			// one replaced. When the namespace domain is registered, also require
			// this generation's own workload tracker to have real data or explicit
			// permission skips.
			return subsystem.NamespaceNotifier == nil || subsystem.NamespaceNotifier.WorkloadsReady()
		}
		stillCurrent := func() bool { return a.getRefreshSubsystem(clusterID) == subsystem }
		if !primeColdServingSnapshots(preparationCtx, subsystem.SnapshotService, clusterID, namespaceBaselineReady, stillCurrent) {
			return
		}
		// A rebuild may have replaced this subsystem while its sources settled.
		// Never transfer readiness across subsystem generations.
		if a.getRefreshSubsystem(clusterID) != subsystem {
			a.reconcileGovernor()
			return
		}
		subsystem.MarkColdServingReady()
		a.reconcileGovernor()
	}()
}

// primeColdServingSnapshots waits for the server-owned namespace lifecycle to
// prove its retained baseline, then builds cluster-overview. Waiting on lifecycle
// state performs no snapshot or Kubernetes API calls. Cache bypass forces the
// overview through its current source gates; its cluster-prefixed empty scope
// matches Global requests exactly.
func primeColdServingSnapshots(
	ctx context.Context,
	service refresh.SnapshotBuilder,
	clusterID string,
	namespaceBaselineReady func() bool,
	stillCurrent func() bool,
) bool {
	if ctx == nil || service == nil || clusterID == "" || namespaceBaselineReady == nil || stillCurrent == nil {
		return false
	}
	scope := refresh.JoinClusterScope(clusterID, "")
	for {
		if !stillCurrent() {
			return false
		}
		if namespaceBaselineReady() {
			if _, err := buildColdPreparationSnapshot(ctx, service, "cluster-overview", scope); err == nil {
				return true
			}
		}
		timer := time.NewTimer(coldPreparationRetryInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return false
		case <-timer.C:
		}
	}
}

func buildColdPreparationSnapshot(
	ctx context.Context,
	service refresh.SnapshotBuilder,
	domainName string,
	scope string,
) (*refresh.Snapshot, error) {
	attemptCtx, cancel := context.WithTimeout(ctx, config.RefreshSyncTimeout+5*time.Second)
	defer cancel()
	return service.Build(refresh.WithCacheBypass(attemptCtx), domainName, scope)
}

// coolClusterToMmapServing transitions a cluster to the Cold-tier SERVING state: it stops the
// feeds, swaps the maintained stores to off-heap mmap-backed columns, installs a cooled
// (always-settled) feed hub so the SnapshotBuilder keeps serving, marks the subsystem
// cooled, stops the object catalog, and reclaims the freed heap. On ANY cooling error it falls
// back to the existing full teardown so a cluster is never left half-cooled. The caller has
// checked that this subsystem has settled; one that replaced it meanwhile stays live.
func (a *RefreshCoordinator) coolClusterToMmapServing(clusterID string, subsystem *system.Subsystem) {
	if a == nil || clusterID == "" || subsystem == nil {
		return
	}

	cooled, err := a.coolSubsystem(clusterID, subsystem)
	if !cooled {
		return
	}
	message := "Governor cooled cluster %s (serving from mmap, heap reclaimed)"
	if err != nil {
		// Retire and spill any partially swapped stores before releasing their mappings.
		if a.logger != nil {
			a.logger.Warn(fmt.Sprintf("Governor cool failed for cluster %s, falling back to full teardown: %v", a.clusterRuntime.clusterLabelForID(clusterID), err), logsources.Refresh, clusterID, a.clusterRuntime.clusterNameForID(clusterID))
		}
		a.teardownSubsystem(clusterID, subsystem)
		message = "Governor cooled cluster %s (heap reclaimed)"
	}

	runtime.GC()
	debug.FreeOSMemory()
	if a.logger != nil {
		a.logger.Info(fmt.Sprintf(message, a.clusterRuntime.clusterLabelForID(clusterID)), logsources.Refresh, clusterID, a.clusterRuntime.clusterNameForID(clusterID))
	}
}

// coolSubsystem stops the feeds and the catalog, and swaps the stores. The subsystem
// stays registered to serve cooled queries. It does nothing and reports false once the
// cluster no longer routes to the subsystem: whatever withdrew that also stops it, and
// waits for this to end first. A factory reset does not wait for a subsystem that was
// withdrawn before it, so no tables are written after one.
func (a *RefreshCoordinator) coolSubsystem(clusterID string, subsystem *system.Subsystem) (bool, error) {
	subsystem.StopMu.Lock()
	defer subsystem.StopMu.Unlock()
	savedData := a.spillEpoch.Load()
	// A publication routes to the subsystem before it has registered what to stop here.
	a.refreshTopologyMu.Lock()
	routed := a.getRefreshSubsystem(clusterID) == subsystem
	a.refreshTopologyMu.Unlock()
	if !routed {
		return false, nil
	}
	a.stopRefreshGenerationProducers(clusterID, subsystem)
	err := errSavedDataReset
	a.spillUnlessReset(savedData, func() { err = a.installCooledStores(clusterID, subsystem) })
	return true, err
}

func (a *RefreshCoordinator) installCooledStores(clusterID string, subsystem *system.Subsystem) error {
	dir, err := a.clusterCooledMmapDir(clusterID, subsystem.APIServer)
	if err != nil {
		return err
	}
	closers, err := subsystem.Registry.CoolMaintainedStoresToMmap(dir)
	a.setCooledClosers(subsystem, closers)
	if err != nil {
		return err
	}
	// Producers have stopped; the frozen stores must no longer wait on their old sync gate.
	if svc, ok := subsystem.SnapshotService.(*snapshot.Service); ok {
		svc.SetFeedHub(system.NewCooledFeedHub())
	}
	subsystem.Cooled.Store(true)
	return nil
}

// seedGovernorFromOpenClusters initializes the MRU/visible/applied state from the
// currently open clusters and starts settling them to the policy's tiers. Called
// each time a cluster's first subsystem has been published.
// A Cold assignment remains live while its retained baseline settles. The first open cluster is treated
// as visible if none has been set yet, so a fresh start lands one Foreground. A window that has
// already reported its cluster owns foreground demand: the default would add a second Foreground
// that no window report clears, so that cluster could never go Cold.
func (a *RefreshCoordinator) seedGovernorFromOpenClusters() {
	if a == nil {
		return
	}
	open := a.openClusterIDs()

	a.governorMu.Lock()
	a.ensureGovernorStateLocked()
	a.governorMRU = intersectOrdered(a.governorMRU, open)
	if len(a.governorWindows) == 0 && (a.governorVisible == "" || !open[a.governorVisible]) {
		if len(a.governorMRU) > 0 {
			a.setGovernorVisibleLocked(a.governorMRU[0])
		}
	}
	a.governorMu.Unlock()

	// Leave last-applied tier updates to the serialized reconcile path. Its
	// ensureRunning calls are idempotent for a subsystem that is already launched;
	// Cold assignments prepare their retained baselines before cooling.
	a.reconcileGovernor()
}

// sampleGovernorMemory reads the heap in use and frees memory when it is over the
// threshold. Garbage that is not collected yet also counts as in use, and can be as much
// as the clusters' own data. A paused cluster stays paused, so none is chosen until the
// garbage is gone.
func (a *RefreshCoordinator) sampleGovernorMemory(heapInuse func() uint64, collectGarbage func()) {
	inUse := heapInuse()
	a.governorMu.Lock()
	couldPause := inUse > a.governorBudget && a.leastRecentlyViewedLiveLocked() != ""
	a.governorMu.Unlock()
	if couldPause {
		collectGarbage()
		inUse = heapInuse()
	}
	a.handleGovernorPressureSample(inUse)
}

// handleGovernorPressureSample pauses at most one cluster per sample, so the next sample
// shows whether that was enough. Every sample over the threshold re-drives reconciliation
// so a Cold transition deferred for retained-baseline preparation can reach its bounded
// pressure fallback.
func (a *RefreshCoordinator) handleGovernorPressureSample(heapInuse uint64) {
	if a == nil {
		return
	}
	a.governorMu.Lock()
	a.ensureGovernorStateLocked()
	underPressure := heapInuse > a.governorBudget
	a.governorPressure = underPressure
	a.governorHeapInuse = heapInuse
	if underPressure {
		if id := a.leastRecentlyViewedLiveLocked(); id != "" {
			a.governorPausedForMemory[id] = true
		}
	}
	a.governorMu.Unlock()

	if underPressure {
		a.reconcileGovernor()
	}
}

// leastRecentlyViewedLiveLocked returns the next cluster to pause for memory, or "" when
// every live one is in view. One that is already being paused is returned again until it
// stops: it has not freed its memory yet, so choosing another would pause too many. The
// caller holds governorMu.
func (a *RefreshCoordinator) leastRecentlyViewedLiveLocked() string {
	visible := a.visibleClustersLocked()
	maps.Copy(visible, a.comparedClustersLocked())
	for _, id := range slices.Backward(a.governorMRU) {
		if !visible[id] && a.clusterIsLive(id) {
			return id
		}
	}
	return ""
}

// startGovernorPressureLoop periodically samples heap usage and answers
// reconcileGovernorSoon. It stops when ctx is cancelled (bound to the refresh context, so
// no goroutine leak on shutdown).
func (a *RefreshCoordinator) startGovernorPressureLoop(ctx context.Context) {
	if a == nil || ctx == nil {
		return
	}
	ticker := time.NewTicker(config.GovernorPressureInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-a.governorRecheck:
			a.reconcileGovernor()
		case <-ticker.C:
			a.sampleGovernorMemory(processHeapInuse, runtime.GC)
		}
	}
}

func processHeapInuse() uint64 {
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	return stats.HeapInuse
}
