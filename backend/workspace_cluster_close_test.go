package backend

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/luxury-yacht/app/internal/panelwindow"
	"github.com/stretchr/testify/require"
)

func (w *WorkspaceCoordinator) testViewClose(windowID, clusterID string) panelwindow.ClusterViewClose {
	w.PanelWorkspaceDirectory().BeginWorkspacePage(windowID, 1)
	w.workspaceSelectionsMu.RLock()
	defer w.workspaceSelectionsMu.RUnlock()
	return panelwindow.ClusterViewClose{WindowName: windowID, ClusterID: clusterID, Page: 1,
		Shared: w.otherWindowOwnsSelectionLocked(windowID, w.selectionForOpenCluster(clusterID))}
}

func (w *WorkspaceCoordinator) closeTestView(windowID, clusterID string) error {
	return w.CloseClusterView(context.Background(), w.testViewClose(windowID, clusterID))
}

type clusterCloseStopper func(string)

func (stop clusterCloseStopper) StopCluster(clusterID string) { stop(clusterID) }

func TestQueuedTabCloseCannotDiscardReplacementPage(t *testing.T) {
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)
	w := app.Workspace
	const selection = "/tmp/config:prod"
	id := clusterIDOf(selection)
	w.selectedKubeconfigs = []string{selection}
	w.admitWorkspaceWindow("source")
	w.admitWorkspaceWindow("peer")
	directory := w.PanelWorkspaceDirectory()
	directory.BeginWorkspacePage("source", 1)
	directory.BeginWorkspacePage("peer", 1)

	w.selectionMutationMu.Lock()
	resume := sync.OnceFunc(w.selectionMutationMu.Unlock)
	defer resume()
	done := make(chan error, 1)
	go func() {
		done <- w.CloseClusterView(t.Context(), panelwindow.ClusterViewClose{WindowName: "source", ClusterID: id, Page: 1, Shared: true})
	}()
	require.Eventually(t, func() bool { return w.selectionWaiting.Load() > 0 }, time.Second, time.Millisecond)

	directory.BeginWorkspacePage("source", 2)
	_, err := directory.ApplyWorkspaceCommand("source", panelwindow.WorkspaceEdit{
		Page: 2, Sequence: 1, Tables: []panelwindow.WorkspaceTables{{ClusterID: id, Entries: "{}"}},
	})
	require.NoError(t, err)
	view := directory.WorkspaceWindow("source")
	resume()
	err = <-done
	require.Equal(t, []string{id}, w.WindowClusterIDs("peer"))
	require.Equal(t, []string{id}, w.WindowClusterIDs("source"))
	require.Equal(t, view.Tables, directory.WorkspaceWindow("source").Tables)
	require.ErrorIs(t, err, panelwindow.ErrStaleWorkspaceEdit)
	require.NoError(t, w.CloseClusterView(t.Context(), panelwindow.ClusterViewClose{WindowName: "source", ClusterID: id, Page: 2, Shared: true}))
	require.Empty(t, w.WindowClusterIDs("source"))
	require.Equal(t, []string{id}, w.WindowClusterIDs("peer"))
}

func TestQueuedLastTabCloseCannotDiscardANewPeersPanels(t *testing.T) {
	setTestConfigEnv(t)
	w := newWorkspaceCoordinatorTestFixture(t).Workspace
	const selection = "/tmp/config:prod"
	id := clusterIDOf(selection)
	w.selectedKubeconfigs = []string{selection}
	w.admitWorkspaceWindow("source")
	directory := w.PanelWorkspaceDirectory()
	directory.BeginWorkspacePage("source", 1)
	require.NoError(t, w.RetainPanelCluster("panel-1", id))

	w.selectionMutationMu.Lock()
	resume := sync.OnceFunc(w.selectionMutationMu.Unlock)
	defer resume()
	done := make(chan error, 1)
	go func() {
		done <- w.CloseClusterView(t.Context(), panelwindow.ClusterViewClose{WindowName: "source", ClusterID: id, Page: 1})
	}()
	require.Eventually(t, func() bool { return w.selectionWaiting.Load() > 0 }, time.Second, time.Millisecond)
	w.admitWorkspaceWindow("peer")
	directory.BeginWorkspacePage("peer", 1)
	visible := w.ApplyClusterWorkspace(ClusterWorkspaceCommand{WindowID: "peer", Page: 1, VisibleClusterID: id})
	require.Nil(t, visible.Error)
	require.Equal(t, id, visible.State.VisibleClusterID)
	resume()
	require.ErrorIs(t, <-done, panelwindow.ErrStaleWorkspaceEdit)
	require.Equal(t, []string{id}, w.WindowClusterIDs("source"))
	require.Equal(t, []string{id}, w.WindowClusterIDs("peer"))
	require.NoError(t, w.CloseClusterView(t.Context(), panelwindow.ClusterViewClose{WindowName: "source", ClusterID: id, Page: 1, Shared: true}))
	require.Empty(t, w.WindowClusterIDs("source"))
	require.Equal(t, []string{selection}, w.GetClusterWorkspaceStateForWindow("panel-1").SelectedKubeconfigs)
}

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
	go func() { done <- w.closeTestView("source", clusterIDOf(closing)) }()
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
	for _, panel := range []string{"none", "docked", "floating"} {
		t.Run(panel, func(t *testing.T) { checkCloseBeforeCleanup(t, panel) })
	}
}

func TestQueuedPeerReopenCannotReuseClosedClusterOperations(t *testing.T) {
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)
	w := app.Workspace
	const closing, survivor = "/tmp/config:prod", "/tmp/config:stage"
	id := clusterIDOf(closing)
	w.selectedKubeconfigs = []string{closing, survivor}
	w.admitWorkspaceWindow("source")
	require.NoError(t, w.RetainPanelCluster(sharedPanelReference+id, id))
	app.ClusterRuntime.availableKubeconfigs = []KubeconfigInfo{
		{Name: "config", Path: "/tmp/config", Context: "prod"},
		{Name: "config", Path: "/tmp/config", Context: "stage"},
	}
	old := &clusterClients{meta: ClusterMeta{ID: id}, kubeconfigPath: "/tmp/config", kubeconfigContext: "prod"}
	healthy := &clusterClients{meta: ClusterMeta{ID: clusterIDOf(survivor)}, kubeconfigPath: "/tmp/config", kubeconfigContext: "stage"}
	app.ClusterRuntime.sessions.seedClients(map[string]*clusterClients{id: old, healthy.meta.ID: healthy})
	stopped := make(chan string, 2)
	w.operations = clusterCloseStopper(func(id string) { stopped <- id })

	// A peer opens the cluster explicitly while the old selection still
	// owns the queue. Only connection work may give way to the new command.
	w.kubeconfigChangeMu.Lock()
	resume := sync.OnceFunc(w.kubeconfigChangeMu.Unlock)
	defer func() {
		resume()
		require.True(t, w.waitForSelectionMutationIdle(time.Second))
	}()
	closed := make(chan error, 1)
	go func() { closed <- w.closeTestView("source", id) }()
	require.Eventually(t, func() bool { return len(w.WindowClusterIDs("source")) == 1 }, time.Second, time.Millisecond)
	w.admitWorkspaceWindow("peer")
	reopened := make(chan ClusterWorkspaceResult, 1)
	go func() {
		reopened <- w.ApplyClusterWorkspace(ClusterWorkspaceCommand{
			WindowID: "peer", UpdateSelectedKubeconfigs: true, SelectedKubeconfigs: []string{survivor, closing},
		})
	}()
	require.Eventually(t, func() bool { return w.selectionWaiting.Load() > 0 }, time.Second, time.Millisecond)
	resume()
	require.NoError(t, <-closed)
	result := <-reopened
	require.Nil(t, result.Error)
	require.Contains(t, result.State.SelectedKubeconfigs, closing)
	select {
	case retired := <-stopped:
		require.Equal(t, id, retired)
	default:
		t.Fatal("peer reopened a cluster before its old operations were stopped")
	}
	require.NotSame(t, old, app.ClusterRuntime.clusterClientsForID(id))
	require.Same(t, healthy, app.ClusterRuntime.clusterClientsForID(healthy.meta.ID))
}

func checkCloseBeforeCleanup(t *testing.T, panel string) {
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
	if panel != "none" {
		require.NoError(t, workspace.RetainPanelCluster(sharedPanelReference+clusterID, clusterID))
	}
	if panel == "floating" {
		require.NoError(t, workspace.RetainPanelCluster("panel-1", clusterID))
	}

	stopping := make(chan string, 1)
	resume := make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	workspace.operations = clusterCloseStopper(func(id string) {
		stopping <- id
		<-resume
	})
	closed := make(chan error, 1)
	go func() {
		err := workspace.closeTestView("app-a", clusterID)
		// The registry destroys the approved panels after the membership
		// commit. Their final notifications must not rejoin slow teardown.
		if err == nil && panel == "floating" {
			err = workspace.ReleasePanelCluster("panel-1")
		}
		if err == nil && panel != "none" {
			err = workspace.ReleasePanelCluster(sharedPanelReference + clusterID)
		}
		closed <- err
	}()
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
	require.Empty(t, app.Refresh.visibleClusterForWindow("panel-1"))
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
	require.NoError(t, workspace.RetainPanelCluster("panel-stage", clusterIDOf("/tmp/config:stage")))
	stopping := make(chan string, 1)
	resume := make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	workspace.operations = clusterCloseStopper(func(id string) { stopping <- id; <-resume })
	t.Cleanup(func() {
		release()
		require.True(t, workspace.waitForSelectionMutationIdle(time.Second))
	})
	accepted := make(chan error, 1)
	go func() { accepted <- workspace.closeTestView("app-a", clusterIDOf("/tmp/config:prod")) }()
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
	require.Equal(t, []string{"/tmp/config:stage"}, workspace.GetClusterWorkspaceStateForWindow("panel-stage").SelectedKubeconfigs)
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
