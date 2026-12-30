/*
 * backend/cluster_auth_contract.go
 *
 * Per-cluster authentication state management.
 * Handles auth failures and recovery independently for each cluster,
 * so auth issues in one cluster don't affect other clusters.
 */

package backend

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/luxury-yacht/app/backend/internal/authstate"
	"github.com/luxury-yacht/app/backend/internal/logsources"
	"github.com/luxury-yacht/app/backend/refresh/system"
	"github.com/luxury-yacht/app/backend/resources/gatewayapi"
)

type clusterAuthMutation string

const (
	clusterAuthMutationNone     clusterAuthMutation = ""
	clusterAuthMutationRebuild  clusterAuthMutation = "rebuild"
	clusterAuthMutationTeardown clusterAuthMutation = "teardown"
)

type clusterAuthStateCommand struct {
	clusterID    string
	clusterName  string
	state        authstate.State
	diagnostic   authstate.FailureDiagnostic
	eventName    string
	eventPayload ClusterAuthEvent
	mutation     clusterAuthMutation
}

func newClusterAuthStateCommand(
	clusterID string,
	clusterName string,
	state authstate.State,
	diag authstate.FailureDiagnostic,
) (clusterAuthStateCommand, bool) {
	command := clusterAuthStateCommand{
		clusterID:   clusterID,
		clusterName: clusterName,
		state:       state,
		diagnostic:  diag,
	}
	switch state {
	case authstate.StateValid:
		command.eventName = clusterAuthRecoveredEventName
		command.mutation = clusterAuthMutationRebuild
	case authstate.StateRecovering:
		command.eventName = clusterAuthRecoveringEventName
		command.mutation = clusterAuthMutationTeardown
	case authstate.StateInvalid:
		command.eventName = clusterAuthFailedEventName
		command.mutation = clusterAuthMutationNone
	default:
		return clusterAuthStateCommand{}, false
	}
	command.eventPayload = authEventPayload(clusterID, clusterName, diag)
	return command, true
}

// authEventPayload builds an auth event payload carrying the per-cluster identity
// plus the typed credential diagnostic. Every diagnostic field is always present
// (empty string when unknown) so the frontend can rely on the payload shape.
func authEventPayload(clusterID, clusterName string, diag authstate.FailureDiagnostic) ClusterAuthEvent {
	return ClusterAuthEvent{
		ClusterID:   clusterID,
		ClusterName: clusterName,
		Reason:      diag.Reason,
		Class:       diag.Class,
		Kind:        diag.Kind,
		Summary:     diag.Summary,
		ExecCommand: diag.ExecCommand,
	}
}

// errClusterClosed reports that the cluster's tab closed while its data services
// were being built, so there is nothing to serve them to.
var errClusterClosed = errors.New("the cluster was closed")

// errClusterTimedOut reports a cluster that used up the time for a connection step.
var errClusterTimedOut = errors.New("the cluster did not answer in time")

// run rebuilds the clients and data services of a cluster that already has clients.
func (r clusterSubsystemRebuild) run(ctx context.Context) (rebuilt bool) {
	newClients, subsystem, ok := r.build(ctx)
	if !ok || !r.activate(newClients, subsystem) {
		r.endFailed(ctx, newClients)
		return false
	}
	if newClients.permissionsUnannounced {
		r.refresh.announcePermissions(newClients)
	}
	r.refresh.logger.Info(fmt.Sprintf("Successfully rebuilt subsystem for cluster %s", r.clusterName), logsources.Auth, r.clusterID, r.clusterName)
	return true
}

func (r *clusterSubsystemRebuild) build(ctx context.Context) (*clusterClients, *system.Subsystem, bool) {
	newClients, ok := r.rebuildClients(ctx)
	if !ok {
		return nil, nil, false
	}
	// The failed discovery is already logged. An edited kubeconfig can name another
	// server; otherwise the kinds in use stay until discovery can read them again.
	if !r.edited() && gatewayapi.LostTrack(r.oldClients.gatewayAPIPresence, newClients.gatewayAPIPresence) {
		newClients.gatewayAPIPresence = r.oldClients.gatewayAPIPresence
	}
	subsystem, ok := r.buildSubsystem(ctx, newClients)
	return newClients, subsystem, ok
}

// endFailed leaves the old data services in place, unless the rebuild read an edited
// kubeconfig: the user has replaced what they use, and the report of the edit may have
// come and gone while this work was applying it.
func (r clusterSubsystemRebuild) endFailed(ctx context.Context, latest *clusterClients) {
	if r.edited() && !clusterOperationCancelled(ctx) {
		r.refresh.teardownClusterSubsystem(r.clusterID)
	}
	r.holdForReconnect(latest)
}

// edited reports whether the kubeconfig changed since the clients in use were built.
func (r clusterSubsystemRebuild) edited() bool {
	return r.entries != kubeconfigEntries{} && r.entries != r.oldClients.kubeconfigEntries
}

func (r clusterSubsystemRebuild) activate(newClients *clusterClients, subsystem *system.Subsystem) bool {
	if err := r.activateSubsystem(newClients, subsystem); err != nil {
		r.reportBuildError("routes", err)
		return false
	}
	r.failures.clear("routes")
	return true
}

// activateSubsystem starts and publishes a built subsystem, or stops it.
func (r clusterSubsystemRebuild) activateSubsystem(newClients *clusterClients, subsystem *system.Subsystem) error {
	activation, previous, err := r.publishSubsystem(newClients, subsystem)
	if err != nil {
		if activation != nil {
			activation.rollback()
		} else {
			// A subsystem that cannot start has not been published, but all resources
			// constructed for that generation still need an owner to stop them.
			r.refresh.stopRefreshGeneration(r.clusterID, subsystem)
		}
		return err
	}
	if previous != nil && previous != subsystem {
		r.refresh.stopRefreshGeneration(r.clusterID, previous)
	}
	r.startObjectCatalog(newClients)
	r.refresh.seedGovernorFromOpenClusters()
	return nil
}

// publishSubsystem starts the subsystem and routes the cluster to it. The result
// holds the activation to roll back on an error, or the subsystem it replaced.
func (r clusterSubsystemRebuild) publishSubsystem(
	newClients *clusterClients,
	subsystem *system.Subsystem,
) (*refreshGenerationActivation, *system.Subsystem, error) {
	a := r.refresh
	a.refreshTopologyMu.Lock()
	defer a.refreshTopologyMu.Unlock()
	if !r.stillOpenLocked() {
		return nil, nil, errClusterClosed
	}
	activation, err := a.startRefreshGeneration(a.ensureRefreshRuntimeContext(), r.clusterID, subsystem)
	if err != nil {
		return nil, nil, err
	}

	previous := a.getRefreshSubsystem(r.clusterID)
	a.setRefreshSubsystem(r.clusterID, subsystem)
	subsystems, clusterOrder := refreshSubsystemTopology(a.snapshotRefreshSubsystems())
	err = r.updateRefreshRouting(subsystems, clusterOrder)
	// Commit the clients only after the matching subsystem is started and every
	// aggregate consumer routes to it. Until this point the previous generation
	// remains available if activation fails. The tab can close until this point.
	if err == nil && !a.clusterRuntime.replaceClusterClient(r.clusterID, r.oldClients, newClients) {
		err = errClusterClosed
	}
	if err != nil {
		if previous == nil {
			a.takeRefreshSubsystem(r.clusterID)
		} else {
			a.setRefreshSubsystem(r.clusterID, previous)
		}
		a.updateAggregateRoutesLocked()
		return activation, nil, err
	}
	activation.commit()
	a.reportPausedAtLocked(r.clusterID, 0)
	return activation, previous, nil
}

// stillOpenLocked reports whether the tab this work belongs to is still open. The
// caller holds refreshTopologyMu, which closing a cluster takes after removing its
// clients.
func (r clusterSubsystemRebuild) stillOpenLocked() bool {
	return r.oldClients.belongToOpenTab(r.refresh.clusterRuntime.clusterClientsForID(r.clusterID))
}

// openRuntime opens the refresh lifetime, with its health checks and reconnect
// loop, before the cluster's first build, which can fail.
func (r clusterSubsystemRebuild) openRuntime() bool {
	r.refresh.refreshTopologyMu.Lock()
	defer r.refresh.refreshTopologyMu.Unlock()
	return r.stillOpenLocked() && r.refresh.beginRefreshRuntimeContext() != nil
}

// holdForReconnect marks an open cluster whose data services could not start. The
// reconnect loop, which belongs to the refresh runtime, starts them once the cluster
// answers. It asks through the latest clients, because the kubeconfig may name
// another server by now. A cooled cluster keeps its state and serves what it has.
func (r clusterSubsystemRebuild) holdForReconnect(latest *clusterClients) {
	a := r.refresh
	a.refreshTopologyMu.Lock()
	defer a.refreshTopologyMu.Unlock()
	registered := a.clusterRuntime.clusterClientsForID(r.clusterID)
	if registered == nil || !r.stillOpenLocked() || a.getRefreshSubsystem(r.clusterID) != nil {
		return
	}
	if latest == nil {
		latest = registered
	}
	if clusterClientsAuthInvalid(latest) || a.beginRefreshRuntimeContext() == nil ||
		!a.clusterRuntime.replaceClusterClient(r.clusterID, r.oldClients, latest) {
		return
	}
	a.clusterRuntime.setClusterLifecycleState(r.clusterID, ClusterStateReconnecting)
}

type clusterSubsystemRebuild struct {
	refresh     *RefreshCoordinator
	clusterID   string
	clusterName string
	selection   kubeconfigSelection
	oldClients  *clusterClients
	entries     kubeconfigEntries // what the kubeconfig said when this work read it
	failures    *clusterRebuildFailures
}

// A permission revalidator owns this state for one cluster generation. Keep
// retrying, but report an unchanged failure only once until its stage succeeds.
type clusterRebuildFailures struct {
	mu   sync.Mutex
	last map[string]string
}

func (f *clusterRebuildFailures) shouldReport(component string, err error) bool {
	if f == nil {
		return true
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.last == nil {
		f.last = make(map[string]string)
	}
	message := err.Error()
	if previous, ok := f.last[component]; ok && previous == message {
		return false
	}
	f.last[component] = message
	return true
}

func (f *clusterRebuildFailures) clear(component string) {
	if f == nil {
		return
	}
	f.mu.Lock()
	delete(f.last, component)
	f.mu.Unlock()
}

func (r *clusterSubsystemRebuild) rebuildClients(ctx context.Context) (*clusterClients, bool) {
	reading := r.refresh.clusterRuntime.readKubeconfigForClients(r.selection)
	r.entries = reading.entries
	// Kept with the old clients too: these may be thrown away, or never be built.
	r.oldClients.permissionsUnannounced = reading.actionsWaited || r.edited() || r.oldClients.permissionsUnannounced
	clients, err := r.refresh.clusterRuntime.buildClusterClientsWithManager(
		ctx, reading, r.oldClients.meta, r.oldClients.authManager,
	)
	if err != nil {
		r.refresh.clusterRuntime.forgetKubeconfigEntries(r.clusterID)
		r.reportBuildError("clients", err)
		return nil, false
	}
	clients.kubeconfigEntries = r.entries
	clients.permissionsUnannounced = r.oldClients.permissionsUnannounced
	if clusterClientsAuthInvalid(clients) {
		r.refresh.logger.Warn(fmt.Sprintf("Skipping subsystem rebuild for cluster %s: auth not valid after client rebuild", r.clusterName), logsources.Auth, r.clusterID, r.clusterName)
		return nil, false
	}
	r.failures.clear("clients")
	return clients, true
}

// clusterClientsAuthInvalid reports whether the cluster waits for a login. The
// auth manager knows of one that followed a failed check of these clients.
func clusterClientsAuthInvalid(clients *clusterClients) bool {
	if clients.authManager == nil {
		return clients.authFailedOnInit
	}
	return !clients.authManager.IsValid()
}

func (r clusterSubsystemRebuild) buildSubsystem(ctx context.Context, clients *clusterClients) (*system.Subsystem, bool) {
	subsystem, err := r.refresh.buildRefreshSubsystemForSelection(ctx, clients, clients.meta)
	if err != nil {
		r.reportBuildError("subsystem", err)
		return nil, false
	}
	r.failures.clear("subsystem")
	return subsystem, true
}

func (r clusterSubsystemRebuild) reportBuildError(component string, err error) {
	// Closing the tab, or newer work for the cluster, ended this one on purpose.
	if errors.Is(err, errClusterClosed) || errors.Is(err, context.Canceled) {
		return
	}
	if !r.failures.shouldReport(component, err) {
		return
	}
	r.refresh.logger.ErrorWithCause(
		err, fmt.Sprintf("Failed to rebuild %s for cluster %s", component, r.clusterName),
		logsources.Auth, r.clusterID, r.clusterName,
	)
}

func refreshSubsystemTopology(subsystems map[string]*system.Subsystem) (map[string]*system.Subsystem, []string) {
	clusterOrder := make([]string, 0, len(subsystems))
	for clusterID := range subsystems {
		clusterOrder = append(clusterOrder, clusterID)
	}
	return subsystems, clusterOrder
}

func (r clusterSubsystemRebuild) updateRefreshRouting(subsystems map[string]*system.Subsystem, clusterOrder []string) error {
	aggregates := r.refresh.refreshAggregates.Load()
	if r.refresh.refreshService.Load() == nil || aggregates == nil {
		return r.bootstrapRefreshRouting(subsystems, clusterOrder)
	}
	if err := aggregates.Update(clusterOrder, subsystems); err != nil {
		return fmt.Errorf("update refresh routes: %w", err)
	}
	return nil
}

func (r clusterSubsystemRebuild) bootstrapRefreshRouting(subsystems map[string]*system.Subsystem, clusterOrder []string) error {
	mux, aggregates, err := r.refresh.buildRefreshMux(subsystems, clusterOrder)
	if err != nil {
		return fmt.Errorf("build refresh routes: %w", err)
	}
	r.refresh.refreshAggregates.Store(aggregates)
	r.refresh.publishRefreshService(mux, subsystems)
	r.refresh.logger.Info(fmt.Sprintf("Published refresh service with cluster %s", r.clusterName), logsources.Refresh, r.clusterID, r.clusterName)
	return nil
}

func (r clusterSubsystemRebuild) startObjectCatalog(clients *clusterClients) {
	target := catalogTarget{selection: r.selection, meta: clients.meta}
	if err := r.refresh.startObjectCatalogForTarget(target); err != nil {
		r.refresh.logger.Warn(fmt.Sprintf("Object catalog skipped for cluster %s: %v", r.clusterName, err), logsources.Auth, r.clusterID, r.clusterName)
	}
}
