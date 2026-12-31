package backend

import (
	"github.com/luxury-yacht/app/internal/panelwindow"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestClusterViewTransferKeepsRuntimeSelectionAndMovesOnlySourceView(t *testing.T) {
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)
	coordinator := app.Workspace
	selection, clusterID := "/tmp/config:prod", clusterIDOf("/tmp/config:prod")
	coordinator.kubeconfigsMu.Lock()
	coordinator.setSelectedKubeconfigsLocked([]string{selection})
	coordinator.kubeconfigsMu.Unlock()
	coordinator.GetClusterWorkspaceStateForWindow("app-a")
	coordinator.GetClusterWorkspaceStateForWindow("app-c")
	tab := panelwindow.TabSnapshot{Kind: panelwindow.TabKindObject, PanelID: "pod", ActiveView: "yaml", ObjectRef: panelwindow.ObjectReference{ClusterID: clusterID, Version: "v1", Kind: "Pod", Namespace: "default", Name: "pod"}}
	_, _, err := coordinator.PanelWorkspaceDirectory().Open(tab, panelwindow.PanelLocation{Kind: panelwindow.PanelLocationDocked, WindowName: "app-a", GroupID: "right", Active: true})
	require.NoError(t, err)
	alreadyOpen, err := coordinator.StageClusterViewTransfer("app-a", "app-b", clusterID)
	require.NoError(t, err)
	require.False(t, alreadyOpen)
	require.Equal(t, []string{selection}, coordinator.GetSelectedKubeconfigs())
	require.Equal(t, []string{clusterID}, coordinator.WindowClusterIDs("app-a"))
	require.Equal(t, []string{clusterID}, coordinator.WindowClusterIDs("app-b"))
	require.Error(t, coordinator.CommitClusterViewTransfer("app-a", "app-b", clusterID, "never-begun"))
	require.Equal(t, []string{clusterID}, coordinator.WindowClusterIDs("app-a"))
	_, err = coordinator.PanelWorkspaceDirectory().BeginViewTransfer("view-1", "app-a", "app-b", clusterID, alreadyOpen)
	require.NoError(t, err)
	require.NoError(t, coordinator.CommitClusterViewTransfer("app-a", "app-b", clusterID, "view-1"))
	require.Empty(t, coordinator.WindowClusterIDs("app-a"))
	require.Equal(t, []string{clusterID}, coordinator.WindowClusterIDs("app-b"))
	require.Equal(t, []string{clusterID}, coordinator.WindowClusterIDs("app-c"))
	require.Equal(t, []string{selection}, coordinator.GetSelectedKubeconfigs())
	require.Equal(t, "app-b", coordinator.PanelWorkspaceDirectory().Snapshot(clusterID).Panels[0].Location.WindowName)
}

func TestCancellingStagedClusterViewPreservesSourceAndExistingDestination(t *testing.T) {
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)
	coordinator := app.Workspace
	coordinator.kubeconfigsMu.Lock()
	coordinator.setSelectedKubeconfigsLocked([]string{"/tmp/config:prod"})
	coordinator.kubeconfigsMu.Unlock()
	coordinator.GetClusterWorkspaceStateForWindow("app-a")
	alreadyOpen, err := coordinator.StageClusterViewTransfer("app-a", "app-b", clusterIDOf("/tmp/config:prod"))
	require.NoError(t, err)
	require.False(t, alreadyOpen)
	require.NoError(t, coordinator.CancelClusterViewTransfer("app-b", clusterIDOf("/tmp/config:prod")))
	require.Empty(t, coordinator.WindowClusterIDs("app-b"))
	require.Equal(t, []string{clusterIDOf("/tmp/config:prod")}, coordinator.WindowClusterIDs("app-a"))
	alreadyOpen, err = coordinator.StageClusterViewTransfer("app-a", "app-a", clusterIDOf("/tmp/config:prod"))
	require.Error(t, err)
	require.False(t, alreadyOpen)
}

func TestPanelOnlyClusterCanSeedAnAppViewWithoutOtherClusters(t *testing.T) {
	setTestConfigEnv(t)
	coordinator := newWorkspaceCoordinatorTestFixture(t).Workspace
	coordinator.kubeconfigsMu.Lock()
	coordinator.setSelectedKubeconfigsLocked([]string{"/tmp/config:prod", "/tmp/config:stage"})
	coordinator.kubeconfigsMu.Unlock()
	require.NoError(t, coordinator.RetainPanelCluster("panel-1", clusterIDOf("/tmp/config:prod")))
	alreadyOpen, err := coordinator.StageClusterViewTransfer("panel-1", "app-new", clusterIDOf("/tmp/config:prod"))
	require.NoError(t, err)
	require.False(t, alreadyOpen)
	require.Equal(t, []string{clusterIDOf("/tmp/config:prod")}, coordinator.WindowClusterIDs("app-new"))
	require.Error(t, coordinator.CommitClusterViewTransfer("panel-1", "app-new", clusterIDOf("/tmp/config:prod"), "never-begun"))
}

func TestRendererReloadFencesOldMembershipAndVisibilityBeforeAClusterCanDisconnect(t *testing.T) {
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)
	coordinator := app.Workspace
	selection := "/tmp/config:prod"
	window := "app-a"
	coordinator.kubeconfigsMu.Lock()
	coordinator.setSelectedKubeconfigsLocked([]string{selection})
	coordinator.kubeconfigsMu.Unlock()
	coordinator.GetClusterWorkspaceStateForWindow(window)
	directory := coordinator.PanelWorkspaceDirectory()
	directory.BeginWorkspacePage(window, 1)
	current := ClusterWorkspaceCommand{WindowID: window, Page: 1, VisibleClusterID: clusterIDOf(selection)}
	require.Nil(t, coordinator.ApplyClusterWorkspace(current).Error)
	directory.BeginWorkspacePage(window, 2)
	stale := ClusterWorkspaceCommand{WindowID: window, Page: 1, UpdateSelectedKubeconfigs: true}
	require.NotNil(t, coordinator.ApplyClusterWorkspace(stale).Error)
	stale.UpdateSelectedKubeconfigs = false
	require.NotNil(t, coordinator.ApplyClusterWorkspace(stale).Error)
	state := coordinator.GetClusterWorkspaceStateForWindow(window)
	require.Equal(t, []string{selection}, state.SelectedKubeconfigs)
	require.Equal(t, clusterIDOf(selection), state.VisibleClusterID)
	stale.Page = 2
	require.Nil(t, coordinator.ApplyClusterWorkspace(stale).Error)
	require.Empty(t, coordinator.GetClusterWorkspaceStateForWindow(window).VisibleClusterID)
}
