package appwindow

import (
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

func TestKubeconfigPruneDisposesItsNativePanelWorkspace(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("APPDATA", home)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) }))
	defer server.Close()
	runtime := backend.NewApplicationRuntime(nil)
	t.Cleanup(func() { require.NoError(t, runtime.Lifecycle.ServiceShutdown()) })
	registry := NewRegistry(application.New(application.Options{}), runtime.Lifecycle)
	path := filepath.Join(home, "config")
	config := fmt.Sprintf("apiVersion: v1\nkind: Config\ncurrent-context: prod\nclusters:\n- name: prod\n  cluster:\n    server: %s\n    insecure-skip-tls-verify: true\ncontexts:\n- name: prod\n  context:\n    cluster: prod\n    user: test\nusers:\n- name: test\n  user:\n    token: fixture-token\n", server.URL)
	require.NoError(t, os.WriteFile(path, []byte(config), 0o600))
	require.NoError(t, runtime.Workspace.SetKubeconfigSearchPath(path, true))
	originalPaths, err := runtime.Preferences.KubeconfigSearchPaths()
	require.NoError(t, err)
	require.Contains(t, originalPaths, path)
	app := registry.Create(true)
	result := runtime.Workspace.ApplyClusterWorkspace(backend.ClusterWorkspaceCommand{WindowID: app.Name(), UpdateSelectedKubeconfigs: true, SelectedKubeconfigs: []string{path + ":prod"}})
	require.Equal(t, []string{path + ":prod"}, result.State.SelectedKubeconfigs)
	clusterID := runtime.Workspace.WindowClusterIDs(app.Name())[0]
	snapshot := validPanelGroupSnapshot()
	snapshot.SourceWindowName = app.Name()
	snapshot.ClusterID = clusterID
	snapshot.Tabs[0].ObjectRef.ClusterID = clusterID
	native := livePanelWindowForTabTransfer(t, registry.panels, snapshot)
	registry.emitWindowEvent = func(string, string, any) bool { return true }
	require.NoError(t, runtime.Workspace.RetainPanelCluster(native.WindowName, clusterID))
	seedNativeGroup(t, registry.workspace, native.WindowName, snapshot)
	require.NoError(t, registry.PublishPanelWindowGroup(native.WindowName, nativeGroup(snapshot)))
	closed := make(chan string, 1)
	registry.closeWindow = func(name string) bool { closed <- name; return true }
	for _, name := range []string{app.Name(), native.WindowName} {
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
	for _, blocker := range []string{app.Name(), native.WindowName} {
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
		require.ElementsMatch(t, []string{app.Name(), native.WindowName}, released)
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
