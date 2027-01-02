package backend

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestLastTabCloseCancelsPendingConnectionWithADockedPanel(t *testing.T) {
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)
	w := app.Workspace
	app.ClusterRuntime.clusterLifecycle = newSessionLifecycle(app.ClusterRuntime.sessions, nil)
	app.ClusterRuntime.availableKubeconfigs = []KubeconfigInfo{{Name: "config", Path: "/tmp/config", Context: "slow"}}
	runtime := &pendingTabRuntime{workspaceClusterRuntime: w.clusterRuntime, started: make(chan struct{})}
	w.clusterRuntime = runtime
	t.Cleanup(func() {
		w.cancelActiveSelectionGeneration()
		require.True(t, w.waitForSelectionMutationIdle(time.Second))
	})
	opened := w.ApplyClusterWorkspace(ClusterWorkspaceCommand{
		WindowID: "app-a", UpdateSelectedKubeconfigs: true,
		SelectedKubeconfigs: []string{"/tmp/config:slow"},
	})
	require.Empty(t, opened.Error)
	<-runtime.started
	id := clusterIDOf("/tmp/config:slow")
	require.NoError(t, w.RetainPanelCluster(sharedPanelReference+id, id))
	closed := make(chan error, 1)
	go func() {
		if err := w.closeTestView("app-a", id); err != nil {
			closed <- err
			return
		}
		closed <- w.ReleasePanelCluster(sharedPanelReference + id)
	}()
	select {
	case err := <-closed:
		require.NoError(t, err)
	case <-time.After(time.Second):
		t.Error("docked panel blocked the close that cancels connection")
		w.cancelActiveSelectionGeneration()
		require.NoError(t, <-closed)
	}
	require.True(t, w.waitForSelectionMutationIdle(time.Second))
	require.Empty(t, w.GetSelectedKubeconfigs())
}
