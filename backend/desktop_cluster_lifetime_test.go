//go:build !headless

package backend

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/luxury-yacht/app/backend/nodemaintenance"
	"github.com/luxury-yacht/app/backend/resources/types"
	"github.com/luxury-yacht/app/internal/panelwindow"
	"github.com/stretchr/testify/require"
)

func TestShutdownCleansRuntimeOperationsForActiveClusters(t *testing.T) {
	app := newDesktopWorkspaceTestFixture(t)
	operations := app.Operations
	setTestAppRuntimeReady(t, app.Lifecycle, context.Background())
	clusterID := fmt.Sprintf("shutdown-%s", t.Name())
	app.ClusterRuntime.sessions.seedClients(map[string]*clusterClients{
		clusterID: {meta: ClusterMeta{ID: clusterID, Name: "Cluster"}},
	})
	operations.shellSessions = map[string]*shellSession{
		"shell-a": {id: "shell-a", clusterID: clusterID},
	}
	operations.portForwardSessions = map[string]*portForwardSessionInternal{
		"pf-a": {
			PortForwardSession: PortForwardSession{ID: "pf-a", ClusterID: clusterID, Status: "active"},
			stopChan:           make(chan struct{}),
		},
	}
	operations.registerRuntimeOperation(runtimeOperationFromShellSession(operations.shellSessions["shell-a"]), func(reason string) error {
		return operations.shellSessionLifecycle().closeForRuntime("shell-a", reason)
	})
	operations.registerRuntimeOperation(runtimeOperationFromPortForward(operations.portForwardSessions["pf-a"]), func(reason string) error {
		return operations.portForwardLifecycle().stopForRuntime("pf-a", reason)
	})
	store := app.NodeMaintenanceStore
	activeDrain, err := store.StartDrainForClusterIfIdle("node-a-"+t.Name(), types.DrainNodeOptions{}, clusterID, "Cluster")
	require.NoError(t, err)
	operations.registerRuntimeOperation(runtimeOperationFromDrainJob(activeDrain), func(reason string) error {
		store.CancelDrainForClusterLifecycle(activeDrain.ID, clusterID, reason)
		return nil
	})

	require.NoError(t, app.Lifecycle.ServiceShutdown())

	require.Equal(t, 0, operations.GetClusterShellSessionCount(clusterID))
	require.Equal(t, 0, operations.GetClusterPortForwardCount(clusterID))
	cancelledDrain, ok := store.JobForCluster(activeDrain.ID, clusterID)
	require.True(t, ok)
	require.Equal(t, nodemaintenance.DrainStatusCancelled, cancelledDrain.Status)
}

func TestCloseClusterViewKeepsSharedRuntimeUntilTheLastViewCloses(t *testing.T) {
	setTestConfigEnv(t)
	app := newDesktopWorkspaceTestFixture(t)
	coordinator := app.Workspace
	app.ClusterRuntime.initializeClusterLifecycle()
	app.ClusterRuntime.setClusterLifecycleState(clusterIDOf("/tmp/config:prod"), ClusterStateReady)
	app.ClusterRuntime.sessions.apiUsageFor(t.Context(), ClusterMeta{ID: clusterIDOf("/tmp/config:prod")}).record(200, time.Now())
	coordinator.kubeconfigsMu.Lock()
	coordinator.setSelectedKubeconfigsLocked([]string{"/tmp/config:prod"})
	coordinator.kubeconfigsMu.Unlock()
	coordinator.GetClusterWorkspaceStateForWindow("app-a")
	coordinator.GetClusterWorkspaceStateForWindow("app-b")
	tab := panelwindow.TabSnapshot{Kind: panelwindow.TabKindObject, PanelID: "pod", ActiveView: "yaml", ObjectRef: panelwindow.ObjectReference{ClusterID: clusterIDOf("/tmp/config:prod"), Version: "v1", Kind: "Pod", Namespace: "default", Name: "pod"}}
	_, _, err := coordinator.PanelWorkspaceDirectory().Open(tab, panelwindow.PanelLocation{Kind: panelwindow.PanelLocationDocked, WindowName: "app-a", GroupID: "right"})
	require.NoError(t, err)
	require.NoError(t, app.Lifecycle.CloseClusterView(t.Context(), coordinator.testViewClose("app-a", clusterIDOf("/tmp/config:prod"))))
	require.Empty(t, coordinator.WindowClusterIDs("app-a"))
	require.Equal(t, []string{clusterIDOf("/tmp/config:prod")}, coordinator.WindowClusterIDs("app-b"))
	require.Equal(t, []string{"/tmp/config:prod"}, coordinator.GetSelectedKubeconfigs())
	diagnostics, err := app.ClusterRuntime.GetKubernetesAPIClientDiagnostics()
	require.NoError(t, err)
	require.Len(t, diagnostics, 1, "a peer still owns the API client diagnostics")
	require.Equal(t, int64(1), diagnostics[0].TotalRequests)
	require.Equal(t, panelwindow.PanelLocationRetained, coordinator.PanelWorkspaceDirectory().Snapshot(clusterIDOf("/tmp/config:prod")).Panels[0].Location.Kind)
	require.Error(t, coordinator.closeTestView("app-a", clusterIDOf("/tmp/config:prod")))
	require.Error(t, coordinator.closeTestView("app-b", "foreign"))
	require.NoError(t, coordinator.closeTestView("app-b", clusterIDOf("/tmp/config:prod")))
	require.Empty(t, coordinator.GetSelectedKubeconfigs())
	require.True(t, coordinator.waitForSelectionMutationIdle(time.Second))
	diagnostics, err = app.ClusterRuntime.GetKubernetesAPIClientDiagnostics()
	require.NoError(t, err)
	require.Empty(t, diagnostics)
}
