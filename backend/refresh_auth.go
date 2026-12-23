package backend

import (
	"context"
	"fmt"

	"github.com/luxury-yacht/app/backend/internal/logsources"
	"github.com/luxury-yacht/app/backend/refresh/system"
)

// teardownClusterSubsystem stops the refresh subsystem for a specific cluster
// without affecting other clusters.
func (a *RefreshCoordinator) teardownClusterSubsystem(clusterID string) {
	if a == nil || clusterID == "" {
		return
	}
	if !a.teardownSubsystems(clusterID, func(*system.Subsystem) bool { return true }) {
		// No routed subsystem; still stop any orphaned generation through the
		// same reverse-order contract.
		a.stopRefreshGenerationRuntimesForCluster(clusterID)
	}
}

// teardownSubsystem leaves a newer subsystem of the cluster alone.
func (a *RefreshCoordinator) teardownSubsystem(clusterID string, subsystem *system.Subsystem) {
	a.teardownSubsystems(clusterID, func(routed *system.Subsystem) bool { return routed == subsystem })
}

func (a *RefreshCoordinator) teardownSubsystems(clusterID string, matches func(*system.Subsystem) bool) bool {
	savedData := a.spillEpoch.Load()
	subsystems, catalogs := a.withdrawClusters(func(id string, routed *system.Subsystem) bool {
		return id == clusterID && matches(routed)
	})
	subsystem := subsystems[clusterID]
	if subsystem == nil {
		return false
	}

	a.logger.Info(fmt.Sprintf("Tearing down subsystem for cluster %s", a.clusterRuntime.clusterLabelForID(clusterID)), logsources.Auth, clusterID, a.clusterRuntime.clusterNameForID(clusterID))

	// Stop all feeds through the shared reverse-order generation contract, and spill this
	// cluster's stores to disk once the subsystem is quiescent, so a re-warm re-paints them
	// fast before its reflectors re-sync (the heap they hold is reclaimed by the governor's
	// Cold action right after this returns). The maintained query stores give the instant
	// warm-paint; the ingest stores (+ their RV) let each reflector resume from a delta
	// instead of a full re-LIST.
	a.stopObjectCatalogEntry(catalogs[clusterID])
	save := func() {
		a.discardOtherServersSpill(clusterID, subsystem.APIServer)
		a.spillClusterStores(clusterID, subsystem)
		a.spillClusterIngestStores(clusterID, subsystem)
	}
	a.stopRefreshGenerationAfter(clusterID, subsystem, func() { a.spillUnlessReset(savedData, save) })
	return true
}

// rebuildClusterSubsystem rebuilds the cluster clients and refresh subsystem
// for a specific cluster after auth recovery. This rebuilds everything with
// fresh credentials from the kubeconfig to pick up refreshed SSO tokens. The
// caller runs it in the cluster's operation slot, so that an older rebuild cannot
// replace the result of a newer one. It reports whether the new ones serve now.
func (a *RefreshCoordinator) rebuildClusterSubsystem(ctx context.Context, clusterID string) (rebuilt bool) {
	if a == nil || clusterID == "" {
		return false
	}
	a.logger.Info(fmt.Sprintf("Rebuilding subsystem for cluster %s", a.clusterRuntime.clusterLabelForID(clusterID)), logsources.Auth, clusterID, a.clusterRuntime.clusterNameForID(clusterID))
	rebuild, ok := a.prepareClusterSubsystemRebuild(clusterID)
	return ok && rebuild.run(ctx)
}

func (a *RefreshCoordinator) prepareClusterSubsystemRebuild(clusterID string) (clusterSubsystemRebuild, bool) {
	oldClients := a.clusterRuntime.clusterClientsForID(clusterID)
	if oldClients == nil {
		a.logger.Warn(fmt.Sprintf("Cannot rebuild subsystem for cluster %s: clients not found", a.clusterRuntime.clusterLabelForID(clusterID)), logsources.Auth, clusterID, a.clusterRuntime.clusterNameForID(clusterID))
		return clusterSubsystemRebuild{}, false
	}
	selection := kubeconfigSelection{Path: oldClients.kubeconfigPath, Context: oldClients.kubeconfigContext}
	if selection.Path == "" {
		a.logger.Warn(fmt.Sprintf("Cannot rebuild subsystem for cluster %s: selection not found", a.clusterRuntime.clusterLabelForID(clusterID)), logsources.Auth, clusterID, oldClients.meta.Name)
		return clusterSubsystemRebuild{}, false
	}
	return clusterSubsystemRebuild{
		refresh: a, clusterID: clusterID, clusterName: oldClients.meta.Name,
		selection: selection, oldClients: oldClients,
	}, true
}
