package backend

import (
	"context"
	"errors"
	"fmt"

	"github.com/luxury-yacht/app/backend/internal/logsources"
)

func (a *WorkspaceCoordinator) initializeSelectedClustersAtStartup() (int, context.Context, error) {
	snapshot, settingsErr := a.preferences.EnsureLoadedForStartup()
	if settingsErr != nil {
		return 0, nil, settingsErr
	}
	if snapshot.Provenance == PreferencesStartupDefault {
		a.logger.Info("Initialized app settings with defaults", logsources.App)
	} else {
		a.logger.Debug("Application settings loaded successfully", logsources.App)
	}

	selectedCount := 0
	var connectionCtx context.Context
	err := a.runSelectionMutation("startup-initialize-selected-clusters", func(mutation *selectionMutation) error {
		a.restoreKubeconfigSelection()
		selectedCount = len(a.GetSelectedKubeconfigs())
		connectionCtx = mutation.context()
		return nil
	})
	return selectedCount, connectionCtx, err
}

func (a *WorkspaceCoordinator) connectSelectedClustersAtStartup(ctx context.Context) error {
	if ctx == nil {
		ctx = a.CtxOrBackground()
	}
	// Startup connects outside the queue, before any work in it, so a command can cancel
	// it at any time. The queue then continues. Finished startup leaves connectionDue
	// alone: work in the queue may have set it.
	defer func() {
		if errors.Is(ctx.Err(), context.Canceled) {
			a.continueConnections(0)
		}
	}()
	if err := ctx.Err(); err != nil {
		return err
	}
	selectedCount := len(a.GetSelectedKubeconfigs())
	if selectedCount == 0 {
		return nil
	}
	a.logger.Info(fmt.Sprintf("Connecting to %d selected cluster(s)", selectedCount), logsources.App)
	if a.kubeClientInitializer != nil {
		return a.kubeClientInitializer(ctx)
	}
	attempts, err := a.startStartupConnections(ctx)
	if err != nil {
		return err
	}
	// The connections run outside the selection lock and can be cancelled there.
	select {
	case <-attempts.ended():
	case <-ctx.Done():
	}
	a.selectionMutationMu.Lock()
	defer a.selectionMutationMu.Unlock()
	return a.finishConnections(ctx, attempts, nil)
}

// startStartupConnections reads the tabs in the selection lock. A command that opens
// or closes one then runs before this, and has cancelled it, or after it.
func (a *WorkspaceCoordinator) startStartupConnections(ctx context.Context) (*clusterAttempts, error) {
	a.selectionMutationMu.Lock()
	defer a.selectionMutationMu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	selections := a.openSelections()
	if len(selections) == 0 {
		return nil, fmt.Errorf("no kubeconfig selections available")
	}
	return a.startConnections(ctx, selections, a.newClusterConnection())
}

func (a *WorkspaceCoordinator) restoreKubeconfigSelection() {
	savedSelections := a.preferences.SelectedKubeconfigs()

	var normalized []string
	if len(savedSelections) > 0 {
		normalized = make([]string, 0, len(savedSelections))
	}
	for _, selection := range savedSelections {
		parsed, err := a.clusterRuntime.resolveKubeconfigSelection(selection)
		if err != nil {
			continue
		}
		normalized = append(normalized, parsed.String())
	}

	a.kubeconfigsMu.Lock()
	a.setSelectedKubeconfigsLocked(normalized)
	a.kubeconfigsMu.Unlock()
	a.replaceWorkspaceSelections(normalized)

	if len(normalized) > 0 {
		a.preferences.SetSelectedKubeconfigsSnapshot(normalized)
	}
}
