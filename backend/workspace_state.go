package backend

import (
	"cmp"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/luxury-yacht/app/backend/internal/errorstatus"
	"github.com/luxury-yacht/app/internal/panelwindow"
)

func (a *WorkspaceCoordinator) removeClusterWorkspaceState(clusterID string) {
	if a == nil {
		return
	}
	a.kubeconfigsMu.Lock()
	delete(a.closedClusters, clusterID)
	a.kubeconfigsMu.Unlock()
	a.refresh.retireClusterDemand(clusterID)
	a.PanelWorkspaceDirectory().RemoveCluster(clusterID)
	a.clusterRuntime.retireClusterSession(clusterID)
}

// GetClusterWorkspaceState returns one revision-consistent snapshot of the
// cluster-indexed state used by selection, lifecycle, auth, health, and
// namespace-scope consumers.
func (a *WorkspaceCoordinator) GetClusterWorkspaceState() ClusterWorkspaceState {
	if a == nil {
		return ClusterWorkspaceState{Clusters: make(map[string]ClusterWorkspaceClusterState)}
	}
	return a.captureClusterWorkspaceState("")
}

// GetClusterWorkspaceStateForWindow projects process-wide cluster state with
// the visible cluster belonging to the requesting peer window.
func (a *WorkspaceCoordinator) GetClusterWorkspaceStateForWindow(windowID string) ClusterWorkspaceState {
	if a == nil {
		return ClusterWorkspaceState{Clusters: make(map[string]ClusterWorkspaceClusterState)}
	}
	windowID = strings.TrimSpace(windowID)
	a.ensureWorkspaceSelections(windowID)
	return a.captureClusterWorkspaceState(windowID)
}

// captureClusterWorkspaceState reads peer selection state independently from
// slow cluster connection work. Independent workspace sources remain protected
// by the revision retry below.
func (a *WorkspaceCoordinator) captureClusterWorkspaceState(windowID string) ClusterWorkspaceState {
	a.workspaceSelectionsMu.RLock()
	defer a.workspaceSelectionsMu.RUnlock()
	return readConsistentClusterWorkspaceState(a.clusterWorkspace.revision, func() ClusterWorkspaceState {
		return a.buildClusterWorkspaceState(windowID)
	})
}

func (a *WorkspaceCoordinator) buildClusterWorkspaceState(windowID string) ClusterWorkspaceState {
	state := ClusterWorkspaceState{
		SelectedKubeconfigs: a.selectedKubeconfigsForWorkspaceLocked(windowID),
		Clusters:            a.clusterRuntime.clusterWorkspaceAuthStates(),
	}
	state.VisibleClusterID = a.refresh.visibleClusterForWindow(windowID)

	mergeClusterLifecycleStates(state.Clusters, a.clusterRuntime.clusterLifecycleStates())
	health, revisions, pausedAt := a.clusterWorkspace.clusterWorkspaceRuntimeState()
	mergeClusterHealthStates(state.Clusters, health)
	mergeClusterScopeRevisions(state.Clusters, revisions)
	mergeClusterPauses(state.Clusters, pausedAt)
	a.describeClusters(state)
	return state
}

// describeClusters adds what people know each cluster by: its name, which its
// clients carry only once they exist, and the kubeconfig context it opens. Every
// open tab is listed: a tab whose kubeconfig cannot be read has left discovery,
// so a window learns the tab's cluster ID here.
func (a *WorkspaceCoordinator) describeClusters(state ClusterWorkspaceState) {
	for _, value := range state.SelectedKubeconfigs {
		selection, err := parseKubeconfigSelection(value)
		if err != nil {
			continue
		}
		meta := clusterMetaForSelection(selection)
		cluster := clusterWorkspaceStateWithDefaults(meta.ID, state.Clusters[meta.ID])
		cluster.ClusterName = cmp.Or(cluster.ClusterName, meta.Name)
		cluster.Kubeconfig = selection.String()
		state.Clusters[meta.ID] = cluster
	}
	for clusterID, cluster := range state.Clusters {
		if cluster.ClusterName == "" {
			cluster.ClusterName = a.clusterRuntime.clusterNameForID(clusterID)
		}
		if selection, known := a.clusterRuntime.clusterSelectionForID(clusterID); known {
			cluster.Kubeconfig = selection.String()
		}
		state.Clusters[clusterID] = cluster
	}
}

func (a *WorkspaceCoordinator) ensureWorkspaceSelections(windowID string) {
	if a.isWorkspaceWindowFn == nil || !a.isWorkspaceWindowFn(windowID) {
		return
	}
	a.admitWorkspaceWindow(windowID)
}

// The registry already knows the role at admission. Only a renderer read
// needs to ask it whether this is an app window (ensureWorkspaceSelections).
func (a *WorkspaceCoordinator) admitWorkspaceWindow(windowID string) {
	if a == nil || windowID == "" {
		return
	}
	a.workspaceSelectionsMu.Lock()
	defer a.workspaceSelectionsMu.Unlock()
	if _, exists := a.workspaceSelections[windowID]; exists || a.panelSelections[windowID] != "" {
		return
	}
	if a.workspaceSelections == nil {
		a.setWorkspaceSelectionsLocked(windowID, a.GetSelectedKubeconfigs())
		return
	}
	// The process selection can still contain a last owner's retiring tab.
	// Inherit the same union the selection transaction is committing.
	a.setWorkspaceSelectionsLocked(windowID, a.aggregateWorkspaceSelectionsLocked())
}

// selectedKubeconfigsForWorkspaceLocked projects the process union for legacy
// callers and one peer's owned tabs for window-aware callers. The caller must
// hold workspaceSelectionsMu for reading.
func (a *WorkspaceCoordinator) selectedKubeconfigsForWorkspaceLocked(windowID string) []string {
	if windowID == "" {
		return a.GetSelectedKubeconfigs()
	}
	if selection := a.panelSelections[windowID]; selection != "" {
		return []string{selection}
	}
	return append([]string(nil), a.workspaceSelections[windowID]...)
}

func (a *WorkspaceCoordinator) setWorkspaceSelectionsLocked(windowID string, selections []string) {
	ids := workspaceClusterIDs(selections)
	a.PanelWorkspaceDirectory().SetWindowClusters(windowID, ids)
	a.recordWorkspaceSelectionsLocked(windowID, selections, ids)
}

func (a *WorkspaceCoordinator) recordWorkspaceSelectionsLocked(windowID string, selections, ids []string) {
	if a.workspaceSelections == nil {
		a.workspaceSelections = make(map[string][]string)
	}
	previous, exists := a.workspaceSelections[windowID]
	if exists && selectionSetsEqual(previous, selections) {
		return
	}
	a.workspaceSelections[windowID] = append([]string(nil), selections...)
	if exists {
		a.refresh.retainWindowDemand(windowID, ids)
	}
	a.clusterWorkspace.markClusterWorkspaceChanged()
}

// retainWorkspaceSelections removes selections that an external source (for
// example kubeconfig discovery) removed from the process selection.
func (a *WorkspaceCoordinator) retainWorkspaceSelections(remaining []string) {
	a.workspaceSelectionsMu.Lock()
	defer a.workspaceSelectionsMu.Unlock()
	allowed := make(map[string]struct{}, len(remaining))
	for _, selection := range remaining {
		allowed[selection] = struct{}{}
	}
	for reference, selection := range a.panelSelections {
		if _, keep := allowed[selection]; !keep {
			delete(a.panelSelections, reference)
		}
	}
	for windowID, selections := range a.workspaceSelections {
		kept := make([]string, 0, len(selections))
		for _, selection := range selections {
			if _, exists := allowed[selection]; exists {
				kept = append(kept, selection)
			}
		}
		a.setWorkspaceSelectionsLocked(windowID, kept)
	}
}

// replaceWorkspaceSelections projects a process-level selection restore into
// peers that registered before startup settings finished loading.
func (a *WorkspaceCoordinator) replaceWorkspaceSelections(selections []string) {
	a.workspaceSelectionsMu.Lock()
	defer a.workspaceSelectionsMu.Unlock()
	for windowID := range a.workspaceSelections {
		a.setWorkspaceSelectionsLocked(windowID, selections)
	}
}

// aggregateWorkspaceSelectionsLocked returns a deterministic union while
// preserving the current process order for tabs that remain owned. The caller
// must hold workspaceSelectionsMu.
func (a *WorkspaceCoordinator) aggregateWorkspaceSelectionsLocked() []string {
	wanted := make(map[string]struct{})
	for _, selection := range a.panelSelections {
		wanted[selection] = struct{}{}
	}
	for _, selections := range a.workspaceSelections {
		for _, selection := range selections {
			wanted[selection] = struct{}{}
		}
	}

	union := make([]string, 0, len(wanted))
	seen := make(map[string]struct{}, len(wanted))

	for _, selection := range a.GetSelectedKubeconfigs() {
		appendWorkspaceSelection(&union, wanted, seen, selection)
	}

	windowIDs := make([]string, 0, len(a.workspaceSelections))
	for windowID := range a.workspaceSelections {
		windowIDs = append(windowIDs, windowID)
	}
	sort.Strings(windowIDs)
	for _, windowID := range windowIDs {
		for _, selection := range a.workspaceSelections[windowID] {
			appendWorkspaceSelection(&union, wanted, seen, selection)
		}
	}
	return union
}

func (a *WorkspaceCoordinator) applyWorkspaceSelections(
	mutation *selectionMutation,
	windowID string,
	selections []string,
) error {
	intent, err := a.commitWorkspaceSelections(mutation, windowID, selections, 0)
	if err != nil || intent == nil {
		return err
	}
	return a.finishKubeconfigSelection(mutation, *intent)
}

func (a *WorkspaceCoordinator) commitWorkspaceSelections(
	mutation *selectionMutation,
	windowID string,
	selections []string, page int64,
) (*selectionChangeIntent, error) {
	var normalized []string
	if len(selections) > 0 {
		_, normalizedSelections, err := a.normalizeSelectionSet(selections)
		if err != nil {
			return nil, err
		}
		normalized = normalizedSelections
	}
	a.workspaceSelectionsMu.Lock()
	if page != 0 {
		ids := workspaceClusterIDs(normalized)
		if err := a.PanelWorkspaceDirectory().SelectOnPage(a.CtxOrBackground(), windowID, page, ids); err != nil {
			a.workspaceSelectionsMu.Unlock()
			return nil, err
		}
		a.recordWorkspaceSelectionsLocked(windowID, normalized, ids)
	} else {
		a.setWorkspaceSelectionsLocked(windowID, normalized)
	}
	union := a.aggregateWorkspaceSelectionsLocked()
	a.workspaceSelectionsMu.Unlock()
	if selectionSetsEqual(union, a.GetSelectedKubeconfigs()) {
		return nil, nil
	}
	intent := a.ownedSelectionIntent(mutation, union)
	a.commitKubeconfigSelection(mutation, intent)
	return intent, nil
}

// ReleaseWorkspaceWindow relinquishes both foreground demand and every cluster
// tab owned by a closed peer. Shared cluster runtime state survives while any
// other peer still owns the same selection.
func (a *WorkspaceCoordinator) ReleaseWorkspaceWindow(windowID string) {
	windowID = strings.TrimSpace(windowID)
	if a == nil || windowID == "" {
		return
	}
	// The registry has already retired the page. Drain admitted reports and
	// drop foreground demand before joining the slower membership queue.
	a.workspaceSelectionsMu.Lock()
	a.refresh.releaseWorkspaceWindowForeground(windowID)
	a.workspaceSelectionsMu.Unlock()
	if err := a.runOrderedSelectionMutation("release-workspace-window", func(mutation *selectionMutation) error {
		a.workspaceSelectionsMu.Lock()
		if _, tracked := a.workspaceSelections[windowID]; !tracked {
			a.workspaceSelectionsMu.Unlock()
			return nil
		}
		delete(a.workspaceSelections, windowID)
		mutation.preserveRestartSelection = len(a.workspaceSelections) == 0
		a.PanelWorkspaceDirectory().CloseWorkspaceWindow(windowID)
		a.clusterWorkspace.markClusterWorkspaceChanged()
		union := a.aggregateWorkspaceSelectionsLocked()
		a.workspaceSelectionsMu.Unlock()
		if selectionSetsEqual(union, a.GetSelectedKubeconfigs()) {
			return nil
		}
		return a.setSelectedKubeconfigs(mutation, union)
	}); err != nil && a.logger != nil {
		a.logger.Warn(
			fmt.Sprintf("Failed to release cluster tabs for workspace window %s: %v", windowID, err),
			"KubeconfigManager",
		)
	}
}

// ApplyClusterWorkspace serializes commands that mutate cluster selections and
// applies visibility-only commands independently. Foreground intent must remain
// writable while a selected cluster is still connecting.
func (a *WorkspaceCoordinator) ApplyClusterWorkspace(command ClusterWorkspaceCommand) ClusterWorkspaceResult {
	windowID := strings.TrimSpace(command.WindowID)
	if command.Page != 0 && !a.PanelWorkspaceDirectory().IsWorkspacePage(windowID, command.Page) {
		return clusterWorkspaceResult(a.captureClusterWorkspaceState(windowID), panelwindow.ErrStaleWorkspaceEdit)
	}
	if !command.UpdateSelectedKubeconfigs {
		if windowID != "" {
			a.ensureWorkspaceSelections(windowID)
		}
		a.updateClusterWorkspaceVisibility(windowID, command)
		return clusterWorkspaceResult(a.captureClusterWorkspaceState(windowID), nil)
	}
	if windowID == "" {
		err := errorstatus.BadRequest(fmt.Errorf("cluster selection requires a window ID"))
		return clusterWorkspaceResult(a.GetClusterWorkspaceState(), err)
	}
	// Reject the whole command before it can interrupt another connection.
	// Only restoring legacy settings may resolve a path without a context.
	for _, selection := range command.SelectedKubeconfigs {
		if _, name, _ := splitSelectionParts(selection); name == "" {
			err := errorstatus.BadRequest(fmt.Errorf("kubeconfig selection missing context"))
			return clusterWorkspaceResult(a.captureClusterWorkspaceState(windowID), err)
		}
	}
	return a.acceptWorkspaceSelection(windowID, command)
}

func (a *WorkspaceCoordinator) updateClusterWorkspaceVisibility(windowID string, command ClusterWorkspaceCommand) {
	clusterID := strings.TrimSpace(command.VisibleClusterID)
	if a.recordWorkspaceVisibility(windowID, clusterID, command) {
		a.refresh.reconcileClusterVisibility(clusterID)
	}
}

// A delayed report may arrive after Settings prunes a window or a tab moves.
// Check the tab owner and record demand together. Never wait for clients or
// reconcile the governor under the membership lock.
func (a *WorkspaceCoordinator) recordWorkspaceVisibility(windowID, clusterID string, command ClusterWorkspaceCommand) bool {
	if windowID == "" {
		a.kubeconfigsMu.RLock()
		defer a.kubeconfigsMu.RUnlock()
		if clusterID == "" || !slices.Contains(workspaceClusterIDs(a.selectedKubeconfigs), clusterID) {
			return false
		}
		a.refresh.recordClusterVisibility("", clusterID, nil)
		return true
	}
	a.workspaceSelectionsMu.RLock()
	defer a.workspaceSelectionsMu.RUnlock()
	if command.Page != 0 && !a.PanelWorkspaceDirectory().IsWorkspacePage(windowID, command.Page) {
		return false
	}
	if _, owned := a.workspaceSelections[windowID]; !owned && a.panelSelections[windowID] == "" {
		return false
	}
	members := workspaceClusterIDs(a.selectedKubeconfigsForWorkspaceLocked(windowID))
	if clusterID != "" && !slices.Contains(members, clusterID) {
		return false
	}
	compared := slices.DeleteFunc(slices.Clone(command.ComparedClusterIDs), func(id string) bool {
		return !slices.Contains(members, id)
	})
	a.refresh.recordClusterVisibility(windowID, clusterID, compared)
	return true
}

func appendWorkspaceSelection(union *[]string, wanted, seen map[string]struct{}, selection string) {
	if _, keep := wanted[selection]; !keep {
		return
	}
	if _, exists := seen[selection]; exists {
		return
	}
	seen[selection] = struct{}{}
	*union = append(*union, selection)
}

// HoldRestartSelection stops selection changes from being written as what the
// next launch opens. A workspace switch claims clusters it may still give up
// and releases the previous windows one at a time; none of those states is one
// to restart into. PersistRestartSelection ends the hold.
func (a *WorkspaceCoordinator) HoldRestartSelection() {
	if a != nil {
		a.restartSelectionHeld.Store(true)
	}
}

// WriteRestartSelectionOf saves the clusters owned by the presented windows
// while the restart selection is still held. The user can quit before the
// previous windows' clusters have been released.
func (a *WorkspaceCoordinator) WriteRestartSelectionOf(windows ...string) {
	if a == nil {
		return
	}
	var selections []string
	a.workspaceSelectionsMu.RLock()
	for _, window := range windows {
		selections = append(selections, a.selectedKubeconfigsForWorkspaceLocked(window)...)
	}
	a.workspaceSelectionsMu.RUnlock()
	if err := a.preferences.SaveSelectedKubeconfigs(normalizeKubeconfigSelections(selections)); err != nil && a.logger != nil {
		a.logger.Warn(fmt.Sprintf("Failed to save kubeconfig selection: %v", err), "KubeconfigManager")
	}
}

// PersistRestartSelection ends the hold a workspace switch placed and writes
// the clusters the next launch opens. Windows that show no cluster are a
// selection too, and an empty one is written for them. Only with nothing open
// at all is what the last window showed kept (see ReleaseWorkspaceWindow).
func (a *WorkspaceCoordinator) PersistRestartSelection() {
	if a == nil {
		return
	}
	err := a.runOrderedSelectionMutation("persist-restart-selection", func(*selectionMutation) error {
		a.restartSelectionHeld.Store(false)
		a.workspaceSelectionsMu.RLock()
		nothingOpen := len(a.workspaceSelections) == 0 && len(a.panelSelections) == 0
		a.workspaceSelectionsMu.RUnlock()
		if nothingOpen {
			return nil
		}
		return a.preferences.SaveSelectedKubeconfigs(a.GetSelectedKubeconfigs())
	})
	if err != nil && a.logger != nil {
		a.logger.Warn(fmt.Sprintf("Failed to save kubeconfig selection: %v", err), "KubeconfigManager")
	}
}

// SeedNamedWorkspaceWindow admits the saved cluster tabs before renderer hydration.
// Sharing selections that other views still own does not change the process
// union. A selection without an owner may be mid-retirement, so it is admitted
// through the ordered mutation instead (see retainOwnedPanelCluster). A switch
// holds the restart selection meanwhile (HoldRestartSelection).
func (a *WorkspaceCoordinator) SeedNamedWorkspaceWindow(window string, selections []string, visible string) error {
	command := ClusterWorkspaceCommand{WindowID: window, SelectedKubeconfigs: selections, UpdateSelectedKubeconfigs: true, VisibleClusterID: visible}
	a.workspaceSelectionsMu.Lock()
	alreadySelected := !slices.ContainsFunc(selections, func(selection string) bool {
		return !a.selectionHasOwnerLocked(selection, "")
	})
	if alreadySelected {
		a.setWorkspaceSelectionsLocked(window, selections)
	}
	a.workspaceSelectionsMu.Unlock()
	if alreadySelected {
		a.updateClusterWorkspaceVisibility(window, command)
		return nil
	}
	result := a.acceptWorkspaceSelection(window, command)
	if result.Error != nil {
		return fmt.Errorf("seed workspace selection: %v", result.Error)
	}
	return nil
}
