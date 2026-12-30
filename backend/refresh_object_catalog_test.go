package backend

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"
	"unsafe"

	"github.com/luxury-yacht/app/backend/internal/config"
	"github.com/luxury-yacht/app/backend/internal/errorstatus"
	"github.com/luxury-yacht/app/backend/kind/streamrows"
	"github.com/luxury-yacht/app/backend/objectcatalog"
	"github.com/luxury-yacht/app/backend/refresh/domain"
	"github.com/luxury-yacht/app/backend/refresh/ingest"
	refreshpermissions "github.com/luxury-yacht/app/backend/refresh/permissions"
	"github.com/luxury-yacht/app/backend/refresh/resourcestream"
	"github.com/luxury-yacht/app/backend/refresh/snapshot"
	"github.com/luxury-yacht/app/backend/refresh/system"
	"github.com/luxury-yacht/app/backend/refresh/telemetry"
	"github.com/luxury-yacht/app/backend/resourcemodel"
	"github.com/luxury-yacht/app/backend/resources/common"
	"github.com/stretchr/testify/require"
	authorizationv1 "k8s.io/api/authorization/v1"
	apiextensionsfake "k8s.io/apiextensions-apiserver/pkg/client/clientset/clientset/fake"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	fakediscovery "k8s.io/client-go/discovery/fake"
	"k8s.io/client-go/dynamic/fake"
	cgofake "k8s.io/client-go/kubernetes/fake"
	cgotesting "k8s.io/client-go/testing"
)

func TestCatalogFinalizerBridgeProjectsArbitraryKindsIntoAttention(t *testing.T) {
	registry := domain.New()
	stream := resourcestream.NewManager(nil, nil, snapshot.ClusterMeta{ClusterID: "cluster-a", ClusterName: "A"}, nil)
	t.Cleanup(stream.Stop)
	index, err := snapshot.RegisterClusterAttentionDomain(
		registry, snapshot.ClusterAttentionPermissions{},
		snapshot.ClusterMeta{ClusterID: "cluster-a", ClusterName: "A"}, nil,
		snapshot.ClusterAttentionOptions{}, stream,
	)
	require.NoError(t, err)

	updates := make(chan objectcatalog.SubsetUpdate, 1)
	blockers := []objectcatalog.FinalizerBlocker{{
		Ref: resourcemodel.ResourceRef{
			ClusterID: "cluster-a", Group: "example.com", Version: "v1", Kind: "Widget", Resource: "widgets",
			Namespace: "default", Name: "sample", UID: "widget-uid",
		},
		DeletionTimestamp: time.Now().Add(-time.Minute).UnixMilli(),
	}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		runCatalogSubsetBridge(ctx, updates, func() []objectcatalog.FinalizerBlocker { return blockers }, index.ReplaceFinalizerBlockers)
	}()

	updates <- objectcatalog.SubsetUpdate{Revision: 1}
	require.Eventually(t, func() bool { return len(index.Snapshot()) == 1 }, time.Second, time.Millisecond)
	require.Equal(t, "Widget", index.Snapshot()[0].Ref.Kind)

	cancel()
	require.Eventually(t, func() bool {
		select {
		case <-done:
			return true
		default:
			return false
		}
	}, time.Second, time.Millisecond)
}

func TestCatalogFinalizerBridgeStopsForUnavailableInputs(t *testing.T) {
	registry := domain.New()
	stream := resourcestream.NewManager(nil, nil, snapshot.ClusterMeta{ClusterID: "cluster-a"}, nil)
	t.Cleanup(stream.Stop)
	index, err := snapshot.RegisterClusterAttentionDomain(
		registry, snapshot.ClusterAttentionPermissions{},
		snapshot.ClusterMeta{ClusterID: "cluster-a"}, nil,
		snapshot.ClusterAttentionOptions{}, stream,
	)
	require.NoError(t, err)

	closedUpdates := make(chan objectcatalog.SubsetUpdate)
	close(closedUpdates)

	runCatalogSubsetBridge(context.Background(), closedUpdates, func() []objectcatalog.FinalizerBlocker {
		t.Fatal("a closed update channel must not read blocker state")
		return nil
	}, index.ReplaceFinalizerBlockers)
	runCatalogSubsetBridge[objectcatalog.FinalizerBlocker](context.Background(), nil, nil, nil)
}

func catalogLifecycleTestApp(t *testing.T, tier system.ResourceTier, cooled bool) (*workspaceCoordinatorTestFixture, catalogTarget) {
	t.Helper()
	const clusterID = "cluster-a:context-a"
	app := newWorkspaceCoordinatorTestFixture(t)
	setTestAppRuntimeReady(t, app.Lifecycle, context.Background())
	app.Refresh.governorPlanned = map[string]system.ResourceTier{clusterID: tier}
	app.Refresh.governorApplied = map[string]system.ResourceTier{clusterID: tier}

	kubeClient := cgofake.NewClientset()
	apiExtensionsClient := apiextensionsfake.NewSimpleClientset()
	checker := refreshpermissions.NewCheckerWithReview(clusterID, time.Minute, func(context.Context, string, string, string, string) (bool, error) {
		return true, nil
	})
	grants := refreshpermissions.NewGrants(checker)
	app.ClusterRuntime.clusterClients = make(map[string]*clusterClients)
	app.ClusterRuntime.clusterClients[clusterID] = &clusterClients{
		meta:                ClusterMeta{ID: clusterID, Name: "Cluster A"},
		kubeconfigPath:      "/p/a",
		kubeconfigContext:   "context-a",
		client:              kubeClient,
		apiextensionsClient: apiExtensionsClient,
		dynamicClient:       fake.NewSimpleDynamicClient(runtime.NewScheme()),
	}
	subsystem := &system.Subsystem{
		PermissionGrants: grants,
		IngestManager: ingest.NewIngestManager(
			streamrows.ClusterMeta{ClusterID: clusterID, ClusterName: "Cluster A"},
			kubeClient,
			apiExtensionsClient,
			nil,
		),
	}
	subsystem.Cooled.Store(cooled)
	app.Refresh.setRefreshSubsystem(clusterID, subsystem)
	app.ClusterRuntime.availableKubeconfigs = []KubeconfigInfo{{
		Name:    "cluster-a",
		Path:    "/p/a",
		Context: "context-a",
	}}
	app.Workspace.selectedKubeconfigs = []string{(kubeconfigSelection{Path: "/p/a", Context: "context-a"}).String()}
	t.Cleanup(func() { app.Refresh.stopObjectCatalogForCluster(clusterID) })
	return app, catalogTarget{
		selection: kubeconfigSelection{Path: "/p/a", Context: "context-a"},
		meta:      ClusterMeta{ID: clusterID, Name: "Cluster A"},
	}
}

func TestStartObjectCatalogForTargetSkipsCooledSubsystem(t *testing.T) {
	app, target := catalogLifecycleTestApp(t, system.TierCold, true)

	err := app.Refresh.startObjectCatalogForTarget(target)

	require.NoError(t, err)
	require.Nil(t, app.Refresh.objectCatalogServiceForCluster(target.meta.ID), "a Cold cluster must not start catalog API work against stopped feeds")
}

func TestStartObjectCatalogForTargetStartsForForegroundSubsystem(t *testing.T) {
	app, target := catalogLifecycleTestApp(t, system.TierForeground, false)

	err := app.Refresh.startObjectCatalogForTarget(target)

	require.NoError(t, err)
	require.NotNil(t, app.Refresh.objectCatalogServiceForCluster(target.meta.ID), "a live cluster must start its catalog")
}

func TestWorkspaceCatalogReconciliationPreservesRetainedClusterCatalog(t *testing.T) {
	app, target := catalogLifecycleTestApp(t, system.TierForeground, false)
	require.NoError(t, app.Refresh.startObjectCatalogForTarget(target))
	previous := app.Refresh.snapshotObjectCatalogEntries()[0]
	// This is the final phase shared by selection changes and startup. A tab
	// changing elsewhere must not withdraw a retained cluster's catalog route.
	app.Workspace.startObjectCatalog()
	require.Same(t, previous.service, app.Refresh.objectCatalogServiceForCluster(target.meta.ID))
	select {
	case <-previous.done:
		t.Fatal("selection reconciliation retired the retained cluster's catalog")
	default:
	}
}

func TestCatalogWaitsForRebuiltIngestStoreBeforeFirstCollection(t *testing.T) {
	app, target := catalogLifecycleTestApp(t, system.TierForeground, false)
	clients := app.ClusterRuntime.clusterClientsForID(target.meta.ID)
	kubeClient, ok := clients.client.(*cgofake.Clientset)
	require.True(t, ok)
	allowSelfSubjectAccessReviews(kubeClient)
	kubeClient.Discovery().(*fakediscovery.FakeDiscovery).Resources = []*metav1.APIResourceList{{
		GroupVersion: "v1",
		APIResources: []metav1.APIResource{{
			Name: "configmaps", Kind: "ConfigMap", Namespaced: true, Verbs: []string{"list", "watch"},
		}},
	}}

	require.NoError(t, app.Refresh.startObjectCatalogForTarget(target))
	service := app.Refresh.objectCatalogServiceForCluster(target.meta.ID)
	require.NotNil(t, service)
	require.Never(t, func() bool {
		return service.Health().Status != objectcatalog.HealthStateUnknown
	}, 300*time.Millisecond, 10*time.Millisecond,
		"catalog collection must wait for rebuilt ingest stores instead of publishing a partial sync")

	subsystem := app.Refresh.getRefreshSubsystem(target.meta.ID)
	require.NotNil(t, subsystem)
	configMapStore := subsystem.IngestManager.StoreFor(schema.GroupVersionResource{Version: "v1", Resource: "configmaps"})
	require.NotNil(t, configMapStore)
	require.NoError(t, configMapStore.Replace(nil, "1"))
	require.Eventually(t, func() bool {
		return service.Health().Status == objectcatalog.HealthStateOK
	}, 3*time.Second, 10*time.Millisecond,
		"catalog should complete its first collection after the ingest store syncs")
}

// A namespace-only identity is forbidden from the cluster-wide ReplicaSet, HPA
// and Event lists. Catalog startup must still publish the rows the identity can
// read instead of waiting forever for stores that can never fill.
func TestCatalogStartsForNamespaceScopedIdentityDeniedClusterWideReflectors(t *testing.T) {
	const namespace = "team-a"
	app, target := catalogLifecycleTestApp(t, system.TierForeground, false)
	app.Refresh.allowedNamespaces = func(string) ([]string, error) { return []string{namespace}, nil }
	clients := app.ClusterRuntime.clusterClientsForID(target.meta.ID)
	kube := clients.client.(*cgofake.Clientset)
	// Only a custom resource in the scope namespace is granted. Denying every
	// registry kind keeps ingest reflectors, which fake typed REST clients cannot
	// run, skipped.
	kube.PrependReactor("create", "selfsubjectaccessreviews", func(action cgotesting.Action) (bool, runtime.Object, error) {
		review := action.(cgotesting.CreateAction).GetObject().(*authorizationv1.SelfSubjectAccessReview)
		attributes := review.Spec.ResourceAttributes
		review.Status.Allowed = attributes != nil && attributes.Namespace == namespace && attributes.Resource == "widgets"
		return true, review, nil
	})
	kube.PrependReactor("list", "*", func(action cgotesting.Action) (bool, runtime.Object, error) {
		if action.GetNamespace() != "" {
			return false, nil, nil
		}
		return true, nil, apierrors.NewForbidden(action.GetResource().GroupResource(), "", errors.New("namespace-only identity"))
	})
	kube.Discovery().(*fakediscovery.FakeDiscovery).Resources = []*metav1.APIResourceList{{
		GroupVersion: "example.com/v1",
		APIResources: []metav1.APIResource{{
			Name: "widgets", Kind: "Widget", Namespaced: true, Verbs: []string{"list", "watch"},
		}},
	}}
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	widgetGVR := schema.GroupVersionResource{Group: "example.com", Version: "v1", Resource: "widgets"}
	widget := &unstructured.Unstructured{}
	widget.SetGroupVersionKind(schema.GroupVersionKind{Group: "example.com", Version: "v1", Kind: "Widget"})
	widget.SetNamespace(namespace)
	widget.SetName("web-5d9f")
	widget.SetUID("widget-uid")
	clients.dynamicClient = fake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
		map[schema.GroupVersionResource]string{widgetGVR: "WidgetList"}, widget)

	subsystem, err := system.NewSubsystemWithServices(context.Background(), system.Config{
		KubernetesClient: kube, APIExtensionsClient: clients.apiextensionsClient, DynamicClient: clients.dynamicClient,
		ClusterID: target.meta.ID, ClusterName: target.meta.Name, Logger: app.AppLogs.Logger(),
		AllowedNamespaces:     []string{namespace},
		ObjectDetailsProvider: app.Resources.objectDetailProvider(), NodeMaintenanceStore: app.NodeMaintenanceStore,
	})
	require.NoError(t, err)
	app.Refresh.setRefreshSubsystem(target.meta.ID, subsystem)
	t.Cleanup(func() {
		app.Refresh.stopObjectCatalogForCluster(target.meta.ID)
		cancel()
		subsystem.ResourceStream.Stop()
		subsystem.IngestManager.Stop()
	})
	subsystem.IngestManager.Start(ctx)

	require.NoError(t, app.Refresh.startObjectCatalogForTarget(target))
	service := app.Refresh.objectCatalogServiceForCluster(target.meta.ID)
	require.NotNil(t, service)
	query := objectcatalog.QueryOptions{Namespaces: []string{namespace}}
	require.Eventuallyf(t, func() bool {
		return service.Health().Status == objectcatalog.HealthStateOK && service.Query(query).TotalItems == 1
	}, 3*time.Second, 10*time.Millisecond,
		"catalog must publish the namespace's Widget; health %+v", service.Health())
	ref := service.Query(query).Items[0].Ref
	require.Equal(t, target.meta.ID, ref.ClusterID)
	require.Equal(t, "Widget", ref.Kind)
	require.Equal(t, namespace, ref.Namespace)
	require.Equal(t, "web-5d9f", ref.Name)
}

type catalogStartingGovernorExecutor struct {
	app    *workspaceCoordinatorTestFixture
	target catalogTarget
}

func (e *catalogStartingGovernorExecutor) ensureRunning(string) bool {
	return e.app.Refresh.startObjectCatalogForTarget(e.target) == nil &&
		e.app.Refresh.objectCatalogServiceForCluster(e.target.meta.ID) != nil
}

func (e *catalogStartingGovernorExecutor) teardown(string) bool {
	_ = e.app.Refresh.startObjectCatalogForTarget(e.target)
	return e.app.Refresh.objectCatalogServiceForCluster(e.target.meta.ID) == nil
}

func TestReconcileGovernorPublishesForegroundPlanBeforeStartingCatalog(t *testing.T) {
	app, target := catalogLifecycleTestApp(t, system.TierCold, false)
	app.Refresh.governorVisible = target.meta.ID
	app.Refresh.governorMRU = []string{target.meta.ID}

	app.Refresh.reconcileGovernorWith(&catalogStartingGovernorExecutor{app: app, target: target})

	require.NotNil(t, app.Refresh.objectCatalogServiceForCluster(target.meta.ID),
		"the catalog start inside the re-warm executor must observe the planned live tier")
	require.Equal(t, system.TierForeground, app.Refresh.governorApplied[target.meta.ID])
}

func TestReconcileGovernorPublishesColdPlanBeforeTeardownStarts(t *testing.T) {
	app, target := catalogLifecycleTestApp(t, system.TierBackground, false)
	app.Refresh.governorPolicy = system.GovernorPolicy{KeepLive: 0}
	app.Refresh.governorMRU = []string{target.meta.ID}

	app.Refresh.reconcileGovernorWith(&catalogStartingGovernorExecutor{app: app, target: target})

	require.Nil(t, app.Refresh.objectCatalogServiceForCluster(target.meta.ID),
		"catalog work started during teardown must observe the planned Cold tier")
	require.Equal(t, system.TierCold, app.Refresh.governorApplied[target.meta.ID])
}

func TestGovernorEnsureRunningStartsMissingCatalogForLiveCluster(t *testing.T) {
	app, target := catalogLifecycleTestApp(t, system.TierForeground, false)
	require.Nil(t, app.Refresh.objectCatalogServiceForCluster(target.meta.ID))

	reachedLiveTier := app.Refresh.realGovernorExecutor().ensureRunning(target.meta.ID)

	require.True(t, reachedLiveTier)
	require.NotNil(t, app.Refresh.objectCatalogServiceForCluster(target.meta.ID),
		"a live tier is incomplete until the cluster object catalog is running")
}

func TestStopObjectCatalogCancelsAndResets(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	app.AppLogs = NewAppLogService(NewLogger(10))

	cancelCalled := 0
	done := make(chan struct{}, 1)
	done <- struct{}{}
	app.Refresh.storeObjectCatalogEntry("cluster-a", &objectCatalogEntry{
		service: &objectcatalog.Service{},
		cancel:  func() { cancelCalled++ },
		done:    done,
	})
	app.Refresh.setTelemetryRecorder(telemetry.NewRecorder())

	app.Refresh.stopObjectCatalog()

	if cancelCalled != 1 {
		t.Fatalf("expected cancel to be invoked once, got %d", cancelCalled)
	}
	if app.Refresh.objectCatalogServiceForCluster("cluster-a") != nil {
		t.Fatalf("expected catalog references to be cleared")
	}

	summary := app.Refresh.currentTelemetryRecorder().SnapshotSummary()
	if summary.Catalog != nil && summary.Catalog.Enabled {
		t.Fatalf("expected catalog telemetry to be disabled")
	}
}

func TestCatalogReplacementStopsPreviousRun(t *testing.T) {
	app, target := catalogLifecycleTestApp(t, system.TierForeground, false)
	require.NoError(t, app.Refresh.startObjectCatalogForTarget(target))
	previous := app.Refresh.snapshotObjectCatalogEntries()[0]
	require.NoError(t, app.Refresh.startObjectCatalogForTarget(target))
	require.NotSame(t, previous.service, app.Refresh.objectCatalogServiceForCluster(target.meta.ID))
	select {
	case <-previous.done:
	default:
		t.Fatal("replacing a catalog must cancel and join its previous run")
	}
}

func TestCatalogStopsOnlyWithOwningGeneration(t *testing.T) {
	app, target := catalogLifecycleTestApp(t, system.TierForeground, false)
	owner := app.Refresh.getRefreshSubsystem(target.meta.ID)
	require.NoError(t, app.Refresh.startObjectCatalogForTarget(target))
	entry := app.Refresh.snapshotObjectCatalogEntries()[0]
	other := &objectcatalog.Service{}
	app.Refresh.storeObjectCatalogEntry("cluster-b", &objectCatalogEntry{service: other})

	app.Refresh.stopRefreshGeneration(target.meta.ID, &system.Subsystem{})
	require.Same(t, entry.service, app.Refresh.objectCatalogServiceForCluster(target.meta.ID),
		"retiring another generation must preserve the catalog's owner")
	app.Refresh.stopRefreshGeneration(target.meta.ID, owner)
	require.Nil(t, app.Refresh.objectCatalogServiceForCluster(target.meta.ID))
	require.Nil(t, app.Refresh.resourceProjection.objectCatalogServiceForCluster(target.meta.ID))
	require.Same(t, other, app.Refresh.objectCatalogServiceForCluster("cluster-b"))
	select {
	case <-entry.done:
	default:
		t.Fatal("catalog survived retirement of its feed generation")
	}
}

func TestStopObjectCatalogDoesNotBlockForeverWaitingForDone(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	app.AppLogs = NewAppLogService(NewLogger(10))

	cancelCalled := make(chan struct{})
	app.Refresh.storeObjectCatalogEntry("cluster-a", &objectCatalogEntry{
		service: &objectcatalog.Service{},
		cancel:  func() { close(cancelCalled) },
		done:    make(chan struct{}),
	})

	returned := make(chan struct{})
	go func() {
		app.Refresh.stopObjectCatalog()
		close(returned)
	}()

	select {
	case <-cancelCalled:
	case <-time.After(100 * time.Millisecond):
		t.Fatal("expected catalog stop to cancel the running catalog")
	}

	select {
	case <-returned:
	case <-time.After(config.RefreshShutdownTimeout + 500*time.Millisecond):
		t.Fatal("stopObjectCatalog blocked waiting for catalog done")
	}
}

func TestCatalogDoorbellBridgeBroadcastsCatalogSource(t *testing.T) {
	manager := resourcestream.NewManager(nil, nil, snapshot.ClusterMeta{ClusterID: "cluster-a", ClusterName: "Cluster A"}, nil)
	selector, err := resourcestream.ParseStreamSelector("cluster-a", "catalog", "")
	require.NoError(t, err)
	sub, err := manager.SubscribeSelector(selector)
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	updates := make(chan objectcatalog.StreamingUpdate, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		runCatalogDoorbellBridge(ctx, updates, manager)
	}()

	updates <- objectcatalog.StreamingUpdate{Ready: true}

	select {
	case update := <-sub.Updates:
		require.Equal(t, "catalog", update.Domain)
		require.Equal(t, "", update.Scope)
		require.Equal(t, resourcestream.SourceCatalog, update.Source)
		require.Equal(t, resourcestream.SignalChanged, update.Signal)
		require.Equal(t, "1", update.Version)
		require.Equal(t, "cluster-a", update.ClusterID)
	case <-time.After(time.Second):
		t.Fatal("expected catalog doorbell update")
	}

	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("catalog doorbell bridge did not stop")
	}
}

func TestGetCatalogDiagnosticsCombinesTelemetryAndServiceState(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	app.AppLogs = NewAppLogService(NewLogger(10))
	app.Refresh.storeObjectCatalogEntry("cluster-a", &objectCatalogEntry{
		service: &objectcatalog.Service{},
	})
	app.Refresh.setTelemetryRecorder(telemetry.NewRecorder())

	app.Refresh.currentTelemetryRecorder().RecordCatalog(true, 7, 3, 1500*time.Millisecond, nil)

	diag, err := app.Resources.GetCatalogDiagnostics()
	if err != nil {
		t.Fatalf("GetCatalogDiagnostics returned error: %v", err)
	}
	if !diag.Enabled {
		t.Fatalf("expected diagnostics to report enabled catalog")
	}
	if diag.ItemCount != 7 || diag.ResourceCount != 3 {
		t.Fatalf("unexpected counts: %#v", diag)
	}
	if diag.LastSyncMs == 0 || diag.LastSuccessMs == 0 {
		t.Fatalf("expected sync timings to be populated")
	}
	if diag.Status != "success" {
		t.Fatalf("expected status success, got %s", diag.Status)
	}
}

func TestMergeCatalogHealthFillsOnlyMissingTelemetry(t *testing.T) {
	health := &CatalogHealth{
		Status: "degraded", ConsecutiveFailures: 3, LastSyncMs: 20, LastSuccessMs: 10,
		LastError: "partial collection", Stale: true, FailedResources: 2,
	}
	diag := &CatalogDiagnostics{Status: "disabled"}
	mergeCatalogHealth(diag, health)
	require.Same(t, health, diag.Health)
	require.Equal(t, "degraded", diag.Status)
	require.Equal(t, 3, diag.ConsecutiveFailures)
	require.Equal(t, int64(20), diag.LastSyncMs)
	require.Equal(t, int64(10), diag.LastSuccessMs)
	require.Equal(t, "partial collection", diag.LastError)
	require.True(t, diag.Stale)
	require.Equal(t, 2, diag.FailedResources)

	diag = &CatalogDiagnostics{
		Status: "success", ConsecutiveFailures: 1, LastSyncMs: 40, LastSuccessMs: 30,
		LastError: "telemetry error", Stale: true, FailedResources: 4,
	}
	mergeCatalogHealth(diag, health)
	require.Equal(t, "success", diag.Status)
	require.Equal(t, 1, diag.ConsecutiveFailures)
	require.Equal(t, int64(40), diag.LastSyncMs)
	require.Equal(t, int64(30), diag.LastSuccessMs)
	require.Equal(t, "telemetry error", diag.LastError)
	require.Equal(t, 4, diag.FailedResources)
}

func TestSnapshotObjectCatalogEntriesSortsByClusterID(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	entryA := &objectCatalogEntry{meta: ClusterMeta{ID: "cluster-a"}}
	entryB := &objectCatalogEntry{meta: ClusterMeta{ID: "cluster-b"}}

	app.Refresh.objectCatalogEntries = map[string]*objectCatalogEntry{
		"b":   entryB,
		"a":   entryA,
		"nil": nil,
	}

	entries := app.Refresh.snapshotObjectCatalogEntries()
	if len(entries) != 3 {
		t.Fatalf("expected 3 entries, got %d", len(entries))
	}
	if entries[0] != entryA || entries[1] != entryB {
		t.Fatalf("expected sorted entries, got %#v", entries)
	}
	if entries[2] != nil {
		t.Fatalf("expected nil entry at the end")
	}
}

func TestCatalogNamespaceGroupsFiltersAndMapsNamespaces(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)

	withNamespaces := objectcatalog.NewService(objectcatalog.Dependencies{}, nil)
	setCatalogServiceNamespaces(t, withNamespaces, []string{"default", "kube-system"})

	app.Refresh.objectCatalogEntries = map[string]*objectCatalogEntry{
		"cluster-a": {
			service: withNamespaces,
			meta: ClusterMeta{
				ID:   "cluster-a",
				Name: "Cluster A",
			},
		},
		"cluster-b": {
			service: objectcatalog.NewService(objectcatalog.Dependencies{}, nil),
			meta: ClusterMeta{
				ID:   "cluster-b",
				Name: "Cluster B",
			},
		},
		"cluster-c": {
			service: withNamespaces,
			meta: ClusterMeta{
				ID:   "",
				Name: "Cluster C",
			},
		},
		"cluster-d": nil,
	}

	groups := app.Refresh.catalogNamespaceGroups()
	if len(groups) != 1 {
		t.Fatalf("expected 1 namespace group, got %d", len(groups))
	}
	group := groups[0]
	if group.ClusterID != "cluster-a" || group.ClusterName != "Cluster A" {
		t.Fatalf("unexpected cluster metadata: %#v", group)
	}
	if len(group.Namespaces) != 2 {
		t.Fatalf("expected namespace list, got %#v", group.Namespaces)
	}
}

func setCatalogServiceNamespaces(t *testing.T, svc *objectcatalog.Service, namespaces []string) {
	t.Helper()
	// Use reflection to set cached namespaces without running the catalog service.
	value := reflect.ValueOf(svc).Elem().FieldByName("cachedNamespaces")
	if !value.IsValid() {
		t.Fatalf("cachedNamespaces field not found")
	}
	copyNamespaces := append([]string(nil), namespaces...)
	reflect.NewAt(value.Type(), unsafe.Pointer(value.UnsafeAddr())).Elem().Set(reflect.ValueOf(copyNamespaces))
}

func TestGetCatalogDiagnosticsFromTelemetryRecorder(t *testing.T) {
	recorder := telemetry.NewRecorder()
	recorder.RecordCatalog(true, 5, 2, 1500*time.Millisecond, errors.New("collect failed"))
	recorder.RecordSnapshot(telemetry.SnapshotRecord{
		Domain: "pods", Scope: "default", ClusterID: "test-cluster", ClusterName: "test",
		Duration: 50 * time.Millisecond, TotalItems: 3, BatchIndex: 1, IsFinal: true, TimeToFirstBatchMs: 25,
	})

	app := newWorkspaceCoordinatorTestFixture(t)
	app.Refresh.setTelemetryRecorder(recorder)

	diag, err := app.Resources.GetCatalogDiagnostics()
	require.NoError(t, err)

	require.True(t, diag.Enabled)
	require.Equal(t, 5, diag.ItemCount)
	require.Equal(t, 2, diag.ResourceCount)
	require.Equal(t, "collect failed", diag.LastError)
	require.Len(t, diag.Domains, 1)
	require.Equal(t, "pods", diag.Domains[0].Domain)
}

// A catalog lookup needs the object's complete identity; an incomplete
// reference is rejected before any cluster's catalog is consulted.
func TestFindCatalogObjectMatchRequiresCompleteIdentity(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	complete := resourcemodel.ResourceRef{ClusterID: "cluster-b", Group: "apps", Version: "v1", Kind: "Deployment", Namespace: "apps", Name: "alpha"}
	for _, tc := range []struct {
		name    string
		edit    func(*resourcemodel.ResourceRef)
		wantErr string
	}{
		{"cluster", func(r *resourcemodel.ResourceRef) { r.ClusterID = "" }, "cluster ID is required"},
		{"version", func(r *resourcemodel.ResourceRef) { r.Version = "" }, "version is required"},
		{"kind", func(r *resourcemodel.ResourceRef) { r.Kind = "" }, "kind is required"},
		{"name", func(r *resourcemodel.ResourceRef) { r.Name = "" }, "name is required"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ref := complete
			tc.edit(&ref)
			_, err := app.Resources.FindCatalogObjectMatch(ref)
			require.EqualError(t, err, tc.wantErr)
		})
	}
	// A complete reference for a cluster with no catalog reports that, not a match.
	_, err := app.Resources.FindCatalogObjectMatch(complete)
	require.EqualError(t, err, `object catalog service unavailable for cluster "cluster-b"`)
	require.Equal(t, errorstatus.ReasonClusterNotReady, errorstatus.Classify(err).Reason)
}

// Diff Objects says "No match found" for a nil match, so every other reason that the
// catalog has no such row must be an error.
func TestFindCatalogObjectMatchIsNilOnlyForAnObjectTheClusterLacks(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	namespaced := func(name, kind string) metav1.APIResource {
		return metav1.APIResource{Name: name, Kind: kind, Namespaced: true, Verbs: metav1.Verbs{"get", "list", "watch"}}
	}
	kube := cgofake.NewClientset()
	kube.Discovery().(*fakediscovery.FakeDiscovery).Resources = []*metav1.APIResourceList{
		{GroupVersion: "v1", APIResources: []metav1.APIResource{namespaced("configmaps", "ConfigMap"), namespaced("secrets", "Secret")}},
		{GroupVersion: "apps/v1", APIResources: []metav1.APIResource{namespaced("deployments", "Deployment")}},
	}
	alpha := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "apps/v1", "kind": "Deployment",
		"metadata": map[string]any{"namespace": "apps", "name": "alpha", "uid": "alpha-uid"},
	}}
	dynamic := fake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{
		{Version: "v1", Resource: "configmaps"}:                 "ConfigMapList",
		{Version: "v1", Resource: "secrets"}:                    "SecretList",
		{Group: "apps", Version: "v1", Resource: "deployments"}: "DeploymentList",
	}, alpha)
	dynamic.PrependReactor("list", "configmaps", func(cgotesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "configmaps"}, "", nil)
	})
	dynamic.PrependReactor("list", "secrets", func(cgotesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("etcd is slow")
	})
	svc := objectcatalog.NewService(objectcatalog.Dependencies{
		ClusterID: "cluster-b", Common: common.Dependencies{KubernetesClient: kube, DynamicClient: dynamic},
	}, &objectcatalog.Options{ResyncInterval: time.Hour, FailedSyncRetryInterval: time.Hour})
	app.Refresh.storeObjectCatalogEntry("cluster-b", &objectCatalogEntry{service: svc})
	find := func(group, version, kind, name string) (*objectcatalog.Summary, errorstatus.Status) {
		match, err := app.Resources.FindCatalogObjectMatch(resourcemodel.ResourceRef{
			ClusterID: "cluster-b", Group: group, Version: version, Kind: kind, Namespace: "apps", Name: name,
		})
		if err == nil {
			return match, errorstatus.Status{}
		}
		require.Nil(t, match)
		return nil, errorstatus.Classify(err)
	}

	// The catalog of a cluster that just became live may still be loading the object.
	_, status := find("apps", "v1", "Deployment", "alpha")
	require.Equal(t, errorstatus.ReasonClusterNotReady, status.Reason)

	ctx, cancel := context.WithCancel(t.Context())
	go func() { _ = svc.Run(ctx) }()
	t.Cleanup(func() { cancel(); svc.Wait() })
	require.Eventually(t, svc.CachesReady, 5*time.Second, 5*time.Millisecond)

	// The two clusters may list the object's kind under different versions.
	for _, version := range []string{"v1", "v1beta1"} {
		match, _ := find("apps", version, "Deployment", "alpha")
		require.NotNil(t, match, version)
		require.Equal(t, "alpha-uid", match.Ref.UID)
		require.Equal(t, "v1", match.Ref.Version)
	}

	for _, absent := range [][4]string{
		{"apps", "v1", "Deployment", "alp"},
		{"example.com", "v1", "Widget", "alpha"}, // the cluster does not serve this kind
	} {
		match, status := find(absent[0], absent[1], absent[2], absent[3])
		require.Nil(t, match)
		require.Empty(t, status.Reason, "%v is a miss, not a failure: %s", absent, status.Message)
	}

	_, status = find("", "v1", "ConfigMap", "settings")
	require.Equal(t, errorstatus.ReasonForbidden, status.Reason)
	require.True(t, status.UserAction, "no view shows this denial, so the window must")

	_, status = find("", "v1", "Secret", "token")
	require.NotEmpty(t, status.Reason)
	require.NotEqual(t, errorstatus.ReasonClusterNotReady, status.Reason)
}

func TestFindCatalogObjectByUIDUsesCatalogIdentity(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	svc := objectcatalog.NewService(objectcatalog.Dependencies{}, nil)
	setCatalogServiceItems(t, svc, map[string]objectcatalog.Summary{
		"apps/v1, Resource=deployments/apps/alpha": {Ref: resourcemodel.ResourceRef{ClusterID: "cluster-b", Group: "apps", Version: "v1", Kind: "Deployment", Resource: "deployments", Namespace: "apps", Name: "alpha", UID: "alpha-uid"}, Scope: objectcatalog.ScopeNamespace},
	})
	app.Refresh.storeObjectCatalogEntry("cluster-b", &objectCatalogEntry{service: svc})

	match, err := app.Resources.FindCatalogObjectByUID("cluster-b", "alpha-uid")
	require.NoError(t, err)
	require.NotNil(t, match)
	require.Equal(t, "Deployment", match.Ref.Kind)
	require.Equal(t, "apps", match.Ref.Namespace)

	noMatch, err := app.Resources.FindCatalogObjectByUID("cluster-b", "missing-uid")
	require.NoError(t, err)
	require.Nil(t, noMatch)
}

func TestHydrateCatalogCustomRowsFetchesOnlyCurrentPageRows(t *testing.T) {
	clusterID := "cluster-b"
	gvrObject := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "example.com/v1",
			"kind":       "Widget",
			"status": map[string]any{
				"phase":              "Ready",
				"ready":              true,
				"observedGeneration": int64(7),
				"conditions": []any{
					map[string]any{
						"type":    "Ready",
						"status":  "True",
						"reason":  "Reconciled",
						"message": "ready",
					},
				},
			},
		},
	}
	gvrObject.SetName("alpha")
	gvrObject.SetNamespace("apps")
	gvrObject.SetUID(types.UID("alpha-uid"))
	gvrObject.SetResourceVersion("12")
	gvrObject.SetCreationTimestamp(metav1.Now())
	gvrObject.SetLabels(map[string]string{"env": "prod"})
	gvrObject.SetAnnotations(map[string]string{"owner": "platform"})

	app := newWorkspaceCoordinatorTestFixture(t)
	app.ClusterRuntime.clusterClients[clusterID] = &clusterClients{
		meta:          ClusterMeta{ID: clusterID, Name: "Cluster B"},
		dynamicClient: fake.NewSimpleDynamicClient(runtime.NewScheme(), gvrObject),
	}

	rows, err := app.Resources.HydrateCatalogCustomRows(clusterID, []snapshot.ResourceQueryRow{
		{
			ClusterID: clusterID,
			Group:     "example.com",
			Version:   "v1",
			Kind:      "Widget",
			Resource:  "widgets",
			Namespace: "apps",
			Name:      "alpha",
			UID:       "alpha-uid",
		},
	})

	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, clusterID, rows[0].Ref.ClusterID)
	require.Equal(t, "Widget", rows[0].Ref.Kind)
	require.Equal(t, "apps", rows[0].Ref.Namespace)
	require.Equal(t, "example.com", rows[0].Ref.Group)
	require.Equal(t, "v1", rows[0].Ref.Version)
	require.Equal(t, "widgets.example.com", rows[0].CRDName)
	require.Equal(t, "Ready", rows[0].Status)
	require.Equal(t, "ready", rows[0].StatusPresentation)
	require.Equal(t, map[string]string{"env": "prod"}, rows[0].Labels)
	require.Equal(t, map[string]string{"owner": "platform"}, rows[0].Annotations)
	require.NotNil(t, rows[0].Ready)
	require.True(t, *rows[0].Ready)
	require.NotNil(t, rows[0].ObservedGeneration)
	require.EqualValues(t, 7, *rows[0].ObservedGeneration)
	require.Len(t, rows[0].Conditions, 1)
	require.Equal(t, "Ready", rows[0].Conditions[0].Type)
}

// A canceled context must surface as an error, never as a silently partial
// (or empty) "complete" result.
func TestHydrateCatalogCustomRowsReportsCanceledContext(t *testing.T) {
	clusterID := "cluster-b"
	app := newWorkspaceCoordinatorTestFixture(t)
	app.ClusterRuntime.clusterClients[clusterID] = &clusterClients{
		meta:          ClusterMeta{ID: clusterID, Name: "Cluster B"},
		dynamicClient: fake.NewSimpleDynamicClient(runtime.NewScheme()),
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	setTestAppRuntimeReady(t, app.Lifecycle, canceled)

	_, err := app.Resources.HydrateCatalogCustomRows(clusterID, []snapshot.ResourceQueryRow{
		{
			ClusterID: clusterID,
			Group:     "example.com",
			Version:   "v1",
			Kind:      "Widget",
			Resource:  "widgets",
			Namespace: "apps",
			Name:      "alpha",
			UID:       "alpha-uid",
		},
	})

	require.ErrorIs(t, err, context.Canceled)
}

func TestHydrateCatalogCustomRowsKeepsPageOnRowFailure(t *testing.T) {
	clusterID := "cluster-b"
	gvrObject := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "example.com/v1",
			"kind":       "Widget",
			"status": map[string]any{
				"phase": "Ready",
			},
		},
	}
	gvrObject.SetName("alpha")
	gvrObject.SetNamespace("apps")

	dynamicClient := fake.NewSimpleDynamicClient(runtime.NewScheme(), gvrObject)
	dynamicClient.PrependReactor("get", "widgets", func(action cgotesting.Action) (bool, runtime.Object, error) {
		getAction, ok := action.(cgotesting.GetAction)
		if !ok || getAction.GetName() != "beta" {
			return false, nil, nil
		}
		return true, nil, apierrors.NewForbidden(
			schema.GroupResource{Group: "example.com", Resource: "widgets"},
			"beta",
			errors.New("forbidden"),
		)
	})

	app := newWorkspaceCoordinatorTestFixture(t)
	setTestAppRuntimeReady(t, app.Lifecycle, context.Background())
	app.ClusterRuntime.clusterClients[clusterID] = &clusterClients{
		meta:          ClusterMeta{ID: clusterID, Name: "Cluster B"},
		dynamicClient: dynamicClient,
	}

	rows, err := app.Resources.HydrateCatalogCustomRows(clusterID, []snapshot.ResourceQueryRow{
		{
			ClusterID: clusterID,
			Group:     "example.com",
			Version:   "v1",
			Kind:      "Widget",
			Resource:  "widgets",
			Namespace: "apps",
			Name:      "alpha",
		},
		{
			ClusterID: clusterID,
			Group:     "example.com",
			Version:   "v1",
			Kind:      "Widget",
			Resource:  "widgets",
			Namespace: "apps",
			Name:      "beta",
		},
	})

	require.NoError(t, err)
	require.Len(t, rows, 2)

	byName := make(map[string]snapshot.CustomResourceSummary, len(rows))
	for _, row := range rows {
		byName[row.Ref.Name] = row
	}
	require.Equal(t, "Ready", byName["alpha"].Status)
	require.Equal(t, "Hydration failed", byName["beta"].Status)
	require.Equal(t, "warning", byName["beta"].StatusState)
	require.Equal(t, "warning", byName["beta"].StatusPresentation)
	require.Equal(t, "widgets.example.com", byName["beta"].CRDName)
}

func setCatalogServiceItems(
	t *testing.T,
	svc *objectcatalog.Service,
	items map[string]objectcatalog.Summary,
) {
	t.Helper()

	value := reflect.ValueOf(svc).Elem().FieldByName("items")
	if !value.IsValid() {
		t.Fatalf("items field not found")
	}

	copyItems := make(map[string]objectcatalog.Summary, len(items))
	for key, item := range items {
		copyItems[key] = item
	}
	reflect.NewAt(value.Type(), unsafe.Pointer(value.UnsafeAddr())).Elem().Set(reflect.ValueOf(copyItems))
}

func TestCatalogNamespaceGroupsServesConfiguredScope(t *testing.T) {
	// Scoped cluster (docs/architecture/namespace-scope.md): Browse's namespace
	// list is synthesized from the configured scope — it must not depend on
	// the catalog having discovered objects (a restricted identity may have
	// nothing catalogued yet), and it must agree with the sidebar.
	setTestConfigEnv(t)
	app := newWorkspaceCoordinatorTestFixture(t)
	_, err := app.Workspace.SetClusterAllowedNamespaces("cluster-a", []string{"prod", "dev"})
	if err != nil {
		t.Fatalf("set scope: %v", err)
	}

	app.Refresh.objectCatalogEntries = map[string]*objectCatalogEntry{
		"cluster-a": {
			service: objectcatalog.NewService(objectcatalog.Dependencies{}, nil),
			meta:    ClusterMeta{ID: "cluster-a", Name: "Cluster A"},
		},
	}

	groups := app.Refresh.catalogNamespaceGroups()
	if len(groups) != 1 {
		t.Fatalf("expected 1 namespace group, got %d", len(groups))
	}
	got := groups[0].Namespaces
	if len(got) != 2 || got[0] != "dev" || got[1] != "prod" {
		t.Fatalf("expected sorted configured scope [dev prod], got %#v", got)
	}
}

// The API Resources table refetches only on this signal, so a published change
// to the cluster's kinds must reach a subscriber of that domain, stamped with
// the catalog's revision.
func TestAPIResourcesDoorbellBridgeSignalsTableAndServiceAccountDetails(t *testing.T) {
	manager := resourcestream.NewManager(nil, nil, snapshot.ClusterMeta{ClusterID: "cluster-a", ClusterName: "Cluster A"}, nil)
	selector, err := resourcestream.ParseStreamSelector("cluster-a", snapshot.ClusterAPIResourcesDomainName, "")
	require.NoError(t, err)
	sub, err := manager.SubscribeSelector(selector)
	require.NoError(t, err)
	account, err := resourcestream.ParseStreamSelector("cluster-a", "object-details", "team-a:/v1:ServiceAccount:builder")
	require.NoError(t, err)
	details, err := manager.SubscribeSelector(account)
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	updates := make(chan objectcatalog.SubsetUpdate, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		runAPIResourcesDoorbellBridge(ctx, updates, manager)
	}()

	updates <- objectcatalog.SubsetUpdate{Revision: 4}

	select {
	case update := <-sub.Updates:
		require.Equal(t, snapshot.ClusterAPIResourcesDomainName, update.Domain)
		require.Equal(t, resourcestream.SourceCatalog, update.Source)
		require.Equal(t, resourcestream.SignalChanged, update.Signal)
		require.Equal(t, "4", update.Version)
		require.Equal(t, "cluster-a", update.ClusterID)
	case <-time.After(time.Second):
		t.Fatal("expected an API resources doorbell update")
	}
	select {
	case update := <-details.Updates:
		require.Equal(t, "object-details", update.Domain)
		require.Equal(t, resourcestream.SignalChanged, update.Signal)
		require.Equal(t, "cluster-a", update.ClusterID)
	case <-time.After(time.Second):
		t.Fatal("expected service account permissions to refresh when discovery learns a resource's scope")
	}

	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("API resources doorbell bridge did not stop")
	}
}

func (a *RefreshCoordinator) stopObjectCatalogForCluster(clusterID string) {
	if a == nil || clusterID == "" {
		return
	}
	a.stopObjectCatalogEntry(a.removeObjectCatalogEntry(clusterID, nil))
}
