package backend

import (
	"github.com/stretchr/testify/require"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

type clusterCloseStopper func(string)

func (stop clusterCloseStopper) StopCluster(clusterID string) { stop(clusterID) }

func TestOrdinaryPeerInheritsOnlyOwnedTabsDuringLastViewClose(t *testing.T) {
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)
	w := app.Workspace
	const closing, survivor = "/tmp/config:prod", "/tmp/config:stage"
	w.selectedKubeconfigs = []string{closing, survivor}
	w.admitWorkspaceWindow("source")
	require.Equal(t, []string{clusterIDOf(closing), clusterIDOf(survivor)}, w.WindowClusterIDs("source"))

	// Pause after removal from the source but before the process selection
	// changes. New Window has to seed its descriptor in this interval too.
	w.kubeconfigChangeMu.Lock()
	resume := sync.OnceFunc(w.kubeconfigChangeMu.Unlock)
	defer func() {
		resume()
		require.True(t, w.waitForSelectionMutationIdle(time.Second))
	}()
	done := make(chan error, 1)
	go func() { done <- w.CloseClusterView("source", clusterIDOf(closing)) }()
	require.Eventually(t, func() bool {
		return len(w.WindowClusterIDs("source")) == 1
	}, time.Second, time.Millisecond)
	require.Equal(t, []string{closing, survivor}, w.GetSelectedKubeconfigs())
	w.admitWorkspaceWindow("peer")
	peer := w.GetClusterWorkspaceStateForWindow("peer")
	resume()
	require.NoError(t, <-done)
	require.Equal(t, []string{survivor}, w.GetSelectedKubeconfigs())
	require.Equal(t, w.GetSelectedKubeconfigs(), peer.SelectedKubeconfigs)
	require.Equal(t, []string{clusterIDOf(survivor)}, w.WindowClusterIDs("peer"))
}

func TestCloseClusterViewAcknowledgesCommittedSelectionBeforeRuntimeCleanup(t *testing.T) {
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)
	workspace := app.Workspace
	path := filepath.Join(t.TempDir(), "config")
	selection := path + ":prod"
	clusterID := clusterIDOf(selection)
	workspace.selectedKubeconfigs = []string{selection}
	app.ClusterRuntime.availableKubeconfigs = []KubeconfigInfo{{Name: "config", Path: path, Context: "prod"}}
	app.ClusterRuntime.sessions.seedClients(map[string]*clusterClients{
		clusterID: {meta: ClusterMeta{ID: clusterID}, kubeconfigPath: path, kubeconfigContext: "prod"},
	})
	workspace.GetClusterWorkspaceStateForWindow("app-a")
	require.NoError(t, app.Preferences.SaveSelectedKubeconfigs([]string{selection}))

	stopping := make(chan string, 1)
	resume := make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	workspace.operations = clusterCloseStopper(func(id string) {
		stopping <- id
		<-resume
	})
	closed := make(chan error, 1)
	go func() { closed <- workspace.CloseClusterView("app-a", clusterID) }()
	t.Cleanup(func() {
		release()
		require.True(t, workspace.waitForSelectionMutationIdle(time.Second))
	})
	select {
	case id := <-stopping:
		require.Equal(t, clusterID, id)
	case <-time.After(time.Second):
		t.Fatal("close never reached runtime cleanup")
	}
	select {
	case err := <-closed:
		require.NoError(t, err)
	case <-time.After(100 * time.Millisecond):
		t.Fatal("tab close acknowledgement waited for runtime cleanup")
	}
	require.Empty(t, workspace.GetClusterWorkspaceStateForWindow("app-a").SelectedKubeconfigs)
	require.Empty(t, workspace.GetSelectedKubeconfigs())
	reloaded := newWorkspaceCoordinatorTestFixture(t)
	_, err := reloaded.Preferences.EnsureLoadedForStartup()
	require.NoError(t, err)
	require.Empty(t, reloaded.Preferences.SelectedKubeconfigs())
	require.False(t, workspace.waitForSelectionMutationIdle(10*time.Millisecond), "shutdown must still wait for cleanup")
	reopened := make(chan ClusterWorkspaceResult, 1)
	go func() {
		reopened <- workspace.ApplyClusterWorkspace(ClusterWorkspaceCommand{
			WindowID: "app-a", UpdateSelectedKubeconfigs: true, SelectedKubeconfigs: []string{selection},
		})
	}()
	require.Eventually(t, func() bool {
		diagnostics, err := workspace.GetSelectionDiagnostics()
		return err == nil && diagnostics.ActiveQueueDepth == 2
	}, time.Second, time.Millisecond)
	require.Empty(t, workspace.WindowClusterIDs("app-a"), "reopen must not commit ahead of old cleanup")
	release()
	select {
	case result := <-reopened:
		// Reopen acknowledges membership before connection. A missing on-disk
		// kubeconfig must retain that admitted tab and report work failure separately.
		require.Empty(t, result.Error)
		require.Equal(t, []string{selection}, result.State.SelectedKubeconfigs)
	case <-time.After(time.Second):
		t.Fatal("reopen did not resume after cleanup")
	}
	require.True(t, workspace.waitForSelectionMutationIdle(time.Second))
	require.Equal(t, []string{clusterID}, workspace.WindowClusterIDs("app-a"))
	diagnostics, err := workspace.GetSelectionDiagnostics()
	require.NoError(t, err)
	require.NotEmpty(t, diagnostics.LastError)
}

func TestCloseClusterViewRetainsOtherClustersAndReportsCleanupFailureAfterAcceptance(t *testing.T) {
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)
	workspace := app.Workspace
	workspace.selectedKubeconfigs = []string{"/tmp/config:prod", "/tmp/config:stage"}
	app.ClusterRuntime.availableKubeconfigs = []KubeconfigInfo{
		{Name: "config", Path: "/tmp/config", Context: "prod"},
		{Name: "config", Path: "/tmp/config", Context: "stage"},
	}
	stageClient := &clusterClients{meta: ClusterMeta{ID: clusterIDOf("/tmp/config:stage")}, kubeconfigPath: "/tmp/config", kubeconfigContext: "stage"}
	app.ClusterRuntime.sessions.seedClients(map[string]*clusterClients{
		clusterIDOf("/tmp/config:prod"):  {meta: ClusterMeta{ID: clusterIDOf("/tmp/config:prod")}, kubeconfigPath: "/tmp/config", kubeconfigContext: "prod"},
		clusterIDOf("/tmp/config:stage"): stageClient,
	})
	workspace.GetClusterWorkspaceStateForWindow("app-a")
	stopping := make(chan string, 1)
	resume := make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	workspace.operations = clusterCloseStopper(func(id string) { stopping <- id; <-resume })
	t.Cleanup(func() {
		release()
		require.True(t, workspace.waitForSelectionMutationIdle(time.Second))
	})
	accepted := make(chan error, 1)
	go func() { accepted <- workspace.CloseClusterView("app-a", clusterIDOf("/tmp/config:prod")) }()
	select {
	case id := <-stopping:
		require.Equal(t, clusterIDOf("/tmp/config:prod"), id)
	case <-time.After(time.Second):
		t.Fatal("close never reached cleanup")
	}
	select {
	case err := <-accepted:
		require.NoError(t, err)
	case <-time.After(100 * time.Millisecond):
		t.Fatal("multi-cluster close waited for cleanup")
	}
	require.Equal(t, []string{"/tmp/config:stage"}, workspace.GetClusterWorkspaceStateForWindow("app-a").SelectedKubeconfigs)
	require.Equal(t, []string{"/tmp/config:stage"}, app.Preferences.SelectedKubeconfigs())
	require.Same(t, stageClient, app.ClusterRuntime.clusterClientsForID(clusterIDOf("/tmp/config:stage")))
	release()
	require.True(t, workspace.waitForSelectionMutationIdle(time.Second))
	// The fixture has no live refresh runtime. Failure after acceptance is
	// diagnostic, and cannot restore the closed view or discard the other one.
	diagnostics, err := workspace.GetSelectionDiagnostics()
	require.NoError(t, err)
	require.Equal(t, uint64(1), diagnostics.FailedMutations)
	require.NotEmpty(t, diagnostics.LastError)
	require.Eventually(t, func() bool {
		for _, entry := range app.AppLogs.Logger().GetEntries() {
			if entry.ClusterID == clusterIDOf("/tmp/config:prod") && entry.Level == "WARN" {
				return true
			}
		}
		return false
	}, time.Second, time.Millisecond)
	require.Equal(t, []string{clusterIDOf("/tmp/config:stage")}, workspace.WindowClusterIDs("app-a"))
}
