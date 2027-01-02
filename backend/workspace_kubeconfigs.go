package backend

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/luxury-yacht/app/backend/internal/config"
	"github.com/luxury-yacht/app/backend/internal/logsources"
)

// A directory picker may stay open across another window's edit. Apply the
// requested folder change to the list current when this command runs.
func (a *WorkspaceCoordinator) SetKubeconfigSearchPath(path string, included bool) error {
	return a.runPreemptingSelectionMutation("set-kubeconfig-search-paths", func(*selectionMutation) error {
		paths, err := a.preferences.KubeconfigSearchPaths()
		if err != nil {
			return err
		}
		if slices.Contains(paths, path) == included {
			return nil
		}
		if included {
			paths = append(paths, path)
		} else {
			paths = slices.DeleteFunc(paths, func(existing string) bool { return existing == path })
		}
		return a.saveKubeconfigSearchPaths(paths)
	})
}

func (a *WorkspaceCoordinator) saveKubeconfigSearchPaths(paths []string) error {
	normalized := normalizeKubeconfigSearchPaths(paths)
	if len(normalized) == 0 {
		return fmt.Errorf("at least one kubeconfig search path is required")
	}
	return a.changeKubeconfigSearchPaths(normalized, func() error {
		return a.preferences.SaveKubeconfigSearchPaths(normalized)
	})
}

// The caller serializes selection changes. Hold every affected panel guard
// through persistence and removal so a veto cannot leave a partial edit.
func (a *WorkspaceCoordinator) changeKubeconfigSearchPaths(paths []string, persist func() error) error {
	prune := planSearchPathPrune(a.GetSelectedKubeconfigs(), paths)
	return a.PanelWorkspaceDirectory().WithClusterRemovalGuards(a.CtxOrBackground(), prune.removedClusterIDs, func() error {
		if err := persist(); err != nil {
			return err
		}
		if err := a.clusterRuntime.refreshKubeconfigDiscoveryAndWatch(); err != nil {
			a.logger.Warn(fmt.Sprintf("Failed to refresh kubeconfig discovery: %v", err), logsources.KubeconfigManager)
		}
		a.migrateFoundClusters() // MIGRATION: delete with saved_data_migration.go.
		if len(prune.removedClusterIDs) > 0 {
			a.applySelectionPrune(prune.remainingSelections, prune.remainingParsed, logsources.KubeconfigManager)
		}
		a.emitEvent(kubeconfigAvailableChangedEventName)
		return nil
	})
}

// GetSelectedKubeconfigs returns the active kubeconfig selections for multi-cluster support.
func (a *WorkspaceCoordinator) GetSelectedKubeconfigs() []string {
	a.kubeconfigsMu.RLock()
	defer a.kubeconfigsMu.RUnlock()
	return append([]string{}, a.selectedKubeconfigs...)
}

// setSelectedKubeconfigsLocked updates the selection snapshot. The caller must
// hold kubeconfigsMu so the value and workspace revision commit together. The work
// that follows every change then removes what is left of the closed clusters.
func (a *WorkspaceCoordinator) setSelectedKubeconfigsLocked(selections []string) {
	if a.closedClusters == nil {
		a.closedClusters = make(map[string]struct{})
	}
	for _, closed := range parseKubeconfigSelections(a.selectedKubeconfigs) {
		a.closedClusters[clusterMetaForSelection(closed).ID] = struct{}{}
	}
	for _, open := range parseKubeconfigSelections(selections) {
		delete(a.closedClusters, clusterMetaForSelection(open).ID)
	}
	a.selectedKubeconfigs = append([]string(nil), selections...)
	a.clusterWorkspace.markClusterWorkspaceChanged()
}

// SetKubeconfig switches to a different kubeconfig file and context
// The parameter is the text of a kubeconfigSelection.
func (a *WorkspaceCoordinator) SetKubeconfig(selection string) error {
	if strings.TrimSpace(selection) == "" {
		return a.SetSelectedKubeconfigs(nil)
	}

	// Delegate to the multi-cluster selection flow to avoid implicit base routing.
	if err := a.SetSelectedKubeconfigs([]string{selection}); err != nil {
		return err
	}

	parsed, err := parseKubeconfigSelection(selection)
	if err == nil {
		a.logger.Info(fmt.Sprintf("Successfully switched to kubeconfig %s with context %s", parsed.Path, parsed.Context), logsources.KubeconfigManager)
	}
	return nil
}

// SetSelectedKubeconfigs replaces the process's whole cluster selection. The frontend does
// not call it: a window changes its own tabs through ApplyClusterWorkspace.
func (a *WorkspaceCoordinator) SetSelectedKubeconfigs(selections []string) error {
	return a.runSelectionMutation("set-selected-kubeconfigs", func(mutation *selectionMutation) error {
		return a.setSelectedKubeconfigs(mutation, selections)
	})
}

func (a *WorkspaceCoordinator) setSelectedKubeconfigs(mutation *selectionMutation, selections []string) error {
	intent, err := a.prepareKubeconfigSelection(mutation, selections)
	if err != nil {
		return err
	}
	a.commitKubeconfigSelection(mutation, &intent)
	return a.finishKubeconfigSelection(mutation, intent)
}

func (a *WorkspaceCoordinator) prepareKubeconfigSelection(mutation *selectionMutation, selections []string) (selectionChangeIntent, error) {
	intentStart := time.Now()
	intent, err := a.buildSelectionChangeIntent(selections, mutation.generation)
	mutation.phases.intent = time.Since(intentStart)
	return intent, err
}

// Commit selection and restart state before potentially slow runtime work.
func (a *WorkspaceCoordinator) commitKubeconfigSelection(mutation *selectionMutation, intent *selectionChangeIntent) {
	a.beginDeferredSelectionGeneration(mutation)
	intent.generation = mutation.generation
	if intent.clearSelection {
		a.retainWorkspaceSelections(nil)
	}
	commitStart := time.Now()
	// A workspace switch holds the restart selection until it has settled.
	a.commitSelectionChangeIntent(*intent, !mutation.preserveRestartSelection && !a.restartSelectionHeld.Load())
	mutation.phases.commit = time.Since(commitStart)
}

func (a *WorkspaceCoordinator) finishKubeconfigSelection(mutation *selectionMutation, intent selectionChangeIntent) error {
	if intent.clearSelection {
		a.clearClusterRuntime()
		return nil
	}
	return a.executeSelectionChangeWork(mutation.context(), intent, &mutation.phases)
}

// CloseCluster atomically tears down runtime operations for a selected cluster
// and removes that cluster from the selected kubeconfig set.
func (a *WorkspaceCoordinator) CloseCluster(selectionOrClusterID string) error {
	target := selectionOrClusterID
	if strings.TrimSpace(target) == "" {
		return fmt.Errorf("cluster selection or ID is required")
	}

	currentSelections := a.GetSelectedKubeconfigs()
	remainingSelections := make([]string, 0, len(currentSelections))
	targetClusterID := target
	found := false
	for _, selection := range currentSelections {
		clusterID := a.clusterIDForSelection(selection)
		if selection == target || clusterID == target {
			if clusterID != "" {
				targetClusterID = clusterID
			}
			found = true
			continue
		}
		remainingSelections = append(remainingSelections, selection)
	}

	if !found {
		if a.operations != nil {
			a.operations.StopCluster(targetClusterID)
		}
		return nil
	}
	return a.SetSelectedKubeconfigs(remainingSelections)
}

func (a *WorkspaceCoordinator) clusterIDForSelection(selection string) string {
	parsed, err := parseKubeconfigSelection(selection)
	if err != nil {
		return ""
	}
	return clusterMetaForSelection(parsed).ID
}

// buildSelectionChangeIntent parses and validates a requested selection set.
func (a *WorkspaceCoordinator) buildSelectionChangeIntent(selections []string, generation uint64) (selectionChangeIntent, error) {
	intent := selectionChangeIntent{generation: generation}
	if len(selections) == 0 {
		intent.clearSelection = true
		return intent, nil
	}

	normalized, normalizedStrings, err := a.normalizeSelectionSet(selections)
	if err != nil {
		return selectionChangeIntent{}, err
	}

	intent.normalizedSelections = normalized
	intent.normalizedSelectionText = normalizedStrings
	return intent, nil
}

// ownedSelectionIntent makes the union of owned tabs the process tab set. Each
// tab was checked when a window opened it. Checking again could fail after the
// window's own tabs are committed, because discovery changes at any time.
func (a *WorkspaceCoordinator) ownedSelectionIntent(mutation *selectionMutation, union []string) *selectionChangeIntent {
	return &selectionChangeIntent{
		generation: mutation.generation, clearSelection: len(union) == 0,
		normalizedSelections: parseKubeconfigSelections(union), normalizedSelectionText: union,
	}
}

// normalizeSelectionSet checks the tabs a command asks for against discovery. A
// tab that is already open stays valid when its kubeconfig goes missing or
// unreadable, so that it cannot block opening or closing another.
func (a *WorkspaceCoordinator) normalizeSelectionSet(selections []string) ([]kubeconfigSelection, []string, error) {
	open := a.GetSelectedKubeconfigs()
	normalized := make([]kubeconfigSelection, 0, len(selections))
	normalizedStrings := make([]string, 0, len(selections))
	seenContexts := make(map[string]struct{}, len(selections))
	for _, selection := range selections {
		resolve := a.clusterRuntime.resolveKubeconfigSelection
		if slices.Contains(open, selection) {
			resolve = parseKubeconfigSelection
		}
		parsed, err := resolve(selection)
		if err != nil {
			return nil, nil, err
		}
		selectionKey := parsed.String()
		if selectionKey != "" {
			if _, exists := seenContexts[selectionKey]; exists {
				return nil, nil, fmt.Errorf("duplicate selection: %s", selectionKey)
			}
			seenContexts[selectionKey] = struct{}{}
		}
		normalized = append(normalized, parsed)
		normalizedStrings = append(normalizedStrings, selectionKey)
	}
	return normalized, normalizedStrings, nil
}

// commitSelectionChangeIntent applies validated selection state in-memory and to settings.
func (a *WorkspaceCoordinator) commitSelectionChangeIntent(intent selectionChangeIntent, persist bool) {
	a.kubeconfigsMu.Lock()
	a.setSelectedKubeconfigsLocked(intent.normalizedSelectionText)
	a.kubeconfigsMu.Unlock()

	if persist {
		if err := a.preferences.SaveSelectedKubeconfigs(intent.normalizedSelectionText); err != nil {
			a.logger.Warn(fmt.Sprintf("Failed to save kubeconfig selection: %v", err), logsources.KubeconfigManager)
		}
	}
}

// executeSelectionChangeWork performs client and refresh work for an already-committed
// intent. It connects every open cluster, so only this work may clear connectionDue.
// Whatever cut it short may not connect them, so it then queues the rest itself. An
// ordered command does not cut it short: the work goes on, but the queue does not
// wait for it any longer.
func (a *WorkspaceCoordinator) executeSelectionChangeWork(
	workCtx context.Context,
	intent selectionChangeIntent,
	phases *selectionMutationPhases,
) error {
	if workCtx == nil {
		workCtx = context.Background()
	}
	if !a.isSelectionGenerationCurrent(intent.generation) {
		a.deferSelectionConnections()
		return nil
	}
	leaveQueue, stop := a.connectionMayLeaveQueue()
	defer stop()
	// A waiting command must not wait for a slow cluster.
	if a.selectionWaiting.Load() > 0 || workCtx.Err() != nil {
		a.deferSelectionConnections()
		return context.Canceled
	}
	a.connectionWork.Add(1)
	connection := a.newClusterConnection()
	defer func() { connection.times.report(phases) }()
	attempts, err := a.startConnections(workCtx, intent.normalizedSelections, connection)
	if err != nil {
		return err
	}
	select {
	case <-attempts.ended():
	case <-workCtx.Done():
	case <-leaveQueue.Done():
		a.connectionDue.Store(false)
		attempts.retired.Wait()
		a.finishConnectionsOutsideQueue(workCtx, attempts)
		return nil
	}
	err = a.finishConnections(workCtx, attempts, phases)
	if workCtx.Err() != nil {
		a.queueOpenClusterConnections()
	} else {
		a.connectionDue.Store(false)
	}
	return err
}

// A waiting command may reopen a cluster that this command just closed.
// Finish retiring its old clients and operations under the selection lease.
// Only the connections of the remaining tabs can wait for a later turn.
func (a *WorkspaceCoordinator) deferSelectionConnections() {
	a.kubeconfigsMu.RLock()
	closing := len(a.closedClusters) > 0
	a.kubeconfigsMu.RUnlock()
	if closing {
		a.retireClosedClustersLocked()
	}
	a.queueOpenClusterConnections()
}

// finishConnections completes connection work in the selection lock.
func (a *WorkspaceCoordinator) finishConnections(
	ctx context.Context,
	attempts *clusterAttempts,
	phases *selectionMutationPhases,
) error {
	err := a.endConnections(ctx, attempts)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	catalogStart := time.Now()
	if !a.refresh.stopWithoutClusters() {
		a.startObjectCatalog()
	}
	if phases != nil {
		phases.objectCatalog = time.Since(catalogStart)
	}
	return err
}

// finishConnectionsOutsideQueue leaves connectionDue alone, as startup does: work in
// the queue may have set it since.
func (a *WorkspaceCoordinator) finishConnectionsOutsideQueue(ctx context.Context, attempts *clusterAttempts) {
	work := a.connectionWork.Load()
	a.runSelectionWorkInBackground("finish-connections", func() error {
		select {
		case <-attempts.ended():
		case <-ctx.Done():
		}
		a.selectionMutationMu.Lock()
		defer a.selectionMutationMu.Unlock()
		err := a.finishConnections(ctx, attempts, nil)
		if ctx.Err() == nil {
			return err
		}
		a.continueConnections(work)
		return nil
	})
}

// continueConnections queues the rest of cancelled connection work. Newer work that ran
// since connects every open cluster, or queues the rest itself.
func (a *WorkspaceCoordinator) continueConnections(work uint64) {
	if a.connectionWork.Load() == work {
		a.queueOpenClusterConnections()
	}
}

// queueOpenClusterConnections connects the open clusters that have no connection,
// such as one whose connection was cancelled or whose kubeconfig was repaired.
func (a *WorkspaceCoordinator) queueOpenClusterConnections() {
	a.connectionDue.Store(true)
	quitting := a.CtxOrBackground().Err() != nil
	if !quitting && a.connectionQueued.CompareAndSwap(false, true) {
		const reason = "connect-open-clusters"
		a.runSelectionWorkInBackground(reason, func() error {
			return a.runSelectionMutationWithQueuePolicy(reason, selectionConnect, a.connectOpenClusters)
		})
	}
}

// connectOpenClusters does nothing when other work has connected them meanwhile.
func (a *WorkspaceCoordinator) connectOpenClusters(mutation *selectionMutation) error {
	a.connectionQueued.Store(false)
	selections := a.openSelections()
	if !a.connectionDue.Load() || len(selections) == 0 {
		return nil
	}
	a.beginDeferredSelectionGeneration(mutation)
	return a.executeSelectionChangeWork(mutation.context(), selectionChangeIntent{
		generation: mutation.generation, normalizedSelections: selections,
	}, &mutation.phases)
}

// Runtime reset callers already own the selection mutation boundary.
func (a *WorkspaceCoordinator) clearKubeconfigSelection() error {
	ids := workspaceClusterIDs(a.GetSelectedKubeconfigs())
	return a.PanelWorkspaceDirectory().WithClusterRemovalGuards(a.CtxOrBackground(), ids, func() error {
		a.retainWorkspaceSelections(nil)
		a.commitSelectionChangeIntent(selectionChangeIntent{clearSelection: true}, true)
		a.clearClusterRuntime()
		return nil
	})
}

// clearClusterRuntime retires the clients after empty selection has committed.
func (a *WorkspaceCoordinator) clearClusterRuntime() {
	a.cleanupRemovedClusterClients(a.clusterRuntime.clearClusterClientPool())
	a.refresh.teardownRefreshSubsystem()
	a.cleanupUnselectedClusterStates(nil)
}

// handleKubeconfigChange is called (debounced) when file changes are detected. An
// edited cluster reconnects at once, apart from the selection queue and every other
// cluster. Closing a tab takes the queue, so it must not hold up the next event.
func (a *WorkspaceCoordinator) handleKubeconfigChange(changedPaths []string) {
	if len(changedPaths) == 0 {
		return
	}
	a.logger.Info(fmt.Sprintf("Kubeconfig file change detected (%d file(s)), refreshing...", len(changedPaths)), logsources.KubeconfigWatcher)
	if err := a.clusterRuntime.refreshKubeconfigDiscoveryAndWatch(); err != nil {
		a.logger.Warn(fmt.Sprintf("Failed to re-discover kubeconfigs; skipping reconnect/deselect until next event: %v", err), logsources.KubeconfigWatcher)
		return
	}
	a.logKubeconfigDiscoveryComplete()
	a.migrateFoundClusters() // MIGRATION: delete with saved_data_migration.go.
	a.emitEvent(kubeconfigAvailableChangedEventName)

	present, missing := a.splitByDiscovery(a.openSelectionsIn(changedKubeconfigPathSet(changedPaths)))
	a.reconnectEditedClusters(present)
	for _, selection := range missing {
		// The user can have changed anything in a kubeconfig that cannot be read.
		a.compareKubeconfig(selection)
	}
	if len(missing) == 0 {
		return
	}
	const reason = "kubeconfig-watcher-change"
	a.runSelectionWorkInBackground(reason, func() error {
		defer a.emitEvent(kubeconfigAvailableChangedEventName)
		return a.runOrderedSelectionMutation(reason, func(mutation *selectionMutation) error {
			a.closeTabsWithoutKubeconfig(mutation, missing)
			return nil
		})
	})
}

func (a *WorkspaceCoordinator) splitByDiscovery(selections []kubeconfigSelection) (present, missing []kubeconfigSelection) {
	discoverable := a.clusterRuntime.discoverableKubeconfigSelections()
	for _, selection := range selections {
		if _, found := discoverable[newKubeconfigSelectionKey(selection.Path, selection.Context)]; found {
			present = append(present, selection)
		} else {
			missing = append(missing, selection)
		}
	}
	return present, missing
}

// reconnectEditedClusters leaves a cluster alone whose own entries did not change. A
// login helper can write the kubeconfig each time a cluster connects or loads, and
// other programs add contexts to a shared one.
func (a *WorkspaceCoordinator) reconnectEditedClusters(selections []kubeconfigSelection) {
	edited := make(map[kubeconfigChangeKey][]kubeconfigSelection)
	for _, selection := range selections {
		if change := a.compareKubeconfig(selection); change.edited {
			key := kubeconfigChangeKey{path: filepath.Clean(selection.Path), replaced: change.replaced}
			edited[key] = append(edited[key], selection)
		}
	}
	for key, clusters := range edited {
		if !a.applyKubeconfigChange(key) {
			continue
		}
		for _, selection := range clusters {
			a.reconnectEditedCluster(selection)
		}
	}
}

func (a *WorkspaceCoordinator) compareKubeconfig(selection kubeconfigSelection) kubeconfigChange {
	change := a.clusterRuntime.compareKubeconfig(selection)
	if change.actionsResumed {
		// Permission checks waited too, and no reconnect follows that asks them again.
		a.refresh.askPermissionsAgain(clusterMetaForSelection(selection).ID)
	}
	return change
}

// applyKubeconfigChange reports whether to apply a change now. Entries that change each
// time their cluster connects or loads must not keep starting that again. A change that
// follows another one of the same kind too soon comes back once its time has come.
func (a *WorkspaceCoordinator) applyKubeconfigChange(key kubeconfigChangeKey) bool {
	now := time.Now()
	a.kubeconfigChangesMu.Lock()
	defer a.kubeconfigChangesMu.Unlock()
	limit := a.kubeconfigChanges[key]
	if limit.scheduled {
		return false
	}
	apply := !now.Before(limit.next)
	switch {
	case !apply:
		limit.scheduled = true
		limit.interval = min(2*limit.interval, config.KubeconfigChangeMaxInterval)
		time.AfterFunc(limit.next.Sub(now), func() { a.applyScheduledKubeconfigChange(key) })
	case now.Sub(limit.next) >= limit.interval:
		// No change came for a while, so the next one is a new edit.
		limit.interval = config.KubeconfigChangeInterval
		fallthrough
	default:
		limit.next = now.Add(limit.interval)
	}
	if a.kubeconfigChanges == nil {
		a.kubeconfigChanges = make(map[kubeconfigChangeKey]kubeconfigChangeLimit)
	}
	a.kubeconfigChanges[key] = limit
	return apply
}

func (a *WorkspaceCoordinator) applyScheduledKubeconfigChange(key kubeconfigChangeKey) {
	a.kubeconfigChangesMu.Lock()
	limit := a.kubeconfigChanges[key]
	limit.scheduled = false
	a.kubeconfigChanges[key] = limit
	a.kubeconfigChangesMu.Unlock()
	if a.CtxOrBackground().Err() == nil {
		a.handleKubeconfigChange([]string{key.path})
	}
}

// recheckKubeconfigLater makes the app look again at a kubeconfig that cannot be read. The
// watcher can miss what mends it: on macOS it cannot watch a file that it may not open.
func (a *WorkspaceCoordinator) recheckKubeconfigLater(path string) {
	a.kubeconfigChangesMu.Lock()
	defer a.kubeconfigChangesMu.Unlock()
	if a.kubeconfigRechecks[path] != nil {
		return
	}
	if a.kubeconfigRechecks == nil {
		a.kubeconfigRechecks = make(map[string]*time.Timer)
	}
	a.kubeconfigRechecks[path] = time.AfterFunc(config.ClusterReconnectInterval, func() { a.recheckKubeconfig(path) })
}

// recheckKubeconfig says nothing while the file is as it was. That discovery lists it again
// does not tell whether anything compared it with what its clusters use.
func (a *WorkspaceCoordinator) recheckKubeconfig(path string) {
	a.kubeconfigChangesMu.Lock()
	delete(a.kubeconfigRechecks, path)
	a.kubeconfigChangesMu.Unlock()
	open := a.openSelectionsIn(changedKubeconfigPathSet([]string{path}))
	switch {
	case a.CtxOrBackground().Err() != nil || len(open) == 0:
	case inspectKubeconfigFile(path).loadErr != nil:
		a.recheckKubeconfigLater(path)
	default:
		a.handleKubeconfigChange([]string{path})
	}
}

// reconnectEditedCluster makes one open cluster use its edited kubeconfig. It ends
// older work for the cluster, which read the kubeconfig before it changed. That can take
// a while, and so can the new connection, so actions wait from here on.
func (a *WorkspaceCoordinator) reconnectEditedCluster(selection kubeconfigSelection) {
	a.clusterRuntime.holdActions(selection)
	a.runSelectionWorkInBackground("kubeconfig-change-reconnect", func() error {
		attempts := &clusterAttempts{}
		attempts.start(func() error {
			unconnected, err := a.rebuildEditedCluster(selection)
			if err != nil || !unconnected {
				return err
			}
			return a.connectEditedCluster(selection)
		})
		err := a.endConnections(a.CtxOrBackground(), attempts)
		if !a.isOpen(selection) {
			a.retireClosedClusters()
		}
		return err
	})
}

// rebuildEditedCluster reports a cluster that has no clients to rebuild. Newer work that
// ends this before it starts has read the edited kubeconfig, so nothing is left to do.
func (a *WorkspaceCoordinator) rebuildEditedCluster(selection kubeconfigSelection) (unconnected bool, err error) {
	clusterID := clusterMetaForSelection(selection).ID
	err = a.clusterRuntime.runClusterOperation(a.CtxOrBackground(), clusterID, func(opCtx context.Context) error {
		if unconnected = a.clusterRuntime.clusterClientsForID(clusterID) == nil; unconnected {
			return nil
		}
		a.logger.Info(fmt.Sprintf("Reconnecting cluster %s after kubeconfig change", a.clusterRuntime.clusterNameForID(clusterID)), logsources.KubeconfigWatcher)
		a.refresh.teardownClusterSubsystem(clusterID)
		// The kubeconfig can name another server now, which may never answer.
		if isRefreshServingState(a.clusterRuntime.clusterLifecycleState(clusterID)) {
			a.clusterRuntime.setClusterLifecycleState(clusterID, ClusterStateReconnecting)
		}
		a.refresh.rebuildClusterSubsystem(opCtx, clusterID)
		return nil
	})
	return unconnected, err
}

// connectEditedCluster connects a tab that has no clients yet. A command that cancels
// the other connections cancels this one too. It belongs to the latest command: the edit
// may have ended that command's own connection of this tab.
func (a *WorkspaceCoordinator) connectEditedCluster(selection kubeconfigSelection) error {
	work, ctx := a.connectionWork.Load(), a.selectionGenerationContext()
	if !a.isOpen(selection) {
		return nil
	}
	err := a.connectCluster(ctx, selection, a.newClusterConnection())
	if errors.Is(ctx.Err(), context.Canceled) {
		a.continueConnections(work)
		return nil
	}
	return err
}

// closeTabsWithoutKubeconfig closes the open clusters whose kubeconfig context is
// gone. A file that was being replaced can be back by now.
func (a *WorkspaceCoordinator) closeTabsWithoutKubeconfig(mutation *selectionMutation, missing []kubeconfigSelection) {
	affected := slices.DeleteFunc(missing, func(selection kubeconfigSelection) bool { return !a.isOpen(selection) })
	if len(affected) == 0 {
		return
	}
	present, gone := a.classifyChangedKubeconfigs(affected)
	if len(gone) > 0 {
		// Startup connects outside the queue. End that work before its clusters go.
		a.beginDeferredSelectionGeneration(mutation)
		a.deselectClusters(gone)
	}
	a.reconnectEditedClusters(present)
}

func (a *WorkspaceCoordinator) isOpen(selection kubeconfigSelection) bool {
	return slices.Contains(a.openSelections(), selection)
}

// openSelections returns the process tab set. Its entries were checked against
// discovery when they were opened.
func (a *WorkspaceCoordinator) openSelections() []kubeconfigSelection {
	return parseKubeconfigSelections(a.GetSelectedKubeconfigs())
}

func parseKubeconfigSelections(values []string) []kubeconfigSelection {
	selections := make([]kubeconfigSelection, 0, len(values))
	for _, value := range values {
		if selection, err := parseKubeconfigSelection(value); err == nil {
			selections = append(selections, selection)
		}
	}
	return selections
}

// openSelectionsIn returns the open clusters whose kubeconfig, or the folder it
// is in, changed: replacing a folder is reported as a change of the folder. It
// goes by tab, not by client, because a tab that failed to connect has no client.
func (a *WorkspaceCoordinator) openSelectionsIn(changed map[string]struct{}) []kubeconfigSelection {
	return slices.DeleteFunc(a.openSelections(), func(selection kubeconfigSelection) bool {
		path := filepath.Clean(selection.Path)
		_, fileChanged := changed[kubeconfigPathKey(path)]
		_, folderChanged := changed[kubeconfigPathKey(filepath.Dir(path))]
		return !fileChanged && !folderChanged
	})
}

func (a *WorkspaceCoordinator) logKubeconfigDiscoveryComplete() {
	count := a.clusterRuntime.availableKubeconfigCount()
	a.logger.Info(fmt.Sprintf("Re-discovery complete, found %d kubeconfig(s)", count), logsources.KubeconfigWatcher)
}

func (a *WorkspaceCoordinator) classifyChangedKubeconfigs(selections []kubeconfigSelection) (reconnect []kubeconfigSelection, deselect []string) {
	a.logger.Info(fmt.Sprintf("Processing %d affected cluster(s)", len(selections)), logsources.KubeconfigWatcher)
	discoverable := a.clusterRuntime.discoverableKubeconfigSelections()
	inspector := kubeconfigFileInspector{cache: make(map[string]kubeconfigFileInspection)}
	for _, selection := range selections {
		switch a.classifyChangedKubeconfig(selection, discoverable, &inspector) {
		case changedKubeconfigReconnect:
			reconnect = append(reconnect, selection)
		case changedKubeconfigDeselect:
			deselect = append(deselect, clusterMetaForSelection(selection).ID)
		}
	}
	return reconnect, deselect
}

func (a *WorkspaceCoordinator) classifyChangedKubeconfig(
	selection kubeconfigSelection,
	discoverable map[kubeconfigSelectionKey]struct{},
	inspector *kubeconfigFileInspector,
) changedKubeconfigAction {
	if _, ok := discoverable[newKubeconfigSelectionKey(selection.Path, selection.Context)]; ok {
		return changedKubeconfigReconnect
	}
	inspection := inspector.inspect(selection.Path)
	if inspection.loadErr != nil {
		a.recheckKubeconfigLater(filepath.Clean(selection.Path))
	}
	return a.classifyInspectedKubeconfig(selection.Context, inspection)
}

func (a *WorkspaceCoordinator) classifyInspectedKubeconfig(contextName string, inspection kubeconfigFileInspection) changedKubeconfigAction {
	switch {
	case inspection.missing:
		a.logger.Info(fmt.Sprintf("Kubeconfig file deleted/renamed for cluster %s, deselecting", contextName), logsources.KubeconfigWatcher)
		return changedKubeconfigDeselect
	case inspection.loadErr != nil:
		a.logger.Warn(fmt.Sprintf("Kubeconfig file for cluster %s changed but is temporarily unreadable (%v); keeping selection until it can be read", contextName, inspection.loadErr), logsources.KubeconfigWatcher)
		return changedKubeconfigKeep
	case kubeconfigContextExists(inspection, contextName):
		a.logger.Info(fmt.Sprintf("Kubeconfig context still present on disk for cluster %s; reconnecting", contextName), logsources.KubeconfigWatcher)
		return changedKubeconfigReconnect
	default:
		a.logger.Info(fmt.Sprintf("Kubeconfig context removed/renamed for cluster %s, deselecting", contextName), logsources.KubeconfigWatcher)
		return changedKubeconfigDeselect
	}
}

// deselectClusters removes the specified cluster IDs from the active selection.
// Caller must run within a coordinated selection mutation boundary.
func (a *WorkspaceCoordinator) deselectClusters(clusterIDs []string) {
	remaining := slices.DeleteFunc(a.openSelections(), func(selection kubeconfigSelection) bool {
		return slices.Contains(clusterIDs, clusterMetaForSelection(selection).ID)
	})
	remainingSelections := make([]string, 0, len(remaining))
	for _, selection := range remaining {
		remainingSelections = append(remainingSelections, selection.String())
	}
	a.applySelectionPrune(remainingSelections, remaining, logsources.KubeconfigWatcher)
}

// Match the discovery roots, not the contents of the last scan. A temporarily
// unreadable file still belongs to its directory and keeps its open panels.
func planSearchPathPrune(currentSelections, paths []string) searchPathPrune {
	var result searchPathPrune
	for _, raw := range currentSelections {
		parsed, err := parseKubeconfigSelection(raw)
		if err != nil {
			continue
		}
		if !searchPathsInclude(paths, parsed.Path) {
			result.removedClusterIDs = append(result.removedClusterIDs, clusterMetaForSelection(parsed).ID)
			continue
		}
		result.remainingSelections = append(result.remainingSelections, parsed.String())
		result.remainingParsed = append(result.remainingParsed, parsed)
	}
	return result
}

func searchPathsInclude(paths []string, file string) bool {
	for _, path := range paths {
		root := resolveKubeconfigSearchPath(path)
		if pathsEqual(root, file) || (pathsEqual(root, filepath.Dir(file)) && !shouldSkipKubeconfigName(filepath.Base(file))) {
			return true
		}
	}
	return false
}

// applySelectionPrune commits an already-computed selection prune and tears down removed cluster state.
// Caller must already hold the coordinated selection mutation boundary.
func (a *WorkspaceCoordinator) applySelectionPrune(
	remainingSelections []string,
	remainingParsed []kubeconfigSelection,
	logComponent string,
) {
	a.retainWorkspaceSelections(remainingSelections)
	a.kubeconfigsMu.Lock()
	a.setSelectedKubeconfigsLocked(remainingSelections)
	a.kubeconfigsMu.Unlock()

	a.retireUnselectedClusters(a.clusterRuntime.desiredClusterClientSelections(remainingParsed))()
	a.refresh.stopWithoutClusters()

	if a.restartSelectionHeld.Load() {
		return
	}
	if err := a.preferences.SaveSelectedKubeconfigs(remainingSelections); err != nil {
		a.logger.Warn(fmt.Sprintf("Failed to save updated selection: %v", err), logComponent)
	}
}
