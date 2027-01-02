package appwindow

import (
	"testing"

	"github.com/luxury-yacht/app/internal/panelwindow"
	"github.com/stretchr/testify/require"
)

func TestWorkspaceViewsSurviveRendererLossAndRejectStaleWrites(t *testing.T) {
	lifecycle := newLifecycle()
	owner := lifecycle.Add()
	peer := lifecycle.Add()
	backend := &recordingLifecycleBackend{windowClusters: map[string][]string{owner: {"dev"}, peer: {"prod"}}}
	registry := &Registry{lifecycle: lifecycle, panels: newPanelIndex(), backend: backend, workspace: panelwindow.NewWorkspaceDirectory()}
	registry.workspace.SetWindowClusters(owner, backend.windowClusters[owner])
	require.NoError(t, registry.WithdrawRendererReady(owner, 1))
	view := panelwindow.WorkspaceViews{
		SchemaVersion: 1, Revision: 4, Workspace: "cluster", ActiveGlobalView: "fleet",
		Clusters: []panelwindow.ClusterView{{ClusterID: "dev", Namespace: "blue"}},
	}
	require.NoError(t, applyViewEdit(registry, owner, 1, view))
	view.Clusters[0].Namespace = "red"
	view.Revision = 3
	require.ErrorIs(t, applyViewEdit(registry, owner, 1, view), panelwindow.ErrStaleWorkspaceEdit)
	registry.rendererLost(owner)
	require.NoError(t, registry.WithdrawRendererReady(owner, 2))
	view.Revision = 5
	require.ErrorIs(t, applyViewEdit(registry, owner, 1, view), panelwindow.ErrStaleWorkspaceEdit)
	description, err := registry.WindowDescriptor(owner)
	require.NoError(t, err)
	require.NotNil(t, description.Workspace.State.Views)
	require.Equal(t, "blue", description.Workspace.State.Views.Clusters[0].Namespace)
	description.Workspace.State.Views.Clusters[0].Namespace = "yellow"
	peerWindow, err := registry.WindowDescriptor(peer)
	require.NoError(t, err)
	require.Nil(t, peerWindow.Workspace.State.Views)
	view.Clusters[0].ClusterID = "prod"
	require.Error(t, applyViewEdit(registry, owner, 2, view))
	description, err = registry.WindowDescriptor(owner)
	require.NoError(t, err)
	require.Equal(t, "blue", description.Workspace.State.Views.Clusters[0].Namespace)
	view.Clusters[0].ClusterID = "dev"
	require.NoError(t, applyViewEdit(registry, owner, 2, view))
	description, err = registry.WindowDescriptor(owner)
	require.NoError(t, err)
	require.Equal(t, "red", description.Workspace.State.Views.Clusters[0].Namespace)
	registry.forgetWorkspaceReady(owner)
	description, err = registry.WindowDescriptor(owner)
	require.NoError(t, err)
	require.Nil(t, description.Workspace.State.Views)
}

func TestWorkspaceViewsExcludeTransferredTabsFromReload(t *testing.T) {
	lifecycle := newLifecycle()
	owner := lifecycle.Add()
	backend := &recordingLifecycleBackend{windowClusters: map[string][]string{owner: {"dev", "test"}}}
	registry := &Registry{lifecycle: lifecycle, panels: newPanelIndex(), backend: backend, workspace: panelwindow.NewWorkspaceDirectory()}
	registry.workspace.SetWindowClusters(owner, backend.windowClusters[owner])
	require.NoError(t, registry.WithdrawRendererReady(owner, 1))
	view := panelwindow.WorkspaceViews{
		SchemaVersion: 1, Revision: 1, Workspace: "global", ActiveGlobalView: "fleet", ActiveClusterID: "prod",
		Clusters: []panelwindow.ClusterView{{ClusterID: "dev"}, {ClusterID: "test"}},
	}
	require.Error(t, applyViewEdit(registry, owner, 1, view))
	view.ActiveClusterID = "dev"
	require.NoError(t, applyViewEdit(registry, owner, 1, view))
	backend.windowClusters[owner] = []string{"test"}
	registry.workspace.SetWindowClusters(owner, backend.windowClusters[owner])
	recovered, err := registry.WindowDescriptor(owner)
	require.NoError(t, err)
	require.Empty(t, recovered.Workspace.State.Views.ActiveClusterID)
	require.Equal(t, "cluster", recovered.Workspace.State.Views.Workspace)
	require.Equal(t, view.Clusters[1:], recovered.Workspace.State.Views.Clusters)
}

func applyViewEdit(r *Registry, name string, page int64, views panelwindow.WorkspaceViews) error {
	_, err := r.ApplyWorkspaceCommand(name, panelwindow.WorkspaceEdit{Page: page, Sequence: views.Revision, Views: &views})
	return err
}

func publishDockedForTest(r *Registry, name string, groups []panelwindow.WorkspaceGroup) error {
	r.workspace.SetWindowClusters(name, r.backend.WindowClusterIDs(name))
	r.workspace.BeginWorkspacePage(name, 1)
	state := r.workspace.WorkspaceWindow(name)
	_, err := r.ApplyWorkspaceCommand(name, panelwindow.WorkspaceEdit{Page: 1, Sequence: int64(state.Revision) + 1, Docked: &groups})
	return err
}

func TestOnlyNamedWorkspaceRestoreCanReplaceSharedTableDefaults(t *testing.T) {
	lifecycle := newLifecycle()
	name, peer := lifecycle.Add(), lifecycle.Add()
	registry := &Registry{lifecycle: lifecycle, workspace: panelwindow.NewWorkspaceDirectory()}
	restore := &namedWorkspaceRestore{}
	restore.addTarget(namedWorkspaceTarget{name: name})
	registry.activeRestore.Store(restore)
	opened, err := registry.WindowDescriptor(name)
	require.NoError(t, err)
	require.True(t, opened.Workspace.NamedRestore)
	other, err := registry.WindowDescriptor(peer)
	require.NoError(t, err)
	require.False(t, other.Workspace.NamedRestore)
	registry.activeRestore.Store(nil)
	reloaded, err := registry.WindowDescriptor(name)
	require.NoError(t, err)
	require.False(t, reloaded.Workspace.NamedRestore)
}
