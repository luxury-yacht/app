package backend

import (
	"context"
	"fmt"

	"github.com/luxury-yacht/app/backend/internal/logsources"
)

// runClusterTransportRebuild rebuilds one cluster in the background. It needs only
// that cluster's slot, so no other cluster and no tab command waits for it. A cluster
// that is busy keeps its work, which already makes or replaces its connections.
func (a *WorkspaceCoordinator) runClusterTransportRebuild(intent ClusterRuntimeIntent) {
	a.runSelectionWorkInBackground(
		fmt.Sprintf("cluster-transport-rebuild:%s", a.clusterRuntime.clusterLabelForID(intent.ClusterID)),
		func() error { return a.rebuildClusterTransport(intent) },
	)
}

func (a *WorkspaceCoordinator) rebuildClusterTransport(intent ClusterRuntimeIntent) error {
	if !a.clusterRuntime.ownsTransportRebuild(intent) {
		return nil
	}
	clusterID, reason := intent.ClusterID, intent.Cause
	started, rebuilt := false, false
	defer func() { a.clusterRuntime.finishTransportRebuild(intent, started) }()

	if err := a.clusterRuntime.runBackgroundClusterOperation(a.CtxOrBackground(), clusterID, func(opCtx context.Context) error {
		if !a.clusterRuntime.startTransportRebuild(intent) {
			return nil
		}
		started = true
		if recorder := a.refresh.currentTelemetryRecorder(); recorder != nil {
			recorder.RecordTransportRebuild(fmt.Sprintf("cluster:%s - %s", a.clusterRuntime.clusterLabelForID(clusterID), reason))
		}
		a.logger.Info(fmt.Sprintf("Starting transport rebuild for cluster %s", a.clusterRuntime.clusterLabelForID(intent.ClusterID)), logsources.KubernetesClient, clusterID, a.clusterRuntime.clusterNameForID(clusterID))
		rebuilt = a.refresh.rebuildClusterSubsystem(opCtx, clusterID)
		return opCtx.Err()
	}); err != nil {
		return err
	}

	if rebuilt && a.logger != nil {
		message := fmt.Sprintf("Transport rebuild complete for cluster %s", a.clusterRuntime.clusterLabelForID(clusterID))
		a.logger.Info(message, logsources.KubernetesClient, clusterID, a.clusterRuntime.clusterNameForID(clusterID))
	}
	return nil
}
