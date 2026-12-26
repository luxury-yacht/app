package backend

import (
	"context"
	"testing"
	"time"

	"github.com/luxury-yacht/app/backend/internal/config"
	"github.com/luxury-yacht/app/backend/objectcatalog"
	"github.com/luxury-yacht/app/backend/refresh/resourcestream"
	"github.com/luxury-yacht/app/backend/refresh/snapshot"
	"github.com/luxury-yacht/app/backend/refresh/system"
	"github.com/luxury-yacht/app/backend/resources/apiextensions"
	"github.com/luxury-yacht/app/backend/resources/gatewayapi"
	"github.com/stretchr/testify/require"
	authorizationv1 "k8s.io/api/authorization/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/watch"
	fakediscovery "k8s.io/client-go/discovery/fake"
	"k8s.io/client-go/dynamic"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"
)

func TestAPIResourcesHandsOffAnUnestablishedCRDVisibleWithListOnly(t *testing.T) {
	app, target := catalogLifecycleTestApp(t, system.TierForeground, false)
	clients := app.ClusterRuntime.clusterClientsForID(target.meta.ID)
	kube := clients.client.(*kubefake.Clientset)
	identity := apiextensions.Identity
	listOnly := func(attrs authorizationv1.ResourceAttributes) bool {
		return attrs.Group == identity.Group && attrs.Resource == identity.Resource && attrs.Verb == "list"
	}
	kube.PrependReactor("create", "selfsubjectaccessreviews", func(action clienttesting.Action) (bool, runtime.Object, error) {
		review := action.(clienttesting.CreateAction).GetObject().(*authorizationv1.SelfSubjectAccessReview)
		review.Status.Allowed = listOnly(*review.Spec.ResourceAttributes)
		return true, review, nil
	})
	kube.Discovery().(*fakediscovery.FakeDiscovery).Resources = []*metav1.APIResourceList{{
		GroupVersion: identity.GVR().GroupVersion().String(),
		APIResources: []metav1.APIResource{{Name: identity.Resource, Kind: identity.Kind, Verbs: []string{"list", "watch"}}},
	}, {
		GroupVersion: "example.com/v1",
		APIResources: []metav1.APIResource{{Name: "gadgets", Kind: "Gadget", Namespaced: true, Verbs: []string{"get"}}},
	}}
	definition := &apiextensionsv1.CustomResourceDefinition{
		ObjectMeta: metav1.ObjectMeta{Name: "widgets.example.com", UID: "definition-a"},
		Spec: apiextensionsv1.CustomResourceDefinitionSpec{
			Group: "example.com", Names: apiextensionsv1.CustomResourceDefinitionNames{Plural: "widgets", Kind: "Widget"},
			Scope:    apiextensionsv1.NamespaceScoped,
			Versions: []apiextensionsv1.CustomResourceDefinitionVersion{{Name: "v1", Served: true, Storage: true}},
		},
	}
	served := definition.DeepCopy()
	served.Name, served.UID = "gadgets.example.com", "definition-b"
	served.Spec.Names.Plural, served.Spec.Names.Kind = "gadgets", "Gadget"
	server := crdAPIServer(t, []string{identity.Resource}, definition, served)
	server.Allow(listOnly)
	clients.apiextensionsClient = server.APIExtensionsClient(t)
	dynamicClient, err := dynamic.NewForConfig(server.Config())
	require.NoError(t, err)
	clients.dynamicClient = dynamicClient
	subsystem, err := system.NewSubsystemWithServices(t.Context(), system.Config{
		KubernetesClient: server.Client(t), APIExtensionsClient: clients.apiextensionsClient, DynamicClient: clients.dynamicClient,
		ClusterID: target.meta.ID, ObjectDetailsProvider: app.Resources.objectDetailProvider(), NodeMaintenanceStore: app.NodeMaintenanceStore,
		ObjectCatalogService: func() *objectcatalog.Service { return app.Refresh.objectCatalogServiceForCluster(target.meta.ID) },
	})
	require.NoError(t, err)
	app.Refresh.setRefreshSubsystem(target.meta.ID, subsystem)
	t.Cleanup(func() {
		app.Refresh.stopObjectCatalogForCluster(target.meta.ID)
		subsystem.ResourceStream.Stop()
		subsystem.IngestManager.Stop()
	})
	subsystem.IngestManager.Start(t.Context())
	require.True(t, subsystem.IngestManager.PermissionSkippedFor(identity.GVR()))
	require.NoError(t, app.Refresh.startObjectCatalogForTarget(target))
	catalog := app.Refresh.objectCatalogServiceForCluster(target.meta.ID)
	require.Eventually(t, func() bool {
		return len(catalog.Query(objectcatalog.QueryOptions{}).Items) == 2
	}, 3*time.Second, 10*time.Millisecond, "Browse must list the CRD without a watch")

	scope := target.meta.ID + "|?limit=20&anchor.clusterId=" + target.meta.ID +
		"&anchor.group=apiextensions.k8s.io&anchor.version=v1&anchor.kind=CustomResourceDefinition&anchor.name=" + definition.Name
	result, err := subsystem.SnapshotService.Build(t.Context(), snapshot.ClusterAPIResourcesDomainName, scope)
	require.NoError(t, err)
	payload := result.Payload.(snapshot.ClusterAPIResourcesSnapshot)
	require.NotNil(t, payload.Anchor)
	require.Equal(t, snapshot.ResourceQueryAnchorUnlisted, payload.Anchor.Reason)

	result, err = subsystem.SnapshotService.Build(t.Context(), snapshot.ClusterAPIResourcesDomainName, target.meta.ID+"|?limit=20&facet.types=Custom")
	require.NoError(t, err)
	payload = result.Payload.(snapshot.ClusterAPIResourcesSnapshot)
	require.Len(t, payload.Rows, 1)
	require.Equal(t, "Custom", payload.Rows[0].Type)
	require.NotNil(t, payload.Rows[0].Definition)
	require.Equal(t, served.Name, payload.Rows[0].Definition.Name)
}

// The Gateway API kinds a cluster serves are read once, when its generation is
// built. An install while connected reaches the app only through the catalog's
// discovery, which must get the generation replaced.
func TestGatewayAPIInstalledWhileConnectedReplacesTheGeneration(t *testing.T) {
	app, target := catalogLifecycleTestApp(t, system.TierForeground, false)
	clients := app.ClusterRuntime.clusterClientsForID(target.meta.ID)
	discovery := clients.client.Discovery().(*fakediscovery.FakeDiscovery)
	discovery.Resources = []*metav1.APIResourceList{{GroupVersion: "v1", APIResources: []metav1.APIResource{{Name: "pods", Kind: "Pod", Namespaced: true, Verbs: []string{"list"}}}}}
	subsystem, err := system.NewSubsystemWithServices(t.Context(), system.Config{
		KubernetesClient: crdAPIServer(t, nil).Client(t), DynamicClient: clients.dynamicClient, ClusterID: target.meta.ID,
		ObjectDetailsProvider: app.Resources.objectDetailProvider(), NodeMaintenanceStore: app.NodeMaintenanceStore,
	})
	require.NoError(t, err)
	app.Refresh.setRefreshSubsystem(target.meta.ID, subsystem)
	t.Cleanup(func() {
		app.Refresh.stopObjectCatalogForCluster(target.meta.ID)
		subsystem.ResourceStream.Stop()
		subsystem.IngestManager.Stop()
	})
	replace := make(chan struct{}, 1)
	subsystem.StartRevalidation(t.Context(), func(context.Context) bool { replace <- struct{}{}; return true })
	discover := func() {
		require.NoError(t, app.Refresh.startObjectCatalogForTarget(target))
		catalog := app.Refresh.objectCatalogServiceForCluster(target.meta.ID)
		require.Eventually(t, func() bool { return catalog.APIResources().Ready }, 3*time.Second, 10*time.Millisecond)
	}

	discover()
	require.Never(t, func() bool { return len(replace) > 0 }, 100*time.Millisecond, 10*time.Millisecond)
	// Stopped so the fake's resources can change without a concurrent read.
	app.Refresh.stopObjectCatalogForCluster(target.meta.ID)
	discovery.Resources = append(discovery.Resources, &metav1.APIResourceList{
		GroupVersion: gatewayapi.Group + "/v1", APIResources: []metav1.APIResource{{Name: "httproutes", Kind: "HTTPRoute", Namespaced: true, Verbs: []string{"list", "watch"}}},
	})
	discover()

	select {
	case <-replace:
	case <-time.After(config.GatewayKindsSettleDelay + 5*time.Second):
		t.Fatal("the new Gateway kinds never reached the generation")
	}
}

// Replace only Kubernetes clients: subsystem construction, ingest, catalog,
// response invalidation and the outbound catalog doorbell are the production path.
func TestCatalogCustomResourceWatchReconcilesTableMembership(t *testing.T) {
	for _, version := range []string{"v1", "v1beta1"} {
		t.Run(version, func(t *testing.T) { testCatalogCustomResourceWatchReconcilesTableMembership(t, version) })
	}
}

func testCatalogCustomResourceWatchReconcilesTableMembership(t *testing.T, storageVersion string) {
	t.Helper()
	app, target := catalogLifecycleTestApp(t, system.TierForeground, false)
	clients := app.ClusterRuntime.clusterClientsForID(target.meta.ID)
	kube := clients.client.(*kubefake.Clientset)
	kube.PrependReactor("create", "selfsubjectaccessreviews", func(action clienttesting.Action) (bool, runtime.Object, error) {
		review := action.(clienttesting.CreateAction).GetObject().(*authorizationv1.SelfSubjectAccessReview)
		resource := review.Spec.ResourceAttributes.Resource
		review.Status.Allowed = resource == "externalsecrets" || resource == "customresourcedefinitions"
		return true, review, nil
	})
	gvr := schema.GroupVersionResource{Group: "external-secrets.io", Version: storageVersion, Resource: "externalsecrets"}
	catalogGVR := gvr
	catalogGVR.Version = "v1"
	kube.Discovery().(*fakediscovery.FakeDiscovery).Resources = []*metav1.APIResourceList{{GroupVersion: catalogGVR.GroupVersion().String(), APIResources: []metav1.APIResource{{Name: gvr.Resource, Kind: "ExternalSecret", Namespaced: true, Verbs: []string{"list", "watch"}}}}}
	resource := &unstructured.Unstructured{}
	resource.SetGroupVersionKind(gvr.GroupVersion().WithKind("ExternalSecret"))
	resource.SetNamespace("argocd")
	resource.SetName("argocd-saml")
	resource.SetUID("secret-uid")
	resource.SetResourceVersion("1")
	other := resource.DeepCopy()
	other.SetNamespace("other")
	other.SetUID("other-uid")
	dynamic := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{gvr: "ExternalSecretList", catalogGVR: "ExternalSecretList"}, resource, other)
	// Like an API server, the fake serves the same storage objects through both versions.
	dynamic.PrependReactor("list", gvr.Resource, func(action clienttesting.Action) (bool, runtime.Object, error) {
		list, err := dynamic.Tracker().List(gvr, resource.GroupVersionKind(), action.GetNamespace())
		return true, list, err
	})
	watchStarts := make(chan schema.GroupVersionResource, 8)
	dynamic.PrependWatchReactor(gvr.Resource, func(action clienttesting.Action) (bool, watch.Interface, error) {
		stream, err := dynamic.Tracker().Watch(gvr, action.GetNamespace())
		if err != nil {
			return true, nil, err
		}
		stream = watch.Filter(stream, func(event watch.Event) (watch.Event, bool) {
			object := event.Object.(*unstructured.Unstructured).DeepCopy()
			object.SetGroupVersionKind(action.GetResource().GroupVersion().WithKind("ExternalSecret"))
			event.Object = object
			return event, true
		})
		watchStarts <- action.GetResource()
		return true, stream, err
	})
	clients.dynamicClient = dynamic
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	versions := []apiextensionsv1.CustomResourceDefinitionVersion{{Name: gvr.Version, Served: true, Storage: true}}
	if catalogGVR != gvr {
		versions = append(versions, apiextensionsv1.CustomResourceDefinitionVersion{Name: "v1", Served: true})
	}
	definition := &apiextensionsv1.CustomResourceDefinition{ObjectMeta: metav1.ObjectMeta{Name: "externalsecrets.external-secrets.io", UID: "definition-a"}, Spec: apiextensionsv1.CustomResourceDefinitionSpec{Group: gvr.Group, Names: apiextensionsv1.CustomResourceDefinitionNames{Plural: gvr.Resource, Kind: "ExternalSecret"}, Scope: apiextensionsv1.NamespaceScoped, Versions: versions}}
	server := crdAPIServer(t, []string{"externalsecrets", "customresourcedefinitions"}, definition)
	subsystem, err := system.NewSubsystemWithServices(context.Background(), system.Config{
		KubernetesClient: server.Client(t), APIExtensionsClient: server.APIExtensionsClient(t), DynamicClient: dynamic,
		ClusterID: target.meta.ID, ClusterName: target.meta.Name, Logger: app.AppLogs.Logger(),
		ObjectDetailsProvider: app.Resources.objectDetailProvider(), NodeMaintenanceStore: app.NodeMaintenanceStore,
	})
	require.NoError(t, err)
	app.Refresh.setRefreshSubsystem(target.meta.ID, subsystem)
	app.Resources.responseCache = newResponseCache(time.Minute, 10)
	app.Refresh.registerResponseCacheInvalidation(subsystem, target.meta.ID)
	t.Cleanup(func() {
		app.Refresh.stopObjectCatalogForCluster(target.meta.ID)
		cancel()
		subsystem.ResourceStream.Stop()
		subsystem.IngestManager.Stop()
	})
	subsystem.IngestManager.Start(ctx)
	selector, err := resourcestream.ParseStreamSelector(target.meta.ID, "catalog", "")
	require.NoError(t, err)
	sub, err := subsystem.ResourceStream.SubscribeSelector(selector)
	require.NoError(t, err)
	defer sub.Cancel()
	require.NoError(t, app.Refresh.startObjectCatalogForTarget(target))
	service := app.Refresh.objectCatalogServiceForCluster(target.meta.ID)
	query := objectcatalog.QueryOptions{Namespaces: []string{"argocd"}}
	require.Eventually(t, func() bool {
		return service.Health().Status == objectcatalog.HealthStateOK && service.Query(query).TotalItems == 1
	}, 3*time.Second, time.Millisecond)
	require.Equal(t, catalogGVR.Version, service.Query(query).Items[0].Ref.Version)
	require.Eventually(t, func() bool {
		source, ok := subsystem.IngestManager.ReadDynamicCatalogSource(gvr.GroupResource())
		return ok && len(source.ReadyNamespaces) > 0 && source.Spec.GVR == catalogGVR
	}, time.Second, time.Millisecond)
	for {
		select {
		case started := <-watchStarts:
			if started != catalogGVR {
				continue
			}
		case <-time.After(time.Second):
			t.Fatal("the selected ingest watch did not start")
		}
		break
	}
	for len(sub.Updates) > 0 {
		<-sub.Updates
	}
	dynamic.ClearActions()
	detailKey := objectDetailCacheKeyForGVK(catalogGVR.GroupVersion().WithKind("ExternalSecret"), "argocd", resource.GetName())
	headerKey := objectHeaderMetadataCacheKey(catalogGVR.GroupVersion().WithKind("ExternalSecret"), "argocd", resource.GetName())
	app.Resources.seedResponseCache(target.meta.ID, detailKey, "old detail")
	app.Resources.seedResponseCache(target.meta.ID, headerKey, "old clock")
	updated := resource.DeepCopy()
	updated.SetResourceVersion("2")
	updated.SetFinalizers([]string{"external-secrets.io/cleanup"})
	deleting := metav1.Now()
	updated.SetDeletionTimestamp(&deleting)
	_, err = dynamic.Resource(gvr).Namespace("argocd").Update(ctx, updated, metav1.UpdateOptions{})
	require.NoError(t, err)
	requireCatalogSignalState(t, sub, "external update and finalizer publication", func() bool {
		rows := service.Query(query).Items
		return len(rows) == 1 && rows[0].ResourceVersion == "2" && len(service.FinalizerBlockers()) == 1
	})
	_, cachedDetail := app.Resources.responseCacheLookup(target.meta.ID, detailKey)
	_, cachedHeader := app.Resources.responseCacheLookup(target.meta.ID, headerKey)
	require.False(t, cachedDetail, "detail invalidation must precede the catalog signal")
	require.False(t, cachedHeader, "the object's source clock must be invalidated with its detail")
	require.NoError(t, dynamic.Resource(gvr).Namespace("argocd").Delete(ctx, resource.GetName(), metav1.DeleteOptions{}))
	requireCatalogSignalState(t, sub, "object deletion", func() bool { return service.Query(query).TotalItems == 0 && len(service.FinalizerBlockers()) == 0 })
	remaining := service.Query(objectcatalog.QueryOptions{}).Items
	require.Len(t, remaining, 1)
	require.Equal(t, "other", remaining[0].Ref.Namespace)
	require.Equal(t, target.meta.ID, remaining[0].Ref.ClusterID)
	require.Equal(t, catalogGVR.Version, remaining[0].Ref.Version)
	for _, action := range dynamic.Actions() {
		require.NotEqual(t, "list", action.GetVerb(), "watch updates must not perform another dynamic LIST")
	}

	// Consumer retirement must retain the generation's source and attach to current rows.
	app.Refresh.stopObjectCatalogForCluster(target.meta.ID)
	dynamic.ClearActions()
	require.NoError(t, app.Refresh.startObjectCatalogForTarget(target))
	replacement := app.Refresh.objectCatalogServiceForCluster(target.meta.ID)
	require.Eventually(t, func() bool {
		return replacement.Health().Status == objectcatalog.HealthStateOK && replacement.Query(objectcatalog.QueryOptions{}).TotalItems == 1
	}, 3*time.Second, time.Millisecond)
	for _, action := range dynamic.Actions() {
		require.NotContains(t, []string{"list", "watch"}, action.GetVerb(), "catalog restart must reuse the live ingest source")
	}
	server.Delete(t, definition)
	requireCatalogSignalState(t, sub, "CRD deletion after catalog restart", func() bool { return replacement.Query(objectcatalog.QueryOptions{}).TotalItems == 0 })
	require.False(t, subsystem.IngestManager.Tracks(catalogGVR), "confirmed CRD deletion retires its source")
}

func requireCatalogSignalState(t *testing.T, sub *resourcestream.Subscription, contract string, current func() bool) {
	t.Helper()
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	for {
		select {
		case update := <-sub.Updates:
			require.Equal(t, "catalog", update.Domain)
			if current() {
				return
			}
		case <-timer.C:
			t.Fatalf("%s: catalog signal did not expose the changed table membership before the periodic resync", contract)
		}
	}
}
