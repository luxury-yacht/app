package backend

import (
	"context"
	"testing"

	"github.com/luxury-yacht/app/backend/objectcatalog"
	"github.com/luxury-yacht/app/backend/refresh/snapshot"
	"github.com/luxury-yacht/app/backend/resourcemodel"
	"github.com/luxury-yacht/app/backend/resources/common"
	"github.com/luxury-yacht/app/backend/resources/customresource"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	fakediscovery "k8s.io/client-go/discovery/fake"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
)

// The Flux table's Source column and a Kustomization's Overview both open the
// GitRepository it reads from, resolved through cluster discovery.
func TestFluxRowsAndDetailsOpenTheSourceTheyReadFrom(t *testing.T) {
	client := fake.NewClientset()
	client.Discovery().(*fakediscovery.FakeDiscovery).Resources = []*metav1.APIResourceList{
		{GroupVersion: "source.toolkit.fluxcd.io/v1", APIResources: []metav1.APIResource{{Name: "gitrepositories", Kind: "GitRepository", Namespaced: true, Verbs: metav1.Verbs{"get", "list"}}}},
		{GroupVersion: "kustomize.toolkit.fluxcd.io/v1", APIResources: []metav1.APIResource{{Name: "kustomizations", Kind: "Kustomization", Namespaced: true, Verbs: metav1.Verbs{"get", "list"}}}},
	}
	kustomization := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "kustomize.toolkit.fluxcd.io/v1", "kind": "Kustomization",
		"metadata": map[string]any{"name": "apps", "namespace": "flux-system"},
		"spec":     map[string]any{"sourceRef": map[string]any{"kind": "GitRepository", "name": "platform"}, "dependsOn": []any{map[string]any{"name": "infra"}}},
	}}
	dynamic := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme(), kustomization)
	gateway := newObjectDetailResourceGateway(map[string]*clusterClients{"a": {meta: ClusterMeta{ID: "a", Name: "a"}, client: client, dynamicClient: dynamic}})
	ctx := snapshot.WithClusterMeta(context.Background(), snapshot.ClusterMeta{ClusterID: "a"})
	catalog := objectcatalog.NewService(objectcatalog.Dependencies{ClusterID: "a", Common: common.Dependencies{KubernetesClient: client}}, nil)
	_, found, err := catalog.ResolveResourceForGVK(ctx, schema.GroupVersionKind{Group: "source.toolkit.fluxcd.io", Version: "v1", Kind: "GitRepository"})
	require.NoError(t, err)
	require.True(t, found)
	gateway.refreshProjection.publishCatalogEntry("a", &objectCatalogEntry{service: catalog, meta: ClusterMeta{ID: "a"}})

	rows, err := gateway.HydrateCatalogCustomRows("a", []snapshot.ResourceQueryRow{
		{ClusterID: "a", Group: "kustomize.toolkit.fluxcd.io", Version: "v1", Kind: "Kustomization", Resource: "kustomizations", Namespace: "flux-system", Name: "apps"},
	})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	source := rows[0].Flux.Source
	require.NotNil(t, source.Ref)
	require.Equal(t, "v1", source.Ref.Version)
	require.Equal(t, "gitrepositories", source.Ref.Resource)
	require.Equal(t, "flux-system", source.Ref.Namespace)
	require.Equal(t, "platform", source.Ref.Name)

	raw, err := gateway.objectDetailProvider().FetchObjectDetails(ctx, kustomization.GroupVersionKind(), "flux-system", "apps")
	require.NoError(t, err)
	facts := raw.Details.(*customresource.Details).Flux.Kustomization
	require.Equal(t, source, facts.Source)
	require.NotNil(t, facts.DependsOn[0].Ref)
	require.Equal(t, "kustomizations", facts.DependsOn[0].Ref.Resource)
}

// A Kustomization's Details list its inventory; an object opens only when this
// cluster's catalog holds it.
func TestFluxDetailsOpenTheManagedResourcesThatExist(t *testing.T) {
	client := fake.NewClientset()
	client.Discovery().(*fakediscovery.FakeDiscovery).Resources = []*metav1.APIResourceList{
		{GroupVersion: "kustomize.toolkit.fluxcd.io/v1", APIResources: []metav1.APIResource{{Name: "kustomizations", Kind: "Kustomization", Namespaced: true, Verbs: metav1.Verbs{"get", "list"}}}},
	}
	kustomization := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "kustomize.toolkit.fluxcd.io/v1", "kind": "Kustomization",
		"metadata": map[string]any{"name": "apps", "namespace": "flux-system", "resourceVersion": "1", "generation": int64(3)},
		"spec":     map[string]any{"path": "./apps"},
		// Flux has applied the current spec, so its inventory is this cluster's.
		"status": map[string]any{"observedGeneration": int64(3), "inventory": map[string]any{"entries": []any{
			map[string]any{"id": "shop_api__Service", "v": "v1"},
			// Pruned since Flux last wrote its inventory.
			map[string]any{"id": "shop_gone__Service", "v": "v1"},
		}}},
	}}
	gateway := newObjectDetailResourceGateway(map[string]*clusterClients{"a": {
		meta: ClusterMeta{ID: "a", Name: "a"}, client: client, restConfig: &rest.Config{Host: "https://cluster-a"},
		dynamicClient: dynamicfake.NewSimpleDynamicClient(runtime.NewScheme(), kustomization),
	}})
	service := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Service", "metadata": map[string]any{"name": "api", "namespace": "shop", "uid": "api-uid"},
	}}
	publishTestCatalog(t, gateway, "a", []*metav1.APIResourceList{{
		GroupVersion: "v1", APIResources: []metav1.APIResource{{Name: "services", Kind: "Service", Namespaced: true, Verbs: metav1.Verbs{"list", "watch", "get"}}},
	}}, service)
	ctx := snapshot.WithClusterMeta(context.Background(), snapshot.ClusterMeta{ClusterID: "a"})

	raw, err := gateway.objectDetailProvider().FetchObjectDetails(ctx, kustomization.GroupVersionKind(), "flux-system", "apps")
	require.NoError(t, err)
	links := raw.Details.(*customresource.Details).Flux.ManagedResources
	require.Len(t, links, 2)
	require.Equal(t, &resourcemodel.ResourceRef{ClusterID: "a", Version: "v1", Kind: "Service", Resource: "services", Namespace: "shop", Name: "api", UID: "api-uid"}, links[0].Ref)
	require.Nil(t, links[1].Ref, "an object the cluster no longer holds must not get a link")
	require.Equal(t, "gone", links[1].Display.Name)
}

// An object Flux applies names the Kustomization that applies it in the Details
// tab, linked only when the catalog holds that one Kustomization and its own
// inventory lists the object: a Kustomization of the same name in another
// cluster stamps the same labels.
func TestObjectHeaderMetadataLinksTheFluxDeployerThatListsTheObject(t *testing.T) {
	for _, test := range []struct {
		name      string
		inventory string
		linked    bool
	}{
		{"listed in its inventory", "default_my-db_rds.services.k8s.aws_DBInstance", true},
		{"not listed", "default_other-db_rds.services.k8s.aws_DBInstance", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			clusterID := "headermeta-flux-" + map[bool]string{true: "linked", false: "unlinked"}[test.linked]
			app := newCollidingDBInstanceCluster(t, clusterID)
			deps, ok := app.resourceDependenciesForClusterID(clusterID)
			require.True(t, ok)
			gvr := schema.GroupVersionResource{Group: "rds.services.k8s.aws", Version: "v1alpha1", Resource: "dbinstances"}
			resource := deps.DynamicClient.Resource(gvr).Namespace("default")
			object, err := resource.Get(context.Background(), "my-db", metav1.GetOptions{})
			require.NoError(t, err)
			object.SetLabels(map[string]string{
				"kustomize.toolkit.fluxcd.io/name":      "apps",
				"kustomize.toolkit.fluxcd.io/namespace": "flux-system",
			})
			_, err = resource.Update(context.Background(), object, metav1.UpdateOptions{})
			require.NoError(t, err)
			kustomization := &unstructured.Unstructured{Object: map[string]any{
				"apiVersion": "kustomize.toolkit.fluxcd.io/v1", "kind": "Kustomization",
				"metadata": map[string]any{"name": "apps", "namespace": "flux-system", "uid": "apps-uid", "generation": int64(3)},
				"status": map[string]any{
					"observedGeneration": int64(3),
					"inventory":          map[string]any{"entries": []any{map[string]any{"id": test.inventory, "v": "v1alpha1"}}},
				},
			}}
			publishTestCatalog(t, app.gateway, clusterID, []*metav1.APIResourceList{{
				GroupVersion: "kustomize.toolkit.fluxcd.io/v1",
				APIResources: []metav1.APIResource{{Name: "kustomizations", Kind: "Kustomization", Namespaced: true, Verbs: []string{"list", "watch", "get"}}},
			}}, kustomization)
			kustomizations := schema.GroupVersionResource{Group: "kustomize.toolkit.fluxcd.io", Version: "v1", Resource: "kustomizations"}
			_, err = deps.DynamicClient.Resource(kustomizations).Namespace("flux-system").Create(context.Background(), kustomization, metav1.CreateOptions{})
			require.NoError(t, err)
			provider := app.gateway.objectDetailProvider().(snapshot.ObjectHeaderMetadataProvider)

			meta, err := provider.FetchObjectHeaderMetadata(
				snapshot.WithClusterMeta(context.Background(), snapshot.ClusterMeta{ClusterID: clusterID, ClusterName: "ctx"}),
				ackDBInstanceGVK, "default", "my-db",
			)

			require.NoError(t, err)
			require.Len(t, meta.ManagedBy, 1)
			require.Equal(t, "Flux", meta.ManagedBy[0].Manager)
			if !test.linked {
				require.Nil(t, meta.ManagedBy[0].Object.Ref, "a Kustomization that does not list the object must not be linked")
				require.Equal(t, "Kustomization", meta.ManagedBy[0].Object.Display.Kind)
				require.Equal(t, "apps", meta.ManagedBy[0].Object.Display.Name)
				return
			}
			require.NotNil(t, meta.ManagedBy[0].Object.Ref)
			ref := *meta.ManagedBy[0].Object.Ref
			require.Equal(t, "kustomizations", ref.Resource)
			require.Equal(t, "flux-system", ref.Namespace)
			require.Equal(t, "apps", ref.Name)
		})
	}
}
