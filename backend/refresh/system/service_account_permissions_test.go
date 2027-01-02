package system

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	authorizationv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	fakediscovery "k8s.io/client-go/discovery/fake"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/luxury-yacht/app/backend/objectcatalog"
	"github.com/luxury-yacht/app/backend/rbacaccess"
	"github.com/luxury-yacht/app/backend/refresh/ingest/ingesttest"
	"github.com/luxury-yacht/app/backend/refresh/snapshot"
	"github.com/luxury-yacht/app/backend/resources/common"
)

const builderDetailsScope = "team-a:/v1:ServiceAccount:builder"

func newDiscoveredCatalog(t *testing.T, resources []*metav1.APIResourceList) *objectcatalog.Service {
	t.Helper()
	client := fake.NewClientset()
	client.Discovery().(*fakediscovery.FakeDiscovery).Resources = resources
	catalog := objectcatalog.NewService(objectcatalog.Dependencies{ClusterID: "c1", Common: common.Dependencies{
		KubernetesClient: client, DynamicClient: dynamicfake.NewSimpleDynamicClient(runtime.NewScheme()),
	}}, nil)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- catalog.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	require.Eventually(t, func() bool { return catalog.APIResources().Ready }, 3*time.Second, 10*time.Millisecond)
	return catalog
}

func TestServiceAccountRoleBindingUsesDiscoveredResourceScopes(t *testing.T) {
	catalog := newDiscoveredCatalog(t, []*metav1.APIResourceList{
		{GroupVersion: "one.example/v1", APIResources: []metav1.APIResource{{Name: "widgets", Kind: "Widget"}}},
		{GroupVersion: "two.example/v1", APIResources: []metav1.APIResource{{Name: "widgets", Kind: "Widget", Namespaced: true}}},
	})
	server := newReflectorAPIServer(t)
	server.Create(t, &rbacv1.ClusterRole{
		ObjectMeta: metav1.ObjectMeta{Name: "mixed"},
		Rules: []rbacv1.PolicyRule{
			{APIGroups: []string{"one.example", "two.example"}, Resources: []string{"widgets"}, Verbs: []string{"get"}},
			{APIGroups: []string{"one.example"}, Resources: []string{"widgets/status"}, Verbs: []string{"watch"}},
			{APIGroups: []string{"*"}, Resources: []string{"*"}, Verbs: []string{"list"}},
		},
	})
	server.Create(t, &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "reader", Namespace: "team-a"},
		RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "mixed"},
		Subjects:   []rbacv1.Subject{builderAccount},
	})
	h := newReflectorHarness(t, server, "", func(cfg *Config) { cfg.ObjectCatalogService = func() *objectcatalog.Service { return catalog } })
	grants := h.permissions(t).Grants
	require.Len(t, grants, 2)
	require.Equal(t, []string{"two.example"}, grants[0].Rule.APIGroups)
	require.Equal(t, []string{"*"}, grants[1].Rule.Resources)
}

var builderAccount = rbacv1.Subject{Kind: "ServiceAccount", Name: "builder", Namespace: "team-a"}

func seedPermissionsCluster(t *testing.T, server *ingesttest.APIServer) {
	t.Helper()
	for _, name := range []string{"team-a", "team-b"} {
		server.Create(t, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}})
	}
	server.Create(t, &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: "builder", Namespace: "team-a"}})
	server.Create(t, &rbacv1.ClusterRole{
		ObjectMeta: metav1.ObjectMeta{Name: "view"},
		Rules:      []rbacv1.PolicyRule{{APIGroups: []string{""}, Resources: []string{"pods"}, Verbs: []string{"get", "list"}}},
	})
	server.Create(t, &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "cross-namespace", Namespace: "team-b"},
		RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "view"},
		Subjects:   []rbacv1.Subject{builderAccount},
	})
	server.Create(t, &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "dangling", Namespace: "team-a"},
		RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: "gone"},
		Subjects:   []rbacv1.Subject{{Kind: "ServiceAccount", Name: "builder"}},
	})
	server.Create(t, &rbacv1.ClusterRoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "every-account"},
		RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "view"},
		Subjects:   []rbacv1.Subject{{Kind: "Group", Name: "system:serviceaccounts"}},
	})
}

func (h *reflectorHarness) permissions(t *testing.T) *snapshot.ObjectPermissions {
	t.Helper()
	snap, err := h.subsystem.SnapshotService.Build(context.Background(), "object-details", "c1|"+builderDetailsScope)
	require.NoError(t, err)
	return snap.Payload.(snapshot.ObjectDetailsSnapshotPayload).Permissions
}

func grantSources(section *snapshot.ObjectPermissions) []string {
	names := make([]string, 0, len(section.Grants))
	for _, grant := range section.Grants {
		names = append(names, grant.Namespace+":"+grant.Binding.Kind+"/"+grant.Binding.Name)
	}
	return names
}

func sourceStates(section *snapshot.ObjectPermissions) map[string]snapshot.ObjectPermissionsSourceState {
	states := make(map[string]snapshot.ObjectPermissionsSourceState, len(section.Sources))
	for _, source := range section.Sources {
		states[source.Kind] = source.State
	}
	return states
}

// The production subsystem joins a service account's bindings from the
// owned RBAC reflectors with live role reads, and a binding created later
// reaches its open Details through the object-details signal.
func TestServiceAccountPermissionsFromProductionStores(t *testing.T) {
	server := newReflectorAPIServer(t)
	seedPermissionsCluster(t, server)
	h := newReflectorHarness(t, server, "")

	section := h.permissions(t)
	require.NotNil(t, section)
	require.Equal(t, []string{":ClusterRoleBinding/every-account", "team-b:RoleBinding/cross-namespace"}, grantSources(section))
	require.Equal(t, []rbacaccess.RoleProblem{{
		Role:     section.Problems[0].Role,
		State:    rbacaccess.RoleMissing,
		Bindings: section.Problems[0].Bindings,
	}}, section.Problems)
	require.Equal(t, "Role", section.Problems[0].Role.Kind)
	require.Equal(t, "team-a", section.Problems[0].Role.Namespace)
	require.Equal(t, "gone", section.Problems[0].Role.Name)
	require.Equal(t, map[string]snapshot.ObjectPermissionsSourceState{
		"RoleBinding": snapshot.ObjectPermissionsSourceReady, "ClusterRoleBinding": snapshot.ObjectPermissionsSourceReady,
	}, sourceStates(section))

	details := h.subscribe(t, "object-details", builderDetailsScope)
	other := h.subscribe(t, "object-details", "team-a:/v1:ConfigMap:builder")
	server.Create(t, &rbacv1.ClusterRoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "by-username"},
		RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "view"},
		Subjects:   []rbacv1.Subject{{Kind: "User", Name: "system:serviceaccount:team-a:builder"}},
	})
	require.Positive(t, collect(details, 2*time.Second), "a new binding must ring the account's open Details")
	require.Zero(t, collect(other, 100*time.Millisecond))
	require.Contains(t, grantSources(h.permissions(t)), ":ClusterRoleBinding/by-username")
}

// Before the RBAC reflectors sync, the section says it is still loading
// instead of reading as an account with no permissions.
func TestServiceAccountPermissionsBeforeTheStoresSync(t *testing.T) {
	server := newReflectorAPIServer(t)
	seedPermissionsCluster(t, server)
	h := newUnstartedReflectorHarness(t, server, "")

	section := h.permissions(t)

	require.Empty(t, section.Grants)
	require.Equal(t, map[string]snapshot.ObjectPermissionsSourceState{
		"RoleBinding": snapshot.ObjectPermissionsSourceSyncing, "ClusterRoleBinding": snapshot.ObjectPermissionsSourceSyncing,
	}, sourceStates(section))
}

// An identity that can't list RoleBindings still sees what ClusterRoleBindings
// grant, and the section says RoleBindings couldn't be read.
func TestServiceAccountPermissionsWithADeniedBindingSource(t *testing.T) {
	server := newReflectorAPIServer(t)
	server.Allow(func(attrs authorizationv1.ResourceAttributes) bool {
		return attrs.Group != "metrics.k8s.io" && attrs.Resource != "rolebindings"
	})
	seedPermissionsCluster(t, server)
	h := newReflectorHarness(t, server, "")

	section := h.permissions(t)

	require.Equal(t, []string{":ClusterRoleBinding/every-account"}, grantSources(section))
	require.Equal(t, map[string]snapshot.ObjectPermissionsSourceState{
		"RoleBinding": snapshot.ObjectPermissionsSourceUnreadable, "ClusterRoleBinding": snapshot.ObjectPermissionsSourceReady,
	}, sourceStates(section))
}

// Under a namespace scope, RoleBindings load only in the scoped namespaces
// the identity may list; the section names the scope and the namespaces it
// couldn't read.
func TestServiceAccountPermissionsOnAScopedCluster(t *testing.T) {
	server := newReflectorAPIServer(t)
	server.Allow(func(attrs authorizationv1.ResourceAttributes) bool {
		if attrs.Resource == "rolebindings" {
			return attrs.Namespace == "team-a"
		}
		return attrs.Group != "metrics.k8s.io"
	})
	seedPermissionsCluster(t, server)
	h := newReflectorHarness(t, server, "", func(cfg *Config) { cfg.AllowedNamespaces = []string{"team-a", "team-b"} })

	// Even with no User or Group in the denied namespace, Identities cannot
	// claim its list of subjects is exhaustive.
	result, err := h.subsystem.SnapshotService.Build(t.Context(), "cluster-identities", "c1|")
	require.NoError(t, err)
	identities := result.Payload.(snapshot.ClusterIdentitiesSnapshot)
	require.Equal(t, snapshot.ResourceQueryPartial, identities.Completeness)
	require.False(t, identities.TotalIsExact)

	section := h.permissions(t)

	require.Equal(t, []string{":ClusterRoleBinding/every-account"}, grantSources(section))
	require.Equal(t, snapshot.ObjectPermissionsSource{
		Kind: "RoleBinding", State: snapshot.ObjectPermissionsSourceReady,
		Scope: []string{"team-a", "team-b"}, Unreadable: []string{"team-b"},
	}, section.Sources[0])
	// team-a's dangling RoleBinding was read; its missing role is reported.
	require.Len(t, section.Problems, 1)
	require.Equal(t, "gone", section.Problems[0].Role.Name)
}
