package backend

import "fmt"

// acceptWorkspaceSelection admits a tab before its connection work. The renderer can then issue a
// close while preflight is still running; runtime publication and teardown keep
// the existing serialized mutation lease and shutdown drain.
func (a *WorkspaceCoordinator) acceptWorkspaceSelection(windowID string, command ClusterWorkspaceCommand) ClusterWorkspaceResult {
	policy := a.workspaceSelectionPolicy(windowID, command.SelectedKubeconfigs)
	accepted := make(chan ClusterWorkspaceResult, 1)
	go func() {
		committed := false
		err := a.runSelectionMutationWithQueuePolicy("apply-cluster-workspace", policy, func(mutation *selectionMutation) error {
			intent, err := a.commitWorkspaceSelections(mutation, windowID, command.SelectedKubeconfigs, command.Page)
			if err != nil {
				return err
			}
			a.updateClusterWorkspaceVisibility(windowID, command)
			committed = true
			accepted <- clusterWorkspaceResult(a.captureClusterWorkspaceState(windowID), nil)
			if intent == nil {
				return nil
			}
			return a.finishKubeconfigSelection(mutation, *intent)
		})
		if !committed {
			accepted <- clusterWorkspaceResult(a.captureClusterWorkspaceState(windowID), err)
		} else if err != nil {
			a.logger.Warn(fmt.Sprintf("Cluster selection connection failed: %v", err), "KubeconfigManager")
		}
	}()
	return <-accepted
}

// Ownership-only edits must preserve another view's in-flight authentication.
// Only a different process-wide selection can preempt connection work.
func (a *WorkspaceCoordinator) workspaceSelectionPolicy(windowID string, selections []string) selectionQueuePolicy {
	_, normalized, err := a.normalizeSelectionSet(selections)
	if err != nil {
		return selectionOrdered
	}
	a.workspaceSelectionsMu.RLock()
	wanted := make(map[string]struct{})
	for peer, owned := range a.workspaceSelections {
		if peer != windowID {
			for _, selection := range owned {
				wanted[selection] = struct{}{}
			}
		}
	}
	for _, selection := range a.panelSelections {
		wanted[selection] = struct{}{}
	}
	for _, selection := range normalized {
		wanted[selection] = struct{}{}
	}
	current := a.GetSelectedKubeconfigs()
	a.workspaceSelectionsMu.RUnlock()
	if workspaceSelectionMatches(wanted, current) {
		return selectionOrdered
	}
	return selectionTabChange
}

func workspaceSelectionMatches(wanted map[string]struct{}, current []string) bool {
	if len(wanted) != len(current) {
		return false
	}
	for _, selection := range current {
		if _, exists := wanted[selection]; !exists {
			return false
		}
	}
	return true
}
