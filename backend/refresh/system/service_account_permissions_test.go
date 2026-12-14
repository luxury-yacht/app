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

	"github.com/luxury-yacht/app/backend/rbacaccess"
	"github.com/luxury-yacht/app/backend/refresh/ingest/ingesttest"
	"github.com/luxury-yacht/app/backend/refresh/snapshot"
)

const builderDetailsScope = "team-a:/v1:ServiceAccount:builder"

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
