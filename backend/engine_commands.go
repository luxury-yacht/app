package backend

import (
	"context"
	"errors"

	"github.com/luxury-yacht/app/backend/internal/errorstatus"
	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/streammux"
	"github.com/luxury-yacht/app/backend/resourcemodel"
	"github.com/luxury-yacht/app/internal/panelwindow"
)

// GetKubeconfigs returns only contexts discovered at the host's search paths.
func (e *HeadlessEngine) GetKubeconfigs() (KubeconfigDiscoveryResult, error) {
	if err := e.core.ClusterRuntime.context().Err(); err != nil {
		return KubeconfigDiscoveryResult{}, err
	}
	return e.core.ClusterRuntime.GetKubeconfigs()
}

func (e *HeadlessEngine) ApplyClusterWorkspace(command ClusterWorkspaceCommand) ClusterWorkspaceResult {
	if err := e.core.ClusterRuntime.context().Err(); err != nil {
		return clusterWorkspaceResult(e.GetClusterWorkspaceState(), err)
	}
	result := e.core.Workspace.ApplyClusterWorkspace(command)
	if err := e.core.ClusterRuntime.context().Err(); err != nil {
		return clusterWorkspaceResult(result.State, err)
	}
	return result
}

func (e *HeadlessEngine) GetClusterWorkspaceState() ClusterWorkspaceState {
	return e.core.Workspace.GetClusterWorkspaceState()
}

func (e *HeadlessEngine) GetClusterWorkspaceStateForWindow(id string) ClusterWorkspaceState {
	return e.core.Workspace.GetClusterWorkspaceStateForWindow(id)
}

func (e *HeadlessEngine) WorkspaceDirectory() *panelwindow.WorkspaceDirectory {
	return e.core.Workspace.PanelWorkspaceDirectory()
}

func (e *HeadlessEngine) GetKubernetesAPIClientDiagnostics() ([]KubernetesAPIClientDiagnostics, error) {
	return e.core.ClusterRuntime.GetKubernetesAPIClientDiagnostics()
}

func (e *HeadlessEngine) GetPodContainers(target resourcemodel.ResourceRef) ([]PodContainer, error) {
	return e.core.Resources.GetPodContainers(target)
}

func (e *HeadlessEngine) ReadSnapshot(ctx context.Context, name string, scope refresh.Scope) (*refresh.Snapshot, error) {
	return e.core.Refresh.ReadSnapshot(ctx, name, scope)
}

// ServeQueryStream runs the same query protocol as a desktop renderer on a
// host-supplied stream. The caller owns the connection until admission. An
// admitted session closes it on cancellation, shutdown or disconnect.
func (e *HeadlessEngine) ServeQueryStream(ctx context.Context, conn streammux.Conn) error {
	return e.core.Refresh.serveQueryStream(ctx, conn)
}

func (c *RefreshCoordinator) serveQueryStream(ctx context.Context, conn streammux.Conn) error {
	aggregates := c.refreshAggregates.Load()
	if aggregates == nil || aggregates.resources == nil {
		return errorstatus.RefreshUnavailable(errors.New(refreshSubsystemUnavailableMessage))
	}
	aggregates.resources.Handle(ctx, conn)
	return nil
}
