package argocd

import (
	"context"
	"testing"

	"github.com/luxury-yacht/app/backend/resourcemodel"
	"github.com/luxury-yacht/app/backend/resources/common"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	ktesting "k8s.io/client-go/testing"
)

// countingResolver serves the kinds it knows and counts lookups per GVK.
type countingResolver struct {
	known   map[schema.GroupVersionKind]common.ResolvedResource
	lookups map[schema.GroupVersionKind]int
}

func (r *countingResolver) ResolveResourceForGVK(_ context.Context, gvk schema.GroupVersionKind) (common.ResolvedResource, bool, error) {
	r.lookups[gvk]++
	resolved, ok := r.known[gvk]
	return resolved, ok, nil
}

func clusterResolver() *countingResolver {
	return &countingResolver{lookups: map[schema.GroupVersionKind]int{}, known: map[schema.GroupVersionKind]common.ResolvedResource{
		{Group: "apps", Version: "v1", Kind: "Deployment"}:                       {Group: "apps", Version: "v1", Kind: "Deployment", Resource: "deployments", Namespaced: true},
		{Group: "", Version: "v1", Kind: "Service"}:                              {Group: "", Version: "v1", Kind: "Service", Resource: "services", Namespaced: true},
		{Group: "", Version: "v1", Kind: "ConfigMap"}:                            {Group: "", Version: "v1", Kind: "ConfigMap", Resource: "configmaps", Namespaced: true},
		{Group: "rbac.authorization.k8s.io", Version: "v1", Kind: "ClusterRole"}: {Group: "rbac.authorization.k8s.io", Version: "v1", Kind: "ClusterRole", Resource: "clusterroles"},
		{Group: "batch", Version: "v1", Kind: "Job"}:                             {Group: "batch", Version: "v1", Kind: "Job", Resource: "jobs", Namespaced: true},
	}}
}

func secretClient(t *testing.T, secrets ...*corev1.Secret) *dynamicfake.FakeDynamicClient {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	objects := make([]runtime.Object, 0, len(secrets))
	for _, secret := range secrets {
		objects = append(objects, secret)
	}
	return dynamicfake.NewSimpleDynamicClient(scheme, objects...)
}

func clusterSecret(name, server string) *corev1.Secret {
	return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "team-a", Labels: map[string]string{"argocd.argoproj.io/secret-type": "cluster"}}, Data: map[string][]byte{
		"server": []byte(server), "name": []byte(name),
	}}
}

func enrichManaged(t *testing.T, client *dynamicfake.FakeDynamicClient, resolver common.ResourceResolver, destination, status string) *ApplicationFacts {
	t.Helper()
	object := resource("Application", `{"project":"default","destination":`+destination+`}`, status)
	facts := BuildFacts("cluster-a", object)
	destinations := NewDestinationResolver("cluster-a", client)
	destinations.EnrichFacts(context.Background(), object, facts)
	destinations.EnrichManagedResources(context.Background(), object, facts, resolver, testAPIServer)
	return facts.Application
}

// testAPIServer is the address the app reaches cluster-a at.
const testAPIServer = "https://abc123.gr7.us-west-2.eks.example.com"

func linkName(link resourcemodel.ResourceLink) string {
	if link.Ref != nil {
		return link.Ref.Name
	}
	return link.Display.Name
}

const mixedResources = `{"resources":[
	{"group":"apps","version":"v1","kind":"Deployment","namespace":"store","name":"web","status":"Synced","health":{"status":"Healthy"}},
	{"version":"v1","kind":"ConfigMap","namespace":"store","name":"settings","status":"OutOfSync"},
	{"group":"rbac.authorization.k8s.io","version":"v1","kind":"ClusterRole","name":"reader","status":"Synced"},
	{"group":"example.com","version":"v1","kind":"Widget","namespace":"store","name":"gadget","status":"Synced","health":{"status":"Healthy"}},
	{"group":"example.com","version":"v1","kind":"Widget","namespace":"store","name":"gizmo","status":"Synced","health":{"status":"Healthy"}},
	{"version":"v1","kind":"Service","namespace":"store","name":"api","status":"Synced","health":{"status":"Degraded","message":"no endpoints"}},
	{"group":"batch","version":"v1","kind":"Job","namespace":"store","name":"migrate","hook":true,"requiresPruning":true,"health":{"status":"Progressing"}},
	{"version":"v1","kind":"ConfigMap","namespace":"store","name":"stale","status":"OutOfSync","requiresPruning":true}
]}`

func TestManagedResourcesLinkObjectsInTheViewedClusterProblemsFirst(t *testing.T) {
	resolver := clusterResolver()
	application := enrichManaged(t, secretClient(t), resolver, `{"server":"https://kubernetes.default.svc/","namespace":"store"}`, mixedResources)

	names := make([]string, 0, len(application.Resources))
	for _, managed := range application.Resources {
		names = append(names, linkName(managed.Resource))
	}
	// Degraded first, then out of sync, then progressing; Argo's order within each.
	require.Equal(t, []string{"api", "settings", "stale", "migrate", "web", "reader", "gadget", "gizmo"}, names)

	byName := map[string]ManagedResource{}
	for _, managed := range application.Resources {
		byName[linkName(managed.Resource)] = managed
	}
	// Core kinds open too: the catalog's related-link resolver cannot resolve them.
	require.Equal(t, &resourcemodel.ResourceRef{ClusterID: "cluster-a", Group: "", Version: "v1", Kind: "Service", Resource: "services", Namespace: "store", Name: "api"}, byName["api"].Resource.Ref)
	require.Equal(t, "Degraded", byName["api"].Health)
	require.Equal(t, "error", byName["api"].HealthPresentation)
	require.Equal(t, "no endpoints", byName["api"].HealthMessage)
	require.Equal(t, "deployments", byName["web"].Resource.Ref.Resource)
	// Cluster-scoped kinds open without a namespace.
	require.Equal(t, &resourcemodel.ResourceRef{ClusterID: "cluster-a", Group: "rbac.authorization.k8s.io", Version: "v1", Kind: "ClusterRole", Resource: "clusterroles", Name: "reader"}, byName["reader"].Resource.Ref)
	// A kind this cluster does not serve stays display-only.
	require.Nil(t, byName["gadget"].Resource.Ref)
	require.Equal(t, "Widget", byName["gadget"].Resource.Display.Kind)
	require.Equal(t, "warning", byName["settings"].SyncPresentation)
	require.Empty(t, byName["settings"].HealthPresentation, "kinds without an Argo CD health check report none")
	require.True(t, byName["migrate"].Hook)
	require.True(t, byName["stale"].RequiresPruning)
	// Argo CD marks every live hook as requiring pruning because hooks are never
	// in the rendered manifests; that is bookkeeping, not pending cleanup.
	require.False(t, byName["migrate"].RequiresPruning)
	require.False(t, application.ResourceHealthUnreported)
	require.Equal(t, int64(8), *application.ResourceCount)
	// Each kind is looked up once per request, so an unserved kind costs one discovery miss.
	require.Equal(t, 1, resolver.lookups[schema.GroupVersionKind{Group: "example.com", Version: "v1", Kind: "Widget"}])
	require.Equal(t, 1, resolver.lookups[schema.GroupVersionKind{Version: "v1", Kind: "ConfigMap"}])
}

func TestManagedResourcesOpenOnlyForTheClusterThatHoldsTheApplication(t *testing.T) {
	deployment := `{"resources":[{"group":"apps","version":"v1","kind":"Deployment","namespace":"store","name":"web","status":"Synced"}]}`
	denied := secretClient(t)
	denied.PrependReactor("list", "secrets", func(ktesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.NewForbidden(schema.GroupResource{Resource: "secrets"}, "", nil)
	})
	for _, test := range []struct {
		name, destination string
		client            *dynamicfake.FakeDynamicClient
		opens             bool
	}{
		{"in-cluster server", `{"server":"https://kubernetes.default.svc"}`, secretClient(t), true},
		{"implicit in-cluster name", `{"name":"in-cluster"}`, secretClient(t), true},
		{"renamed local cluster", `{"name":"hub"}`, secretClient(t, clusterSecret("hub", "https://kubernetes.default.svc")), true},
		// Argo CD still resolves "in-cluster" to its own cluster after a rename
		// (argo-cd util/db/cluster.go GetClusterServersByName).
		{"in-cluster name after a rename", `{"name":"in-cluster"}`, secretClient(t, clusterSecret("hub", "https://kubernetes.default.svc")), true},
		{"in-cluster name claimed by a remote cluster", `{"name":"in-cluster"}`, secretClient(t, clusterSecret("in-cluster", "https://prod.example.com")), false},
		// Host names compare without case: kubeconfigs and Argo CD may differ.
		{"this cluster's API address", `{"server":"https://ABC123.gr7.us-west-2.eks.example.com/"}`, secretClient(t), true},
		{"name registered for this cluster's API address", `{"name":"svc"}`, secretClient(t, clusterSecret("svc", "https://ABC123.gr7.us-west-2.eks.example.com")), true},
		{"remote server", `{"server":"https://prod.example.com"}`, secretClient(t), false},
		{"remote name", `{"name":"prod"}`, secretClient(t, clusterSecret("prod", "https://prod.example.com")), false},
		{"unreadable registrations", `{"name":"in-cluster"}`, denied, false},
		{"name and server both set", `{"name":"in-cluster","server":"https://kubernetes.default.svc"}`, secretClient(t), false},
		{"no destination", `{}`, secretClient(t), false},
	} {
		t.Run(test.name, func(t *testing.T) {
			application := enrichManaged(t, test.client, clusterResolver(), test.destination, deployment)
			require.Len(t, application.Resources, 1)
			link := application.Resources[0].Resource
			if test.opens {
				require.NotNil(t, link.Ref)
				require.Equal(t, "cluster-a", link.Ref.ClusterID)
				return
			}
			require.Nil(t, link.Ref, "objects in another cluster must not open in this one")
			require.Equal(t, "web", link.Display.Name)
		})
	}
}

func TestManagedResourcesMarkHealthKeptInTheResourceTree(t *testing.T) {
	application := enrichManaged(t, secretClient(t), clusterResolver(), `{"server":"https://kubernetes.default.svc"}`,
		`{"resourceHealthSource":"appTree","resources":[{"group":"apps","version":"v1","kind":"Deployment","namespace":"store","name":"web","status":"Synced"}]}`)
	require.True(t, application.ResourceHealthUnreported)
	require.Empty(t, application.Resources[0].Health)
}
