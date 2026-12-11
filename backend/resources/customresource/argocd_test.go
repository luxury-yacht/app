package customresource

import (
	"encoding/json"
	"github.com/luxury-yacht/app/backend/kind/streamrows"
	"github.com/luxury-yacht/app/backend/objectaction"
	"github.com/luxury-yacht/app/backend/resourcemodel"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"testing"
)

func TestArgoCDNamespaceRowsAndDetailsUseTheSameProjection(t *testing.T) {
	for _, test := range []struct{ kind, resource, spec, status, health, project string }{
		{"Application", "applications", `{"project":"production","source":{"repoURL":"https://git.example.com/config"},"destination":{"server":"https://prod.example.com","namespace":"store"}}`, `{"health":{"status":"Progressing"},"sync":{"status":"OutOfSync"}}`, "Progressing", "production"},
		{"ApplicationSet", "applicationsets", `{"template":{"spec":{"project":"{{project}}","destination":{"name":"{{cluster}}"}}}}`, `{"conditions":[{"type":"ResourcesUpToDate","status":"True"}]}`, "Healthy", "{{project}}"},
		{"AppProject", "appprojects", `{"sourceRepos":["repo"],"roles":[{"name":"reader"}]}`, `{}`, "", ""},
	} {
		t.Run(test.kind, func(t *testing.T) {
			object := &unstructured.Unstructured{}
			require.NoError(t, object.UnmarshalJSON([]byte(`{"apiVersion":"argoproj.io/v1alpha1","kind":"`+test.kind+`","metadata":{"name":"shop","namespace":"team-a"},"spec":`+test.spec+`,"status":`+test.status+`}`)))
			descriptor := NewDescriptor("argoproj.io", "v1alpha1", test.resource, test.kind, test.resource+".argoproj.io")
			detail := BuildDetails("cluster-a", object, descriptor, resourcemodel.ResourceScopeNamespaced)
			row := BuildNamespaceStreamSummary(streamrows.ClusterMeta{ClusterID: "cluster-a"}, object, descriptor, "team-a")
			require.Equal(t, detail.Ref, row.Ref)
			require.Equal(t, detail.Status, row.Status)
			require.Equal(t, detail.StatusPresentation, row.StatusPresentation)
			require.Equal(t, test.health, row.ArgoCD.Health)
			require.Equal(t, test.project, row.ArgoCD.Project)
			encoded, err := json.Marshal(row.ArgoCD)
			require.NoError(t, err)
			require.NotContains(t, string(encoded), "sourceRepos")
			require.NotContains(t, string(encoded), "roles")
		})
	}
}

// The panel offers exactly what the details say this object offers, so the
// details carry each family action with the reason it is unavailable, if any.
func TestDetailsOfferFamilyActionsWithTheirAvailability(t *testing.T) {
	build := func(t *testing.T, kind, metadata string) *Details {
		t.Helper()
		object := &unstructured.Unstructured{}
		require.NoError(t, object.UnmarshalJSON([]byte(`{"apiVersion":"argoproj.io/v1alpha1","kind":"`+kind+`","metadata":`+metadata+`}`)))
		descriptor := NewDescriptor("argoproj.io", "v1alpha1", "resources", kind, "resources.argoproj.io")
		return BuildDetails("cluster-a", object, descriptor, resourcemodel.ResourceScopeNamespaced)
	}

	t.Run("an Application can be refreshed", func(t *testing.T) {
		detail := build(t, "Application", `{"name":"shop","namespace":"argocd"}`)
		require.Equal(t, []objectaction.FamilyActionAvailability{{ID: "argocd-refresh"}, {ID: "argocd-hard-refresh"}}, detail.FamilyActions)
	})

	t.Run("a pending refresh disables both refreshes with a reason", func(t *testing.T) {
		detail := build(t, "Application", `{"name":"shop","namespace":"argocd","annotations":{"argocd.argoproj.io/refresh":"normal"}}`)
		require.Len(t, detail.FamilyActions, 2)
		for _, action := range detail.FamilyActions {
			require.NotEmpty(t, action.DisabledReason, action.ID)
		}
	})

	t.Run("kinds without declared actions offer none", func(t *testing.T) {
		require.Empty(t, build(t, "AppProject", `{"name":"default","namespace":"argocd"}`).FamilyActions)
	})
}

// The object panel's Details show an Application's sync history; its table
// row, rebuilt on every update, never carries it.
func TestArgoCDApplicationDetailsCarrySyncHistoryAndRowsDoNot(t *testing.T) {
	object := &unstructured.Unstructured{}
	require.NoError(t, object.UnmarshalJSON([]byte(`{"apiVersion":"argoproj.io/v1alpha1","kind":"Application","metadata":{"name":"shop","namespace":"team-a"},"spec":{"destination":{"namespace":"store"}},"status":{"history":[{"id":7,"revision":"abc123","deployedAt":"2026-12-03T12:00:00Z","initiatedBy":{"username":"alice"}}]}}`)))
	descriptor := NewDescriptor("argoproj.io", "v1alpha1", "applications", "Application", "applications.argoproj.io")

	detail := BuildDetails("cluster-a", object, descriptor, resourcemodel.ResourceScopeNamespaced)
	row := BuildNamespaceStreamSummary(streamrows.ClusterMeta{ClusterID: "cluster-a"}, object, descriptor, "team-a")

	require.Len(t, detail.ArgoCD.Application.History, 1)
	require.Equal(t, int64(7), detail.ArgoCD.Application.History[0].ID)
	encoded, err := json.Marshal(row)
	require.NoError(t, err)
	require.NotContains(t, string(encoded), "abc123")
}
