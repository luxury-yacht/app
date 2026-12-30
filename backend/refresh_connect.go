package backend

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/luxury-yacht/app/backend/internal/config"
	"github.com/luxury-yacht/app/backend/internal/errorstatus"
	"github.com/luxury-yacht/app/backend/refresh/system"
	authorizationv1 "k8s.io/api/authorization/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// startClusterSubsystem starts the data services of one connected cluster and
// routes its requests to them, without waiting for any other cluster. It owns a
// cluster until its first attempt has ended: then the governor and the rebuild
// paths own it, or the reconnect loop. A selection command comes here for every
// open cluster, so those are left alone without waiting for their work.
func (a *RefreshCoordinator) startClusterSubsystem(ctx context.Context, selection kubeconfigSelection) error {
	start := clusterSubsystemRebuild{refresh: a, clusterID: clusterMetaForSelection(selection).ID, selection: selection}
	if !a.awaitsFirstPublication(start.clusterID) {
		return nil
	}
	return a.clusterRuntime.runWaitingClusterOperation(ctx, start.clusterID, start.firstPublication)
}

// firstPublication runs in the cluster's operation slot. It reads the clients
// there, because the work it waited for may have replaced them.
func (r clusterSubsystemRebuild) firstPublication(ctx context.Context) error {
	a := r.refresh
	clients := a.clusterRuntime.clusterClientsForID(r.clusterID)
	if clients == nil || !a.awaitsFirstPublication(r.clusterID) {
		return nil
	}
	if !a.runtimeAvailable() {
		return errors.New("application context not initialised")
	}
	r.oldClients, r.clusterName = clients, clients.meta.Name
	// A cluster that needs a login first gets the runtime too: its data services
	// start with the login, and reconnect in that runtime if they fail.
	if !r.openRuntime() || !a.clusterClientsAllowRefresh(clients, clients.meta) {
		return nil
	}
	err := r.buildFirstServices(ctx, clients)
	if err == nil || errors.Is(err, errClusterClosed) || clusterOperationCancelled(ctx) {
		// Without a result, closing the tab or newer work for the cluster ended this one.
		return nil
	}
	r.holdForReconnect(clients)
	return fmt.Errorf("cluster %s: start data services: %w", r.clusterName, err)
}

// buildFirstServices does not ask a cluster again that has just used up its time.
func (r clusterSubsystemRebuild) buildFirstServices(ctx context.Context, clients *clusterClients) error {
	if clients.timedOutOnInit {
		return errorstatus.ClusterNotReady(errClusterTimedOut)
	}
	subsystem, err := r.refresh.buildRefreshSubsystemForSelection(ctx, clients, clients.meta)
	if err != nil {
		return err
	}
	return r.activateSubsystem(clients, subsystem)
}

func (a *RefreshCoordinator) awaitsFirstPublication(clusterID string) bool {
	state := a.clusterRuntime.clusterLifecycleState(clusterID)
	return a.getRefreshSubsystem(clusterID) == nil && !isRefreshServingState(state) && state != ClusterStateReconnecting
}

// startsWithItsConnection reports whether the work that connects the cluster, or
// the reconnect loop, is about to start its data services.
func (a *RefreshCoordinator) startsWithItsConnection(clusterID string) bool {
	state := a.clusterRuntime.clusterLifecycleState(clusterID)
	return isClientInitializationState(state) || state == ClusterStateReconnecting
}

// retireClustersExcept withdraws the routes of every cluster that is not kept.
// Stopping their data services can take a while, so the caller runs the returned
// stop apart from the connections of other clusters.
func (a *RefreshCoordinator) retireClustersExcept(keep map[string]struct{}) (stop func()) {
	subsystems, catalogs := a.withdrawClusters(func(clusterID string, _ *system.Subsystem) bool {
		_, kept := keep[clusterID]
		return !kept
	})
	return func() {
		for clusterID, subsystem := range subsystems {
			a.stopObjectCatalogEntry(catalogs[clusterID])
			a.stopRefreshGeneration(clusterID, subsystem)
		}
		// A closed cluster makes room for one that is paused, also if it never had data
		// services to stop.
		a.reconcileGovernorSoon()
	}
}

// withdrawClusters ends the serving of the matching clusters. The caller stops
// what it returns; until then those services still run, but no request reaches
// them. It looks for them under the lock: a publication that is under way has
// seen the tab open and ends first, so its result is found here.
func (a *RefreshCoordinator) withdrawClusters(matches func(string, *system.Subsystem) bool) (map[string]*system.Subsystem, map[string]*objectCatalogEntry) {
	a.refreshTopologyMu.Lock()
	defer a.refreshTopologyMu.Unlock()
	subsystems := make(map[string]*system.Subsystem)
	catalogs := make(map[string]*objectCatalogEntry)
	for clusterID, subsystem := range a.snapshotRefreshSubsystems() {
		if matches(clusterID, subsystem) {
			subsystems[clusterID] = a.takeRefreshSubsystem(clusterID)
			catalogs[clusterID] = a.removeObjectCatalogEntry(clusterID, nil)
		}
	}
	if len(subsystems) > 0 {
		a.updateAggregateRoutesLocked()
	}
	return subsystems, catalogs
}

// updateAggregateRoutesLocked points every aggregate route at the current
// subsystems. The caller holds refreshTopologyMu.
func (a *RefreshCoordinator) updateAggregateRoutesLocked() {
	if aggregates := a.refreshAggregates.Load(); aggregates != nil {
		subsystems, order := refreshSubsystemTopology(a.snapshotRefreshSubsystems())
		_ = aggregates.Update(order, subsystems)
	}
}

// clusterReconnector starts the data services of the clusters that could not
// start them, once a cluster answers again. It also re-warms the clusters that the
// governor moved out of memory and wants back, such as one the user returned to.
type clusterReconnector struct {
	refresh  *RefreshCoordinator
	attempts sync.WaitGroup
	failures map[string]*clusterRebuildFailures
}

func newClusterReconnector(refresh *RefreshCoordinator) *clusterReconnector {
	return &clusterReconnector{refresh: refresh, failures: make(map[string]*clusterRebuildFailures)}
}

func (r *clusterReconnector) run(ctx context.Context) {
	ticker := time.NewTicker(config.ClusterReconnectInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-r.refresh.reconnectNow:
			if ctx.Err() != nil {
				// The loop of the next refresh runtime has to act on it.
				r.refresh.reconnectSoon()
				return
			}
		}
		r.attempt(ctx)
	}
}

// reconnectSoon makes the reconnect loop look at the clusters now.
func (a *RefreshCoordinator) reconnectSoon() {
	select {
	case a.reconnectNow <- struct{}{}:
	default:
	}
}

// attempt does not wait for the clusters it reconnects: a slow one must not
// hold up the next. A cluster that is still busy is skipped.
func (r *clusterReconnector) attempt(ctx context.Context) {
	a := r.refresh
	waiting := make(map[string]*clusterRebuildFailures)
	for _, clusterID := range a.clusterRuntime.snapshotClusterIDs() {
		if !a.awaitsReconnect(clusterID) {
			continue
		}
		failures := r.failures[clusterID]
		if failures == nil {
			failures = &clusterRebuildFailures{}
		}
		waiting[clusterID] = failures
		r.attempts.Go(func() { a.reconnectCluster(ctx, clusterID, failures) })
	}
	r.failures = waiting
}

func (a *RefreshCoordinator) awaitsReconnect(clusterID string) bool {
	return a.clusterRuntime.clusterLifecycleState(clusterID) == ClusterStateReconnecting || a.governorAwaitsRewarm(clusterID)
}

func (a *RefreshCoordinator) reconnectCluster(ctx context.Context, clusterID string, failures *clusterRebuildFailures) {
	_ = a.clusterRuntime.runBackgroundClusterOperation(ctx, clusterID, func(opCtx context.Context) error {
		if !a.awaitsReconnect(clusterID) {
			return nil
		}
		rebuild, ok := a.prepareClusterSubsystemRebuild(clusterID)
		// A rejected login has its own recovery, which starts the data services.
		if !ok || clusterClientsAuthInvalid(rebuild.oldClients) {
			return nil
		}
		if !a.clusterRuntime.clientsAreOutdated(clusterID, rebuild.oldClients) && !clusterAnswers(opCtx, rebuild.oldClients) {
			rebuild.holdForReconnect(nil)
			return nil
		}
		rebuild.failures = failures
		rebuild.run(opCtx)
		return nil
	})
}

// clusterAnswers asks one of the permission checks that data services start with,
// because building clients for a cluster that is still away is wasted work. It
// does not rely on the health check, which a working API server can fail.
func clusterAnswers(ctx context.Context, clients *clusterClients) bool {
	if clients.client == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, config.ClusterHealthHeartbeatTimeout)
	defer cancel()
	review := &authorizationv1.SelfSubjectAccessReview{Spec: authorizationv1.SelfSubjectAccessReviewSpec{
		ResourceAttributes: &authorizationv1.ResourceAttributes{Verb: "list", Resource: "namespaces"},
	}}
	_, err := clients.client.AuthorizationV1().SelfSubjectAccessReviews().Create(ctx, review, metav1.CreateOptions{})
	return errorstatus.ClusterAnswered(err)
}

// clusterAttempts collects the failures of clusters that connect side by side.
type clusterAttempts struct {
	work     sync.WaitGroup
	retired  sync.WaitGroup // the data services of closed clusters, which stop meanwhile
	endOnce  sync.Once
	end      chan struct{}
	mu       sync.Mutex
	failures []error
}

func (c *clusterAttempts) start(attempt func() error) {
	c.work.Go(func() {
		if err := attempt(); err != nil {
			c.mu.Lock()
			c.failures = append(c.failures, err)
			c.mu.Unlock()
		}
	})
}

// ended is closed once every attempt has ended. No attempt may start after it.
func (c *clusterAttempts) ended() <-chan struct{} {
	c.endOnce.Do(func() {
		c.end = make(chan struct{})
		go func() { c.work.Wait(); close(c.end) }()
	})
	return c.end
}

// failure joins the failures of attempts that have ended. The first one in a joined
// error would otherwise decide for all of them whether they are reported.
func (c *clusterAttempts) failure() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	joined := errors.Join(c.failures...)
	if slices.ContainsFunc(c.failures, func(err error) bool { return !errorstatus.Classify(err).Expected }) {
		return errorstatus.ApplicationFailure(joined)
	}
	return errorstatus.ClusterOutcome(joined)
}
