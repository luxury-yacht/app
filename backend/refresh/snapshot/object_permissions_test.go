package snapshot

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/luxury-yacht/app/backend/kind/objectmapnode"
	"github.com/luxury-yacht/app/backend/objectcatalog"
	"github.com/luxury-yacht/app/backend/rbacaccess"
	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/domainpermissions"
	"github.com/luxury-yacht/app/backend/refresh/doorbell"
	"github.com/luxury-yacht/app/backend/refresh/ingest"
	"github.com/luxury-yacht/app/backend/refresh/permissions"
	"github.com/luxury-yacht/app/backend/resourcemodel"
	"github.com/luxury-yacht/app/backend/resources/clusterrolebinding"
	"github.com/luxury-yacht/app/backend/resources/rolebinding"
)

const permissionsTestCluster = "cluster-a"

var (
	roleBindingsGVR        = rolebinding.Identity.GVR()
	clusterRoleBindingsGVR = clusterrolebinding.Identity.GVR()
	permissionsReadPods    = rbacv1.PolicyRule{APIGroups: []string{""}, Resources: []string{"pods"}, Verbs: []string{"get", "list"}}
)

// roleAPI answers role GETs the way the API server does: the roles it holds,
// 403 for the names in forbidden, 404 for anything else, and no answer for
// the names in hang until the request's context ends.
type roleAPI struct {
	roles     map[string]rbacv1.PolicyRule
	forbidden map[string]bool
	hang      map[string]bool
}

func (a roleAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/apis/rbac.authorization.k8s.io/v1/"), "/")
	name := parts[len(parts)-1]
	resource := schema.GroupResource{Group: rbacv1.GroupName, Resource: parts[len(parts)-2]}
	w.Header().Set("Content-Type", "application/json")
	switch {
	case name == "proxy":
		http.Error(w, "404 page not found", http.StatusNotFound)
	case name == "different":
		writeStatus(w, apierrors.NewNotFound(resource, "another-role"))
	case a.hang[name]:
		<-r.Context().Done()
	case a.forbidden[name]:
		writeStatus(w, apierrors.NewForbidden(resource, name, errors.New("denied")))
	default:
		rule, ok := a.roles[name]
		if !ok {
			writeStatus(w, apierrors.NewNotFound(resource, name))
			return
		}
		kind := "ClusterRole"
		if resource.Resource == "roles" {
			kind = "Role"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"apiVersion": "rbac.authorization.k8s.io/v1", "kind": kind,
			"metadata": map[string]any{"name": name}, "rules": []rbacv1.PolicyRule{rule},
		})
	}
}

func writeStatus(w http.ResponseWriter, err *apierrors.StatusError) {
	status := err.ErrStatus
	status.APIVersion, status.Kind = "v1", "Status"
	w.WriteHeader(int(status.Code))
	_ = json.NewEncoder(w).Encode(&status)
}

func roleAPIClient(t *testing.T, api roleAPI) kubernetes.Interface {
	t.Helper()
	server := httptest.NewServer(api)
	t.Cleanup(server.Close)
	client, err := kubernetes.NewForConfig(&rest.Config{Host: server.URL, QPS: -1})
	require.NoError(t, err)
	return client
}

type permissionsFixture struct {
	permissions *ServiceAccountPermissions
	rows        map[schema.GroupVersionResource][]*objectmapnode.Node
	parts       map[schema.GroupVersionResource][]ingest.PartitionReadiness
	decision    domainpermissions.AccessDecision
	accessErr   error
}

func newPermissionsFixture(t *testing.T, api roleAPI) *permissionsFixture {
	t.Helper()
	f := &permissionsFixture{
		decision: domainpermissions.AccessDecision{Allowed: true},
		rows:     map[schema.GroupVersionResource][]*objectmapnode.Node{},
		parts:    map[schema.GroupVersionResource][]ingest.PartitionReadiness{},
	}
	f.permissions = &ServiceAccountPermissions{
		clusterID: permissionsTestCluster,
		rows:      func(gvr schema.GroupVersionResource) []*objectmapnode.Node { return f.rows[gvr] },
		partitions: func(gvr schema.GroupVersionResource) []ingest.PartitionReadiness {
			if parts, ok := f.parts[gvr]; ok {
				return parts
			}
			return []ingest.PartitionReadiness{{State: refresh.ResourceReadinessReady}}
		},
		access: func(context.Context) (domainpermissions.AccessDecision, error) { return f.decision, f.accessErr },
		client: roleAPIClient(t, api),
	}
	return f
}

func (f *permissionsFixture) roleBinding(namespace, name string, roleRef rbacv1.RoleRef, subjects ...rbacv1.Subject) {
	binding := &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name, UID: types.UID("rb-" + name)}, RoleRef: roleRef, Subjects: subjects}
	f.rows[roleBindingsGVR] = append(f.rows[roleBindingsGVR], identityTestProjection(rolebinding.Descriptor, binding))
}

func (f *permissionsFixture) clusterRoleBinding(name string, roleRef rbacv1.RoleRef, subjects ...rbacv1.Subject) {
	binding := &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: name, UID: types.UID("crb-" + name)}, RoleRef: roleRef, Subjects: subjects}
	f.rows[clusterRoleBindingsGVR] = append(f.rows[clusterRoleBindingsGVR], identityTestProjection(clusterrolebinding.Descriptor, binding))
}

func (f *permissionsFixture) join(t *testing.T) ObjectPermissions {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	return f.permissions.JoinServiceAccountPermissions(ctx, "team-a", "builder")
}

func clusterRole(name string) rbacv1.RoleRef {
	return rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: name}
}

func namespacedRole(name string) rbacv1.RoleRef {
	return rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: name}
}

var builderSubject = rbacv1.Subject{Kind: "ServiceAccount", Name: "builder", Namespace: "team-a"}

func bindingNames(matches []rbacaccess.Match) []string {
	names := make([]string, 0, len(matches))
	for _, match := range matches {
		names = append(names, match.Binding.Kind+"/"+match.Binding.Namespace+"/"+match.Binding.Name)
	}
	return names
}

func grantedBy(grants []rbacaccess.Grant) []string {
	names := make([]string, 0, len(grants))
	for _, grant := range grants {
		names = append(names, grant.Namespace+":"+grant.Binding.Name+"->"+grant.Role.Kind+"/"+grant.Role.Name)
	}
	return names
}

func TestServiceAccountPermissionsJoinsBindingsWithTheirRolesRules(t *testing.T) {
	f := newPermissionsFixture(t, roleAPI{roles: map[string]rbacv1.PolicyRule{"view": permissionsReadPods}})
	f.roleBinding("team-b", "cross-namespace", clusterRole("view"), builderSubject)
	f.clusterRoleBinding("every-account", clusterRole("view"), rbacv1.Subject{Kind: "Group", Name: "system:serviceaccounts"})
	f.clusterRoleBinding("someone-else", clusterRole("view"), rbacv1.Subject{Kind: "User", Name: "alice"})

	section := f.join(t)

	require.Equal(t, []string{":every-account->ClusterRole/view", "team-b:cross-namespace->ClusterRole/view"}, grantedBy(section.Grants))
	require.Equal(t, []string{"ClusterRoleBinding//every-account", "RoleBinding/team-b/cross-namespace"}, bindingNames(section.Bindings))
	require.Equal(t, &rbacaccess.Subject{Kind: "Group", Name: "system:serviceaccounts"}, section.Grants[0].Via)
	require.Equal(t, rbacaccess.Rule{APIGroups: []string{""}, Resources: []string{"pods"}, Verbs: []string{"get", "list"}}, section.Grants[0].Rule)
	// Each link opens the exact binding and role objects in this cluster.
	require.Equal(t, resourcemodel.ResourceRef{ClusterID: permissionsTestCluster, Group: rbacv1.GroupName, Version: "v1",
		Kind: "RoleBinding", Resource: "rolebindings", Namespace: "team-b", Name: "cross-namespace", UID: "rb-cross-namespace"}, section.Grants[1].Binding)
	require.Equal(t, resourcemodel.ResourceRef{ClusterID: permissionsTestCluster, Group: rbacv1.GroupName, Version: "v1",
		Kind: "ClusterRole", Resource: "clusterroles", Name: "view"}, section.Grants[1].Role)
	require.Equal(t, []ObjectPermissionsSource{
		{Kind: "RoleBinding", State: ObjectPermissionsSourceReady},
		{Kind: "ClusterRoleBinding", State: ObjectPermissionsSourceReady},
	}, section.Sources)
}

func TestServiceAccountPermissionsReportsRolesItCouldNotRead(t *testing.T) {
	f := newPermissionsFixture(t, roleAPI{
		roles:     map[string]rbacv1.PolicyRule{"view": permissionsReadPods},
		forbidden: map[string]bool{"hidden": true},
		hang:      map[string]bool{"slow": true},
	})
	f.roleBinding("team-a", "dangling", namespacedRole("gone"), builderSubject)
	f.roleBinding("team-a", "route", namespacedRole("proxy"), builderSubject)
	f.clusterRoleBinding("other-object", clusterRole("different"), builderSubject)
	f.clusterRoleBinding("denied", clusterRole("hidden"), builderSubject)
	f.clusterRoleBinding("timed-out", clusterRole("slow"), builderSubject)
	f.clusterRoleBinding("readable", clusterRole("view"), builderSubject)

	started := time.Now()
	section := f.join(t)

	// A slow read stops at the shared deadline instead of holding Details.
	require.Less(t, time.Since(started), 2*time.Second)
	require.Equal(t, []string{":readable->ClusterRole/view"}, grantedBy(section.Grants))
	states := map[string]rbacaccess.RoleState{}
	for _, problem := range section.Problems {
		states[problem.Role.Kind+"/"+problem.Role.Name] = problem.State
	}
	require.Equal(t, map[string]rbacaccess.RoleState{
		"Role/gone":             rbacaccess.RoleMissing,
		"Role/proxy":            rbacaccess.RoleNotLoaded,
		"ClusterRole/different": rbacaccess.RoleNotLoaded,
		"ClusterRole/hidden":    rbacaccess.RoleUnreadable,
		"ClusterRole/slow":      rbacaccess.RoleNotLoaded,
	}, states)
}

func TestServiceAccountPermissionsCoverage(t *testing.T) {
	allowed := func(resources ...string) domainpermissions.AccessDecision {
		decision := domainpermissions.AccessDecision{Allowed: true, AllowedResources: domainpermissions.AllowedResources{}}
		for _, resource := range []string{"rolebindings", "clusterrolebindings"} {
			decision.AllowedResources["rbac.authorization.k8s.io/"+resource] = false
		}
		for _, resource := range resources {
			decision.AllowedResources["rbac.authorization.k8s.io/"+resource] = true
		}
		return decision
	}
	seed := func(f *permissionsFixture) {
		f.roleBinding("team-a", "local", clusterRole("view"), builderSubject)
		f.roleBinding("team-b", "elsewhere", clusterRole("view"), builderSubject)
		f.clusterRoleBinding("global", clusterRole("view"), builderSubject)
	}

	t.Run("a source still syncing is never an empty answer", func(t *testing.T) {
		f := newPermissionsFixture(t, roleAPI{roles: map[string]rbacv1.PolicyRule{"view": permissionsReadPods}})
		seed(f)
		f.parts[roleBindingsGVR] = []ingest.PartitionReadiness{{State: refresh.ResourceReadinessPending}}
		f.parts[clusterRoleBindingsGVR] = []ingest.PartitionReadiness{{State: refresh.ResourceReadinessDegraded}}

		section := f.join(t)

		require.Equal(t, []ObjectPermissionsSource{
			{Kind: "RoleBinding", State: ObjectPermissionsSourceSyncing},
			{Kind: "ClusterRoleBinding", State: ObjectPermissionsSourceSyncing},
		}, section.Sources)
	})

	t.Run("a denied source serves none of its rows", func(t *testing.T) {
		f := newPermissionsFixture(t, roleAPI{roles: map[string]rbacv1.PolicyRule{"view": permissionsReadPods}})
		seed(f)
		f.decision = allowed("clusterrolebindings")

		section := f.join(t)

		require.Equal(t, []string{":global->ClusterRole/view"}, grantedBy(section.Grants))
		require.Equal(t, []ObjectPermissionsSource{
			{Kind: "RoleBinding", State: ObjectPermissionsSourceUnreadable},
			{Kind: "ClusterRoleBinding", State: ObjectPermissionsSourceReady},
		}, section.Sources)
	})

	t.Run("a failed access check defers instead of denying", func(t *testing.T) {
		f := newPermissionsFixture(t, roleAPI{roles: map[string]rbacv1.PolicyRule{"view": permissionsReadPods}})
		seed(f)
		f.accessErr = errors.New("review failed")

		section := f.join(t)

		require.Equal(t, ObjectPermissionsSourceSyncing, section.Sources[0].State)
		require.Equal(t, ObjectPermissionsSourceSyncing, section.Sources[1].State)
		require.Empty(t, section.Bindings)
		require.Empty(t, section.Grants)
	})

	t.Run("denial without individual resource decisions discloses no bindings", func(t *testing.T) {
		f := newPermissionsFixture(t, roleAPI{roles: map[string]rbacv1.PolicyRule{"view": permissionsReadPods}})
		seed(f)
		f.decision = domainpermissions.AccessDecision{Allowed: false}
		section := f.join(t)
		require.Empty(t, section.Bindings)
		require.Empty(t, section.Grants)
		require.Equal(t, ObjectPermissionsSourceUnreadable, section.Sources[0].State)
	})

	t.Run("a scoped cluster names what it read and what it couldn't", func(t *testing.T) {
		f := newPermissionsFixture(t, roleAPI{roles: map[string]rbacv1.PolicyRule{"view": permissionsReadPods}})
		seed(f)
		f.parts[roleBindingsGVR] = []ingest.PartitionReadiness{
			{Namespace: "team-c", State: refresh.ResourceReadinessPending},
			{Namespace: "team-a", State: refresh.ResourceReadinessReady},
			{Namespace: "team-b", State: refresh.ResourceReadinessUnavailable},
		}

		section := f.join(t)

		// team-b's RoleBinding is not served: its namespace can't be read.
		require.Equal(t, []string{":global->ClusterRole/view", "team-a:local->ClusterRole/view"}, grantedBy(section.Grants))
		require.Equal(t, ObjectPermissionsSource{Kind: "RoleBinding", State: ObjectPermissionsSourceSyncing,
			Scope: []string{"team-a", "team-b", "team-c"}, Unreadable: []string{"team-b"}, Syncing: []string{"team-c"}}, section.Sources[0])
	})

	t.Run("no ingest source means nothing can be read", func(t *testing.T) {
		f := newPermissionsFixture(t, roleAPI{})
		f.parts[roleBindingsGVR] = nil
		f.parts[clusterRoleBindingsGVR] = nil

		section := f.join(t)

		require.Empty(t, section.Grants)
		require.Equal(t, ObjectPermissionsSourceUnreadable, section.Sources[0].State)
		require.Equal(t, ObjectPermissionsSourceUnreadable, section.Sources[1].State)
	})
}

func TestServiceAccountPermissionsRecheckPreviouslySyncedNamespaces(t *testing.T) {
	f := newPermissionsFixture(t, roleAPI{roles: map[string]rbacv1.PolicyRule{"view": permissionsReadPods}})
	namespaces := []string{"team-a", "team-b", "team-c"}
	for _, ns := range namespaces {
		f.parts[roleBindingsGVR] = append(f.parts[roleBindingsGVR], ingest.PartitionReadiness{Namespace: ns, State: refresh.ResourceReadinessReady})
		f.roleBinding(ns, "read", clusterRole("view"), builderSubject)
	}
	require.Len(t, f.join(t).Bindings, 3)
	checker := permissions.NewCheckerWithReview(permissionsTestCluster, 0, func(_ context.Context, _, _, verb, ns string) (bool, error) {
		if ns == "team-c" {
			return false, errors.New("review failed")
		}
		return ns != "team-b" || verb != "watch", nil
	})
	checker.SetScope(namespaces, func(_, resource string) bool { return resource == "rolebindings" })
	f.permissions.access = func(ctx context.Context) (domainpermissions.AccessDecision, error) {
		return domainpermissions.NewRuntimeAccess().Check(ctx, "cluster-identities", checker)
	}
	section := f.join(t)
	require.Equal(t, []string{"RoleBinding/team-a/read"}, bindingNames(section.Bindings))
	require.Equal(t, []string{"team-a:read->ClusterRole/view"}, grantedBy(section.Grants))
	require.Equal(t, []string{"team-b"}, section.Sources[0].Unreadable)
	require.Equal(t, []string{"team-c"}, section.Sources[0].Syncing)
}

func TestServiceAccountPermissionsAreStableAcrossStoreIterationOrders(t *testing.T) {
	f := newPermissionsFixture(t, roleAPI{roles: map[string]rbacv1.PolicyRule{"view": permissionsReadPods}})
	f.roleBinding("team-b", "read", clusterRole("view"), builderSubject)
	f.roleBinding("team-a", "write", clusterRole("view"), builderSubject)
	f.roleBinding("team-a", "read", clusterRole("view"), builderSubject)
	f.clusterRoleBinding("two", clusterRole("view"), builderSubject)
	f.clusterRoleBinding("one", clusterRole("view"), builderSubject)
	first := f.join(t)
	for _, rows := range f.rows {
		slices.Reverse(rows)
	}
	require.Equal(t, bindingNames(first.Bindings), bindingNames(f.join(t).Bindings))
}

func TestServiceAccountPermissionsExcludeClusterResourcesInRoleBindings(t *testing.T) {
	mixed := rbacv1.PolicyRule{APIGroups: []string{""}, Resources: []string{"nodes", "pods/log", "nodes/proxy", "pods"}, Verbs: []string{"get"}}
	f := newPermissionsFixture(t, roleAPI{roles: map[string]rbacv1.PolicyRule{"mixed": mixed}})
	f.roleBinding("team-a", "local", clusterRole("mixed"), builderSubject)
	f.clusterRoleBinding("global", clusterRole("mixed"), builderSubject)
	grants := f.join(t).Grants
	require.Len(t, grants, 2)
	require.Equal(t, mixed.Resources, grants[0].Rule.Resources)
	require.Equal(t, []string{"pods/log", "pods"}, grants[1].Rule.Resources)
}

func TestServiceAccountPermissionsLimitNamespaceAccessToTheBindingNamespace(t *testing.T) {
	mixed := rbacv1.PolicyRule{
		APIGroups: []string{""}, Resources: []string{"namespaces", "pods", "nodes", "namespaces/status", "namespaces/finalize"},
		Verbs: []string{"get", "list", "update"},
	}
	f := newPermissionsFixture(t, roleAPI{roles: map[string]rbacv1.PolicyRule{"mixed": mixed}})
	f.roleBinding("team-b", "local", clusterRole("mixed"), builderSubject)
	f.clusterRoleBinding("global", clusterRole("mixed"), builderSubject)

	grants := f.join(t).Grants
	require.Len(t, grants, 3)
	require.Empty(t, grants[0].Namespace)
	require.Equal(t, rbacaccess.Rule{APIGroups: mixed.APIGroups, Resources: mixed.Resources, Verbs: mixed.Verbs}, grants[0].Rule)
	require.Equal(t, "team-b", grants[1].Namespace)
	require.Equal(t, "team-b", grants[2].Namespace)
	require.ElementsMatch(t, []rbacaccess.Rule{
		{APIGroups: []string{""}, Resources: []string{"pods"}, Verbs: mixed.Verbs},
		{APIGroups: []string{""}, Resources: []string{"namespaces", "namespaces/status", "namespaces/finalize"},
			ResourceNames: []string{"team-b"}, Verbs: []string{"get", "update"}},
	}, []rbacaccess.Rule{grants[1].Rule, grants[2].Rule})
}

type timedHeader struct{ deadline time.Time }

func (h *timedHeader) FetchObjectHeaderMetadata(ctx context.Context, _ schema.GroupVersionKind, _, _ string) (ObjectHeaderMetadata, error) {
	h.deadline, _ = ctx.Deadline()
	return ObjectHeaderMetadata{}, nil
}

func TestServiceAccountOptionalReadsShareOneDeadline(t *testing.T) {
	f := newPermissionsFixture(t, roleAPI{roles: map[string]rbacv1.PolicyRule{"view": permissionsReadPods}})
	f.clusterRoleBinding("global", clusterRole("view"), builderSubject)
	header := &timedHeader{}
	var reviewDeadline time.Time
	f.permissions.access = func(ctx context.Context) (domainpermissions.AccessDecision, error) {
		reviewDeadline, _ = ctx.Deadline()
		return domainpermissions.AccessDecision{Allowed: true}, nil
	}
	builder := &ObjectDetailsBuilder{provider: &stubDetailProvider{details: ObjectDetail{Type: "serviceaccount"}}, metadataProvider: header, permissions: f.permissions}
	snap, err := builder.Build(t.Context(), "cluster-a|team-a:/v1:ServiceAccount:builder")
	require.NoError(t, err)
	require.False(t, header.deadline.IsZero())
	require.Equal(t, header.deadline, reviewDeadline)
	require.Len(t, snap.Payload.(ObjectDetailsSnapshotPayload).Permissions.Grants, 1)
}

func TestObjectDetailsJoinsPermissionsOnlyForServiceAccounts(t *testing.T) {
	f := newPermissionsFixture(t, roleAPI{roles: map[string]rbacv1.PolicyRule{"view": permissionsReadPods}})
	f.clusterRoleBinding("global", clusterRole("view"), builderSubject)
	builder := &ObjectDetailsBuilder{provider: &stubDetailProvider{details: ObjectDetail{Type: "serviceaccount"}}, permissions: f.permissions}
	ctx := WithClusterMeta(context.Background(), ClusterMeta{ClusterID: permissionsTestCluster})

	build := func(scope string) ObjectDetailsSnapshotPayload {
		snapshot, err := builder.Build(ctx, permissionsTestCluster+"|"+scope)
		require.NoError(t, err)
		return snapshot.Payload.(ObjectDetailsSnapshotPayload)
	}

	account := build("team-a:/v1:ServiceAccount:builder")
	require.NotNil(t, account.Permissions)
	require.Equal(t, []string{":global->ClusterRole/view"}, grantedBy(account.Permissions.Grants))
	require.Nil(t, build("team-a:/v1:ConfigMap:builder").Permissions)
}

func TestServiceAccountPermissionsRingsServiceAccountDetailsOnRBACChanges(t *testing.T) {
	bell := newRecordingBell()
	t.Cleanup(bell.Stop)
	permissions := &ServiceAccountPermissions{}
	permissions.signals = newChangeKeyDebouncer(bell, "permissions", 10*time.Millisecond, func(version string, _ map[string]struct{}) {
		RingServiceAccountDetails(bell, version)
	})
	sink := permissionsSignalSink{permissions: permissions}
	summary := func(version string) objectcatalog.Summary {
		return objectcatalog.Summary{Ref: resourcemodel.ResourceRef{Kind: "RoleBinding", Namespace: "team-a", Name: "rb"}, ResourceVersion: version}
	}
	awaitRing := func() doorbell.Change {
		t.Helper()
		select {
		case change := <-bell.rung:
			return change
		case <-time.After(2 * time.Second):
			t.Fatal("no object-details ring")
			return doorbell.Change{}
		}
	}

	sink.UpsertChange(summary("1"), summary("1"))
	sink.BeginRelist("")
	sink.EndRelist("")
	change := awaitRing()
	require.Equal(t, objectDetailsDomain, change.Domain)
	matches, ok := change.Target.Matcher()
	require.True(t, ok)
	require.True(t, matches("cluster-a|team-b:/v1:ServiceAccount:deployer"))
	require.False(t, matches("cluster-a|team-a:/v1:ConfigMap:builder"))

	// A relist's unchanged row rings nothing; a real change and a delete ring.
	sink.UpsertChange(summary("1"), summary("1"))
	select {
	case <-bell.rung:
		t.Fatal("an unchanged row rang")
	case <-time.After(100 * time.Millisecond):
	}
	sink.UpsertChange(summary("1"), summary("2"))
	awaitRing()
	sink.Delete(summary("2"))
	awaitRing()
}
