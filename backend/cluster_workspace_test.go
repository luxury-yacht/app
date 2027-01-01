package backend

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/luxury-yacht/app/backend/internal/authstate"
	"github.com/luxury-yacht/app/backend/internal/errorstatus"
	"github.com/luxury-yacht/app/backend/refresh/system"
	"github.com/luxury-yacht/app/internal/panelwindow"
	"github.com/stretchr/testify/require"
)

func TestReadConsistentClusterWorkspaceStateRetriesChangedCapture(t *testing.T) {
	var revision atomic.Uint64
	attempts := 0

	state := readConsistentClusterWorkspaceState(revision.Load, func() ClusterWorkspaceState {
		attempts++
		if attempts == 1 {
			revision.Add(1)
			return ClusterWorkspaceState{VisibleClusterID: "stale"}
		}
		return ClusterWorkspaceState{VisibleClusterID: "current"}
	})

	require.Equal(t, "current", state.VisibleClusterID)
	require.Equal(t, 2, attempts)
}

func TestClusterWorkspaceSnapshotSourcesAdvanceRevision(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	assertAdvance := func(mutate func()) {
		t.Helper()
		before := app.ClusterWorkspace.revision()
		mutate()
		require.Greater(t, app.ClusterWorkspace.revision(), before)
	}

	assertAdvance(func() {
		app.Workspace.kubeconfigsMu.Lock()
		app.Workspace.setSelectedKubeconfigsLocked([]string{"/tmp/config:prod"})
		app.Workspace.kubeconfigsMu.Unlock()
	})
	assertAdvance(func() {
		app.Refresh.governorMu.Lock()
		app.Refresh.setGovernorVisibleLocked("cluster-a")
		app.Refresh.governorMu.Unlock()
	})
	assertAdvance(func() {
		require.True(t, app.ClusterRuntime.sessions.installClient(t.Context(), "cluster-a", &clusterClients{meta: ClusterMeta{ID: "cluster-a"}}))
	})
	assertAdvance(func() {
		app.ClusterWorkspace.setClusterHealth("cluster-a", ClusterHealthHealthy)
	})
	assertAdvance(func() {
		app.ClusterWorkspace.incrementClusterScopeRevision("cluster-a")
	})
	assertAdvance(func() {
		app.ClusterWorkspace.setClusterPausedAt("cluster-a", 1)
	})
	assertAdvance(func() {
		lifecycle := newSessionLifecycle(app.ClusterRuntime.sessions, nil)
		lifecycle.SetState("cluster-a", ClusterStateReady)
	})
}

func TestGetClusterWorkspaceStateRemainsReadableDuringSelectionMutation(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	app.Workspace.kubeconfigsMu.Lock()
	app.Workspace.setSelectedKubeconfigsLocked([]string{"/tmp/config:prod"})
	app.Workspace.kubeconfigsMu.Unlock()
	app.Workspace.selectionMutationMu.Lock()
	result := make(chan ClusterWorkspaceState, 1)
	go func() {
		result <- app.Workspace.GetClusterWorkspaceStateForWindow("workspace-1")
	}()

	select {
	case state := <-result:
		require.Equal(t, []string{"/tmp/config:prod"}, state.SelectedKubeconfigs)
	case <-time.After(50 * time.Millisecond):
		app.Workspace.selectionMutationMu.Unlock()
		t.Fatal("workspace snapshot was blocked by cluster connection work")
	}
	app.Workspace.selectionMutationMu.Unlock()
}

func TestApplyClusterWorkspaceVisibilityRemainsWritableDuringSelectionMutation(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	app.Workspace.kubeconfigsMu.Lock()
	app.Workspace.setSelectedKubeconfigsLocked([]string{"/tmp/config:prod"})
	app.Workspace.kubeconfigsMu.Unlock()
	generation := app.Workspace.selectionGeneration.Add(1)
	generationContext := app.Workspace.activateSelectionGeneration()
	defer app.Workspace.cancelActiveSelectionGeneration()
	app.Workspace.selectionMutationMu.Lock()
	result := make(chan ClusterWorkspaceResult, 1)
	go func() {
		result <- app.Workspace.ApplyClusterWorkspace(ClusterWorkspaceCommand{
			WindowID:         "workspace-1",
			VisibleClusterID: clusterIDOf("/tmp/config:prod"),
		})
	}()

	select {
	case state := <-result:
		require.Empty(t, state.Error)
		require.Equal(t, clusterIDOf("/tmp/config:prod"), state.State.VisibleClusterID)
		require.Equal(t, generation, app.Workspace.selectionGeneration.Load())
		require.NoError(t, generationContext.Err())
	case <-time.After(50 * time.Millisecond):
		app.Workspace.selectionMutationMu.Unlock()
		<-result
		t.Fatal("visibility-only workspace update was blocked by cluster connection work")
	}
	app.Workspace.selectionMutationMu.Unlock()
}

func TestClusterWorkspaceStateCombinesClusterFacts(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	app.Workspace.selectedKubeconfigs = []string{"/tmp/config:prod"}
	app.Refresh.governorVisible = "cluster-a"
	app.ClusterRuntime.clusterLifecycle = newSessionLifecycle(app.ClusterRuntime.sessions, nil)
	app.ClusterRuntime.clusterLifecycle.SetState("cluster-a", ClusterStateReady)
	app.ClusterWorkspace.setClusterHealth("cluster-a", ClusterHealthHealthy)
	app.ClusterWorkspace.incrementClusterScopeRevision("cluster-a")

	authManager := authstate.New(authstate.Config{MaxAttempts: 0})
	reportTestAuthFailure(authManager, "token expired")
	app.ClusterRuntime.sessions.seedClient("cluster-a", &clusterClients{
		meta:        ClusterMeta{ID: "cluster-a", Name: "Production"},
		authManager: authManager,
	})

	state := app.Workspace.GetClusterWorkspaceState()
	require.Equal(t, []string{"/tmp/config:prod"}, state.SelectedKubeconfigs)
	require.Equal(t, "cluster-a", state.VisibleClusterID)
	require.Equal(t, ClusterStateReady, state.Clusters["cluster-a"].Lifecycle)
	require.Equal(t, "invalid", state.Clusters["cluster-a"].Auth.State)
	require.Equal(t, ClusterHealthHealthy, state.Clusters["cluster-a"].Health)
	require.Equal(t, uint64(1), state.Clusters["cluster-a"].ScopeRevision)
}

// A tab opens before its cluster has clients; the interface names the cluster in
// confirmations and notices from then on, so it cannot fall back to the ID.
func TestConnectingClusterIsReportedByItsDisplayName(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	app.ClusterRuntime.availableKubeconfigs = []KubeconfigInfo{{Name: "config", Path: "/tmp/config", Context: "prod"}}
	var events []ClusterLifecycleEvent
	app.ClusterRuntime.emitEvent = func(name string, args ...interface{}) {
		if name == clusterLifecycleEventName {
			events = append(events, args[0].(ClusterLifecycleEvent))
		}
	}
	app.ClusterRuntime.initializeClusterLifecycle()

	app.ClusterRuntime.setClusterLifecycleState(clusterIDOf("/tmp/config:prod"), ClusterStateConnecting)

	connecting := app.Workspace.GetClusterWorkspaceState().Clusters[clusterIDOf("/tmp/config:prod")]
	require.Equal(t, "prod", connecting.ClusterName)
	// Panel windows tell same-named clusters apart by it.
	require.Equal(t, "/tmp/config:prod", connecting.Kubeconfig)
	require.Equal(t, []ClusterLifecycleEvent{{
		ClusterID: clusterIDOf("/tmp/config:prod"), ClusterName: "prod", Kubeconfig: "/tmp/config:prod",
		State: ClusterStateConnecting,
	}}, events)
}

// A tab stays open while its kubeconfig cannot be read, so discovery does not
// list it. A window opened then has only this state to learn the tab's cluster.
func TestEveryOpenTabIsReportedWithItsCluster(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	app.Workspace.selectedKubeconfigs = []string{"/tmp/config:prod"}

	open := app.Workspace.GetClusterWorkspaceState().Clusters[clusterIDOf("/tmp/config:prod")]

	require.Equal(t, clusterIDOf("/tmp/config:prod"), open.ClusterID)
	require.Equal(t, "prod", open.ClusterName)
	require.Equal(t, "/tmp/config:prod", open.Kubeconfig)
}

func TestClusterWorkspaceStateProjectsVisibleClusterPerPeerWindow(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	app.Refresh.governorMu.Lock()
	app.Refresh.governorWindows["workspace-1"] = "cluster-a"
	app.Refresh.governorWindows["workspace-2"] = "cluster-b"
	app.Refresh.governorMu.Unlock()

	require.Equal(t, "cluster-a", app.Workspace.GetClusterWorkspaceStateForWindow("workspace-1").VisibleClusterID)
	require.Equal(t, "cluster-b", app.Workspace.GetClusterWorkspaceStateForWindow("workspace-2").VisibleClusterID)

	app.Workspace.ReleaseWorkspaceWindow("workspace-1")
	require.Empty(t, app.Workspace.GetClusterWorkspaceStateForWindow("workspace-1").VisibleClusterID)
	require.Equal(t, "cluster-b", app.Workspace.GetClusterWorkspaceStateForWindow("workspace-2").VisibleClusterID)
}

func TestApplyClusterWorkspaceRecordsWindowIdentity(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	app.Workspace.selectedKubeconfigs = []string{"/tmp/config:prod", "/tmp/config:stage"}
	prod, stage := clusterIDOf("/tmp/config:prod"), clusterIDOf("/tmp/config:stage")

	first := app.Workspace.ApplyClusterWorkspace(ClusterWorkspaceCommand{
		WindowID:         "workspace-1",
		VisibleClusterID: prod,
	})
	second := app.Workspace.ApplyClusterWorkspace(ClusterWorkspaceCommand{
		WindowID:         "workspace-2",
		VisibleClusterID: stage,
	})

	require.Empty(t, first.Error)
	require.Empty(t, second.Error)
	require.Equal(t, prod, app.Workspace.GetClusterWorkspaceStateForWindow("workspace-1").VisibleClusterID)
	require.Equal(t, stage, app.Workspace.GetClusterWorkspaceStateForWindow("workspace-2").VisibleClusterID)
	app.Refresh.governorMu.Lock()
	require.Equal(t, map[string]string{
		"workspace-1": prod,
		"workspace-2": stage,
	}, app.Refresh.governorWindows)
	require.Equal(t, map[string]bool{prod: true, stage: true}, app.Refresh.visibleClustersLocked())
	app.Refresh.governorMu.Unlock()
}

func TestApplyClusterWorkspaceKeepsClusterUntilEveryWindowClosesItsTab(t *testing.T) {
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)
	selection := "/tmp/config:prod"
	app.Workspace.kubeconfigsMu.Lock()
	app.Workspace.setSelectedKubeconfigsLocked([]string{selection})
	app.Workspace.kubeconfigsMu.Unlock()
	app.ClusterRuntime.sessions.seedClient("cluster-a", &clusterClients{meta: ClusterMeta{ID: "cluster-a", Name: "Production"}})

	require.Equal(t, []string{selection}, app.Workspace.GetClusterWorkspaceStateForWindow("workspace-1").SelectedKubeconfigs)
	require.Equal(t, []string{selection}, app.Workspace.GetClusterWorkspaceStateForWindow("workspace-2").SelectedKubeconfigs)

	firstClose := app.Workspace.ApplyClusterWorkspace(ClusterWorkspaceCommand{
		WindowID:                  "workspace-1",
		UpdateSelectedKubeconfigs: true,
	})
	require.Empty(t, firstClose.Error)
	require.Empty(t, firstClose.State.SelectedKubeconfigs)
	require.Equal(t, []string{selection}, app.Workspace.GetSelectedKubeconfigs())
	require.Equal(t, []string{selection}, app.Workspace.GetClusterWorkspaceStateForWindow("workspace-2").SelectedKubeconfigs)
	require.Contains(t, app.ClusterRuntime.snapshotClusterClients(), "cluster-a")

	lastClose := app.Workspace.ApplyClusterWorkspace(ClusterWorkspaceCommand{
		WindowID:                  "workspace-2",
		UpdateSelectedKubeconfigs: true,
	})
	require.Empty(t, lastClose.Error)
	require.Empty(t, app.Workspace.GetSelectedKubeconfigs())
	// The close is answered before its disconnect finishes in the background.
	require.True(t, app.Workspace.waitForSelectionMutationIdle(time.Second))
	require.NotContains(t, app.ClusterRuntime.snapshotClusterClients(), "cluster-a")
}

func TestApplyClusterWorkspaceRecordsTheClustersAWindowCompares(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	app.Workspace.selectedKubeconfigs = []string{"/tmp/config:prod", "/tmp/config:stage"}
	prod, stage := clusterIDOf("/tmp/config:prod"), clusterIDOf("/tmp/config:stage")

	app.Workspace.ApplyClusterWorkspace(ClusterWorkspaceCommand{
		WindowID:           "workspace-1",
		VisibleClusterID:   prod,
		ComparedClusterIDs: []string{stage},
	})
	require.Equal(t, map[string][]string{"workspace-1": {stage}}, app.Refresh.governorCompared)

	app.Workspace.ApplyClusterWorkspace(ClusterWorkspaceCommand{WindowID: "workspace-1", VisibleClusterID: prod})
	require.Empty(t, app.Refresh.governorCompared)
}

func TestClusterDemandRequiresTheReportingWindowsOwnTab(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	w := app.Workspace
	w.selectedKubeconfigs = []string{"/tmp/config:prod", "/tmp/config:stage"}
	prod, stage := clusterIDOf("/tmp/config:prod"), clusterIDOf("/tmp/config:stage")
	w.GetClusterWorkspaceStateForWindow("peer")
	report := ClusterWorkspaceCommand{WindowID: "source", VisibleClusterID: prod, ComparedClusterIDs: []string{prod, stage}}
	require.Equal(t, prod, w.ApplyClusterWorkspace(report).State.VisibleClusterID)
	require.NoError(t, w.CloseClusterView("source", prod))
	require.Empty(t, w.GetClusterWorkspaceStateForWindow("source").VisibleClusterID)
	require.Equal(t, []string{stage}, app.Refresh.governorCompared["source"])
	report.VisibleClusterID = stage
	require.Equal(t, stage, w.ApplyClusterWorkspace(report).State.VisibleClusterID)
	require.Equal(t, []string{stage}, app.Refresh.governorCompared["source"])
	report.VisibleClusterID = prod
	require.Equal(t, stage, w.ApplyClusterWorkspace(report).State.VisibleClusterID)
	report.WindowID = "peer"
	require.Equal(t, prod, w.ApplyClusterWorkspace(report).State.VisibleClusterID)
}

func TestReleaseWorkspaceWindowDropsOnlyThatWindowsTabOwnership(t *testing.T) {
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)
	selection := "/tmp/config:prod"
	app.Workspace.kubeconfigsMu.Lock()
	app.Workspace.setSelectedKubeconfigsLocked([]string{selection})
	app.Workspace.kubeconfigsMu.Unlock()
	app.Workspace.GetClusterWorkspaceStateForWindow("workspace-1")
	app.Workspace.GetClusterWorkspaceStateForWindow("workspace-2")

	app.Workspace.ReleaseWorkspaceWindow("workspace-1")

	require.Equal(t, []string{selection}, app.Workspace.GetSelectedKubeconfigs())
	require.Equal(t, []string{selection}, app.Workspace.GetClusterWorkspaceStateForWindow("workspace-2").SelectedKubeconfigs)
	app.Workspace.workspaceSelectionsMu.RLock()
	require.NotContains(t, app.Workspace.workspaceSelections, "workspace-1")
	app.Workspace.workspaceSelectionsMu.RUnlock()

	app.Workspace.ReleaseWorkspaceWindow("workspace-2")

	require.Empty(t, app.Workspace.GetSelectedKubeconfigs())
}

func TestClusterWorkspaceProjectionDoesNotRegisterPanelWindowsAsWorkspacePeers(t *testing.T) {
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)
	selection := "/tmp/config:prod"
	app.Workspace.isWorkspaceWindowFn = func(windowID string) bool {
		return windowID == "workspace-1"
	}
	app.Workspace.kubeconfigsMu.Lock()
	app.Workspace.setSelectedKubeconfigsLocked([]string{selection})
	app.Workspace.kubeconfigsMu.Unlock()

	require.Equal(t, []string{selection}, app.Workspace.GetClusterWorkspaceStateForWindow("workspace-1").SelectedKubeconfigs)
	panelState := app.Workspace.GetClusterWorkspaceStateForWindow("panel-1")

	require.Empty(t, panelState.SelectedKubeconfigs)
	app.Workspace.workspaceSelectionsMu.RLock()
	require.NotContains(t, app.Workspace.workspaceSelections, "panel-1")
	app.Workspace.workspaceSelectionsMu.RUnlock()
}

func TestVisibilityUpdateBypassesQueuedPeerSelectionAndPreservesTabOwnership(t *testing.T) {
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)
	selection := "/tmp/config:prod"
	app.Workspace.kubeconfigsMu.Lock()
	app.Workspace.setSelectedKubeconfigsLocked([]string{selection})
	app.Workspace.kubeconfigsMu.Unlock()
	app.Workspace.GetClusterWorkspaceStateForWindow("workspace-1")
	app.Workspace.GetClusterWorkspaceStateForWindow("workspace-2")

	app.Workspace.selectionMutationMu.Lock()
	firstResult := make(chan ClusterWorkspaceResult, 1)
	go func() {
		firstResult <- app.Workspace.ApplyClusterWorkspace(ClusterWorkspaceCommand{
			WindowID:                  "workspace-1",
			UpdateSelectedKubeconfigs: true,
		})
	}()
	require.Eventually(t, func() bool {
		app.Workspace.selectionMutationDrainMu.Lock()
		defer app.Workspace.selectionMutationDrainMu.Unlock()
		return app.Workspace.selectionMutationPending == 1
	}, time.Second, time.Millisecond)

	secondResult := make(chan ClusterWorkspaceResult, 1)
	go func() {
		secondResult <- app.Workspace.ApplyClusterWorkspace(ClusterWorkspaceCommand{
			WindowID:         "workspace-2",
			VisibleClusterID: clusterIDOf(selection),
		})
	}()
	requireWorkspaceResult(t, secondResult)
	require.Equal(t, clusterIDOf(selection), app.Workspace.GetClusterWorkspaceStateForWindow("workspace-2").VisibleClusterID)
	require.Eventually(t, func() bool {
		app.Workspace.selectionMutationDrainMu.Lock()
		defer app.Workspace.selectionMutationDrainMu.Unlock()
		return app.Workspace.selectionMutationPending == 1
	}, time.Second, time.Millisecond)
	app.Workspace.selectionMutationMu.Unlock()

	requireWorkspaceResult(t, firstResult)
	require.Empty(t, app.Workspace.GetClusterWorkspaceStateForWindow("workspace-1").SelectedKubeconfigs)
	require.Equal(t, []string{selection}, app.Workspace.GetClusterWorkspaceStateForWindow("workspace-2").SelectedKubeconfigs)
	require.Equal(t, []string{selection}, app.Workspace.GetSelectedKubeconfigs())
}

func TestApplySelectionPruneRemovesSelectionFromEveryWorkspaceWindow(t *testing.T) {
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)
	selection := "/tmp/config:prod"
	app.Workspace.kubeconfigsMu.Lock()
	app.Workspace.setSelectedKubeconfigsLocked([]string{selection})
	app.Workspace.kubeconfigsMu.Unlock()
	app.Workspace.GetClusterWorkspaceStateForWindow("workspace-1")
	app.Workspace.GetClusterWorkspaceStateForWindow("workspace-2")

	app.Workspace.selectionMutationMu.Lock()
	app.Workspace.applySelectionPrune(nil, nil, "test")
	app.Workspace.selectionMutationMu.Unlock()

	require.Empty(t, app.Workspace.GetSelectedKubeconfigs())
	require.Empty(t, app.Workspace.GetClusterWorkspaceStateForWindow("workspace-1").SelectedKubeconfigs)
	require.Empty(t, app.Workspace.GetClusterWorkspaceStateForWindow("workspace-2").SelectedKubeconfigs)
}

func TestClearSelectionRemovesTabsFromEveryWorkspaceWindow(t *testing.T) {
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)
	selection := "/tmp/config:prod"
	app.Workspace.kubeconfigsMu.Lock()
	app.Workspace.setSelectedKubeconfigsLocked([]string{selection})
	app.Workspace.kubeconfigsMu.Unlock()
	app.Workspace.GetClusterWorkspaceStateForWindow("workspace-1")
	app.Workspace.GetClusterWorkspaceStateForWindow("workspace-2")

	require.NoError(t, app.Workspace.SetSelectedKubeconfigs(nil))

	require.Empty(t, app.Workspace.GetSelectedKubeconfigs())
	require.Empty(t, app.Workspace.GetClusterWorkspaceStateForWindow("workspace-1").SelectedKubeconfigs)
	require.Empty(t, app.Workspace.GetClusterWorkspaceStateForWindow("workspace-2").SelectedKubeconfigs)
}

// A tab can close before its connection has begun. Its panels must not outlive it, in
// whichever way it closes.
func TestClosingATabThatNeverConnectedDropsItsPanels(t *testing.T) {
	for name, closeTab := range map[string]func(app *workspaceCoordinatorTestFixture, other string){
		"kubeconfig is gone": func(app *workspaceCoordinatorTestFixture, other string) {
			selection, err := parseKubeconfigSelection(other)
			require.NoError(t, err)
			require.NoError(t, app.Workspace.SetKubeconfigSearchPaths([]string{selection.Path}))
		},
		"another tab stays": func(app *workspaceCoordinatorTestFixture, other string) {
			_ = app.Workspace.SetSelectedKubeconfigs([]string{other}) // the other cluster does not answer
		},
		"last tab": func(app *workspaceCoordinatorTestFixture, _ string) {
			_ = app.Workspace.SetSelectedKubeconfigs(nil)
		},
	} {
		t.Run(name, func(t *testing.T) {
			setTestConfigEnv(t)
			app := newWorkspaceCoordinatorTestFixture(t)
			var tabs []string
			for _, context := range []string{"closing", "other"} {
				selection := kubeconfigSelection{Path: createTempKubeconfig(t, t.TempDir(), "config", context), Context: context}
				app.ClusterRuntime.availableKubeconfigs = append(app.ClusterRuntime.availableKubeconfigs, KubeconfigInfo{Path: selection.Path, Context: context})
				tabs = append(tabs, selection.String())
			}
			app.Workspace.kubeconfigsMu.Lock()
			app.Workspace.setSelectedKubeconfigsLocked(tabs)
			app.Workspace.kubeconfigsMu.Unlock()
			directory, clusterID := app.Workspace.PanelWorkspaceDirectory(), clusterIDOf(tabs[0])
			tab := panelwindow.TabSnapshot{Kind: panelwindow.TabKindObject, PanelID: "pod", ActiveView: "yaml", ObjectRef: panelwindow.ObjectReference{ClusterID: clusterID, Version: "v1", Kind: "Pod", Namespace: "default", Name: "pod"}}
			_, _, err := directory.Open(tab, panelwindow.PanelLocation{Kind: panelwindow.PanelLocationDocked, WindowName: "app-a", GroupID: "right"})
			require.NoError(t, err)

			closeTab(app, tabs[1])
			require.Empty(t, directory.Snapshot(clusterID).Panels)
		})
	}
}

func TestStartupSelectionRestoreUpdatesAnAlreadyRegisteredWorkspaceWindow(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	configPath := createTempKubeconfig(t, t.TempDir(), "config", "prod")
	selection := kubeconfigSelection{Path: configPath, Context: "prod"}.String()
	app.ClusterRuntime.availableKubeconfigs = []KubeconfigInfo{{Path: configPath, Context: "prod"}}
	app.Preferences.appSettings = getDefaultAppSettings()
	app.Preferences.appSettings.SelectedKubeconfigs = []string{selection}
	require.Empty(t, app.Workspace.GetClusterWorkspaceStateForWindow("workspace-1").SelectedKubeconfigs)

	app.Workspace.selectionMutationMu.Lock()
	app.Workspace.restoreKubeconfigSelection()
	app.Workspace.selectionMutationMu.Unlock()

	require.Equal(t, []string{selection}, app.Workspace.GetSelectedKubeconfigs())
	require.Equal(t, []string{selection}, app.Workspace.GetClusterWorkspaceStateForWindow("workspace-1").SelectedKubeconfigs)
}

func TestClosingAWindowsLastTabClearsItsForegroundDemand(t *testing.T) {
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)
	selection := "/tmp/config:prod"
	app.Workspace.kubeconfigsMu.Lock()
	app.Workspace.setSelectedKubeconfigsLocked([]string{selection})
	app.Workspace.kubeconfigsMu.Unlock()
	app.Workspace.GetClusterWorkspaceStateForWindow("workspace-1")
	app.Refresh.SetWindowVisibleCluster("workspace-1", "cluster-a")

	result := app.Workspace.ApplyClusterWorkspace(ClusterWorkspaceCommand{
		WindowID:                  "workspace-1",
		UpdateSelectedKubeconfigs: true,
	})

	require.Empty(t, result.Error)
	require.Empty(t, result.State.VisibleClusterID)
	app.Refresh.governorMu.Lock()
	require.Empty(t, app.Refresh.visibleClustersLocked())
	app.Refresh.governorMu.Unlock()
}

func TestClearKubeconfigSelectionRemovesClusterWorkspaceState(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	app.ClusterRuntime.clusterLifecycle = newSessionLifecycle(app.ClusterRuntime.sessions, nil)
	app.ClusterRuntime.clusterLifecycle.SetState("cluster-a", ClusterStateReady)
	app.ClusterWorkspace.setClusterHealth("cluster-a", ClusterHealthDegraded)
	app.ClusterWorkspace.incrementClusterScopeRevision("cluster-a")
	app.ClusterWorkspace.setClusterPausedAt("cluster-a", 1)
	app.ClusterRuntime.sessions.seedClient("cluster-a", &clusterClients{meta: ClusterMeta{ID: "cluster-a", Name: "Production"}})

	require.NoError(t, app.Workspace.clearKubeconfigSelection())

	state := app.Workspace.GetClusterWorkspaceState()
	require.NotContains(t, state.Clusters, "cluster-a")
	require.Empty(t, app.ClusterRuntime.clusterLifecycle.GetAllStates())

	app.ClusterRuntime.sessions.seedClient("cluster-a", &clusterClients{meta: ClusterMeta{ID: "cluster-a", Name: "Production"}})
	app.ClusterRuntime.clusterLifecycle.SetState("cluster-a", ClusterStateConnected)
	readded := app.Workspace.GetClusterWorkspaceState().Clusters["cluster-a"]
	require.Equal(t, ClusterHealthUnknown, readded.Health)
	require.Zero(t, readded.ScopeRevision)
	require.Zero(t, readded.PausedAt)
}

func TestApplySelectionPruneRemovesClusterWorkspaceState(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	survivor := kubeconfigSelection{Path: "/tmp/config", Context: "staging"}
	clusterB := clusterMetaForSelection(survivor).ID
	app.ClusterRuntime.clusterLifecycle = newSessionLifecycle(app.ClusterRuntime.sessions, nil)
	app.ClusterRuntime.clusterLifecycle.SetState("cluster-a", ClusterStateReady)
	app.ClusterWorkspace.setClusterHealth("cluster-a", ClusterHealthHealthy)
	app.ClusterWorkspace.incrementClusterScopeRevision("cluster-a")
	app.ClusterRuntime.sessions.seedClient("cluster-a", &clusterClients{meta: ClusterMeta{ID: "cluster-a", Name: "Production"}})
	app.ClusterRuntime.clusterLifecycle.SetState(clusterB, ClusterStateReady)
	app.ClusterWorkspace.setClusterHealth(clusterB, ClusterHealthDegraded)
	app.ClusterWorkspace.incrementClusterScopeRevision(clusterB)
	app.ClusterRuntime.sessions.seedClient(clusterB, &clusterClients{meta: ClusterMeta{ID: clusterB, Name: "Staging"}})

	registry := app.ClusterRuntime.sessions
	registry.apiUsageFor(t.Context(), ClusterMeta{ID: "cluster-a"})
	registry.apiUsageFor(t.Context(), ClusterMeta{ID: clusterB})
	app.Workspace.applySelectionPrune([]string{survivor.String()}, []kubeconfigSelection{survivor}, "test")

	state := app.Workspace.GetClusterWorkspaceState()
	require.NotContains(t, state.Clusters, "cluster-a")
	require.Equal(t, ClusterStateReady, state.Clusters[clusterB].Lifecycle)
	require.Equal(t, ClusterHealthDegraded, state.Clusters[clusterB].Health)
	require.Equal(t, uint64(1), state.Clusters[clusterB].ScopeRevision)
	require.Equal(t, map[string]ClusterLifecycleState{clusterB: ClusterStateReady}, app.ClusterRuntime.clusterLifecycle.GetAllStates())
	diagnostics, err := app.ClusterRuntime.GetKubernetesAPIClientDiagnostics()
	require.NoError(t, err)
	require.Len(t, diagnostics, 1)
	require.Equal(t, clusterB, diagnostics[0].ClusterID)
}

func TestApplyClusterWorkspaceReturnsAuthoritativeActivationState(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	app.Workspace.selectedKubeconfigs = []string{"/tmp/config:prod"}
	prod := clusterIDOf("/tmp/config:prod")
	app.ClusterRuntime.sessions.seedClient(prod, &clusterClients{meta: ClusterMeta{ID: prod, Name: "Production"}})
	app.ClusterRuntime.clusterLifecycle = newSessionLifecycle(app.ClusterRuntime.sessions, nil)
	app.ClusterRuntime.clusterLifecycle.SetState(prod, ClusterStateReady)
	app.Refresh.governorApplied[prod] = system.TierForeground
	app.Refresh.governorPlanned[prod] = system.TierForeground

	result := app.Workspace.ApplyClusterWorkspace(ClusterWorkspaceCommand{VisibleClusterID: prod})
	require.Empty(t, result.Error)
	require.Equal(t, prod, result.State.VisibleClusterID)
	require.Equal(t, ClusterStateReady, result.State.Clusters[prod].Lifecycle)
}

func requireWorkspaceResult(t *testing.T, result <-chan ClusterWorkspaceResult) {
	t.Helper()
	select {
	case got := <-result:
		require.Empty(t, got.Error)
	case <-time.After(time.Second):
		t.Fatal("workspace command did not complete after releasing the selection mutation boundary")
	}
}

// A rejected selection comes back with its status, so the frontend shows the
// reason instead of an unclassified failure; the state still comes back too.
func TestApplyClusterWorkspaceReportsARejectedSelectionWithItsStatus(t *testing.T) {
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)
	app.Workspace.GetClusterWorkspaceStateForWindow("workspace-1")

	result := app.Workspace.ApplyClusterWorkspace(ClusterWorkspaceCommand{
		WindowID:                  "workspace-1",
		SelectedKubeconfigs:       []string{":prod"},
		UpdateSelectedKubeconfigs: true,
	})

	require.NotNil(t, result.Error)
	require.Equal(t, errorstatus.ReasonBadRequest, result.Error.Reason)
	require.Empty(t, result.State.SelectedKubeconfigs)
}

func TestSearchPathChangeNotifiesWindowsAfterPruningMembership(t *testing.T) {
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)
	app.Workspace.kubeconfigsMu.Lock()
	app.Workspace.setSelectedKubeconfigsLocked([]string{"/tmp/config:prod"})
	app.Workspace.kubeconfigsMu.Unlock()
	app.Workspace.GetClusterWorkspaceStateForWindow("workspace-1")
	app.Workspace.GetClusterWorkspaceStateForWindow("workspace-2")
	var selections [][]string
	app.Workspace.emitEventFn = func(name string, _ ...interface{}) {
		if name == kubeconfigAvailableChangedEventName {
			for _, window := range []string{"workspace-1", "workspace-2"} {
				state := app.Workspace.GetClusterWorkspaceStateForWindow(window)
				selections = append(selections, state.SelectedKubeconfigs)
			}
		}
	}
	require.NoError(t, app.Workspace.SetKubeconfigSearchPaths([]string{t.TempDir()}))
	require.Len(t, selections, 2)
	require.Empty(t, selections[0])
	require.Empty(t, selections[1])
}
