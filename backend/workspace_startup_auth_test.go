package backend

import (
	"context"
	"testing"
	"time"

	"github.com/luxury-yacht/app/backend/internal/authstate"
	"github.com/stretchr/testify/require"
)

func TestStartupPanelBookkeepingPreservesAuthenticationResults(t *testing.T) {
	for _, action := range []string{"release-absent", "retain", "release-retained", "open-peer", "close-peer", "move-cluster", "cancel-move", "auth-recovering"} {
		t.Run(action, func(t *testing.T) {
			setTestConfigEnv(t)
			app := newWorkspaceCoordinatorTestFixture(t)
			selections := []string{"/tmp/config:expired", "/tmp/config:healthy"}
			app.ClusterRuntime.availableKubeconfigs = []KubeconfigInfo{
				{Name: "config", Path: "/tmp/config", Context: "expired"},
				{Name: "config", Path: "/tmp/config", Context: "healthy"},
			}
			settings := defaultSettingsFile()
			settings.Kubeconfig.Selected = selections
			require.NoError(t, app.Preferences.saveSettingsFile(settings))
			_, startupCtx, err := app.Workspace.initializeSelectedClustersAtStartup()
			require.NoError(t, err)
			app.Workspace.GetClusterWorkspaceStateForWindow("workspace-1")
			if action == "release-retained" {
				app.Workspace.panelSelections = map[string]string{"panel-workspace:" + clusterIDOf("/tmp/config:expired"): selections[0]}
			}

			started := make(chan struct{}, 2)
			resume := make(chan struct{})
			app.Workspace.kubeClientInitializer = func(ctx context.Context) error {
				selected, err := app.Workspace.selectedKubeconfigSelections()
				if err != nil {
					return err
				}
				return app.Workspace.syncClusterClientPoolWithBuilder(ctx, selected,
					func(_ context.Context, selection kubeconfigSelection, meta ClusterMeta) (*clusterClients, error) {
						started <- struct{}{}
						<-resume
						manager := authstate.New(authstate.Config{MaxAttempts: 0})
						t.Cleanup(manager.Shutdown)
						if selection.Context == "expired" {
							manager.ReportFailure("SSO token has expired")
						}
						return &clusterClients{meta: meta, kubeconfigPath: selection.Path,
							kubeconfigContext: selection.Context, client: createHealthyClient(), authManager: manager}, nil
					})
			}
			connected := make(chan error, 1)
			go func() { connected <- app.Workspace.connectSelectedClustersAtStartup(startupCtx) }()
			for range 2 {
				select {
				case <-started:
				case <-time.After(time.Second):
					close(resume)
					t.Fatal("startup did not begin both client builds")
				}
			}

			switch action {
			case "auth-recovering":
				app.Workspace.consumeClusterRuntimeIntent(ClusterRuntimeIntent{
					Kind: ClusterRuntimeIntentAuthRebuild, ClusterID: clusterIDOf("/tmp/config:expired"), Generation: 1,
					AuthState: authstate.StateRecovering,
				})
				require.Eventually(t, func() bool {
					app.Workspace.selectionMutationDrainMu.Lock()
					defer app.Workspace.selectionMutationDrainMu.Unlock()
					return app.Workspace.selectionMutationPending > 0
				}, time.Second, time.Millisecond)
			case "retain":
				err = app.Workspace.RetainPanelCluster("panel-workspace:"+clusterIDOf("/tmp/config:expired"), clusterIDOf("/tmp/config:expired"))
			case "open-peer":
				result := app.Workspace.ApplyClusterWorkspace(ClusterWorkspaceCommand{
					WindowID: "workspace-2", UpdateSelectedKubeconfigs: true, SelectedKubeconfigs: selections,
				})
				require.Empty(t, result.Error)
			case "close-peer":
				app.Workspace.GetClusterWorkspaceStateForWindow("workspace-2")
				app.Workspace.ReleaseWorkspaceWindow("workspace-1")
			case "move-cluster", "cancel-move":
				_, err = app.Workspace.StageClusterViewTransfer("workspace-1", "workspace-2", clusterIDOf("/tmp/config:expired"))
				if err == nil && action == "move-cluster" {
					if _, err = app.Workspace.PanelWorkspaceDirectory().BeginViewTransfer("move-cluster", "workspace-1", "workspace-2", clusterIDOf("/tmp/config:expired")); err == nil {
						err = app.Workspace.CommitClusterViewTransfer("workspace-1", "workspace-2", clusterIDOf("/tmp/config:expired"), "move-cluster")
					}
				} else if err == nil {
					err = app.Workspace.CancelClusterViewTransfer("workspace-2", clusterIDOf("/tmp/config:expired"))
				}
			default:
				err = app.Workspace.ReleasePanelCluster("panel-workspace:" + clusterIDOf("/tmp/config:expired"))
			}
			close(resume)
			connectionErr := <-connected
			require.True(t, app.Workspace.waitForSelectionMutationIdle(time.Second))
			require.NoError(t, err)
			require.NoError(t, startupCtx.Err(), "unchanged cluster selections must preserve startup connection work")
			require.NoError(t, connectionErr, "panel bookkeeping must not discard startup authentication results")
			state := app.Workspace.GetClusterWorkspaceState()
			require.Equal(t, selections, state.SelectedKubeconfigs)
			require.Equal(t, "invalid", state.Clusters[clusterIDOf("/tmp/config:expired")].Auth.State)
			require.Equal(t, "SSO token has expired", state.Clusters[clusterIDOf("/tmp/config:expired")].Auth.Reason)
			require.Equal(t, "valid", state.Clusters[clusterIDOf("/tmp/config:healthy")].Auth.State)
		})
	}
}

func TestRemovingStartupSelectionCancelsBuildAndRejectsItsLateClient(t *testing.T) {
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)
	selection := "/tmp/config:removed"
	app.ClusterRuntime.availableKubeconfigs = []KubeconfigInfo{{Name: "config", Path: "/tmp/config", Context: "removed"}}
	settings := defaultSettingsFile()
	settings.Kubeconfig.Selected = []string{selection}
	require.NoError(t, app.Preferences.saveSettingsFile(settings))
	_, startupCtx, err := app.Workspace.initializeSelectedClustersAtStartup()
	require.NoError(t, err)
	app.Workspace.GetClusterWorkspaceStateForWindow("workspace-1")
	started, resume := make(chan struct{}), make(chan struct{})
	app.Workspace.kubeClientInitializer = func(ctx context.Context) error {
		return app.Workspace.syncClusterClientPoolWithBuilder(ctx, []kubeconfigSelection{{Path: "/tmp/config", Context: "removed"}}, func(_ context.Context, selection kubeconfigSelection, meta ClusterMeta) (*clusterClients, error) {
			close(started)
			<-resume
			return &clusterClients{meta: meta, kubeconfigPath: selection.Path, kubeconfigContext: selection.Context, client: createHealthyClient()}, nil
		})
	}
	connected := make(chan error, 1)
	go func() { connected <- app.Workspace.connectSelectedClustersAtStartup(startupCtx) }()
	<-started
	result := app.Workspace.ApplyClusterWorkspace(ClusterWorkspaceCommand{WindowID: "workspace-1", UpdateSelectedKubeconfigs: true, SelectedKubeconfigs: []string{}})
	close(resume)
	<-connected
	require.Empty(t, result.Error)
	require.ErrorIs(t, startupCtx.Err(), context.Canceled)
	require.Empty(t, app.Workspace.GetSelectedKubeconfigs())
	require.NotContains(t, app.Workspace.GetClusterWorkspaceState().Clusters, clusterIDOf("/tmp/config:removed"))
	require.Empty(t, app.ClusterRuntime.clusterClients)
}
