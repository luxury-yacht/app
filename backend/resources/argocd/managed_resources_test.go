package argocd

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/luxury-yacht/app/backend/resourcemodel"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	ktesting "k8s.io/client-go/testing"
)

// clusterObjects is the viewed cluster's catalog: the live objects it holds.
func clusterObjects() resourcemodel.ObjectFinder {
	ref := func(group, kind, resource, namespace, name string) resourcemodel.ResourceRef {
		return resourcemodel.ResourceRef{ClusterID: "cluster-a", Group: group, Version: "v1", Kind: kind, Resource: resource, Namespace: namespace, Name: name}
	}
	live := []resourcemodel.ResourceRef{
		ref("apps", "Deployment", "deployments", "store", "web"),
		ref("", "ConfigMap", "configmaps", "store", "settings"),
		ref("", "ConfigMap", "configmaps", "store", "stale"),
		ref("rbac.authorization.k8s.io", "ClusterRole", "clusterroles", "", "reader"),
		ref("", "Service", "services", "store", "api"),
		ref("batch", "Job", "jobs", "store", "migrate"),
	}
	return func(group, kind, namespace, name string) (resourcemodel.ResourceRef, bool) {
		for _, object := range live {
			if object.Group == group && object.Kind == kind && object.Namespace == namespace && object.Name == name {
				return object, true
			}
		}
		return resourcemodel.ResourceRef{}, false
	}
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

// enrichManaged enriches an Application whose recorded comparison used its
// current destination.
func enrichManaged(t *testing.T, client *dynamicfake.FakeDynamicClient, find resourcemodel.ObjectFinder, destination, status string) *ApplicationFacts {
	t.Helper()
	return enrichManagedComparedTo(t, client, find, destination, destination, status)
}

// enrichManagedComparedTo enriches an Application whose status.resources Argo CD
// last compared against recorded (status.sync.comparedTo.destination); an empty
// recorded destination means none is recorded.
func enrichManagedComparedTo(t *testing.T, client *dynamicfake.FakeDynamicClient, find resourcemodel.ObjectFinder, destination, recorded, status string) *ApplicationFacts {
	t.Helper()
	object := resource("Application", `{"project":"default","destination":`+destination+`}`, status)
	if recorded != "" {
		var comparedTo map[string]any
		require.NoError(t, json.Unmarshal([]byte(recorded), &comparedTo))
		require.NoError(t, unstructured.SetNestedMap(object.Object, comparedTo, "status", "sync", "comparedTo", "destination"))
	}
	facts := BuildFacts("cluster-a", object)
	destinations := NewResolver("cluster-a", client)
	destinations.EnrichFacts(context.Background(), object, facts)
	destinations.EnrichManagedResources(context.Background(), object, facts, find, testAPIServer)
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
	application := enrichManaged(t, secretClient(t), clusterObjects(), `{"server":"https://kubernetes.default.svc/","namespace":"store"}`, mixedResources)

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
	// Core kinds open too.
	require.Equal(t, &resourcemodel.ResourceRef{ClusterID: "cluster-a", Group: "", Version: "v1", Kind: "Service", Resource: "services", Namespace: "store", Name: "api"}, byName["api"].Resource.Ref)
	require.Equal(t, "Degraded", byName["api"].Health)
	require.Equal(t, "error", byName["api"].HealthPresentation)
	require.Equal(t, "no endpoints", byName["api"].HealthMessage)
	require.Equal(t, "deployments", byName["web"].Resource.Ref.Resource)
	// Cluster-scoped kinds open without a namespace.
	require.Equal(t, &resourcemodel.ResourceRef{ClusterID: "cluster-a", Group: "rbac.authorization.k8s.io", Version: "v1", Kind: "ClusterRole", Resource: "clusterroles", Name: "reader"}, byName["reader"].Resource.Ref)
	// An object this cluster does not hold stays display-only.
	require.Nil(t, byName["gadget"].Resource.Ref)
	require.Equal(t, "Widget", byName["gadget"].Resource.Display.Kind)
	require.Equal(t, "warning", byName["settings"].SyncPresentation)
	require.Empty(t, byName["settings"].HealthPresentation, "kinds without an Argo CD health check report none")
	require.True(t, byName["migrate"].Hook)
	require.True(t, byName["stale"].RequiresPruning)
	// Argo CD marks every live hook as requiring pruning because hooks are never
	// in the rendered manifests; that is bookkeeping, not pending cleanup.
	require.False(t, byName["migrate"].RequiresPruning)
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
			application := enrichManaged(t, test.client, clusterObjects(), test.destination, deployment)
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

// status.resources describe the destination Argo CD last compared against, which
// it records with them. Until it compares again after the destination changes,
// they still describe the old cluster, so the recorded destination decides.
func TestManagedResourcesFollowTheDestinationArgoCDComparedAgainst(t *testing.T) {
	deployment := `{"resources":[{"group":"apps","version":"v1","kind":"Deployment","namespace":"store","name":"web","status":"Synced"}]}`
	local, remote := `{"server":"https://kubernetes.default.svc"}`, `{"server":"https://prod.example.com"}`
	for _, test := range []struct {
		name, destination, recorded string
		opens                       bool
	}{
		{"moved here, not yet compared", local, remote, false},
		{"moved away, not yet compared", remote, local, true},
		{"never compared", local, "", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			application := enrichManagedComparedTo(t, secretClient(t), clusterObjects(), test.destination, test.recorded, deployment)
			require.Len(t, application.Resources, 1)
			require.Equal(t, test.opens, application.Resources[0].Resource.Ref != nil)
		})
	}
}
