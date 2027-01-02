package backend

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	cgofake "k8s.io/client-go/kubernetes/fake"

	"github.com/luxury-yacht/app/backend/internal/authstate"
	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/snapshot"
	"github.com/luxury-yacht/app/backend/refresh/system"
)

type instantClientRuntime struct{ workspaceClusterRuntime }

func (r *instantClientRuntime) buildClusterClientsWithContext(_ context.Context, selection kubeconfigReading, meta ClusterMeta) (*clusterClients, error) {
	return &clusterClients{
		meta: meta, kubeconfigPath: selection.Path, kubeconfigContext: selection.Context,
		client: cgofake.NewClientset(),
	}, nil
}

// Two search folders can each hold a file named "config" with a "default"
// context. Each tab must act on its own cluster, whichever tabs are open.
func TestSameNamedKubeconfigsKeepSeparateClusters(t *testing.T) {
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)
	setTestAppRuntimeReady(t, app.signals, context.Background())
	original := newRefreshSubsystemWithServices
	newRefreshSubsystemWithServices = func(_ context.Context, cfg system.Config) (*system.Subsystem, error) {
		return &system.Subsystem{
			Manager: refresh.NewManager(nil, nil, nil, nil, nil),
			SnapshotService: stubSnapshotService{build: func(_ context.Context, domain, scope string) (*refresh.Snapshot, error) {
				return &refresh.Snapshot{Domain: domain, Scope: scope, Payload: snapshot.NamespaceSnapshot{WorkloadReadiness: snapshot.NamespaceWorkloadReady}}, nil
			}},
			ClusterMeta:        snapshot.ClusterMeta{ClusterID: cfg.ClusterID, ClusterName: cfg.ClusterName},
			NamespacesDoorbell: &system.NamespacesDoorbellObserver{},
		}, nil
	}
	t.Cleanup(func() { newRefreshSubsystemWithServices = original })
	t.Cleanup(app.Refresh.teardownRefreshSubsystem)

	prodDir, devDir := t.TempDir(), t.TempDir()
	prod, dev := filepath.Join(prodDir, "config"), filepath.Join(devDir, "config")
	writeMultiContextKubeconfig(t, prod, []string{"default"})
	writeMultiContextKubeconfig(t, dev, []string{"default"})
	require.NoError(t, app.Workspace.SetKubeconfigSearchPaths([]string{prodDir, devDir}))
	app.Workspace.clusterRuntime = &instantClientRuntime{workspaceClusterRuntime: app.Workspace.clusterRuntime}

	open := func(selections ...string) {
		t.Helper()
		result := app.Workspace.ApplyClusterWorkspace(ClusterWorkspaceCommand{
			WindowID: "app-a", UpdateSelectedKubeconfigs: true, SelectedKubeconfigs: selections,
		})
		require.Empty(t, result.Error)
		require.True(t, app.Workspace.waitForSelectionMutationIdle(2*time.Second))
	}
	clusterID := func(path string) string {
		return clusterMetaForSelection(kubeconfigSelection{Path: path, Context: "default"}).ID
	}
	requireReaches := func(path string) {
		t.Helper()
		deps, _, err := app.ClusterRuntime.resolveClusterDependencies(clusterID(path))
		require.NoError(t, err)
		require.Equal(t, path, deps.SelectedKubeconfig)
	}

	open(prod + ":default")
	open(prod+":default", dev+":default")
	requireReaches(prod)
	requireReaches(dev)

	open(dev + ":default")
	requireReaches(dev)

	// The frontend receives the same IDs the backend uses.
	discovered, err := app.ClusterRuntime.GetKubeconfigs()
	require.NoError(t, err)
	sent := map[string]string{}
	for _, config := range discovered.Kubeconfigs {
		sent[config.Path] = config.ClusterID
	}
	require.Equal(t, map[string]string{prod: clusterID(prod), dev: clusterID(dev)}, sent)

	// Saved settings are keyed by the ID, so neither search order nor another
	// file appearing or disappearing may change it.
	prodID, devID := clusterID(prod), clusterID(dev)
	require.NoError(t, app.Workspace.SetKubeconfigSearchPaths([]string{devDir, prodDir}))
	require.Equal(t, []string{prodID, devID}, []string{clusterID(prod), clusterID(dev)})
	require.NoError(t, os.Remove(prod))
	require.NoError(t, app.ClusterRuntime.discoverKubeconfigs())
	require.Equal(t, []string{prodID, devID}, []string{clusterID(prod), clusterID(dev)})
	requireReaches(dev)
}

// Cluster IDs are hashes, so any text a person reads has to name the cluster.
func TestClusterTextNamesTheClusterInsteadOfItsID(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	app.ClusterRuntime.availableKubeconfigs = []KubeconfigInfo{
		{Name: "config", Path: "/work/config", Context: "prod"},
		{Name: "config", Path: "/home/config", Context: "prod"},
		{Name: "config", Path: "/home/config", Context: "dev"},
	}
	var events []ClusterAuthEvent
	app.ClusterRuntime.emitEvent = func(name string, args ...interface{}) {
		if name == clusterAuthFailedEventName {
			events = append(events, args[0].(ClusterAuthEvent))
		}
	}
	work, home := clusterIDOf("/work/config:prod"), clusterIDOf("/home/config:prod")

	// Two files that share a name and context are told apart by folder.
	require.Equal(t, "/work/config:prod", app.ClusterRuntime.clusterLabelForID(work))
	require.Equal(t, "/home/config:prod", app.ClusterRuntime.clusterLabelForID(home))
	require.Equal(t, "config:dev", app.ClusterRuntime.clusterLabelForID(clusterIDOf("/home/config:dev")))

	_, _, err := app.ClusterRuntime.resolveClusterDependencies(work)
	require.ErrorContains(t, err, "/work/config:prod")

	// Credentials are first rejected while the cluster is still connecting.
	app.ClusterRuntime.initializeClusterLifecycle()
	app.ClusterRuntime.setClusterLifecycleState(work, ClusterStateConnecting)
	manager := app.ClusterRuntime.createClusterAuthManager(ClusterMeta{ID: work})
	defer manager.Shutdown()
	app.ClusterRuntime.handleClusterAuthStateChange(work, manager, authstate.StateInvalid, authstate.FailureDiagnostic{Reason: "401"})
	require.Len(t, events, 1)
	require.Equal(t, "prod", events[0].ClusterName)
}
