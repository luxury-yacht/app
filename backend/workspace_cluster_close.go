package backend

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/luxury-yacht/app/backend/internal/logsources"
	"github.com/luxury-yacht/app/internal/panelwindow"
)

// CloseClusterView acknowledges committed membership before runtime cleanup.
// The registry has already checked panel guards. Cleanup retains the selection
// mutation lease so reopen and shutdown cannot race the retiring runtime.
func (a *WorkspaceCoordinator) CloseClusterView(ctx context.Context, request panelwindow.ClusterViewClose) error {
	windowID, clusterID := request.WindowName, request.ClusterID
	if ctx.Err() != nil || !a.PanelWorkspaceDirectory().IsWorkspacePage(windowID, request.Page) {
		return panelwindow.ErrStaleWorkspaceEdit
	}
	current := a.captureClusterWorkspaceState(windowID).SelectedKubeconfigs
	remaining := slices.DeleteFunc(slices.Clone(current), func(selection string) bool {
		return a.clusterIDForSelection(selection) == clusterID
	})
	policy := selectionOrdered
	if len(remaining) != len(current) {
		policy = a.workspaceSelectionPolicy(windowID, remaining)
	}
	// Closing removes the runtime that names the cluster.
	label, name := a.clusterRuntime.clusterLabelForID(clusterID), a.clusterRuntime.clusterNameForID(clusterID)
	accepted := make(chan error, 1)
	go func() {
		committed := false
		err := a.runSelectionMutationWithQueuePolicy("close-cluster-view", policy, func(mutation *selectionMutation) error {
			intent, err := a.commitClusterViewClose(ctx, mutation, request)
			if err != nil {
				return err
			}
			committed = true
			accepted <- nil
			if intent == nil {
				return nil
			}
			return a.finishKubeconfigSelection(mutation, *intent)
		})
		if !committed {
			accepted <- err
		} else if err != nil {
			a.logger.Warn(fmt.Sprintf("Cluster close cleanup failed for %s: %v", label, err), logsources.KubeconfigManager, clusterID, name)
		}
	}()
	return <-accepted
}

func (a *WorkspaceCoordinator) commitClusterViewClose(ctx context.Context, mutation *selectionMutation, request panelwindow.ClusterViewClose) (*selectionChangeIntent, error) {
	intent, err := a.removeClusterView(ctx, mutation, request)
	if err != nil || intent == nil {
		return intent, err
	}
	a.commitKubeconfigSelection(mutation, intent)
	return intent, nil
}

func (a *WorkspaceCoordinator) removeClusterView(ctx context.Context, mutation *selectionMutation, request panelwindow.ClusterViewClose) (*selectionChangeIntent, error) {
	windowID, clusterID := request.WindowName, request.ClusterID
	selection := a.selectionForOpenCluster(clusterID)
	a.workspaceSelectionsMu.Lock()
	defer a.workspaceSelectionsMu.Unlock()
	current := a.workspaceSelections[windowID]
	if selection == "" || !slices.Contains(current, selection) {
		return nil, fmt.Errorf("cluster close source no longer displays the cluster")
	}
	remaining := slices.DeleteFunc(slices.Clone(current), func(value string) bool { return value == selection })
	// A peer may have opened this cluster while the close waited. Consent
	// for one view does not authorize tearing down another view's panels.
	if a.otherWindowOwnsSelectionLocked(windowID, selection) != request.Shared {
		return nil, panelwindow.ErrStaleWorkspaceEdit
	}
	ids := workspaceClusterIDs(remaining)
	if err := a.PanelWorkspaceDirectory().SelectOnPage(ctx, windowID, request.Page, ids); err != nil {
		return nil, err
	}
	a.recordWorkspaceSelectionsLocked(windowID, remaining, ids)
	if !request.Shared {
		// The final view's guards approved its whole panel workspace. Retire
		// those references with the tab, before New Window can inherit them
		// or native panel destruction can become the last owner of cleanup.
		maps.DeleteFunc(a.panelSelections, func(_ string, owned string) bool { return owned == selection })
	}
	union := a.aggregateWorkspaceSelectionsLocked()
	var intent *selectionChangeIntent
	if !selectionSetsEqual(union, a.GetSelectedKubeconfigs()) {
		intent = a.ownedSelectionIntent(mutation, union)
	}
	return intent, nil
}

func (a *WorkspaceCoordinator) otherWindowOwnsSelectionLocked(windowID, selection string) bool {
	for peer, selections := range a.workspaceSelections {
		if peer != windowID && slices.Contains(selections, selection) {
			return true
		}
	}
	return false
}
