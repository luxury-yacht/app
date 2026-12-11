package argocd

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	ktesting "k8s.io/client-go/testing"
)

// Argo CD records the Application that manages an object in the object's
// tracking id. It is read the way Argo CD reads it, so an id copied onto
// another object, a malformed id, or the instance label alone names none.
func TestTrackedApplicationReadsArgoCDsTrackingID(t *testing.T) {
	object := func(apiVersion, kind, namespace, name string, annotations, labels map[string]string) *unstructured.Unstructured {
		obj := &unstructured.Unstructured{}
		obj.SetAPIVersion(apiVersion)
		obj.SetKind(kind)
		obj.SetNamespace(namespace)
		obj.SetName(name)
		obj.SetAnnotations(annotations)
		obj.SetLabels(labels)
		return obj
	}
	tracked := func(id string) map[string]string {
		return map[string]string{"argocd.argoproj.io/tracking-id": id}
	}
	cases := []struct {
		name   string
		object *unstructured.Unstructured
		want   TrackedApplication
		found  bool
	}{
		{
			name:   "an Application in Argo CD's own namespace records only its name",
			object: object("apps/v1", "Deployment", "store", "web", tracked("shop:apps/Deployment:store/web"), nil),
			want:   TrackedApplication{Name: "shop"}, found: true,
		},
		{
			name:   "an Application in another namespace records that namespace",
			object: object("apps/v1", "Deployment", "store", "web", tracked("team-a_shop:apps/Deployment:store/web"), nil),
			want:   TrackedApplication{Namespace: "team-a", Name: "shop"}, found: true,
		},
		{
			name:   "a core kind records an empty group",
			object: object("v1", "ConfigMap", "store", "settings", tracked("shop:/ConfigMap:store/settings"), nil),
			want:   TrackedApplication{Name: "shop"}, found: true,
		},
		{
			name:   "a cluster-scoped object records the destination namespace",
			object: object("rbac.authorization.k8s.io/v1", "ClusterRole", "", "reader", tracked("shop:rbac.authorization.k8s.io/ClusterRole:store/reader"), nil),
			want:   TrackedApplication{Name: "shop"}, found: true,
		},
		{
			name:   "an id copied from another object",
			object: object("apps/v1", "Deployment", "store", "web", tracked("shop:apps/Deployment:store/api"), nil),
		},
		{
			name:   "an id copied into another namespace",
			object: object("apps/v1", "Deployment", "other", "web", tracked("shop:apps/Deployment:store/web"), nil),
		},
		{
			name:   "an id copied onto another kind",
			object: object("apps/v1", "StatefulSet", "store", "web", tracked("shop:apps/Deployment:store/web"), nil),
		},
		{
			name:   "a malformed id",
			object: object("apps/v1", "Deployment", "store", "web", tracked("shop"), nil),
		},
		{
			name:   "only the instance label, which charts set without Argo CD",
			object: object("apps/v1", "Deployment", "store", "web", nil, map[string]string{"app.kubernetes.io/instance": "shop"}),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, found := TrackedApplicationOf(tc.object)
			require.Equal(t, tc.found, found)
			require.Equal(t, tc.want, got)
		})
	}
}

// An object names its Application by name alone, so a same-named Application of
// another Argo CD installation, or one deploying elsewhere, is not its manager.
// The Application is credited only as its own Argo CD would credit it.
func TestArgoCDCreditsOnlyTheApplicationItsInstallationTracks(t *testing.T) {
	// An Application that compared against destination and lists store/web.
	application := func(namespace, controllerNamespace, destination string) *unstructured.Unstructured {
		return resourceJSON(`{"apiVersion":"argoproj.io/v1alpha1","kind":"Application",
			"metadata":{"name":"shop","namespace":"` + namespace + `"},
			"spec":{"destination":` + destination + `},
			"status":{"controllerNamespace":"` + controllerNamespace + `",
				"sync":{"comparedTo":{"destination":` + destination + `}},
				"resources":[{"group":"apps","version":"v1","kind":"Deployment","namespace":"store","name":"web"}]}}`)
	}
	withoutWeb := func(application *unstructured.Unstructured) *unstructured.Unstructured {
		require.NoError(t, unstructured.SetNestedSlice(application.Object, []any{
			map[string]any{"group": "apps", "version": "v1", "kind": "Deployment", "namespace": "store", "name": "api"},
		}, "status", "resources"))
		return application
	}
	movedHere := func(application *unstructured.Unstructured) *unstructured.Unstructured {
		require.NoError(t, unstructured.SetNestedMap(application.Object, map[string]any{"server": "https://prod.example.com"}, "status", "sync", "comparedTo", "destination"))
		return application
	}
	deployment := func(trackingID, installationID string) *unstructured.Unstructured {
		annotations := map[string]any{trackingAnnotation: trackingID}
		if installationID != "" {
			annotations["argocd.argoproj.io/installation-id"] = installationID
		}
		obj := resourceJSON(`{"apiVersion":"apps/v1","kind":"Deployment","metadata":{"name":"web","namespace":"store"}}`)
		obj.SetAnnotations(nil)
		require.NoError(t, unstructured.SetNestedField(obj.Object, annotations, "metadata", "annotations"))
		return obj
	}
	settings := func(installationID string) *unstructured.Unstructured {
		cm := argoSettings("argocd", "")
		if installationID != "" {
			require.NoError(t, unstructured.SetNestedField(cm.Object, installationID, "data", "installationID"))
		}
		return cm
	}
	local := `{"server":"https://kubernetes.default.svc"}`
	unqualified := "shop:apps/Deployment:store/web"
	forbidden := func(client *dynamicfake.FakeDynamicClient) {
		client.PrependReactor("get", "configmaps", func(ktesting.Action) (bool, runtime.Object, error) {
			return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "configmaps"}, "argocd-cm", nil)
		})
	}
	for _, test := range []struct {
		name        string
		application *unstructured.Unstructured
		object      *unstructured.Unstructured
		settings    *unstructured.Unstructured
		deny        bool
		credited    bool
	}{
		{"an installation without an ID", application("argocd", "argocd", local), deployment(unqualified, ""), settings(""), false, true},
		{"this installation's ID", application("argocd", "argocd", local), deployment(unqualified, "hub"), settings("hub"), false, true},
		{"another installation's ID", application("argocd", "argocd", local), deployment(unqualified, "remote"), settings("hub"), false, false},
		{"no ID where this installation sets one", application("argocd", "argocd", local), deployment(unqualified, ""), settings("hub"), false, false},
		// Only an installation with an ID stamps one, so the stamp names another deployer.
		{"another installation's ID where this one sets none", application("argocd", "argocd", local), deployment(unqualified, "remote"), settings(""), false, false},
		{"unreadable settings", application("argocd", "argocd", local), deployment(unqualified, ""), settings(""), true, false},
		{"a name alone names Argo CD's own namespace", application("team-a", "argocd", local), deployment(unqualified, ""), settings(""), false, false},
		{"an Application outside Argo CD's namespace", application("team-a", "argocd", local), deployment("team-a_shop:apps/Deployment:store/web", ""), settings(""), false, true},
		{"an Application deploying to another cluster", application("argocd", "argocd", `{"server":"https://prod.example.com"}`), deployment(unqualified, ""), settings(""), false, false},
		// Another controller can apply an object under the same Application
		// name; only the Application whose own list includes it manages it here.
		{"an Application that does not list the object", withoutWeb(application("argocd", "argocd", local)), deployment(unqualified, ""), settings(""), false, false},
		// Its list still describes the cluster it compared against last.
		{"an Application moved here but not compared yet", movedHere(application("argocd", "argocd", local)), deployment(unqualified, ""), settings(""), false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme(), test.settings)
			if test.deny {
				forbidden(client)
			}

			credited := NewResolver("cluster-a", client).Credits(context.Background(), test.application, test.object, testAPIServer)

			require.Equal(t, test.credited, credited)
		})
	}
}

func resourceJSON(raw string) *unstructured.Unstructured {
	object := &unstructured.Unstructured{}
	if err := object.UnmarshalJSON([]byte(raw)); err != nil {
		panic(err)
	}
	return object
}

// Argo CD omits an empty group and namespace from status.resources (core kinds,
// cluster-scoped kinds), so those objects must still match their entries.
func TestArgoCDCreditsMatchHowArgoCDRecordsCoreAndClusterScopedObjects(t *testing.T) {
	for _, test := range []struct{ name, object, trackingID, entry string }{
		{"a core kind", `{"apiVersion":"v1","kind":"Service","metadata":{"name":"web","namespace":"store"}}`,
			"shop:/Service:store/web", `{"version":"v1","kind":"Service","namespace":"store","name":"web"}`},
		{"a cluster-scoped kind", `{"apiVersion":"rbac.authorization.k8s.io/v1","kind":"ClusterRole","metadata":{"name":"reader"}}`,
			"shop:rbac.authorization.k8s.io/ClusterRole:/reader", `{"group":"rbac.authorization.k8s.io","version":"v1","kind":"ClusterRole","name":"reader"}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			application := resourceJSON(`{"apiVersion":"argoproj.io/v1alpha1","kind":"Application",
				"metadata":{"name":"shop","namespace":"argocd"},
				"status":{"controllerNamespace":"argocd","sync":{"comparedTo":{"destination":{"server":"https://kubernetes.default.svc"}}},
					"resources":[` + test.entry + `]}}`)
			object := resourceJSON(test.object)
			require.NoError(t, unstructured.SetNestedField(object.Object, test.trackingID, "metadata", "annotations", trackingAnnotation))
			client := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme(), argoSettings("argocd", ""))

			require.True(t, NewResolver("cluster-a", client).Credits(context.Background(), application, object, testAPIServer))
		})
	}
}
