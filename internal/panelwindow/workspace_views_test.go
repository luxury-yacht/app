package panelwindow

import (
	"github.com/stretchr/testify/require"
	"testing"
)

func TestRecoveryReadsOneWorkspaceRevisionAndFencesOldRenderers(t *testing.T) {
	d := NewWorkspaceDirectory()
	d.SetWindowClusters("first", []string{"east", "west"})
	d.BeginWorkspacePage("first", 1)
	tab := workspaceTab("west", "api")
	_, _, err := d.Open(tab, PanelLocation{Kind: PanelLocationDocked, WindowName: "first", GroupID: "right"})
	require.NoError(t, err)
	groups := []WorkspaceGroup{{ClusterID: "west", GroupID: "bottom", Tabs: []TabSnapshot{tab}, ActivePanelID: tab.PanelID}}
	edit := WorkspaceEdit{Page: 1, Sequence: 1, Views: &WorkspaceViews{
		SchemaVersion: 1, Revision: 4, Workspace: "global", ActiveClusterID: "west", ActiveGlobalView: "fleet",
		Clusters: []ClusterView{{ClusterID: "west", Namespace: "blue"}},
	}, Docked: &groups, Order: []string{"west", "east"}, Tables: []WorkspaceTables{{ClusterID: "west", Entries: "{}"}}}
	revision, err := d.ApplyWorkspaceCommand("first", edit)
	require.NoError(t, err)
	d.BeginWorkspacePage("first", 2)
	edit.Sequence++
	edit.Views.Clusters[0].Namespace = "stale"
	groups[0].GroupID = "right"
	_, err = d.ApplyWorkspaceCommand("first", edit)
	require.ErrorIs(t, err, ErrStaleWorkspaceEdit)
	got := d.WorkspaceWindow("first")
	require.Equal(t, revision, got.Revision)
	require.Equal(t, "bottom", got.Panels[0].Location.GroupID)
	require.Equal(t, []string{"west", "east"}, got.ClusterIDs)
	require.Equal(t, "blue", got.Views.Clusters[0].Namespace)
	require.Equal(t, edit.Tables, got.Tables)
	edit.Page = 2
	edit.Tables[0].ClusterID = "south"
	_, err = d.ApplyWorkspaceCommand("first", edit)
	require.Error(t, err)
	require.Equal(t, got, d.WorkspaceWindow("first"), "A foreign table must reject the entire edit, including valid panel and navigation changes")
	d.SetWindowClusters("first", []string{"east"})
	d.SetWindowClusters("first", []string{"east", "west"})
	got = d.WorkspaceWindow("first")
	require.Greater(t, got.Revision, revision)
	require.Empty(t, got.Tables)
	require.Empty(t, got.Views.Clusters)
	require.Empty(t, got.Views.ActiveClusterID)
	require.Equal(t, "cluster", got.Views.Workspace)
	require.Equal(t, PanelLocationRetained, got.Panels[0].Location.Kind)
}

func TestClusterTransferCommitsItsLogicalViewTogetherWithPanelPlacement(t *testing.T) {
	d := NewWorkspaceDirectory()
	d.SetWindowClusters("source", []string{"east"})
	d.SetWindowClusters("dest", []string{"east"})
	d.BeginWorkspacePage("source", 1)
	_, err := d.ApplyWorkspaceCommand("source", WorkspaceEdit{Page: 1, Sequence: 1, Views: &WorkspaceViews{
		SchemaVersion: 1, Revision: 1, Workspace: "cluster", ActiveClusterID: "east", ActiveGlobalView: "fleet",
		Clusters: []ClusterView{{ClusterID: "east", Namespace: "blue"}},
	}, Tables: []WorkspaceTables{{ClusterID: "east", Entries: "{}"}}})
	require.NoError(t, err)
	tab := workspaceTab("east", "api")
	_, _, err = d.Open(tab, PanelLocation{Kind: PanelLocationDocked, WindowName: "source", GroupID: "right"})
	require.NoError(t, err)
	_, err = d.BeginViewTransfer("move", "source", "dest", "east", false)
	require.NoError(t, err)
	require.Error(t, d.CommitViewTransfer("move", "source", "dest", "wrong"))
	require.Len(t, d.WorkspaceWindow("source").Views.Clusters, 1)
	require.NoError(t, d.CommitViewTransfer("move", "source", "dest", "east"))
	require.Empty(t, d.WorkspaceWindow("source").ClusterIDs)
	dest := d.WorkspaceWindow("dest")
	require.Equal(t, "dest", dest.Panels[0].Location.WindowName)
	require.Equal(t, "blue", dest.Views.Clusters[0].Namespace)
	require.Equal(t, "east", dest.Tables[0].ClusterID)
}

func TestSavedRevisionExistsBeforeTheNewRendererArrives(t *testing.T) {
	d := NewWorkspaceDirectory()
	d.SetWindowClusters("view", []string{"east", "west"})
	saved := NamedWorkspaceAppView{SelectedClusterID: "west", ClusterTabs: []NamedWorkspaceClusterTab{
		{ClusterID: "west", ViewState: []byte(`{"clusterId":"west","namespace":"blue","tables":{},"navigation":{"viewType":"namespace","activeNamespaceView":"pods"}}`)},
		{ClusterID: "east", ViewState: []byte(`{"clusterId":"east","tables":{}}`)},
	}, GlobalView: &NamedWorkspaceGlobalView{View: "global-namespaces"}}
	require.NoError(t, d.RestoreWindow("view", saved))
	state := d.WorkspaceWindow("view")
	require.Equal(t, []string{"west", "east"}, state.ClusterIDs)
	require.Equal(t, "global", state.Views.Workspace)
	require.Equal(t, "west", state.Views.ActiveClusterID)
	require.Equal(t, "blue", state.Views.Clusters[0].Namespace)
	require.Len(t, state.Tables, 2)
	d.BeginWorkspacePage("view", 1)
	saved.ClusterTabs[0].ViewState = []byte(`{"clusterId":"east","namespace":"red"}`)
	require.Error(t, d.RestoreWindow("view", saved))
	require.Equal(t, state, d.WorkspaceWindow("view"))
}

func TestWindowKeepsAGlobalLayoutWithoutBorrowingACluster(t *testing.T) {
	d := NewWorkspaceDirectory()
	d.BeginWorkspacePage("view", 1)
	_, err := d.ApplyWorkspaceCommand("view", WorkspaceEdit{Page: 1, Sequence: 1, GlobalTables: "{}"})
	require.NoError(t, err)
	d.SetWindowClusters("view", []string{"west"})
	d.SetWindowClusters("view", nil)
	require.Equal(t, "{}", d.WorkspaceWindow("view").GlobalTables)
}
