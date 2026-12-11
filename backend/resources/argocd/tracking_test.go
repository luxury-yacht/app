package argocd

import (
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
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
