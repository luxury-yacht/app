package rbacaccess

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/luxury-yacht/app/backend/resourcemodel"
)

const testCluster = "cluster-a"

func roleBindingRef(namespace, name string) resourcemodel.ResourceRef {
	return resourcemodel.ResourceRef{ClusterID: testCluster, Group: "rbac.authorization.k8s.io", Version: "v1",
		Kind: "RoleBinding", Resource: "rolebindings", Namespace: namespace, Name: name}
}

func clusterRoleBindingRef(name string) resourcemodel.ResourceRef {
	return resourcemodel.ResourceRef{ClusterID: testCluster, Group: "rbac.authorization.k8s.io", Version: "v1",
		Kind: "ClusterRoleBinding", Resource: "clusterrolebindings", Name: name}
}

func roleRef(namespace, name string) resourcemodel.ResourceRef {
	return resourcemodel.ResourceRef{ClusterID: testCluster, Group: "rbac.authorization.k8s.io", Version: "v1",
		Kind: "Role", Resource: "roles", Namespace: namespace, Name: name}
}

func clusterRoleRef(name string) resourcemodel.ResourceRef {
	return resourcemodel.ResourceRef{ClusterID: testCluster, Group: "rbac.authorization.k8s.io", Version: "v1",
		Kind: "ClusterRole", Resource: "clusterroles", Name: name}
}

var builder = ServiceAccount{Namespace: "team-a", Name: "builder"}

func found(rules ...Rule) Role { return Role{State: RoleFound, Rules: rules} }

var readPods = Rule{APIGroups: []string{""}, Resources: []string{"pods"}, Verbs: []string{"get", "list"}}

// resolve runs the whole pipeline the joiner runs: match, then resolve with the
// roles keyed as the joiner keys its reads.
func resolve(t *testing.T, bindings []Binding, roles map[resourcemodel.ResourceRef]Role) Result {
	t.Helper()
	matches := MatchServiceAccount(builder, bindings)
	keyed := make(map[string]Role, len(roles))
	for ref, role := range roles {
		keyed[RoleKey(ref)] = role
	}
	return Resolve(matches, keyed, nil)
}

func TestMatchServiceAccountSubjects(t *testing.T) {
	saSubject := func(namespace string) Subject {
		return Subject{Kind: "ServiceAccount", Name: "builder", Namespace: namespace}
	}
	cases := []struct {
		name    string
		binding Binding
		matches bool
		via     *Subject
	}{
		{name: "direct in its own namespace", matches: true,
			binding: Binding{Ref: roleBindingRef("team-a", "rb"), Role: roleRef("team-a", "r"), Subjects: []Subject{saSubject("team-a")}}},
		{name: "a RoleBinding's subject without namespace defaults to the binding's", matches: true,
			binding: Binding{Ref: roleBindingRef("team-a", "rb"), Role: roleRef("team-a", "r"), Subjects: []Subject{saSubject("")}}},
		{name: "a defaulted subject in another namespace names that namespace's account", matches: false,
			binding: Binding{Ref: roleBindingRef("team-b", "rb"), Role: roleRef("team-b", "r"), Subjects: []Subject{saSubject("")}}},
		{name: "a RoleBinding in another namespace naming the account", matches: true,
			binding: Binding{Ref: roleBindingRef("team-b", "rb"), Role: roleRef("team-b", "r"), Subjects: []Subject{saSubject("team-a")}}},
		{name: "a ClusterRoleBinding subject must name its namespace", matches: false,
			binding: Binding{Ref: clusterRoleBindingRef("crb"), Role: clusterRoleRef("cr"), Subjects: []Subject{saSubject("")}}},
		{name: "another account with the same name", matches: false,
			binding: Binding{Ref: clusterRoleBindingRef("crb"), Role: clusterRoleRef("cr"), Subjects: []Subject{saSubject("team-b")}}},
		{name: "the account's username", matches: true,
			via:     &Subject{Kind: "User", Name: "system:serviceaccount:team-a:builder"},
			binding: Binding{Ref: clusterRoleBindingRef("crb"), Role: clusterRoleRef("cr"), Subjects: []Subject{{Kind: "User", Name: "system:serviceaccount:team-a:builder"}}}},
		{name: "another account's username", matches: false,
			binding: Binding{Ref: clusterRoleBindingRef("crb"), Role: clusterRoleRef("cr"), Subjects: []Subject{{Kind: "User", Name: "system:serviceaccount:team-b:builder"}}}},
		{name: "every service account", matches: true,
			via:     &Subject{Kind: "Group", Name: "system:serviceaccounts"},
			binding: Binding{Ref: clusterRoleBindingRef("crb"), Role: clusterRoleRef("cr"), Subjects: []Subject{{Kind: "Group", Name: "system:serviceaccounts"}}}},
		{name: "the account's namespace group", matches: true,
			via:     &Subject{Kind: "Group", Name: "system:serviceaccounts:team-a"},
			binding: Binding{Ref: roleBindingRef("team-b", "rb"), Role: roleRef("team-b", "r"), Subjects: []Subject{{Kind: "Group", Name: "system:serviceaccounts:team-a"}}}},
		{name: "another namespace's group", matches: false,
			binding: Binding{Ref: clusterRoleBindingRef("crb"), Role: clusterRoleRef("cr"), Subjects: []Subject{{Kind: "Group", Name: "system:serviceaccounts:team-b"}}}},
		{name: "every signed-in identity", matches: true,
			via:     &Subject{Kind: "Group", Name: "system:authenticated"},
			binding: Binding{Ref: clusterRoleBindingRef("crb"), Role: clusterRoleRef("cr"), Subjects: []Subject{{Kind: "Group", Name: "system:authenticated"}}}},
		{name: "a group named like the username is not the account", matches: false,
			binding: Binding{Ref: clusterRoleBindingRef("crb"), Role: clusterRoleRef("cr"), Subjects: []Subject{{Kind: "Group", Name: "system:serviceaccount:team-a:builder"}}}},
		{name: "unauthenticated requests are not the account", matches: false,
			binding: Binding{Ref: clusterRoleBindingRef("crb"), Role: clusterRoleRef("cr"), Subjects: []Subject{{Kind: "Group", Name: "system:unauthenticated"}}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			matches := MatchServiceAccount(builder, []Binding{tc.binding})
			if !tc.matches {
				require.Empty(t, matches)
				return
			}
			require.Equal(t, []Match{{Binding: tc.binding.Ref, Role: tc.binding.Role, Via: tc.via}}, matches)
		})
	}
}

func TestMatchServiceAccountCountsABindingOnceWithItsMostSpecificSubject(t *testing.T) {
	binding := Binding{Ref: clusterRoleBindingRef("crb"), Role: clusterRoleRef("cr"), Subjects: []Subject{
		{Kind: "Group", Name: "system:authenticated"},
		{Kind: "Group", Name: "system:serviceaccounts:team-a"},
		{Kind: "ServiceAccount", Name: "builder", Namespace: "team-a"},
	}}
	grouped := Binding{Ref: clusterRoleBindingRef("grouped"), Role: clusterRoleRef("cr"), Subjects: []Subject{
		{Kind: "Group", Name: "system:authenticated"},
		{Kind: "Group", Name: "system:serviceaccounts:team-a"},
	}}

	matches := MatchServiceAccount(builder, []Binding{binding, grouped, binding})

	require.Equal(t, []Match{
		{Binding: binding.Ref, Role: binding.Role},
		{Binding: grouped.Ref, Role: grouped.Role, Via: &Subject{Kind: "Group", Name: "system:serviceaccounts:team-a"}},
	}, matches)
}

func TestRoleRefsListsEachReferencedRoleOnce(t *testing.T) {
	matches := []Match{
		{Binding: roleBindingRef("team-a", "one"), Role: clusterRoleRef("view")},
		{Binding: roleBindingRef("team-b", "two"), Role: clusterRoleRef("view")},
		{Binding: roleBindingRef("team-a", "three"), Role: roleRef("team-a", "deployer")},
	}

	require.Equal(t, []resourcemodel.ResourceRef{clusterRoleRef("view"), roleRef("team-a", "deployer")}, RoleRefs(matches))
}

func TestResolveScopesEachGrantToWhereItsBindingApplies(t *testing.T) {
	local := Binding{Ref: roleBindingRef("team-a", "local"), Role: roleRef("team-a", "deployer"),
		Subjects: []Subject{{Kind: "ServiceAccount", Name: "builder"}}}
	elsewhere := Binding{Ref: roleBindingRef("team-b", "elsewhere"), Role: clusterRoleRef("view"),
		Subjects: []Subject{{Kind: "ServiceAccount", Name: "builder", Namespace: "team-a"}}}
	everywhere := Binding{Ref: clusterRoleBindingRef("everywhere"), Role: clusterRoleRef("view"),
		Subjects: []Subject{{Kind: "Group", Name: "system:serviceaccounts"}}}
	deploy := Rule{APIGroups: []string{"apps"}, Resources: []string{"deployments"}, Verbs: []string{"patch"}}

	result := resolve(t, []Binding{local, elsewhere, everywhere}, map[resourcemodel.ResourceRef]Role{
		roleRef("team-a", "deployer"): found(deploy),
		clusterRoleRef("view"):        found(readPods),
	})

	require.Empty(t, result.Problems)
	require.Equal(t, []Grant{
		// A ClusterRoleBinding grants in every namespace.
		{Rule: readPods, Binding: everywhere.Ref, Role: everywhere.Role, Via: &Subject{Kind: "Group", Name: "system:serviceaccounts"}},
		{Rule: deploy, Namespace: "team-a", Binding: local.Ref, Role: local.Role},
		// A RoleBinding grants a ClusterRole's rules only in its own namespace.
		{Rule: readPods, Namespace: "team-b", Binding: elsewhere.Ref, Role: elsewhere.Role},
	}, result.Grants)
}

func TestResolveKeepsRulesExactlyAsWritten(t *testing.T) {
	binding := Binding{Ref: clusterRoleBindingRef("crb"), Role: clusterRoleRef("custom"),
		Subjects: []Subject{{Kind: "ServiceAccount", Name: "builder", Namespace: "team-a"}}}
	wildcard := Rule{APIGroups: []string{"*"}, Resources: []string{"*"}, Verbs: []string{"*"}}
	exec := Rule{APIGroups: []string{""}, Resources: []string{"pods/exec"}, Verbs: []string{"create"}}
	named := Rule{APIGroups: []string{""}, Resources: []string{"configmaps"}, ResourceNames: []string{"settings"}, Verbs: []string{"get", "update"}}
	healthz := Rule{NonResourceURLs: []string{"/healthz", "/metrics/*"}, Verbs: []string{"get"}}

	result := resolve(t, []Binding{binding}, map[resourcemodel.ResourceRef]Role{
		clusterRoleRef("custom"): found(wildcard, exec, named, healthz),
	})

	rules := make([]Rule, 0, len(result.Grants))
	for _, grant := range result.Grants {
		rules = append(rules, grant.Rule)
	}
	require.Equal(t, []Rule{wildcard, exec, named, healthz}, rules)
}

func TestResolvePreservesMultiGroupNamespacedRules(t *testing.T) {
	binding := Binding{Ref: roleBindingRef("team-a", "local"), Role: clusterRoleRef("custom"),
		Subjects: []Subject{{Kind: "ServiceAccount", Name: "builder"}}}
	rule := Rule{APIGroups: []string{"apps", "extensions"}, Resources: []string{"deployments/scale"},
		ResourceNames: []string{"builder"}, Verbs: []string{"update"}}
	result := resolve(t, []Binding{binding}, map[resourcemodel.ResourceRef]Role{binding.Role: found(rule)})
	require.Len(t, result.Grants, 1)
	require.Equal(t, rule, result.Grants[0].Rule)
}

func TestResolveIntersectsCoreNamespaceGrantsWithRoleRestrictions(t *testing.T) {
	binding := Binding{Ref: roleBindingRef("team-a", "local"), Role: roleRef("team-a", "reader"),
		Subjects: []Subject{{Kind: "ServiceAccount", Name: "builder"}}}
	mixed := Rule{APIGroups: []string{"", "example.io"}, Resources: []string{"namespaces"},
		ResourceNames: []string{"team-a", "team-b"}, Verbs: []string{"get"}}
	other := Rule{APIGroups: []string{""}, Resources: []string{"namespaces/status"},
		ResourceNames: []string{"team-b"}, Verbs: []string{"update"}}
	collection := Rule{APIGroups: []string{""}, Resources: []string{"namespaces"},
		Verbs: []string{"create", "list", "deletecollection"}}

	result := resolve(t, []Binding{binding}, map[resourcemodel.ResourceRef]Role{binding.Role: found(mixed, other, collection)})

	var rules []Rule
	for _, grant := range result.Grants {
		rules = append(rules, grant.Rule)
	}
	require.ElementsMatch(t, []Rule{
		{APIGroups: []string{""}, Resources: []string{"namespaces"}, ResourceNames: []string{"team-a"}, Verbs: []string{"get"}},
		{APIGroups: []string{"example.io"}, Resources: []string{"namespaces"}, ResourceNames: mixed.ResourceNames, Verbs: mixed.Verbs},
	}, rules)
}

func TestResolveNeverGrantsNonResourceURLsThroughARoleBinding(t *testing.T) {
	binding := Binding{Ref: roleBindingRef("team-a", "rb"), Role: clusterRoleRef("mixed"),
		Subjects: []Subject{{Kind: "ServiceAccount", Name: "builder"}}}
	healthz := Rule{NonResourceURLs: []string{"/healthz"}, Verbs: []string{"get"}}

	result := resolve(t, []Binding{binding}, map[resourcemodel.ResourceRef]Role{
		clusterRoleRef("mixed"): found(readPods, healthz),
	})

	require.Equal(t, []Grant{{Rule: readPods, Namespace: "team-a", Binding: binding.Ref, Role: binding.Role}}, result.Grants)
}

func TestResolveCountsARepeatedGrantOnce(t *testing.T) {
	binding := Binding{Ref: clusterRoleBindingRef("crb"), Role: clusterRoleRef("view"),
		Subjects: []Subject{{Kind: "ServiceAccount", Name: "builder", Namespace: "team-a"}, {Kind: "Group", Name: "system:serviceaccounts"}}}

	result := resolve(t, []Binding{binding, binding}, map[resourcemodel.ResourceRef]Role{
		clusterRoleRef("view"): found(readPods, readPods),
	})

	require.Equal(t, []Grant{{Rule: readPods, Binding: binding.Ref, Role: binding.Role}}, result.Grants)
}

func TestResolveReportsRolesThatGrantNothingReadable(t *testing.T) {
	missingA := Binding{Ref: roleBindingRef("team-a", "dangling"), Role: roleRef("team-a", "gone"),
		Subjects: []Subject{{Kind: "ServiceAccount", Name: "builder"}}}
	missingB := Binding{Ref: roleBindingRef("team-a", "dangling-too"), Role: roleRef("team-a", "gone"),
		Subjects: []Subject{{Kind: "ServiceAccount", Name: "builder"}}}
	denied := Binding{Ref: clusterRoleBindingRef("secret"), Role: clusterRoleRef("hidden"),
		Subjects: []Subject{{Kind: "ServiceAccount", Name: "builder", Namespace: "team-a"}}}
	slow := Binding{Ref: clusterRoleBindingRef("slow"), Role: clusterRoleRef("slow"),
		Subjects: []Subject{{Kind: "ServiceAccount", Name: "builder", Namespace: "team-a"}}}
	unread := Binding{Ref: clusterRoleBindingRef("unread"), Role: clusterRoleRef("never-read"),
		Subjects: []Subject{{Kind: "ServiceAccount", Name: "builder", Namespace: "team-a"}}}

	result := resolve(t, []Binding{missingA, missingB, denied, slow, unread}, map[resourcemodel.ResourceRef]Role{
		roleRef("team-a", "gone"): {State: RoleMissing},
		clusterRoleRef("hidden"):  {State: RoleUnreadable},
		clusterRoleRef("slow"):    {State: RoleNotLoaded},
	})

	require.Empty(t, result.Grants)
	require.Equal(t, []RoleProblem{
		{Role: clusterRoleRef("hidden"), State: RoleUnreadable, Bindings: []resourcemodel.ResourceRef{denied.Ref}},
		{Role: clusterRoleRef("never-read"), State: RoleNotLoaded, Bindings: []resourcemodel.ResourceRef{unread.Ref}},
		{Role: clusterRoleRef("slow"), State: RoleNotLoaded, Bindings: []resourcemodel.ResourceRef{slow.Ref}},
		{Role: roleRef("team-a", "gone"), State: RoleMissing, Bindings: []resourcemodel.ResourceRef{missingA.Ref, missingB.Ref}},
	}, result.Problems)
}

// The built-in discovery roles every signed-in identity gets are flagged so
// the panel can fold them; any other grant to all signed-in identities, such
// as cluster-admin bound to system:authenticated, stays unflagged.
func TestResolveFlagsOnlyTheBuiltInDiscoveryGrantsAsDefaults(t *testing.T) {
	authenticated := Subject{Kind: "Group", Name: "system:authenticated"}
	accounts := Subject{Kind: "Group", Name: "system:serviceaccounts"}
	discovery := Rule{NonResourceURLs: []string{"/api"}, Verbs: []string{"get"}}
	cases := []struct {
		name     string
		role     resourcemodel.ResourceRef
		subject  Subject
		rule     Rule
		expected bool
	}{
		{"basic-user", clusterRoleRef("system:basic-user"), authenticated, readPods, true},
		{"discovery", clusterRoleRef("system:discovery"), authenticated, discovery, true},
		{"public-info-viewer", clusterRoleRef("system:public-info-viewer"), authenticated, discovery, true},
		{"any other role to everyone", clusterRoleRef("cluster-admin"), authenticated, readPods, false},
		{"a discovery role through another group", clusterRoleRef("system:discovery"), accounts, discovery, false},
		{"a namespaced Role named like one", roleRef("team-a", "system:basic-user"), authenticated, readPods, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			binding := clusterRoleBindingRef("grant")
			if tc.role.Kind == "Role" {
				binding = roleBindingRef("team-a", "grant")
			}
			result := resolve(t, []Binding{{Ref: binding, Role: tc.role, Subjects: []Subject{tc.subject}}},
				map[resourcemodel.ResourceRef]Role{tc.role: found(tc.rule)})
			require.Len(t, result.Grants, 1)
			require.Equal(t, tc.expected, result.Grants[0].Default)
		})
	}
}
