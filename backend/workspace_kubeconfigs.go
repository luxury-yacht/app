package backend

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/luxury-yacht/app/backend/internal/config"
	"github.com/luxury-yacht/app/backend/internal/logsources"
)

// SetKubeconfigSearchPaths persists the search paths and refreshes kubeconfig discovery.
func (a *WorkspaceCoordinator) SetKubeconfigSearchPaths(paths []string) error {
	return a.runPreemptingSelectionMutation("set-kubeconfig-search-paths", func(mutation *selectionMutation) error {
		normalized := normalizeKubeconfigSearchPaths(paths)
		if len(normalized) == 0 {
			return fmt.Errorf("at least one kubeconfig search path is required")
		}

		if err := a.preferences.SaveKubeconfigSearchPaths(normalized); err != nil {
			return err
		}

		a.refreshKubeconfigDiscoveryAfterSearchPathChange()
		return nil
	})
}

func (a *WorkspaceCoordinator) refreshKubeconfigDiscoveryAfterSearchPathChange() {
	if err := a.clusterRuntime.refreshKubeconfigDiscoveryAndWatch(); err != nil {
		a.logger.Warn(fmt.Sprintf("Failed to refresh kubeconfig discovery: %v", err), logsources.KubeconfigManager)
	}
	a.pruneSelectionsAgainstDiscoveredKubeconfigs()
}

// GetSelectedKubeconfigs returns the active kubeconfig selections for multi-cluster support.
func (a *WorkspaceCoordinator) GetSelectedKubeconfigs() []string {
	a.kubeconfigsMu.RLock()
	defer a.kubeconfigsMu.RUnlock()
	return append([]string{}, a.selectedKubeconfigs...)
}

// setSelectedKubeconfigsLocked updates the selection snapshot. The caller must
// hold kubeconfigsMu so the value and workspace revision commit together.
func (a *WorkspaceCoordinator) setSelectedKubeconfigsLocked(selections []string) {
	a.selectedKubeconfigs = append([]string(nil), selections...)
	a.clusterWorkspace.markClusterWorkspaceChanged()
}

// SetKubeconfig switches to a different kubeconfig file and context
// The parameter should be in the format "path:context"
func (a *WorkspaceCoordinator) SetKubeconfig(selection string) error {
	a.logger.Info(fmt.Sprintf("Switching kubeconfig to: %s", selection), logsources.KubeconfigManager)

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

// SetSelectedKubeconfigs updates the active kubeconfig selection set for multi-cluster support.
//
// This function is the primary entry point for changing which Kubernetes clusters the application
// is connected to. It's called by the frontend when the user selects one or more clusters from the UI.
//
// The function performs several critical operations in sequence:
//  1. Validates and normalizes the incoming selection strings
//  2. Persists the selection to disk so it survives app restarts
//  3. Creates/updates Kubernetes API clients for each selected cluster
//  4. Initializes or updates the refresh subsystem (the HTTP server that serves data to the frontend)
//  5. Starts the object catalog service (required for the Browse/All Objects views)
//
// IMPORTANT: This function is called at runtime when the user changes their cluster selection.
// Startup follows the same client, refresh, and object-catalog initialization sequence through
// connectSelectedClustersAtStartup.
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
	target := strings.TrimSpace(selectionOrClusterID)
	if target == "" {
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
	intent.selectionChanged = !selectionSetsEqual(a.GetSelectedKubeconfigs(), normalizedStrings)
	return intent, nil
}

// ownedSelectionIntent makes the union of owned tabs the process tab set. Each
// tab was checked when a window opened it. Checking again could fail after the
// window's own tabs are committed, because discovery changes at any time.
func (a *WorkspaceCoordinator) ownedSelectionIntent(mutation *selectionMutation, union []string) *selectionChangeIntent {
	return &selectionChangeIntent{
		generation: mutation.generation, clearSelection: len(union) == 0,
		normalizedSelections: parseKubeconfigSelections(union), normalizedSelectionText: union,
		selectionChanged: !selectionSetsEqual(a.GetSelectedKubeconfigs(), union),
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
// Whatever cut it short may not connect them, so it then queues the rest itself.
func (a *WorkspaceCoordinator) executeSelectionChangeWork(
	workCtx context.Context,
	intent selectionChangeIntent,
	phases *selectionMutationPhases,
) error {
	if workCtx == nil {
		workCtx = context.Background()
	}
	workCtx, cancel := context.WithTimeout(workCtx, config.KubeconfigSelectionChangeWorkTimeout)
	defer cancel()
	if a.selectionWaiting.Load() > 0 {
		// A waiting command must not wait for a slow cluster.
		cancel()
	}
	// Work that was cut short may have stopped at any step, so go through them all.
	intent.selectionChanged = intent.selectionChanged || a.connectionDue.Load()

	err := a.applySelectionChange(workCtx, intent, phases)
	if errors.Is(workCtx.Err(), context.Canceled) || !a.isSelectionGenerationCurrent(intent.generation) {
		a.queueOpenClusterConnections()
	} else {
		a.connectionDue.Store(false)
	}
	return err
}

func (a *WorkspaceCoordinator) applySelectionChange(
	workCtx context.Context,
	intent selectionChangeIntent,
	phases *selectionMutationPhases,
) error {
	if err := workCtx.Err(); err != nil {
		return err
	}
	if !a.isSelectionGenerationCurrent(intent.generation) {
		a.logger.Debug(
			fmt.Sprintf("Skipping superseded selection work (generation=%d)", intent.generation),
			"KubeconfigManager",
		)
		return nil
	}

	clientSyncStart := time.Now()
	clientErr := a.syncClusterClientPoolWithContext(workCtx, intent.normalizedSelections)
	if phases != nil {
		phases.clientSync = time.Since(clientSyncStart)
	}
	if err := workCtx.Err(); err != nil {
		return err
	}

	if !intent.selectionChanged {
		return clientErr
	}

	if err := workCtx.Err(); err != nil {
		return err
	}
	refreshStart := time.Now()
	if err := a.publishConnectedClusterSelections(workCtx, intent.normalizedSelections); err != nil {
		return errors.Join(clientErr, err)
	}
	if phases != nil {
		phases.refresh = time.Since(refreshStart)
	}
	if err := workCtx.Err(); err != nil {
		return err
	}

	catalogStart := time.Now()
	a.startObjectCatalog()
	if phases != nil {
		phases.objectCatalog = time.Since(catalogStart)
	}
	return clientErr
}

// queueOpenClusterConnections connects the open clusters that have no connection,
// such as one whose connection was cancelled or whose kubeconfig was repaired.
func (a *WorkspaceCoordinator) queueOpenClusterConnections() {
	a.connectionDue.Store(true)
	quitting := a.CtxOrBackground().Err() != nil
	if !quitting && a.connectionQueued.CompareAndSwap(false, true) {
		a.runSelectionMutationAsync("connect-open-clusters", a.connectOpenClusters)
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
		generation: mutation.generation, normalizedSelections: selections, selectionChanged: true,
	}, &mutation.phases)
}

// Runtime reset callers already own the selection mutation boundary.
func (a *WorkspaceCoordinator) clearKubeconfigSelection(persist bool) error {
	a.retainWorkspaceSelections(nil)
	a.commitSelectionChangeIntent(selectionChangeIntent{clearSelection: true}, persist)
	a.clearClusterRuntime()
	return nil
}

// clearClusterRuntime retires the clients after empty selection has committed.
func (a *WorkspaceCoordinator) clearClusterRuntime() {
	a.cleanupRemovedClusterClients(a.clusterRuntime.clearClusterClientPool())
	a.cleanupUnselectedClusterStates(nil)
	a.refresh.teardownRefreshSubsystem()
}

// handleKubeconfigChange is called (debounced) when file changes are detected.
// Discovery has its own lock, so new files are offered at once. Open clusters
// follow in the selection queue, which a connection in progress keeps busy, so
// that work must not hold up the next event.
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
	a.emitEvent(kubeconfigAvailableChangedEventName)

	changed := changedKubeconfigPathSet(changedPaths)
	affected := a.openSelectionsIn(changed)
	if len(affected) == 0 {
		return
	}
	a.addChangedKubeconfigs(changed)
	run := a.runOrderedSelectionMutation
	if a.claimConnectionRestart(affected) {
		// The connection in progress reads the old file. Do not wait for it.
		run = a.runPreemptingSelectionMutation
	}
	const reason = "kubeconfig-watcher-change"
	a.runSelectionWorkInBackground(reason, func() error {
		defer a.emitEvent(kubeconfigAvailableChangedEventName)
		return run(reason, func(mutation *selectionMutation) error {
			a.applyKubeconfigFileChanges(mutation, a.takeChangedKubeconfigs())
			return nil
		})
	})
}

// addChangedKubeconfigs records a change for the next queued work.
func (a *WorkspaceCoordinator) addChangedKubeconfigs(changed map[string]struct{}) {
	a.changedKubeconfigsMu.Lock()
	defer a.changedKubeconfigsMu.Unlock()
	if a.changedKubeconfigs == nil {
		a.changedKubeconfigs = make(map[string]struct{}, len(changed))
	}
	maps.Copy(a.changedKubeconfigs, changed)
}

// claimConnectionRestart reports whether the change may restart the connections
// that read an affected file. A credential helper can write its kubeconfig on
// every attempt, which must not keep cancelling them, so each file has a limit.
func (a *WorkspaceCoordinator) claimConnectionRestart(affected []kubeconfigSelection) bool {
	a.changedKubeconfigsMu.Lock()
	defer a.changedKubeconfigsMu.Unlock()
	now, claimed := time.Now(), false
	for _, selection := range affected {
		path := kubeconfigPathKey(selection.Path)
		last, restarted := a.connectionRestarts[path]
		if !a.isConnecting(selection) || restarted && now.Sub(last) < config.KubeconfigConnectionRestartInterval {
			continue
		}
		if a.connectionRestarts == nil {
			a.connectionRestarts = make(map[string]time.Time)
		}
		a.connectionRestarts[path] = now
		claimed = true
	}
	return claimed
}

// takeChangedKubeconfigs hands every waiting change to the first work that runs.
// The work queued for the others then finds nothing left to do.
func (a *WorkspaceCoordinator) takeChangedKubeconfigs() map[string]struct{} {
	a.changedKubeconfigsMu.Lock()
	defer a.changedKubeconfigsMu.Unlock()
	changed := a.changedKubeconfigs
	a.changedKubeconfigs = nil
	return changed
}

func (a *WorkspaceCoordinator) isConnecting(selection kubeconfigSelection) bool {
	return a.clusterRuntime.clusterLifecycleState(clusterMetaForSelection(selection).ID) == ClusterStateConnecting
}

// applyKubeconfigFileChanges closes the open clusters whose kubeconfig context is
// gone and reconnects the others that read a changed file.
func (a *WorkspaceCoordinator) applyKubeconfigFileChanges(mutation *selectionMutation, changed map[string]struct{}) {
	affected := a.openSelectionsIn(changed)
	if len(affected) == 0 {
		return
	}
	toReconnect, toDeselect := a.classifyChangedKubeconfigs(affected)
	if len(toDeselect) > 0 {
		// Startup connects outside the queue. End that work before its clusters go.
		a.beginDeferredSelectionGeneration(mutation)
		a.deselectClusters(toDeselect)
	}
	if a.reconnectChangedKubeconfigClusters(toReconnect) {
		a.queueOpenClusterConnections()
	}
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

func (a *WorkspaceCoordinator) classifyChangedKubeconfigs(selections []kubeconfigSelection) ([]string, []string) {
	a.logger.Info(fmt.Sprintf("Processing %d affected cluster(s)", len(selections)), logsources.KubeconfigWatcher)
	discoverable := a.clusterRuntime.discoverableKubeconfigSelections()
	inspector := kubeconfigFileInspector{cache: make(map[string]kubeconfigFileInspection)}
	var reconnect, deselect []string
	for _, selection := range selections {
		clusterID := clusterMetaForSelection(selection).ID
		switch a.classifyChangedKubeconfig(selection, discoverable, &inspector) {
		case changedKubeconfigReconnect:
			reconnect = append(reconnect, clusterID)
		case changedKubeconfigDeselect:
			deselect = append(deselect, clusterID)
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
	return a.classifyInspectedKubeconfig(selection.Context, inspector.inspect(selection.Path))
}

func (a *WorkspaceCoordinator) classifyInspectedKubeconfig(contextName string, inspection kubeconfigFileInspection) changedKubeconfigAction {
	switch {
	case inspection.missing:
		a.logger.Info(fmt.Sprintf("Kubeconfig file deleted/renamed for cluster %s, deselecting", contextName), logsources.KubeconfigWatcher)
		return changedKubeconfigDeselect
	case inspection.loadErr != nil:
		a.logger.Warn(fmt.Sprintf("Kubeconfig file for cluster %s changed but is temporarily unreadable (%v); keeping selection until next event", contextName, inspection.loadErr), logsources.KubeconfigWatcher)
		return changedKubeconfigKeep
	case kubeconfigContextExists(inspection, contextName):
		a.logger.Info(fmt.Sprintf("Kubeconfig context still present on disk for cluster %s; reconnecting", contextName), logsources.KubeconfigWatcher)
		return changedKubeconfigReconnect
	default:
		a.logger.Info(fmt.Sprintf("Kubeconfig context removed/renamed for cluster %s, deselecting", contextName), logsources.KubeconfigWatcher)
		return changedKubeconfigDeselect
	}
}

// reconnectChangedKubeconfigClusters rebuilds the connected clusters. It reports
// whether there are others, which have nothing to rebuild and still must connect.
func (a *WorkspaceCoordinator) reconnectChangedKubeconfigClusters(clusterIDs []string) (unconnected bool) {
	for _, clusterID := range clusterIDs {
		clients := a.clusterRuntime.clusterClientsForID(clusterID)
		if clients == nil {
			unconnected = true
			continue
		}
		a.logger.Info(fmt.Sprintf("Reconnecting cluster %s after kubeconfig change", clients.meta.Name), logsources.KubeconfigWatcher)
		a.refresh.teardownClusterSubsystem(clusterID)
		a.refresh.rebuildClusterSubsystem(clusterID)
	}
	return unconnected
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
	a.applySelectionPrune(remainingSelections, remaining, clusterIDs, logsources.KubeconfigWatcher)
}

// pruneSelectionsAgainstDiscoveredKubeconfigs drops active selections that are no longer discoverable.
// Caller must already hold the coordinated selection mutation boundary.
func (a *WorkspaceCoordinator) pruneSelectionsAgainstDiscoveredKubeconfigs() {
	currentSelections := a.GetSelectedKubeconfigs()
	if len(currentSelections) == 0 {
		return
	}

	prune := a.classifyDiscoveredSelections(currentSelections)
	if len(prune.remainingSelections) == len(currentSelections) {
		return
	}

	a.applySelectionPrune(prune.remainingSelections, prune.remainingParsed, prune.removedClusterIDs, logsources.KubeconfigManager)
}

func (a *WorkspaceCoordinator) classifyDiscoveredSelections(currentSelections []string) discoveredSelectionPrune {
	result := discoveredSelectionPrune{
		remainingSelections: make([]string, 0, len(currentSelections)),
		remainingParsed:     make([]kubeconfigSelection, 0, len(currentSelections)),
	}
	removedSeen := make(map[string]struct{})

	for _, raw := range currentSelections {
		parsed, err := parseKubeconfigSelection(raw)
		if err != nil {
			continue
		}
		if a.clusterRuntime.validateKubeconfigSelection(parsed) == nil {
			result.remainingSelections = append(result.remainingSelections, parsed.String())
			result.remainingParsed = append(result.remainingParsed, parsed)
			continue
		}
		appendUniqueClusterID(&result.removedClusterIDs, removedSeen, clusterMetaForSelection(parsed).ID)
	}
	return result
}

// applySelectionPrune commits an already-computed selection prune and tears down removed cluster state.
// Caller must already hold the coordinated selection mutation boundary.
func (a *WorkspaceCoordinator) applySelectionPrune(
	remainingSelections []string,
	remainingParsed []kubeconfigSelection,
	removedClusterIDs []string,
	logComponent string,
) {
	if err := a.publishConnectedClusterSelections(a.CtxOrBackground(), remainingParsed); err != nil {
		a.logger.Warn(fmt.Sprintf("Failed to reconcile refresh subsystems after deselect, aborting: %v", err), logComponent)
		return
	}

	a.retainWorkspaceSelections(remainingSelections)
	a.kubeconfigsMu.Lock()
	a.setSelectedKubeconfigsLocked(remainingSelections)
	a.kubeconfigsMu.Unlock()

	removed := a.clusterRuntime.removeClusterClients(removedClusterIDs)
	for _, item := range removed {
		if item.authManager != nil {
			item.authManager.Shutdown()
		}
	}
	for _, id := range removedClusterIDs {
		if a.operations != nil {
			a.operations.StopCluster(id)
		}
		a.removeClusterWorkspaceState(id)
	}

	if a.restartSelectionHeld.Load() {
		return
	}
	if err := a.preferences.SaveSelectedKubeconfigs(remainingSelections); err != nil {
		a.logger.Warn(fmt.Sprintf("Failed to save updated selection: %v", err), logComponent)
	}
}
