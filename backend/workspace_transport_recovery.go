package backend

import (
	"context"
	"fmt"
	"time"

	"github.com/luxury-yacht/app/backend/internal/logsources"
)

// runClusterTransportRebuild rebuilds one cluster in the background. It needs only
// that cluster's slot, so no other cluster and no tab command waits for it. A cluster
// that is busy keeps its work, which already makes or replaces its connections.
func (a *WorkspaceCoordinator) runClusterTransportRebuild(clusterID, reason string, cause error) {
	a.runSelectionWorkInBackground(
		fmt.Sprintf("cluster-transport-rebuild:%s", a.clusterRuntime.clusterLabelForID(clusterID)),
		func() error { return a.rebuildClusterTransport(clusterID, reason, cause) },
	)
}

func (a *WorkspaceCoordinator) rebuildClusterTransport(clusterID, reason string, cause error) error {
	state := a.clusterRuntime.getTransportState(clusterID)
	started, rebuilt := false, false
	defer func() {
		state.mu.Lock()
		if !started {
			state.lastRebuild = time.Time{}
		}
		state.failureCount = 0
		state.windowStart = time.Time{}
		state.rebuildInProgress = false
		state.mu.Unlock()
	}()

	if err := a.clusterRuntime.runBackgroundClusterOperation(a.CtxOrBackground(), clusterID, func(opCtx context.Context) error {
		started = true
		if recorder := a.refresh.currentTelemetryRecorder(); recorder != nil {
			recorder.RecordTransportRebuild(fmt.Sprintf("cluster:%s - %s", a.clusterRuntime.clusterLabelForID(clusterID), reason))
		}
		a.logger.Info(fmt.Sprintf("Starting transport rebuild for cluster %s", a.clusterRuntime.clusterLabelForID(clusterID)), logsources.KubernetesClient, clusterID, a.clusterRuntime.clusterNameForID(clusterID))
		rebuilt = a.refresh.rebuildClusterSubsystem(opCtx, clusterID)
		return opCtx.Err()
	}); err != nil {
		return err
	}

	if rebuilt && a.logger != nil {
		message := fmt.Sprintf("Transport rebuild complete for cluster %s", a.clusterRuntime.clusterLabelForID(clusterID))
		if cause != nil {
			message = fmt.Sprintf("%s after %v", message, cause)
		}
		a.logger.Info(message, logsources.KubernetesClient, clusterID, a.clusterRuntime.clusterNameForID(clusterID))
	}
	return nil
}
