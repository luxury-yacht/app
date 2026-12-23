package backend

import (
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/luxury-yacht/app/backend/refresh/system"
)

// ResetRuntimeState unpublishes refresh transports before clearing transient
// resource caches and the app-owned cache tree. It is safe to call repeatedly.
func (a *RefreshCoordinator) ResetRuntimeState() error {
	if a == nil {
		return nil
	}
	a.teardownRefreshSubsystem()
	if a.resources != nil {
		a.resources.clearCaches()
	}
	if a.preferences == nil {
		return nil
	}
	cacheRoot, err := a.preferences.cacheDirPath()
	if err != nil {
		return err
	}
	a.spillMu.Lock()
	defer a.spillMu.Unlock()
	a.spillEpoch.Add(1)
	return os.RemoveAll(cacheRoot)
}

func (a *RefreshCoordinator) teardownRefreshSubsystem() {
	a.teardownRefreshIf(func() bool { return true })
}

// stopWithoutClusters ends the refresh runtime once no cluster has a connection. A
// cluster can connect at any time, and publishes only after it has clients.
func (a *RefreshCoordinator) stopWithoutClusters() (stopped bool) {
	return a.teardownRefreshIf(func() bool { return len(a.clusterRuntime.snapshotClusterIDs()) == 0 })
}

// teardownRefreshIf asks for the condition while nothing can be published.
func (a *RefreshCoordinator) teardownRefreshIf(condition func() bool) bool {
	// Reverse publication before stopping producers so no new request or stream
	// can resolve a generation while it is being torn down.
	a.refreshTopologyMu.Lock()
	if !condition() {
		a.refreshTopologyMu.Unlock()
		return false
	}
	a.refreshService.Store(nil)
	aggregates := a.refreshAggregates.Swap(nil)
	subsystems := a.replaceRefreshSubsystems(nil)
	cancelRuntime := a.detachRefreshRuntimeContext()
	a.setTelemetryRecorder(nil)
	a.refreshTopologyMu.Unlock()

	if aggregates != nil && aggregates.resources != nil {
		aggregates.resources.Stop()
	}
	a.stopObjectCatalog()

	for clusterID, subsystem := range subsystems {
		a.stopRefreshGeneration(clusterID, subsystem)
	}
	a.stopRemainingRefreshGenerationRuntimes()
	cancelRuntime()
	return true
}

func (a *RefreshCoordinator) handlePermissionIssues(issues []system.PermissionIssue) {
	if a == nil || a.logger == nil {
		return
	}
	for _, issue := range issues {
		if issue.Err == nil {
			continue
		}
		a.logger.Warn(
			fmt.Sprintf("Refresh domain %s unavailable (%s): %v", issue.Domain, issue.Resource, issue.Err),
			"Refresh",
		)
		// NOTE: Per-cluster auth recovery is now handled by the auth manager via 401 responses.
		// Permission issues without cluster context are logged but not auto-recovered.
	}
}

// transportFailureState tracks transport failures for a single cluster.
// This allows isolated recovery per-cluster without affecting other clusters.
type transportFailureState struct {
	mu                sync.Mutex
	failureCount      int
	windowStart       time.Time
	rebuildInProgress bool
	lastRebuild       time.Time
}
