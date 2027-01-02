package backend

import (
	"context"
	"maps"
	"sync"
	"time"
)

// clusterConnection holds the two steps that connect one cluster.
type clusterConnection struct {
	build clusterClientBuilder
	// start starts the data services of a cluster whose clients are installed.
	start func(context.Context, kubeconfigSelection) error
	times *clusterConnectionTimes
}

// clusterConnectionTimes holds the longest client build and data service start.
// The clusters connect side by side, so a sum would mean nothing.
type clusterConnectionTimes struct {
	mu     sync.Mutex
	phases selectionMutationPhases
}

func (t *clusterConnectionTimes) record(phase *time.Duration, start time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	*phase = max(*phase, time.Since(start))
}

// report copies the times, because a connection can outlive its caller.
func (t *clusterConnectionTimes) report(phases *selectionMutationPhases) {
	if phases == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	phases.clientSync, phases.refresh = t.phases.clientSync, t.phases.refresh
}

func (a *WorkspaceCoordinator) newClusterConnection() clusterConnection {
	times := &clusterConnectionTimes{}
	return clusterConnection{
		build: func(ctx context.Context, reading kubeconfigReading, meta ClusterMeta) (*clusterClients, error) {
			defer times.record(&times.phases.clientSync, time.Now())
			return a.clusterRuntime.buildClusterClientsWithContext(ctx, reading, meta)
		},
		start: func(ctx context.Context, selection kubeconfigSelection) error {
			defer times.record(&times.phases.refresh, time.Now())
			return a.refresh.startClusterSubsystem(ctx, selection)
		},
		times: times,
	}
}

// startConnections retires the clusters without a tab and connects the others. Each
// connects on its own: it serves its data as soon as it has answered, whatever the
// others do, and its failure does not stop them.
func (a *WorkspaceCoordinator) startConnections(
	ctx context.Context,
	selections []kubeconfigSelection,
	connection clusterConnection,
) (*clusterAttempts, error) {
	ctx, err := validateClusterClientSync(a.clusterRuntime, ctx, connection.build)
	if err != nil {
		return nil, err
	}
	desired := a.clusterRuntime.desiredClusterClientSelections(selections)
	attempts := &clusterAttempts{}
	attempts.retired.Go(a.retireUnselectedClusters(desired))
	for _, selection := range desired {
		attempts.start(func() error { return a.connectCluster(ctx, selection, connection) })
	}
	return attempts, nil
}

// endConnections waits for the attempts. A cancelled call returns at once and
// without an error, because a login helper cannot be interrupted.
func (a *WorkspaceCoordinator) endConnections(ctx context.Context, attempts *clusterAttempts) error {
	defer attempts.retired.Wait()
	select {
	case <-attempts.ended():
		return attempts.failure()
	case <-ctx.Done():
		a.finishCancelledConnections(attempts)
		return nil
	}
}

func (a *WorkspaceCoordinator) connectCluster(ctx context.Context, selection kubeconfigSelection, connection clusterConnection) error {
	task := clusterClientCreateTask{selection: selection, meta: clusterMetaForSelection(selection)}
	if a.clusterRuntime.clusterClientsForID(task.meta.ID) == nil {
		if err := a.clusterRuntime.createClusterClient(ctx, task, connection.build); err != nil {
			return err
		}
	}
	return connection.start(ctx, selection)
}

// finishCancelledConnections removes the states that cancelled connections record
// after their tabs have closed. It takes the selection lock without queueing as a
// command, because a connection gives way to a waiting command.
func (a *WorkspaceCoordinator) finishCancelledConnections(attempts *clusterAttempts) {
	a.runSelectionWorkInBackground("finish-cancelled-connections", func() error {
		<-attempts.ended()
		a.selectionMutationMu.Lock()
		defer a.selectionMutationMu.Unlock()
		a.cleanupUnselectedClusterStates(a.clusterRuntime.desiredClusterClientSelections(a.openSelections()))
		return nil
	})
}

// retireUnselectedClusters ends everything that belongs to a cluster without a
// tab. The returned stop waits for its data services, which can take a while.
func (a *WorkspaceCoordinator) retireUnselectedClusters(desired map[string]kubeconfigSelection) (stop func()) {
	a.cleanupRemovedClusterClients(a.clusterRuntime.removeUndesiredClusterClients(desired))
	connected := make(map[string]struct{}, len(desired))
	for clusterID := range desired {
		if a.clusterRuntime.clusterClientsForID(clusterID) != nil {
			connected[clusterID] = struct{}{}
		}
	}
	stop = a.refresh.retireClustersExcept(connected)
	// A connection that was publishing until now may have recorded a state.
	a.cleanupUnselectedClusterStates(desired)
	return stop
}

// retireClosedClusters ends what work apart from the queue has made for a tab that
// closed meanwhile. The command that closed it may have looked before that existed.
func (a *WorkspaceCoordinator) retireClosedClusters() {
	a.selectionMutationMu.Lock()
	defer a.selectionMutationMu.Unlock()
	a.retireClosedClustersLocked()
}

func (a *WorkspaceCoordinator) retireClosedClustersLocked() {
	a.retireUnselectedClusters(a.clusterRuntime.desiredClusterClientSelections(a.openSelections()))()
}

// cleanupUnselectedClusterStates removes what is left of clusters without a tab. A
// cancelled connection leaves a lifecycle state but no clients, and a tab that
// closed before its connection began leaves neither.
func (a *WorkspaceCoordinator) cleanupUnselectedClusterStates(desired map[string]kubeconfigSelection) {
	leftovers := make(map[string]struct{})
	a.kubeconfigsMu.RLock()
	maps.Copy(leftovers, a.closedClusters)
	a.kubeconfigsMu.RUnlock()
	for clusterID := range a.clusterRuntime.clusterLifecycleStates() {
		leftovers[clusterID] = struct{}{}
	}
	for clusterID := range leftovers {
		if _, keep := desired[clusterID]; !keep {
			a.removeClusterWorkspaceState(clusterID)
		}
	}
}

func (a *WorkspaceCoordinator) cleanupRemovedClusterClients(removed []removedClusterClient) {
	for _, item := range removed {
		if item.authManager != nil {
			item.authManager.Shutdown()
		}
	}
	for _, item := range removed {
		a.clusterRuntime.endClusterOperations(item.clusterID)
		if a.operations != nil {
			a.operations.StopCluster(item.clusterID)
		}
	}
	for _, item := range removed {
		a.removeClusterWorkspaceState(item.clusterID)
	}
}
