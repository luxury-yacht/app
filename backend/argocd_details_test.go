package backend

import (
	"context"
	"testing"
	"time"

	"github.com/luxury-yacht/app/backend/objectaction"
	"github.com/luxury-yacht/app/backend/refresh/domain"
	"github.com/luxury-yacht/app/backend/refresh/snapshot"
	"github.com/luxury-yacht/app/backend/resourcemodel"
	"github.com/luxury-yacht/app/backend/resources/argocd"
	"github.com/luxury-yacht/app/backend/resources/customresource"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	fakediscovery "k8s.io/client-go/discovery/fake"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	ktesting "k8s.io/client-go/testing"
)

func TestArgoCDDetailsKeepNamespaceClusterAndLiveStatus(t *testing.T) {
	gvk := schema.GroupVersionKind{Group: "argoproj.io", Version: "v1alpha1", Kind: "Application"}
	client := fake.NewClientset()
	client.Discovery().(*fakediscovery.FakeDiscovery).Resources = []*metav1.APIResourceList{{GroupVersion: gvk.GroupVersion().String(), APIResources: []metav1.APIResource{{Name: "applications", Kind: "Application", Namespaced: true, Verbs: metav1.Verbs{"list", "get"}}}}}
	object := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": gvk.GroupVersion().String(), "kind": gvk.Kind,
		"metadata": map[string]any{"name": "shop", "namespace": "team-a", "resourceVersion": "1"},
		"spec":     map[string]any{"project": "production", "destination": map[string]any{"name": "remote-prod", "namespace": "store"}},
		"status":   map[string]any{"sync": map[string]any{"status": "OutOfSync"}, "health": map[string]any{"status": "Degraded"}},
	}}
	other := object.DeepCopy()
	other.SetNamespace("team-b")
	require.NoError(t, unstructured.SetNestedField(other.Object, "Healthy", "status", "health", "status"))
	dynamic := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme(), object, other)
	gateway := newObjectDetailResourceGateway(map[string]*clusterClients{"a": {meta: ClusterMeta{ID: "a", Name: "a"}, client: client, dynamicClient: dynamic}})
	gateway.responseCache = newResponseCache(time.Minute, 20)
	provider := gateway.objectDetailProvider()
	ctx := snapshot.WithClusterMeta(context.Background(), snapshot.ClusterMeta{ClusterID: "a"})
	raw, err := provider.FetchObjectDetails(ctx, gvk, "team-a", "shop")
	require.NoError(t, err)
	require.Equal(t, customResourceDetailType, raw.Type)
	detail := raw.Details.(*customresource.Details)
	require.Equal(t, "argocd", detail.ResourceFamily)
	require.Equal(t, "a", detail.Ref.ClusterID)
	require.Equal(t, "team-a", detail.Ref.Namespace)
	require.Equal(t, "applications", detail.Ref.Resource)
	require.Equal(t, "Degraded", detail.Status)
	require.Equal(t, "error", detail.StatusPresentation)
	rows, err := gateway.HydrateCatalogCustomRows("a", []snapshot.ResourceQueryRow{{ClusterID: "a", Group: gvk.Group, Version: gvk.Version, Kind: gvk.Kind, Resource: "applications", Namespace: "team-a", Name: "shop"}})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, detail.Ref, rows[0].Ref)
	require.Equal(t, detail.Status, rows[0].Status)
	require.Equal(t, detail.Status, rows[0].ArgoCD.Health)
	require.Equal(t, detail.ArgoCD.Application.Sync, rows[0].ArgoCD.Sync)
	require.Equal(t, "production", rows[0].ArgoCD.Project)
	require.Equal(t, "remote-prod", rows[0].ArgoCD.Destination)
	require.Equal(t, "store", rows[0].ArgoCD.DestinationNamespace)
	raw, err = provider.FetchObjectDetails(ctx, gvk, "team-b", "shop")
	require.NoError(t, err)
	require.Equal(t, "Healthy", raw.Details.(*customresource.Details).Status)
	_, err = provider.FetchObjectDetails(ctx, gvk, "", "shop")
	require.Error(t, err)
	_, err = provider.FetchObjectDetails(ctx, gvk, "missing", "shop")
	require.Error(t, err)
	_, err = provider.FetchObjectDetails(context.Background(), gvk, "team-a", "shop")
	require.Error(t, err)
	_, err = provider.FetchObjectDetails(snapshot.WithClusterMeta(context.Background(), snapshot.ClusterMeta{ClusterID: "b"}), gvk, "team-a", "shop")
	require.Error(t, err)
	reg := domain.New()
	require.NoError(t, snapshot.RegisterObjectDetailsDomain(reg, provider, nil, nil))
	config, ok := reg.Get("object-details")
	require.True(t, ok)
	first, err := config.BuildSnapshot(ctx, "team-a:argoproj.io/v1alpha1:application:shop")
	require.NoError(t, err)
	require.Equal(t, uint64(1), first.Version)
	object.SetResourceVersion("2")
	require.NoError(t, unstructured.SetNestedField(object.Object, "Healthy", "status", "health", "status"))
	_, err = dynamic.Resource(gvk.GroupVersion().WithResource("applications")).Namespace("team-a").Update(ctx, object, metav1.UpdateOptions{})
	require.NoError(t, err)
	second, err := config.BuildSnapshot(ctx, "team-a:argoproj.io/v1alpha1:application:shop")
	require.NoError(t, err)
	require.Equal(t, uint64(2), second.Version)
	require.Equal(t, "Healthy", second.Payload.(snapshot.ObjectDetailsSnapshotPayload).Details.(*customresource.Details).Status)
	dynamic.PrependReactor("get", "applications", func(ktesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Group: gvk.Group, Resource: "applications"}, "shop", nil)
	})
	_, err = provider.FetchObjectDetails(ctx, gvk, "team-a", "shop")
	require.Error(t, err)
}

// A table row's context menu offers the same family actions as the object's
// details, judged on the live object the row was hydrated from.
func TestCatalogRowsOfferFamilyActionsWithTheirAvailability(t *testing.T) {
	application := func(name string, annotations map[string]any) *unstructured.Unstructured {
		return &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "argoproj.io/v1alpha1", "kind": "Application",
			"metadata": map[string]any{"name": name, "namespace": "team-a", "uid": name + "-uid", "annotations": annotations},
		}}
	}
	project := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "argoproj.io/v1alpha1", "kind": "AppProject",
		"metadata": map[string]any{"name": "production", "namespace": "team-a", "uid": "production-uid"},
	}}
	dynamic := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme(),
		application("shop", nil),
		application("checkout", map[string]any{"argocd.argoproj.io/refresh": "normal"}),
		project,
	)
	gateway := newObjectDetailResourceGateway(map[string]*clusterClients{"a": {meta: ClusterMeta{ID: "a", Name: "a"}, client: fake.NewClientset(), dynamicClient: dynamic}})
	row := func(kind, resource, name string) snapshot.ResourceQueryRow {
		return snapshot.ResourceQueryRow{ClusterID: "a", Group: "argoproj.io", Version: "v1alpha1", Kind: kind, Resource: resource, Namespace: "team-a", Name: name}
	}

	rows, err := gateway.HydrateCatalogCustomRows("a", []snapshot.ResourceQueryRow{
		row("Application", "applications", "shop"),
		row("Application", "applications", "checkout"),
		row("AppProject", "appprojects", "production"),
	})

	require.NoError(t, err)
	require.Len(t, rows, 3)
	require.Equal(t, "shop-uid", rows[0].Ref.UID)
	require.Equal(t, []objectaction.FamilyActionAvailability{{ID: "argocd-refresh"}, {ID: "argocd-hard-refresh"}}, rows[0].FamilyActions)
	pending := "A refresh is already pending."
	require.Equal(t, []objectaction.FamilyActionAvailability{
		{ID: "argocd-refresh", DisabledReason: pending},
		{ID: "argocd-hard-refresh", DisabledReason: pending},
	}, rows[1].FamilyActions)
	require.Empty(t, rows[2].FamilyActions)
}

// An Application's managed resources open the objects this cluster's catalog
// holds; what Argo CD lists but the cluster does not hold stays plain text.
func TestArgoCDApplicationDetailsOpenTheManagedResourcesThatExist(t *testing.T) {
	gvk := schema.GroupVersionKind{Group: "argoproj.io", Version: "v1alpha1", Kind: "Application"}
	// Argo CD often registers the cluster it runs in under the address this app
	// connects to (e.g. an EKS endpoint), not only https://kubernetes.default.svc.
	const apiServer = "https://ABC123.gr7.us-west-2.eks.example.com"
	registration := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "svc", Namespace: "team-a", Labels: map[string]string{"argocd.argoproj.io/secret-type": "cluster"}},
		Data:       map[string][]byte{"name": []byte("svc"), "server": []byte(apiServer)},
	}
	for _, test := range []struct {
		name        string
		destination map[string]any
	}{
		{"in-cluster address", map[string]any{"server": "https://kubernetes.default.svc", "namespace": "store"}},
		{"name registered for this cluster's API address", map[string]any{"name": "svc", "namespace": "store"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := fake.NewClientset()
			client.Discovery().(*fakediscovery.FakeDiscovery).Resources = []*metav1.APIResourceList{
				{GroupVersion: gvk.GroupVersion().String(), APIResources: []metav1.APIResource{{Name: "applications", Kind: "Application", Namespaced: true, Verbs: metav1.Verbs{"list", "get"}}}},
				{GroupVersion: "v1", APIResources: []metav1.APIResource{{Name: "services", Kind: "Service", Namespaced: true, Verbs: metav1.Verbs{"list", "get"}}}},
			}
			object := &unstructured.Unstructured{Object: map[string]any{
				"apiVersion": gvk.GroupVersion().String(), "kind": gvk.Kind,
				"metadata": map[string]any{"name": "shop", "namespace": "team-a", "resourceVersion": "1"},
				"spec":     map[string]any{"project": "default", "destination": test.destination},
				"status": map[string]any{
					"sync": map[string]any{"comparedTo": map[string]any{"destination": test.destination}},
					"resources": []any{
						map[string]any{"version": "v1", "kind": "Service", "namespace": "store", "name": "api", "status": "OutOfSync"},
						// Argo CD lists what the manifests want even before it exists.
						map[string]any{"version": "v1", "kind": "Service", "namespace": "store", "name": "planned", "status": "OutOfSync", "health": map[string]any{"status": "Missing"}},
					},
				},
			}}
			scheme := runtime.NewScheme()
			require.NoError(t, corev1.AddToScheme(scheme)) // Destinations read Argo CD cluster registrations.
			gateway := newObjectDetailResourceGateway(map[string]*clusterClients{"a": {
				meta: ClusterMeta{ID: "a", Name: "a"}, client: client, restConfig: &rest.Config{Host: apiServer},
				dynamicClient: dynamicfake.NewSimpleDynamicClient(scheme, object, registration),
			}})
			gateway.responseCache = newResponseCache(time.Minute, 20)
			service := &unstructured.Unstructured{Object: map[string]any{
				"apiVersion": "v1", "kind": "Service", "metadata": map[string]any{"name": "api", "namespace": "store", "uid": "api-uid"},
			}}
			publishTestCatalog(t, gateway, "a", []*metav1.APIResourceList{{
				GroupVersion: "v1", APIResources: []metav1.APIResource{{Name: "services", Kind: "Service", Namespaced: true, Verbs: metav1.Verbs{"list", "watch", "get"}}},
			}}, service)
			ctx := snapshot.WithClusterMeta(context.Background(), snapshot.ClusterMeta{ClusterID: "a"})

			raw, err := gateway.objectDetailProvider().FetchObjectDetails(ctx, gvk, "team-a", "shop")
			require.NoError(t, err)
			byName := map[string]argocd.ManagedResource{}
			for _, managed := range raw.Details.(*customresource.Details).ArgoCD.Application.Resources {
				if managed.Resource.Ref != nil {
					byName[managed.Resource.Ref.Name] = managed
				} else {
					byName[managed.Resource.Display.Name] = managed
				}
			}
			require.Len(t, byName, 2)
			// The core-group Service opens in this cluster.
			require.Equal(t, &resourcemodel.ResourceRef{ClusterID: "a", Version: "v1", Kind: "Service", Resource: "services", Namespace: "store", Name: "api", UID: "api-uid"}, byName["api"].Resource.Ref)
			require.Equal(t, "OutOfSync", byName["api"].Sync)
			// A Service the manifests want but the cluster does not hold has nothing to open.
			require.Nil(t, byName["planned"].Resource.Ref, "a missing object must not get a link")
			require.Equal(t, "Service", byName["planned"].Resource.Display.Kind)
		})
	}
}

// An Application's details (the panel's Actions menu) and its hydrated table row
// (the row menu) both offer its page in Argo CD's web UI, built from the address
// in Argo CD's settings.
func TestArgoCDApplicationsOfferTheirArgoCDPage(t *testing.T) {
	gvk := schema.GroupVersionKind{Group: "argoproj.io", Version: "v1alpha1", Kind: "Application"}
	client := fake.NewClientset()
	client.Discovery().(*fakediscovery.FakeDiscovery).Resources = []*metav1.APIResourceList{{GroupVersion: gvk.GroupVersion().String(), APIResources: []metav1.APIResource{{Name: "applications", Kind: "Application", Namespaced: true, Verbs: metav1.Verbs{"list", "get"}}}}}
	application := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": gvk.GroupVersion().String(), "kind": gvk.Kind,
		"metadata": map[string]any{"name": "shop", "namespace": "argocd", "uid": "shop-uid", "resourceVersion": "1"},
	}}
	settings := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "ConfigMap",
		"metadata": map[string]any{"name": "argocd-cm", "namespace": "argocd"},
		"data":     map[string]any{"url": "https://argo.example.com/"},
	}}
	gateway := newObjectDetailResourceGateway(map[string]*clusterClients{"a": {
		meta: ClusterMeta{ID: "a", Name: "a"}, client: client,
		dynamicClient: dynamicfake.NewSimpleDynamicClient(runtime.NewScheme(), application, settings),
	}})
	gateway.responseCache = newResponseCache(time.Minute, 20)
	ctx := snapshot.WithClusterMeta(context.Background(), snapshot.ClusterMeta{ClusterID: "a"})
	want := []objectaction.FamilyWebLink{{ID: "argocd-open", URL: "https://argo.example.com/applications/argocd/shop"}}

	raw, err := gateway.objectDetailProvider().FetchObjectDetails(ctx, gvk, "argocd", "shop")
	require.NoError(t, err)
	require.Equal(t, want, raw.Details.(*customresource.Details).FamilyWebLinks)

	rows, err := gateway.HydrateCatalogCustomRows("a", []snapshot.ResourceQueryRow{{ClusterID: "a", Group: gvk.Group, Version: gvk.Version, Kind: gvk.Kind, Resource: "applications", Namespace: "argocd", Name: "shop"}})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, want, rows[0].FamilyWebLinks)
}

// A custom resource Argo CD deploys, such as an app-of-apps child Application,
// names its manager however the panel reads its header: opening its details
// first must not cache a header without it.
func TestCustomResourceDetailsKeepTheirManagerInTheHeader(t *testing.T) {
	gvk := schema.GroupVersionKind{Group: "argoproj.io", Version: "v1alpha1", Kind: "Application"}
	client := fake.NewClientset()
	client.Discovery().(*fakediscovery.FakeDiscovery).Resources = []*metav1.APIResourceList{{GroupVersion: gvk.GroupVersion().String(), APIResources: []metav1.APIResource{{Name: "applications", Kind: "Application", Namespaced: true, Verbs: metav1.Verbs{"list", "get"}}}}}
	child := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": gvk.GroupVersion().String(), "kind": gvk.Kind,
		"metadata": map[string]any{"name": "child", "namespace": "team-a", "resourceVersion": "1", "annotations": map[string]any{
			"argocd.argoproj.io/tracking-id": "team-a_parent:argoproj.io/Application:team-a/child",
		}},
	}}
	gateway := newObjectDetailResourceGateway(map[string]*clusterClients{"a": {meta: ClusterMeta{ID: "a", Name: "a"}, client: client, dynamicClient: dynamicfake.NewSimpleDynamicClient(runtime.NewScheme(), child)}})
	gateway.responseCache = newResponseCache(time.Minute, 20)
	provider := gateway.objectDetailProvider()
	ctx := snapshot.WithClusterMeta(context.Background(), snapshot.ClusterMeta{ClusterID: "a"})

	_, err := provider.FetchObjectDetails(ctx, gvk, "team-a", "child")
	require.NoError(t, err)
	meta, err := provider.(snapshot.ObjectHeaderMetadataProvider).FetchObjectHeaderMetadata(ctx, gvk, "team-a", "child")

	require.NoError(t, err)
	require.Equal(t, []snapshot.ObjectManagerLink{{
		Manager: "Argo CD",
		Object:  resourcemodel.NewDisplayResourceLink("a", "argoproj.io", "", "Application", "", "team-a", "parent"),
	}}, meta.ManagedBy)
}
