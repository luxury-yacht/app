package backend

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/luxury-yacht/app/backend/internal/config"
	"github.com/luxury-yacht/app/backend/internal/logsources"
	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/domain"
	"github.com/luxury-yacht/app/backend/refresh/system"
)

// refreshGenerationRuntime owns the contexts attached to one exact subsystem
// generation. Several generations may overlap briefly during a routed swap;
// the replacement retires only the old revalidator until reverse-order
// teardown reaches the old manager.
type refreshGenerationRuntime struct {
	clusterID          string
	managerCancel      context.CancelFunc
	revalidationCancel context.CancelFunc
}

// refreshGenerationActivation owns work started before a subsystem is
// published. Commit transfers revalidation ownership to the
// coordinator; rollback cancels and stops only this uncommitted generation.
type refreshGenerationActivation struct {
	refresh            *RefreshCoordinator
	clusterID          string
	subsystem          *system.Subsystem
	managerCancel      context.CancelFunc
	revalidationCancel context.CancelFunc
	committed          bool
	rolledBack         bool
}

func (a *RefreshCoordinator) startRefreshGeneration(
	ctx context.Context,
	clusterID string,
	subsystem *system.Subsystem,
) (*refreshGenerationActivation, error) {
	if a == nil {
		return nil, fmt.Errorf("refresh coordinator is nil")
	}
	if ctx == nil {
		return nil, fmt.Errorf("refresh runtime unavailable for cluster %s", a.clusterRuntime.clusterLabelForID(clusterID))
	}
	if clusterID == "" {
		return nil, fmt.Errorf("refresh generation cluster identifier is empty")
	}
	if subsystem == nil || subsystem.Manager == nil {
		return nil, fmt.Errorf("refresh manager unavailable for cluster %s", a.clusterRuntime.clusterLabelForID(clusterID))
	}

	clusterName := subsystem.ClusterMeta.ClusterName
	if clusterName == "" {
		clusterName = a.clusterRuntime.clusterNameForID(clusterID)
	}
	managerCtx, managerCancel := context.WithCancel(ctx)
	go a.runRefreshGenerationManager(managerCtx, clusterID, clusterName, subsystem.Manager, subsystem.Registry)

	revalidationCtx, revalidationCancel := context.WithCancel(ctx)
	failures := &clusterRebuildFailures{}
	subsystem.StartRevalidation(revalidationCtx, func(ctx context.Context) bool {
		return a.replaceOutdatedGeneration(ctx, clusterID, subsystem, failures)
	})
	return &refreshGenerationActivation{
		refresh:            a,
		clusterID:          clusterID,
		subsystem:          subsystem,
		managerCancel:      managerCancel,
		revalidationCancel: revalidationCancel,
	}, nil
}

func (a *RefreshCoordinator) runRefreshGenerationManager(
	ctx context.Context,
	clusterID string,
	clusterName string,
	manager *refresh.Manager,
	registry *domain.Registry,
) {
	if err := manager.Start(ctx); err != nil && !errors.Is(err, context.Canceled) {
		a.logger.Warn(fmt.Sprintf("Refresh manager for cluster %s stopped: %v", clusterName, err), logsources.Refresh, clusterID, clusterName)
		return
	}
	// Start blocks until the reflector stores settle. Remove rows
	// restored from spill when their objects disappeared while the app was closed.
	if registry != nil {
		registry.ReconcileMaintainedStores()
	}
}

func (activation *refreshGenerationActivation) commit() {
	if activation == nil || activation.refresh == nil || activation.committed || activation.rolledBack {
		return
	}
	activation.refresh.commitRefreshGenerationRuntime(
		activation.clusterID,
		activation.subsystem,
		activation.managerCancel,
		activation.revalidationCancel,
	)
	activation.managerCancel = nil
	activation.revalidationCancel = nil
	activation.committed = true
	activation.refresh.startPublishedClusterReadiness(activation.clusterID)
}

func (activation *refreshGenerationActivation) rollback() {
	if activation == nil || activation.refresh == nil || activation.committed || activation.rolledBack {
		return
	}
	activation.rolledBack = true
	if activation.managerCancel != nil {
		activation.managerCancel()
		activation.managerCancel = nil
	}
	if activation.revalidationCancel != nil {
		activation.revalidationCancel()
		activation.revalidationCancel = nil
	}
	activation.refresh.stopRefreshGeneration(activation.clusterID, activation.subsystem)
}

func refreshGenerationRuntimeCancellations(runtime refreshGenerationRuntime) []context.CancelFunc {
	cancellations := make([]context.CancelFunc, 0, 2)
	if runtime.revalidationCancel != nil {
		cancellations = append(cancellations, runtime.revalidationCancel)
	}
	if runtime.managerCancel != nil {
		cancellations = append(cancellations, runtime.managerCancel)
	}
	return cancellations
}

func (a *RefreshCoordinator) commitRefreshGenerationRuntime(
	clusterID string,
	subsystem *system.Subsystem,
	managerCancel context.CancelFunc,
	revalidationCancel context.CancelFunc,
) {
	if a == nil || clusterID == "" || subsystem == nil || managerCancel == nil || revalidationCancel == nil {
		return
	}
	a.refreshGenerationMu.Lock()
	if a.refreshGenerationRuntimes == nil {
		a.refreshGenerationRuntimes = make(map[*system.Subsystem]refreshGenerationRuntime)
	}
	var retired []context.CancelFunc
	for candidate, runtime := range a.refreshGenerationRuntimes {
		if candidate == subsystem {
			retired = append(retired, refreshGenerationRuntimeCancellations(runtime)...)
			delete(a.refreshGenerationRuntimes, candidate)
			continue
		}
		if runtime.clusterID == clusterID && runtime.revalidationCancel != nil {
			retired = append(retired, runtime.revalidationCancel)
			runtime.revalidationCancel = nil
			a.refreshGenerationRuntimes[candidate] = runtime
		}
	}
	a.refreshGenerationRuntimes[subsystem] = refreshGenerationRuntime{
		clusterID:          clusterID,
		managerCancel:      managerCancel,
		revalidationCancel: revalidationCancel,
	}
	a.refreshGenerationMu.Unlock()
	for _, cancel := range retired {
		cancel()
	}
}

func (a *RefreshCoordinator) takeRefreshGenerationRuntime(
	subsystem *system.Subsystem,
) refreshGenerationRuntime {
	if a == nil || subsystem == nil {
		return refreshGenerationRuntime{}
	}
	a.refreshGenerationMu.Lock()
	runtime := a.refreshGenerationRuntimes[subsystem]
	delete(a.refreshGenerationRuntimes, subsystem)
	a.refreshGenerationMu.Unlock()
	return runtime
}

func (a *RefreshCoordinator) stopRefreshGenerationRuntimesForCluster(clusterID string) {
	if a == nil || clusterID == "" {
		return
	}
	a.refreshGenerationMu.Lock()
	var subsystems []*system.Subsystem
	for subsystem, runtime := range a.refreshGenerationRuntimes {
		if runtime.clusterID != clusterID {
			continue
		}
		subsystems = append(subsystems, subsystem)
	}
	a.refreshGenerationMu.Unlock()
	for _, subsystem := range subsystems {
		a.stopRefreshGeneration(clusterID, subsystem)
	}
}

func (a *RefreshCoordinator) stopRemainingRefreshGenerationRuntimes() {
	if a == nil {
		return
	}
	a.refreshGenerationMu.Lock()
	remaining := make(map[*system.Subsystem]string, len(a.refreshGenerationRuntimes))
	for subsystem, runtime := range a.refreshGenerationRuntimes {
		remaining[subsystem] = runtime.clusterID
	}
	a.refreshGenerationMu.Unlock()
	for subsystem, clusterID := range remaining {
		a.stopRefreshGeneration(clusterID, subsystem)
	}
}

// stopRefreshGeneration is the single reverse-order stop contract for a live
// or partially built subsystem generation. It is generation-aware so stopping
// a replaced subsystem cannot cancel its routed replacement's revalidator.
func (a *RefreshCoordinator) stopRefreshGeneration(clusterID string, subsystem *system.Subsystem) {
	a.stopRefreshGenerationAfter(clusterID, subsystem, func() {
		// Nothing to save: only teardownSubsystems keeps the tables.
	})
}

// stopRefreshGenerationAfter lets save read the tables once they are quiescent, before
// the files that cooled ones are served from are released.
func (a *RefreshCoordinator) stopRefreshGenerationAfter(clusterID string, subsystem *system.Subsystem, save func()) {
	if a == nil || subsystem == nil {
		return
	}
	subsystem.StopMu.Lock()
	defer subsystem.StopMu.Unlock()
	a.stopRefreshGenerationProducers(clusterID, subsystem)
	retireRefreshGenerationReads(subsystem)
	save()
	a.closeCooledClosers(clusterID, subsystem)
}

// retireRefreshGenerationReads ends what cooling keeps live after producers
// stop: the stream hub's subscriptions, then snapshot serving.
func retireRefreshGenerationReads(subsystem *system.Subsystem) {
	if subsystem.ResourceStream != nil {
		subsystem.ResourceStream.Stop()
	}
	subsystem.RetireSnapshotServing()
}

// stopRefreshGenerationProducers is also used by cooling, which keeps reads
// live: snapshot serving and stream subscriptions.
func (a *RefreshCoordinator) stopRefreshGenerationProducers(clusterID string, subsystem *system.Subsystem) {
	if a == nil || subsystem == nil {
		return
	}
	// Catalog sync and its bridges retain this generation's ingest producers. Join them first, without touching a replacement's catalog.
	a.stopObjectCatalogEntry(a.removeObjectCatalogEntry(clusterID, subsystem))
	runtime := a.takeRefreshGenerationRuntime(subsystem)
	subsystem.CancelColdPreparation()
	subsystem.CancelInFlightSnapshots()
	if runtime.revalidationCancel != nil {
		runtime.revalidationCancel()
	}
	// The resource stream is the generation's doorbell: StopProducers waits for
	// running producer callbacks, so nothing rings or invalidates after it
	// returns.
	if subsystem.ResourceStream != nil {
		subsystem.ResourceStream.StopProducers()
	}
	if subsystem.ContainerLogs != nil {
		subsystem.ContainerLogs.Stop()
	}
	if runtime.managerCancel != nil {
		runtime.managerCancel()
	}
	if subsystem.Manager != nil {
		a.shutdownRefreshGenerationManager(clusterID, subsystem)
	}
}

func (a *RefreshCoordinator) shutdownRefreshGenerationManager(
	clusterID string,
	subsystem *system.Subsystem,
) {
	done := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), config.RefreshShutdownTimeout)
		defer cancel()
		done <- subsystem.Manager.Shutdown(ctx)
	}()

	timer := time.NewTimer(config.RefreshShutdownTimeout)
	defer timer.Stop()
	select {
	case err := <-done:
		if err != nil {
			a.logger.Warn(fmt.Sprintf("Failed to shutdown refresh manager for cluster %s: %v", subsystem.ClusterMeta.ClusterName, err), logsources.Refresh, clusterID, subsystem.ClusterMeta.ClusterName)
		}
	case <-timer.C:
		a.logger.Warn(fmt.Sprintf("Timed out waiting for refresh manager shutdown for cluster %s", subsystem.ClusterMeta.ClusterName), logsources.Refresh, clusterID, subsystem.ClusterMeta.ClusterName)
	}
}

// A revalidator belongs to one generation. Failed builds leave that generation serving
// and revalidating, unless they read an edited kubeconfig (endFailed); stale callbacks
// cannot replace a newer generation. It reports whether it ran: a cluster at other
// work is left alone.
func (a *RefreshCoordinator) replaceOutdatedGeneration(ctx context.Context, clusterID string, expected *system.Subsystem, failures *clusterRebuildFailures) (ran bool) {
	if a == nil || clusterID == "" || expected == nil || ctx.Err() != nil {
		return false
	}
	err := a.clusterRuntime.runBackgroundClusterOperation(ctx, clusterID, func(opCtx context.Context) error {
		ran = true
		a.replaceGeneration(opCtx, clusterID, expected, failures)
		return nil
	})
	if err != nil {
		a.logger.Warn(fmt.Sprintf("Refresh replacement for cluster %s failed: %v", expected.ClusterMeta.ClusterName, err), logsources.Refresh, clusterID, expected.ClusterMeta.ClusterName)
	}
	return ran
}

func (a *RefreshCoordinator) replaceGeneration(ctx context.Context, clusterID string, expected *system.Subsystem, failures *clusterRebuildFailures) {
	stillServed := func() bool {
		return !clusterOperationCancelled(ctx) && a.getRefreshSubsystem(clusterID) == expected
	}
	if !stillServed() {
		return
	}
	rebuild, ok := a.prepareClusterSubsystemRebuild(clusterID)
	if !ok {
		return
	}
	rebuild.failures = failures
	clients, next, ok := rebuild.build(ctx)
	if !stillServed() {
		a.stopRefreshGeneration(clusterID, next)
		return
	}
	if !ok || !rebuild.activate(clients, next) {
		rebuild.endFailed(ctx, clients)
		return
	}
	a.announcePermissions(clients)
}

// announcePermissions makes the windows ask again for what the account was denied, once
// these clients are in use. It may be another account, or have other permissions.
func (a *RefreshCoordinator) announcePermissions(clients *clusterClients) {
	clients.permissionsUnannounced = false
	if a.resources != nil {
		a.resources.forgetClusterResponses(clients.meta.ID)
	}
	a.askPermissionsAgain(clients.meta.ID)
}

// askPermissionsAgain makes the windows ask again for what they have no valid answer to.
func (a *RefreshCoordinator) askPermissionsAgain(clusterID string) {
	if a.emitEventFn != nil {
		a.emitEventFn(clusterPermissionsChangedEventName, ClusterPermissionsChangedEvent{ClusterID: clusterID})
	}
}
