//go:build !headless

package backend

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/luxury-yacht/app/backend/internal/errorstatus"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

func TestStartupClusterConnectionUsesExistingClusterClients(t *testing.T) {
	setTestConfigEnv(t)
	// Startup launches real refresh workers, which require a REST transport.
	// A typed fake client has a nil RESTClient and can panic inside ListWatch.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/version" {
			fmt.Fprint(w, `{"major":"1","minor":"30"}`)
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
		fmt.Fprint(w, `{"apiVersion":"v1","kind":"Status","status":"Failure","reason":"ServiceUnavailable","code":503}`)
	}))
	defer server.Close()
	// QPS -1 disables client-go's default 5 QPS limiter. Startup primes dozens of
	// access reviews through this client, which the default throttled for ~30 s.
	client, err := kubernetes.NewForConfig(&rest.Config{Host: server.URL, QPS: -1})
	require.NoError(t, err)
	app := NewApplicationRuntime(nil)
	t.Cleanup(app.Refresh.teardownRefreshSubsystem)
	app.AppLogs = NewAppLogService(NewLogger(10))
	setTestAppRuntimeReady(t, app.Lifecycle, context.Background())

	// Seed a selection and client pool so startup uses the existing cluster client.
	configPath := "/tmp/config"
	app.ClusterRuntime.availableKubeconfigs = []KubeconfigInfo{{
		Name:    "config",
		Path:    configPath,
		Context: "ctx",
	}}
	app.Workspace.selectedKubeconfigs = []string{configPath + ":ctx"}
	clusterID := clusterMetaForSelection(kubeconfigSelection{Path: configPath, Context: "ctx"}).ID
	app.ClusterRuntime.sessions.seedClients(map[string]*clusterClients{
		clusterID: {
			meta:              ClusterMeta{ID: clusterID, Name: "ctx"},
			kubeconfigPath:    configPath,
			kubeconfigContext: "ctx",
			client:            client,
			dynamicClient:     dynamicfake.NewSimpleDynamicClient(runtime.NewScheme()),
		},
	})

	requireAwaitsItsCluster(t, app, clusterID)
	require.Same(t, client, app.ClusterRuntime.clusterClientsForID(clusterID).client)
	app.Refresh.teardownRefreshSubsystem()
}

// requireAwaitsItsCluster connects at startup to a cluster that answers nothing.
// It must not count as connected, nor as an application failure.
func requireAwaitsItsCluster(t *testing.T, app *ApplicationRuntime, clusterID string) {
	t.Helper()
	app.ClusterRuntime.clusterLifecycle = newSessionLifecycle(app.ClusterRuntime.sessions, nil)
	status := errorstatus.Classify(app.Workspace.connectSelectedClustersAtStartup(context.Background()))
	require.Equal(t, errorstatus.ReasonClusterNotReady, status.Reason, status.Message)
	require.True(t, status.Expected)
	require.Equal(t, ClusterStateReconnecting, app.ClusterRuntime.clusterLifecycleState(clusterID))
}

func TestStartupClusterConnectionFromKubeconfigPath(t *testing.T) {
	setTestConfigEnv(t)
	kubeconfig := `
apiVersion: v1
clusters:
- cluster:
    server: https://127.0.0.1
  name: test
contexts:
- context:
    cluster: test
    user: test-user
  name: test
current-context: test
kind: Config
preferences: {}
users:
- name: test-user
  user:
    token: dummy
`
	file := t.TempDir() + "/config"
	if err := os.WriteFile(file, []byte(kubeconfig), 0o644); err != nil {
		t.Fatalf("failed to write kubeconfig: %v", err)
	}

	app := NewApplicationRuntime(nil)
	app.AppLogs = NewAppLogService(NewLogger(10))
	setTestAppRuntimeReady(t, app.Lifecycle, context.Background())
	app.ClusterRuntime.availableKubeconfigs = []KubeconfigInfo{{
		Name:    "config",
		Path:    file,
		Context: "test",
	}}
	app.Workspace.selectedKubeconfigs = []string{file + ":test"}

	clusterID := clusterMetaForSelection(kubeconfigSelection{Path: file, Context: "test"}).ID
	requireAwaitsItsCluster(t, app, clusterID)
	clients := app.ClusterRuntime.clusterClientsForID(clusterID)
	if clients == nil || clients.client == nil || clients.restConfig == nil {
		t.Fatalf("expected cluster clients and restConfig to be initialized")
	}
	app.Refresh.teardownRefreshSubsystem()
}
