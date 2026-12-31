package backend

import (
	"context"
	"testing"
	"time"

	"github.com/luxury-yacht/app/backend/internal/authstate"
	"github.com/luxury-yacht/app/backend/internal/errorstatus"
	"github.com/luxury-yacht/app/backend/internal/preferenceschema"
	"github.com/luxury-yacht/app/backend/objectcatalog"
	"github.com/luxury-yacht/app/backend/refresh/telemetry"
	"github.com/luxury-yacht/app/backend/resourcemodel"
	"github.com/luxury-yacht/app/backend/resources/common"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	cgofake "k8s.io/client-go/kubernetes/fake"
)

func TestResourceGatewayNarrowCollaboratorDefaultsAndDelegation(t *testing.T) {
	var nilGateway *ResourceGateway
	if nilGateway.CtxOrBackground() == nil {
		t.Fatal("nil gateway must provide a background context")
	}
	if _, _, err := nilGateway.resolveClusterDependencies("cluster-a"); err == nil {
		t.Fatal("nil gateway must reject cluster resolution")
	}
	if _, ok := nilGateway.resourceDependenciesForClusterID("cluster-a"); ok {
		t.Fatal("nil gateway must not return resource dependencies")
	}
	nilGateway.clearCaches()

	recorder := telemetry.NewRecorder()
	catalog := objectcatalog.NewService(objectcatalog.Dependencies{
		Common:    common.Dependencies{KubernetesClient: cgofake.NewClientset()},
		ClusterID: "cluster-a",
	}, nil)
	refreshProjection := newRefreshResourceProjection(&clusterSessions{})
	refreshProjection.publishCatalogEntry("cluster-a", &objectCatalogEntry{service: catalog, meta: ClusterMeta{ID: "cluster-a"}})
	refreshProjection.publishTelemetry(recorder)
	gateway := newResourceGateway(resourceGatewayDependencies{
		resolveClusterDependencies: func(clusterID string) (common.Dependencies, string, error) {
			return common.Dependencies{ClusterID: clusterID}, clusterID, nil
		},
		resourceDependenciesForClusterID: func(clusterID string) (common.Dependencies, bool) {
			return common.Dependencies{ClusterID: clusterID}, true
		},
		context:     func() context.Context { return nil },
		logger:      NewLogger(10),
		clusterName: func(string) string { return "Cluster A" },
		resourceResolverForCluster: func(clusterID string) common.ResourceResolver {
			return clusterRuntimeResourceResolver{clusterID: clusterID, catalogService: func(string) *objectcatalog.Service { return catalog }}
		},
		refreshProjection: refreshProjection,
	})

	if gateway.CtxOrBackground() == nil {
		t.Fatal("nil collaborator context must fall back to background")
	}
	deps, selectionKey, err := gateway.resolveClusterDependencies("cluster-a")
	if err != nil || selectionKey != "cluster-a" || deps.ClusterID != "cluster-a" || deps.ResourceResolver == nil {
		t.Fatalf("resolved dependencies = (%+v, %q, %v)", deps, selectionKey, err)
	}
	if deps, ok := gateway.resourceDependenciesForClusterID("cluster-a"); !ok || deps.ClusterID != "cluster-a" || deps.ResourceResolver == nil {
		t.Fatalf("resource dependencies = (%+v, %t)", deps, ok)
	}
	if got := gateway.objectCatalogServiceForCluster("cluster-a"); got != catalog {
		t.Fatalf("catalog service = %p, want %p", got, catalog)
	}
	if entries := gateway.snapshotObjectCatalogEntries(); entries == nil {
		t.Fatal("catalog entries collaborator was not used")
	}
	if _, ok := gateway.telemetrySummary(); !ok {
		t.Fatal("catalog telemetry collaborator was not used")
	}
	if got := gateway.clusterNameForID("cluster-a"); got != "Cluster A" {
		t.Fatalf("cluster name = %q", got)
	}
	gateway.clearCaches()

	resolver := clusterRuntimeResourceResolver{}
	if _, ok, err := resolver.ResolveResourceForGVK(context.Background(), corev1.SchemeGroupVersion.WithKind("Pod")); err != nil || ok {
		t.Fatalf("resolver without catalog = (ok=%t, err=%v)", ok, err)
	}
}

func TestRefreshCoordinatorPublishesCatalogAndTelemetryToResourceProjection(t *testing.T) {
	refresh := newRefreshCoordinatorTestFixture(t).Refresh
	catalog := objectcatalog.NewService(objectcatalog.Dependencies{
		Common:    common.Dependencies{KubernetesClient: cgofake.NewClientset()},
		ClusterID: "cluster-a",
	}, nil)
	entry := &objectCatalogEntry{service: catalog, meta: ClusterMeta{ID: "cluster-a"}}
	recorder := telemetry.NewRecorder()

	refresh.storeObjectCatalogEntry("cluster-a", entry)
	refresh.setTelemetryRecorder(recorder)
	require.Same(t, catalog, refresh.resourceProjection.objectCatalogServiceForCluster("cluster-a"))
	require.Same(t, recorder, refresh.resourceProjection.currentTelemetry())

	refresh.removeObjectCatalogEntry("cluster-a", nil)
	refresh.setTelemetryRecorder(nil)
	require.Nil(t, refresh.resourceProjection.objectCatalogServiceForCluster("cluster-a"))
	require.Nil(t, refresh.resourceProjection.currentTelemetry())
}

func TestResourceGatewayUsesDefaultAndLiveRuntimePolicies(t *testing.T) {
	defaultGateway := newResourceGateway(resourceGatewayDependencies{})
	if got := defaultGateway.permissionFetchPolicy.Concurrency(); got != preferenceschema.DefaultPermissionSSRRFetchConcurrency {
		t.Fatalf("default permission concurrency = %d, want %d", got, preferenceschema.DefaultPermissionSSRRFetchConcurrency)
	}
	if got := defaultGateway.withResourcePolicies(common.Dependencies{}, "cluster-a").ContainerLogsPerScopeTargetLimit; got != preferenceschema.DefaultObjPanelLogsTargetPerScopeLimit {
		t.Fatalf("default container-log limit = %d, want %d", got, preferenceschema.DefaultObjPanelLogsTargetPerScopeLimit)
	}

	permissionPolicy := NewPermissionFetchPolicy(3)
	containerLogsPolicy := NewContainerLogsSelectionPolicy(7)
	gateway := newResourceGateway(resourceGatewayDependencies{
		permissionFetchPolicy:        permissionPolicy,
		containerLogsSelectionPolicy: containerLogsPolicy,
	})
	if got := gateway.permissionFetchPolicy.Concurrency(); got != 3 {
		t.Fatalf("configured permission concurrency = %d, want 3", got)
	}
	if got := gateway.withResourcePolicies(common.Dependencies{}, "cluster-a").ContainerLogsPerScopeTargetLimit; got != 7 {
		t.Fatalf("configured container-log limit = %d, want 7", got)
	}

	permissionPolicy.SetPermissionFetchConcurrency(1)
	containerLogsPolicy.SetContainerLogsPerScopeLimit(2)
	if got := gateway.permissionFetchPolicy.Concurrency(); got != 1 {
		t.Fatalf("live permission concurrency = %d, want 1", got)
	}
	if got := gateway.withResourcePolicies(common.Dependencies{}, "cluster-a").ContainerLogsPerScopeTargetLimit; got != 2 {
		t.Fatalf("live container-log limit = %d, want 2", got)
	}
}

func TestResourceGatewayResumesRequestsAfterAuthRecovery(t *testing.T) {
	const clusterID = "cluster-auth-recovery"
	resume := make(chan struct{})
	manager := authstate.New(authstate.Config{MaxAttempts: 1, RecoveryTest: func() error {
		<-resume
		return nil
	}})
	defer manager.Shutdown()
	client := cgofake.NewClientset(&corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default"},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "app"}}},
	})
	fixture := newRefreshCoordinatorTestFixture(t)
	fixture.ClusterRuntime.sessions.seedClient(clusterID, &clusterClients{
		meta:        ClusterMeta{ID: clusterID, Name: "Recovered"},
		client:      client,
		authManager: manager,
	})

	reportTestAuthFailure(manager, "expired credentials")
	ref := resourcemodel.ResourceRef{ClusterID: clusterID, Version: "v1", Kind: "Pod", Namespace: "default", Name: "web"}
	_, err := fixture.Resources.GetPodContainers(ref)
	close(resume)
	require.Equal(t, errorstatus.ReasonCredentialsRejected, errorstatus.Classify(err).Reason)
	require.Eventually(t, manager.IsValid, time.Second, time.Millisecond)
	containers, err := fixture.Resources.GetPodContainers(ref)
	if err != nil {
		t.Fatalf("request after auth recovery: %v", err)
	}
	if len(containers) != 1 || containers[0].Name != "app" {
		t.Fatalf("request after auth recovery returned %#v", containers)
	}
}
