package appwindow

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/luxury-yacht/app/backend"
	"github.com/luxury-yacht/app/internal/panelwindow"
	"github.com/stretchr/testify/require"
	"github.com/wailsapp/wails/v3/pkg/application"
)

// Hold the call at the boundary where selection may wait for other cluster work.
type waitingClusterClose struct {
	lifecycleBackend
	beforeCommit func()
}

func (b waitingClusterClose) CloseClusterView(ctx context.Context, request panelwindow.ClusterViewClose) error {
	b.beforeCommit()
	return b.lifecycleBackend.CloseClusterView(ctx, request)
}

func TestLastTabCloseKeepsPanelsUntilMembershipCommits(t *testing.T) {
	runtime, registry, _, path, source := clusterRemovalFixture(t)
	clusterID := runtime.Workspace.WindowClusterIDs(source)[0]
	require.NoError(t, registry.AcknowledgePanelWorkspaceReady(source, 1))
	snapshot := validPanelGroupSnapshot()
	snapshot.SourceWindowName = source
	snapshot.ClusterID = clusterID
	snapshot.Tabs[0].ObjectRef.ClusterID = clusterID
	native := livePanelWindowForTabTransfer(t, registry.panels, snapshot)
	require.NoError(t, runtime.Workspace.RetainPanelCluster(native.WindowName, clusterID))
	require.NoError(t, registry.retainPanelWorkspace(clusterID))
	seedNativeGroup(t, registry.workspace, native.WindowName, snapshot)
	require.NoError(t, registry.AcknowledgePanelWorkspaceReady(native.WindowName, 1))
	var approved, attempted int
	var peer string
	registry.emitWindowEvent = func(name, event string, payload any) bool {
		if event == panelwindow.ClusterPanelCloseRequestedEventName {
			approved++
			request := payload.(panelwindow.ClusterPanelCloseEvent)
			require.NoError(t, registry.AcknowledgeClusterPanelClose(name, request.TransactionID, true))
		}
		return true
	}
	registry.closeWindow = func(name string) bool {
		attempted++
		require.Equal(t, native.WindowName, name)
		// New Window runs while the floating panel's descriptor still exists.
		// Its cluster was just closed and must not be inherited.
		peer = registry.Create(false).Name()
		// The approved window has disappeared from the Wails window list.
		return false
	}

	original := registry.backend
	registry.backend = waitingClusterClose{original, func() {
		require.NoError(t, registry.WithdrawRendererReady(native.WindowName, 2))
		require.NoError(t, registry.AcknowledgePanelWorkspaceReady(native.WindowName, 2))
	}}
	closed, err := registry.CloseClusterView(t.Context(), source, clusterID, 1)
	require.NoError(t, err)
	require.False(t, closed)
	require.Zero(t, attempted)
	require.Equal(t, []string{clusterID}, runtime.Workspace.WindowClusterIDs(source))
	require.Len(t, registry.workspace.Snapshot(clusterID).Panels, 1)
	require.Equal(t, PanelWindowStateLive, registry.panels.State(native.WindowName))

	registry.backend = original
	require.NoError(t, registry.WithdrawRendererReady(source, 2))
	closed, err = registry.CloseClusterView(t.Context(), source, clusterID, 1)
	require.ErrorIs(t, err, panelwindow.ErrStaleWorkspaceEdit)
	require.False(t, closed)
	require.Equal(t, 1, approved)
	require.NoError(t, registry.AcknowledgePanelWorkspaceReady(source, 2))
	closed, err = registry.CloseClusterView(t.Context(), source, clusterID, 2)
	require.NoError(t, err)
	require.True(t, closed)
	require.Equal(t, 2, approved)
	require.Equal(t, 1, attempted)
	require.Empty(t, runtime.Workspace.WindowClusterIDs(peer))
	require.Equal(t, PanelWindowStateMissing, registry.panels.State(native.WindowName))
	require.False(t, registry.rendererReady(native.WindowName))
	require.Empty(t, runtime.Workspace.GetSelectedKubeconfigs())
	require.Empty(t, registry.workspace.Snapshot(clusterID).Panels)
	reopened := runtime.Workspace.ApplyClusterWorkspace(backend.ClusterWorkspaceCommand{
		WindowID: source, UpdateSelectedKubeconfigs: true, Page: 2, SelectedKubeconfigs: []string{path + ":prod"},
	})
	require.Nil(t, reopened.Error)
	require.Equal(t, []string{clusterID}, runtime.Workspace.WindowClusterIDs(source))
	require.Empty(t, registry.workspace.Snapshot(clusterID).Panels)
}

func clusterRemovalFixture(t *testing.T) (*backend.ApplicationRuntime, *Registry, *Bridge, string, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("APPDATA", home)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) }))
	t.Cleanup(server.Close)
	bridge := &Bridge{}
	runtime := backend.NewApplicationRuntime(nil, backend.ApplicationRuntimeOptions{
		IsWorkspaceWindow: bridge.IsWorkspaceWindow, CreateWorkspaceWindow: bridge.CreateWorkspaceWindow,
	})
	t.Cleanup(func() { require.NoError(t, runtime.Lifecycle.ServiceShutdown()) })
	registry := NewRegistry(application.New(application.Options{}), runtime.Lifecycle)
	bridge.Bind(registry)
	path := filepath.Join(home, "config")
	config := fmt.Sprintf("apiVersion: v1\nkind: Config\ncurrent-context: prod\nclusters:\n- name: prod\n  cluster:\n    server: %s\n    insecure-skip-tls-verify: true\ncontexts:\n- name: prod\n  context:\n    cluster: prod\n    user: test\nusers:\n- name: test\n  user:\n    token: fixture-token\n", server.URL)
	require.NoError(t, os.WriteFile(path, []byte(config), 0o600))
	require.NoError(t, runtime.Workspace.SetKubeconfigSearchPath(path, true))
	app := registry.Create(true)
	result := runtime.Workspace.ApplyClusterWorkspace(backend.ClusterWorkspaceCommand{WindowID: app.Name(), UpdateSelectedKubeconfigs: true, SelectedKubeconfigs: []string{path + ":prod"}})
	require.Equal(t, []string{path + ":prod"}, result.State.SelectedKubeconfigs)
	return runtime, registry, bridge, path, app.Name()
}

func TestKubeconfigRemovalGuardsAnOrdinaryPeerThatFirstHydratesDuringApproval(t *testing.T) {
	runtime, registry, bridge, path, source := clusterRemovalFixture(t)
	require.NoError(t, registry.AcknowledgePanelWorkspaceReady(source, 1))
	peer := registry.Create(false).Name()
	clusterID := runtime.Workspace.WindowClusterIDs(source)[0]
	tab := validPanelGroupSnapshot().Tabs[0]
	tab.ObjectRef.ClusterID = clusterID
	var createErr, openErr error
	registry.emitWindowEvent = func(name, event string, payload any) bool {
		if event == panelwindow.ClusterPanelCloseRequestedEventName {
			request := payload.(panelwindow.ClusterPanelCloseEvent)
			createErr = runtime.DesktopShell.ExecuteApplicationMenuCommand(source, backend.ApplicationMenuCommandNewWindow)
			require.NoError(t, registry.WithdrawRendererReady(peer, 1))
			state := runtime.Workspace.GetClusterWorkspaceStateForWindow(peer)
			require.Equal(t, []string{path + ":prod"}, state.SelectedKubeconfigs)
			require.NoError(t, registry.AcknowledgePanelWorkspaceReady(peer, 1))
			_, openErr = registry.OpenPanelWorkspaceObject(peer, tab)
			require.NoError(t, registry.AcknowledgeClusterPanelClose(name, request.TransactionID, true))
		}
		return true
	}
	err := runtime.Workspace.SetKubeconfigSearchPath(path, false)
	var conflict panelwindow.WorkspaceConflict
	require.ErrorAs(t, err, &conflict)
	require.ErrorAs(t, createErr, &conflict)
	require.ErrorAs(t, openErr, &conflict)
	require.ElementsMatch(t, []string{source, peer}, registry.lifecycle.Names())
	paths, err := runtime.Preferences.KubeconfigSearchPaths()
	require.NoError(t, err)
	require.Contains(t, paths, path)
	require.NoError(t, bridge.CreateWorkspaceWindow())
	_, err = registry.OpenPanelWorkspaceObject(peer, tab)
	require.NoError(t, err)

	// The peer can now veto a retry to protect its newly opened panel.
	var asked []string
	registry.emitWindowEvent = func(name, event string, payload any) bool {
		if event == panelwindow.ClusterPanelCloseRequestedEventName {
			asked = append(asked, name)
			request := payload.(panelwindow.ClusterPanelCloseEvent)
			require.NoError(t, registry.AcknowledgeClusterPanelClose(name, request.TransactionID, name != peer))
		}
		return true
	}
	require.ErrorAs(t, runtime.Workspace.SetKubeconfigSearchPath(path, false), &conflict)
	require.ElementsMatch(t, []string{source, peer}, asked)
	require.Len(t, registry.workspace.Snapshot(clusterID).Panels, 1)
}

func TestClusterRemovalExcludesNewViewsUntilTheSettingsCommitFinishes(t *testing.T) {
	backend := &recordingLifecycleBackend{windowClusters: map[string][]string{}}
	registry := NewRegistry(application.New(application.Options{}), backend)
	registry.emitWindowEvent = func(string, string, any) bool { return true }
	source := registry.Create(true).Name()
	backend.windowClusters[source] = []string{"cluster-1", "healthy"}
	move := panelwindow.ClusterTabTransferRequest{TransferID: "move", SourceWindowName: source, ClusterID: "cluster-1"}
	snapshot := validPanelGroupSnapshot()
	snapshot.SourceWindowName = source
	_, err := registry.OpenPanelWorkspaceObject(source, snapshot.Tabs[0])
	require.NoError(t, err)
	require.NoError(t, registry.workspace.WithClusterRemovalGuards(t.Context(), []string{"cluster-1"}, func() error {
		var conflict panelwindow.WorkspaceConflict
		require.ErrorAs(t, registry.CreateWorkspaceWindow(), &conflict)
		require.ErrorAs(t, registry.RequestClusterTabTransfer(source, move), &conflict)
		_, err := registry.BeginPanelWindowOpen(snapshot)
		require.ErrorAs(t, err, &conflict)
		require.NoError(t, registry.OpenClusterWindow(source, "healthy"))
		return nil
	}))
	require.NoError(t, registry.CreateWorkspaceWindow())
	require.NoError(t, registry.RequestClusterTabTransfer(source, move))
	require.NoError(t, registry.FailClusterTabTransfer(source, move.TransferID))
}

func TestKubeconfigPruneDisposesItsNativePanelWorkspace(t *testing.T) {
	runtime, registry, _, path, source := clusterRemovalFixture(t)
	originalPaths, err := runtime.Preferences.KubeconfigSearchPaths()
	require.NoError(t, err)
	require.Contains(t, originalPaths, path)
	clusterID := runtime.Workspace.WindowClusterIDs(source)[0]
	snapshot := validPanelGroupSnapshot()
	snapshot.SourceWindowName = source
	snapshot.ClusterID = clusterID
	snapshot.Tabs[0].ObjectRef.ClusterID = clusterID
	native := livePanelWindowForTabTransfer(t, registry.panels, snapshot)
	registry.emitWindowEvent = func(string, string, any) bool { return true }
	require.NoError(t, runtime.Workspace.RetainPanelCluster(native.WindowName, clusterID))
	seedNativeGroup(t, registry.workspace, native.WindowName, snapshot)
	require.NoError(t, registry.PublishPanelWindowGroup(native.WindowName, nativeGroup(snapshot)))
	closed := make(chan string, 1)
	registry.closeWindow = func(name string) bool { closed <- name; return true }
	for _, name := range []string{source, native.WindowName} {
		require.NoError(t, registry.AcknowledgePanelWorkspaceReady(name, 0))
	}
	var denied string
	var released []string
	registry.emitWindowEvent = func(name, event string, payload any) bool {
		switch event {
		case panelwindow.ClusterPanelCloseRequestedEventName:
			request := payload.(panelwindow.ClusterPanelCloseEvent)
			if err := registry.AcknowledgeClusterPanelClose(name, request.TransactionID, name != denied); err != nil {
				t.Error(err)
			}
		case panelwindow.ClusterPanelCloseSettledEventName:
			released = append(released, name)
		}
		return true
	}
	for _, blocker := range []string{source, native.WindowName} {
		denied, released = blocker, nil
		err := runtime.Workspace.SetKubeconfigSearchPath(path, false)
		require.Error(t, err)
		var status struct {
			Reason   string `json:"reason"`
			Expected bool   `json:"expected"`
		}
		require.NoError(t, json.Unmarshal(backend.MarshalBindingError(err), &status))
		require.Equal(t, "Conflict", status.Reason)
		require.True(t, status.Expected)
		require.ElementsMatch(t, []string{source, native.WindowName}, released)
		paths, err := runtime.Preferences.KubeconfigSearchPaths()
		require.NoError(t, err)
		require.Equal(t, originalPaths, paths)
		require.Equal(t, []string{path + ":prod"}, runtime.Workspace.GetSelectedKubeconfigs())
		require.NotEmpty(t, registry.workspace.Snapshot(clusterID).Panels)
	}
	denied = ""
	require.NoError(t, runtime.Workspace.SetKubeconfigSearchPath(path, false))
	require.Empty(t, runtime.Workspace.GetSelectedKubeconfigs())
	require.Empty(t, registry.workspace.Snapshot(clusterID).Panels)
	select {
	case name := <-closed:
		require.Equal(t, native.WindowName, name)
	case <-time.After(time.Second):
		t.Fatal("kubeconfig removal left its native panel window alive")
	}
	require.Eventually(t, func() bool { _, err := registry.panels.Descriptor(native.WindowName); return err != nil }, time.Second, time.Millisecond)
	require.Empty(t, registry.workspace.Snapshot(clusterID).Panels)
}
