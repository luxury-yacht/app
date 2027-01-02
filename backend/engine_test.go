package backend

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/luxury-yacht/app/backend/internal/errorstatus"
	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/ingest/ingesttest"
	"github.com/luxury-yacht/app/backend/refresh/snapshot"
	"github.com/luxury-yacht/app/backend/refresh/streammux"
	"github.com/luxury-yacht/app/backend/resourcemodel"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/clientcmd"
)

func TestHeadlessWorkspaceRequiresExplicitContextsBeforeConnecting(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()
	single := writeTestKubeconfig(t, server.URL)
	multi := writeTestKubeconfig(t, server.URL)
	config, err := clientcmd.LoadFromFile(multi)
	require.NoError(t, err)
	config.Contexts["second"] = config.Contexts[config.CurrentContext].DeepCopy()
	require.NoError(t, clientcmd.WriteToFile(*config, multi))
	engine, err := OpenEngine(t.Context(), EngineOptions{
		ProfileDir: t.TempDir(), KubeconfigPaths: []string{single, multi},
	})
	require.NoError(t, err)
	defer engine.Close()
	explicit := kubeconfigSelection{Path: multi, Context: "second"}.String()
	for _, tabs := range [][]string{{multi}, {single}, {explicit, single}} {
		result := engine.ApplyClusterWorkspace(ClusterWorkspaceCommand{
			WindowID: "one", UpdateSelectedKubeconfigs: true, SelectedKubeconfigs: tabs,
		})
		require.NotNil(t, result.Error)
		require.Equal(t, errorstatus.ReasonBadRequest, result.Error.Reason)
		require.Empty(t, result.State.SelectedKubeconfigs)
		require.Empty(t, engine.GetClusterWorkspaceState().SelectedKubeconfigs)
	}
	engine.Close()
	require.Zero(t, requests.Load())
}

func TestHeadlessEngineOpensOnlyRequestedClustersAndRetiresTheirClients(t *testing.T) {
	setTestConfigEnv(t)
	t.Setenv("KUBECONFIG", "")
	config, api := engineKubeconfig(t)
	selection := kubeconfigSelection{Path: config, Context: "test-context"}
	id := clusterMetaForSelection(selection).ID
	target := resourcemodel.ResourceRef{ClusterID: id, Group: "", Version: "v1", Kind: "Pod", Namespace: "default", Name: "web"}
	options := EngineOptions{ProfileDir: t.TempDir(), KubeconfigPaths: []string{config}}
	engine, err := OpenEngine(t.Context(), options)
	require.NoError(t, err)
	t.Cleanup(engine.Close)
	_, err = engine.GetPodContainers(target)
	require.Error(t, err)
	_, err = engine.SelectCluster(config, "missing")
	require.Error(t, err)
	selected, err := engine.SelectCluster(config, selection.Context)
	require.NoError(t, err)
	require.Equal(t, id, selected)
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		containers, err := engine.GetPodContainers(target)
		require.NoError(c, err)
		require.Len(c, containers, 1)
		require.Equal(c, "app", containers[0].Name)
	}, 8*time.Second, 20*time.Millisecond)
	scope := refresh.Scope{ClusterID: id, Selector: refresh.ClusterSelector()}
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		snap, err := engine.ReadSnapshot(t.Context(), "namespaces", scope)
		require.NoError(c, err)
		list := snap.Payload.(snapshot.NamespaceSnapshot)
		require.Len(c, list.Namespaces, 1)
		require.Equal(c, id, list.Namespaces[0].Ref.ClusterID)
		require.Equal(c, "default", list.Namespaces[0].Ref.Name)
	}, 8*time.Second, 100*time.Millisecond)
	sub, err := engine.WatchQuery(t.Context(), "namespaces", scope)
	require.NoError(t, err)
	defer sub.Cancel()
	awaitList := func(size int) snapshot.NamespaceSnapshot {
		t.Helper()
		deadline := time.After(5 * time.Second)
		for {
			select {
			case msg, ok := <-sub.Updates:
				require.True(t, ok)
				require.Equal(t, "namespaces", msg.Domain)
				require.Equal(t, id, msg.ClusterID)
				require.Nil(t, msg.ErrorDetails)
				require.NotNil(t, msg.Result)
				result := msg.Result.Payload.(snapshot.NamespaceSnapshot)
				if len(result.Namespaces) == size {
					return result
				}
			case <-deadline:
				t.Fatal("namespace watch did not deliver the updated list")
			}
		}
	}
	require.Equal(t, "default", awaitList(1).Namespaces[0].Ref.Name)
	api.Create(t, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "created"}})
	names := []string{}
	for _, ns := range awaitList(2).Namespaces {
		require.Equal(t, id, ns.Ref.ClusterID)
		names = append(names, ns.Ref.Name)
	}
	require.ElementsMatch(t, []string{"default", "created"}, names)
	diagnostics, err := engine.GetKubernetesAPIClientDiagnostics()
	require.NoError(t, err)
	require.Len(t, diagnostics, 1)
	require.Equal(t, id, diagnostics[0].ClusterID)
	engine.Close()
	select {
	case reason := <-sub.Drops:
		require.Equal(t, streammux.DropReasonClosed, reason)
	case <-time.After(time.Second):
		t.Fatal("engine closed without retiring the subscription")
	}
	_, err = engine.SelectCluster(config, selection.Context)
	require.ErrorIs(t, err, context.Canceled)
	_, err = engine.ReadSnapshot(t.Context(), "namespaces", scope)
	require.Error(t, err)
	_, err = engine.WatchQuery(t.Context(), "namespaces", scope)
	require.Error(t, err)
	diagnostics, err = engine.GetKubernetesAPIClientDiagnostics()
	require.NoError(t, err)
	require.Empty(t, diagnostics)
	require.Empty(t, engine.GetClusterWorkspaceState().Clusters[id].Lifecycle)
	_, err = engine.GetPodContainers(target)
	require.Error(t, err)
	reopened, err := OpenEngine(t.Context(), options)
	require.NoError(t, err)
	defer reopened.Close()
	require.Empty(t, reopened.GetClusterWorkspaceState().SelectedKubeconfigs)
	_, err = reopened.GetPodContainers(target)
	require.Error(t, err)
}

func TestHeadlessAuthEventCanReadTheWorkspace(t *testing.T) {
	var engine *HeadlessEngine
	var err error
	observed := make(chan string, 1)
	engine, err = OpenEngine(t.Context(), EngineOptions{
		ProfileDir: t.TempDir(),
		EmitEvent: func(_ context.Context, name string, _ ...interface{}) {
			if name != clusterAuthRecoveringEventName {
				return
			}
			// Host code commonly reacts to a notification by reading current state.
			// Bound the read so a lock regression does not hang engine shutdown.
			state := make(chan string, 1)
			go func() { state <- engine.GetClusterWorkspaceState().Clusters["alpha"].Auth.State }()
			select {
			case value := <-state:
				observed <- value
			case <-time.After(time.Second):
				observed <- "blocked"
			}
		},
	})
	require.NoError(t, err)
	defer engine.Close()
	runtime := engine.core.ClusterRuntime
	meta := ClusterMeta{ID: "alpha", Name: "Alpha"}
	manager := runtime.createClusterAuthManager(meta)
	manager.SetRecoveryTest(func() error { return context.DeadlineExceeded })
	runtime.sessions.seedClient(meta.ID, &clusterClients{meta: meta, authManager: manager})
	reportTestAuthFailure(manager, "credentials expired")
	select {
	case state := <-observed:
		require.Equal(t, "recovering", state)
	case <-time.After(2 * time.Second):
		t.Fatal("missing recovery event")
	}
}

func TestHeadlessEngineRejectsCanceledStartup(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	engine, err := OpenEngine(ctx, EngineOptions{})
	require.ErrorIs(t, err, context.Canceled)
	require.Nil(t, engine)
}

func TestHeadlessSelectionQueuedAtShutdownCannotCommitToTheProfile(t *testing.T) {
	path := writeTestKubeconfig(t, "https://127.0.0.1:1")
	engine, err := OpenEngine(t.Context(), EngineOptions{ProfileDir: t.TempDir(), KubeconfigPaths: []string{path}})
	require.NoError(t, err)
	t.Cleanup(engine.Close)
	workspace := engine.core.Workspace
	workspace.selectionMutationMu.Lock()
	done := make(chan error, 1)
	go func() {
		_, err := engine.SelectCluster(path, "test-context")
		done <- err
	}()
	queued := assert.Eventually(t, func() bool { return workspace.selectionWaiting.Load() > 0 }, time.Second, time.Millisecond)
	closed := closeEngineDuringSelection(t, engine)
	workspace.selectionMutationMu.Unlock()
	<-closed
	require.True(t, queued)
	require.ErrorIs(t, <-done, context.Canceled)
	require.Empty(t, engine.GetClusterWorkspaceState().SelectedKubeconfigs)
	require.Empty(t, engine.core.Preferences.SelectedKubeconfigs())
}

func closeEngineDuringSelection(t *testing.T, engine *HeadlessEngine) <-chan struct{} {
	t.Helper()
	closed := make(chan struct{})
	go func() {
		engine.Close()
		close(closed)
	}()
	select {
	case <-engine.core.ClusterRuntime.context().Done():
	case <-time.After(2 * time.Second):
		t.Error("shutdown did not cancel selection work")
	}
	return closed
}

func TestHeadlessCloseWaitsForAdmittedProfileWrite(t *testing.T) {
	path := writeTestKubeconfig(t, "https://127.0.0.1:1")
	profile := t.TempDir()
	engine, err := OpenEngine(t.Context(), EngineOptions{ProfileDir: profile, KubeconfigPaths: []string{path}})
	require.NoError(t, err)
	t.Cleanup(engine.Close)
	// Hold the settings writer between membership publication and persistence.
	preferences := engine.core.Preferences
	preferences.loadMu.Lock()
	done := make(chan error, 1)
	go func() {
		_, err := engine.SelectCluster(path, "test-context")
		done <- err
	}()
	assert.Eventually(t, func() bool {
		return len(engine.GetClusterWorkspaceState().SelectedKubeconfigs) > 0
	}, time.Second, time.Millisecond)
	closed := closeEngineDuringSelection(t, engine)
	select {
	case <-closed:
		t.Error("profile released while its previous owner can still write")
	case <-time.After(50 * time.Millisecond):
	}
	preferences.loadMu.Unlock()
	<-closed
	require.ErrorIs(t, <-done, context.Canceled)
	reopened, err := OpenEngine(t.Context(), EngineOptions{ProfileDir: profile})
	require.NoError(t, err)
	defer reopened.Close()
	require.Equal(t, []string{kubeconfigSelection{Path: path, Context: "test-context"}.String()}, reopened.core.Preferences.SelectedKubeconfigs())
}

func TestReadingHeadlessWindowStatusDoesNotRetainOtherWindowsClusters(t *testing.T) {
	path, _ := engineKubeconfig(t)
	engine, err := OpenEngine(t.Context(), EngineOptions{ProfileDir: t.TempDir(), KubeconfigPaths: []string{path}})
	require.NoError(t, err)
	defer engine.Close()
	id, err := engine.SelectCluster(path, "test-context")
	require.NoError(t, err)
	require.Equal(t, id, engine.GetClusterWorkspaceStateForWindow("headless").VisibleClusterID)
	observer := engine.GetClusterWorkspaceStateForWindow("observer")
	visibility := engine.ApplyClusterWorkspace(ClusterWorkspaceCommand{WindowID: "observer", VisibleClusterID: id})
	require.Nil(t, visibility.Error)
	closed := engine.ApplyClusterWorkspace(ClusterWorkspaceCommand{WindowID: "headless", UpdateSelectedKubeconfigs: true})
	require.Nil(t, closed.Error)
	require.Empty(t, engine.GetClusterWorkspaceState().SelectedKubeconfigs)
	require.Empty(t, observer.SelectedKubeconfigs)
	require.Empty(t, visibility.State.SelectedKubeconfigs)
}

func TestUnscopedWorkspaceSelectionCannotCloseAnotherWindowsTabs(t *testing.T) {
	path, _ := engineKubeconfig(t)
	engine, err := OpenEngine(t.Context(), EngineOptions{ProfileDir: t.TempDir(), KubeconfigPaths: []string{path}})
	require.NoError(t, err)
	defer engine.Close()
	_, err = engine.SelectCluster(path, "test-context")
	require.NoError(t, err)
	selected := engine.GetClusterWorkspaceState().SelectedKubeconfigs
	require.Len(t, selected, 1)
	result := engine.ApplyClusterWorkspace(ClusterWorkspaceCommand{UpdateSelectedKubeconfigs: true})
	require.Equal(t, selected, engine.GetClusterWorkspaceState().SelectedKubeconfigs)
	require.NotNil(t, result.Error)
	require.Equal(t, errorstatus.ReasonBadRequest, result.Error.Reason)
	require.Equal(t, selected, result.State.SelectedKubeconfigs)
}

func TestEngineDiscoveryAndStorageAreBoundToTheHost(t *testing.T) {
	setTestConfigEnv(t)
	ctx := t.Context()
	_, err := OpenEngine(ctx, EngineOptions{})
	require.ErrorIs(t, err, os.ErrInvalid)
	_, err = OpenEngine(ctx, EngineOptions{ProfileDir: t.TempDir(), KubeconfigPaths: []string{"~/.kube"}})
	require.ErrorIs(t, err, os.ErrInvalid)

	path := writeTestKubeconfig(t, "https://127.0.0.1:1")
	t.Setenv("KUBECONFIG", path)
	// Neither a process default nor a previous host's search path may expand discovery.
	profile := t.TempDir()
	old := filepath.Join(profile, "settings.json")
	require.NoError(t, os.WriteFile(old, []byte(`{"kubeconfig":{"searchPaths":["`+filepath.ToSlash(path)+`"]}}`), 0600))
	a, err := OpenEngine(ctx, EngineOptions{ProfileDir: profile})
	require.NoError(t, err)
	defer a.Close()
	b, err := OpenEngine(ctx, EngineOptions{ProfileDir: t.TempDir(), KubeconfigPaths: []string{path}})
	require.NoError(t, err)
	defer b.Close()
	_, err = a.SelectCluster(path, "test-context")
	require.Error(t, err)
	inventory, err := a.GetKubeconfigs()
	require.NoError(t, err)
	require.Empty(t, inventory.Kubeconfigs)
	discovered, err := b.GetKubeconfigs()
	require.NoError(t, err)
	require.Len(t, discovered.Kubeconfigs, 1)
	require.Equal(t, path, discovered.Kubeconfigs[0].Path)
	require.NotSame(t, a.WorkspaceDirectory(), b.WorkspaceDirectory())
}

// The source is a local Kubernetes API tracker. Client construction, permission
// requests, reflectors, service routing and subscriptions use application code.
func engineKubeconfig(t *testing.T) (string, *ingesttest.APIServer) {
	t.Helper()
	api := ingesttest.NewAPIServer(t, corev1.SchemeGroupVersion.WithKind("Namespace"), corev1.SchemeGroupVersion.WithKind("Pod"))
	api.Create(t, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "default"}})
	api.Create(t, &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default"},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "app"}}},
	})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/apis/authorization.k8s.io/v1/selfsubjectaccessreviews" {
			// The production client sends protobuf reviews. The tracker fixture
			// reads JSON request bodies, so answer reviews at this boundary.
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"apiVersion":"authorization.k8s.io/v1","kind":"SelfSubjectAccessReview","status":{"allowed":true}}`))
			return
		}
		if r.URL.Path == "/version" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"major":"1","minor":"30","gitVersion":"v1.30.0"}`))
			return
		}
		api.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	config := writeTestKubeconfig(t, server.URL)
	return config, api
}

func TestHeadlessQueriesRejectLossyScopeBeforeLookingUpACluster(t *testing.T) {
	engine, err := OpenEngine(t.Context(), EngineOptions{ProfileDir: t.TempDir()})
	require.NoError(t, err)
	defer engine.Close()
	for _, scope := range []refresh.Scope{
		{ClusterID: "alpha", Selector: refresh.NamespaceSelector("private"), QueryMode: refresh.ScopeQueryCatalog, Query: "limit=1"},
		{ClusterID: "alpha", Selector: refresh.ScopeSelector{Kind: "unknown"}},
		{Selector: refresh.ClusterSelector()},
	} {
		_, readErr := engine.ReadSnapshot(t.Context(), "catalog", scope)
		_, watchErr := engine.WatchQuery(t.Context(), "catalog", scope)
		for _, err := range []error{readErr, watchErr} {
			require.Error(t, err)
			assert.Equal(t, errorstatus.ReasonBadRequest, errorstatus.Classify(err).Reason, "%+v", scope.Selector)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	scope := refresh.Scope{ClusterID: "alpha", Selector: refresh.ClusterSelector()}
	_, err = engine.ReadSnapshot(ctx, "catalog", scope)
	require.ErrorIs(t, err, context.Canceled)
	_, err = engine.WatchQuery(ctx, "catalog", scope)
	require.ErrorIs(t, err, context.Canceled)
}

// A credential helper can outlive cancellation. The other cluster's live
// subscriptions must still retire before the host reuses the profile.
func TestHeadlessCloseRetiresHealthyWatchDespiteStalledSelection(t *testing.T) {
	path, _ := engineKubeconfig(t)
	engine, err := OpenEngine(t.Context(), EngineOptions{ProfileDir: t.TempDir(), KubeconfigPaths: []string{path}})
	require.NoError(t, err)
	t.Cleanup(engine.Close)
	id, err := engine.SelectCluster(path, "test-context")
	require.NoError(t, err)
	scope := refresh.Scope{ClusterID: id, Selector: refresh.ClusterSelector()}
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		_, err := engine.ReadSnapshot(t.Context(), "namespaces", scope)
		require.NoError(c, err)
	}, 8*time.Second, 20*time.Millisecond)
	sub, err := engine.WatchQuery(t.Context(), "namespaces", scope)
	require.NoError(t, err)
	defer sub.Cancel()
	release := make(chan struct{})
	defer close(release)
	engine.core.Workspace.runSelectionWorkInBackground("blocked login", func() error {
		<-release
		return nil
	})
	closed := closeEngineDuringSelection(t, engine)
	select {
	case <-closed:
		select {
		case reason := <-sub.Drops:
			require.Equal(t, streammux.DropReasonClosed, reason)
		case <-time.After(time.Second):
			t.Fatal("healthy subscription survived shutdown")
		}
	case <-time.After(beforeCloseSelectionFlushTimeout + time.Second):
		t.Fatal("shutdown is still waiting on a cancelled connection")
	}
}

func TestClosedHeadlessEngineCannotOverwriteReopenedSelection(t *testing.T) {
	profile := t.TempDir()
	previous, err := OpenEngine(t.Context(), EngineOptions{ProfileDir: profile})
	require.NoError(t, err)
	previous.Close()
	current, err := OpenEngine(t.Context(), EngineOptions{ProfileDir: profile})
	require.NoError(t, err)
	defer current.Close()
	require.NoError(t, current.core.Preferences.SaveSelectedKubeconfigs([]string{"new:current"}))
	require.ErrorIs(t, previous.core.Preferences.SaveSelectedKubeconfigs([]string{"stale:closed"}), context.Canceled)
	current.Close()
	reopened, err := OpenEngine(t.Context(), EngineOptions{ProfileDir: profile})
	require.NoError(t, err)
	defer reopened.Close()
	require.Equal(t, []string{"new:current"}, reopened.core.Preferences.SelectedKubeconfigs())
}
