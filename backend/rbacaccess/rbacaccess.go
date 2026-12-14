/*
 * backend/rbacaccess/rbacaccess.go
 *
 * Resolves what RBAC grants a service account, and why, from bindings and
 * role rules the caller already read. It makes no client calls, so the
 * service account Details section, Best Practices risk checks or a
 * "who can do X?" view can share it.
 */

package rbacaccess

import (
	"cmp"
	"encoding/json"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/luxury-yacht/app/backend/resourcemodel"
)

// Subject is a binding subject as the binding wrote it.
type Subject struct {
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Namespace string `json:"namespace,omitempty"`
}

// ServiceAccount names the account whose grants are resolved.
type ServiceAccount struct {
	Namespace string
	Name      string
}

// Binding is one RoleBinding or ClusterRoleBinding: its own reference, the
// complete reference of the role it names, and its subjects. A RoleBinding's
// Ref carries its namespace; a ClusterRoleBinding's has none.
type Binding struct {
	Ref      resourcemodel.ResourceRef
	Role     resourcemodel.ResourceRef
	Subjects []Subject
}

// Rule describes a role's policy or the portion granted by a binding.
// Wildcards and subresources are never expanded.
type Rule struct {
	APIGroups       []string `json:"apiGroups,omitempty"`
	Resources       []string `json:"resources,omitempty"`
	ResourceNames   []string `json:"resourceNames,omitempty"`
	Verbs           []string `json:"verbs"`
	NonResourceURLs []string `json:"nonResourceURLs,omitempty"`
}

// RoleState is what reading a role found.
type RoleState string

const (
	// RoleFound: the role was read; its rules grant.
	RoleFound RoleState = "found"
	// RoleMissing: the role doesn't exist, so its bindings grant nothing.
	RoleMissing RoleState = "missing"
	// RoleUnreadable: the identity may not read the role.
	RoleUnreadable RoleState = "unreadable"
	// RoleNotLoaded: the read failed or timed out, or never ran.
	RoleNotLoaded RoleState = "notLoaded"
)

// Role is one role's read: its state and, when found, its rules.
type Role struct {
	State RoleState
	Rules []Rule
}

// Match is a binding that applies to the account. Via names the subject it
// matched through when that isn't the account's own ServiceAccount subject:
// its username or one of its groups.
type Match struct {
	Binding resourcemodel.ResourceRef `json:"binding"`
	Role    resourcemodel.ResourceRef `json:"role"`
	Via     *Subject                  `json:"via,omitempty"`
}

// Grant is one rule a matched binding grants and where it applies: a
// namespace, or every namespace when Namespace is empty.
type Grant struct {
	Rule      Rule                      `json:"rule"`
	Namespace string                    `json:"namespace,omitempty"`
	Binding   resourcemodel.ResourceRef `json:"binding"`
	Role      resourcemodel.ResourceRef `json:"role"`
	Via       *Subject                  `json:"via,omitempty"`
	// Default marks the discovery grants Kubernetes gives every signed-in
	// identity, which the panel folds away from the account's own grants.
	Default bool `json:"default,omitempty"`
}

// RoleProblem is a role whose bindings grant nothing that could be read:
// it is missing, unreadable or not loaded.
type RoleProblem struct {
	Role     resourcemodel.ResourceRef   `json:"role"`
	State    RoleState                   `json:"state"`
	Bindings []resourcemodel.ResourceRef `json:"bindings"`
}

// Result is what the matched bindings grant, and the roles that grant
// nothing readable.
type Result struct {
	Grants   []Grant
	Problems []RoleProblem
}

// Username is the name the account authenticates as.
func (sa ServiceAccount) Username() string {
	return "system:serviceaccount:" + sa.Namespace + ":" + sa.Name
}

// MatchServiceAccount returns each applicable binding once with its most
// specific subject. Order the matches by identity because stores iterate maps.
func MatchServiceAccount(sa ServiceAccount, bindings []Binding) []Match {
	matches := make([]Match, 0)
	seen := make(map[string]bool, len(bindings))
	for _, binding := range bindings {
		key := refKey(binding.Ref)
		if seen[key] {
			continue
		}
		via, ok := bestSubject(sa, binding)
		if !ok {
			continue
		}
		seen[key] = true
		matches = append(matches, Match{Binding: binding.Ref, Role: binding.Role, Via: via})
	}
	slices.SortFunc(matches, func(a, b Match) int { return compareRefs(a.Binding, b.Binding) })
	return matches
}

// bestSubject finds the subject naming the account with the lowest rank. A
// nil via means the account's own ServiceAccount subject.
func bestSubject(sa ServiceAccount, binding Binding) (*Subject, bool) {
	best, bestRank := (*Subject)(nil), noMatch
	for _, subject := range binding.Subjects {
		rank := subjectRank(sa, binding.Ref.Namespace, subject)
		if rank < bestRank {
			best, bestRank = &Subject{Kind: subject.Kind, Name: subject.Name}, rank
		}
	}
	if bestRank == direct {
		return nil, true
	}
	return best, bestRank != noMatch
}

// Subject ranks, most specific first.
const (
	direct = iota
	byUsername
	byNamespaceGroup
	byServiceAccountsGroup
	byAuthenticatedGroup
	noMatch
)

// subjectRank says whether subject names the account and how specifically.
// A ServiceAccount subject without a namespace means the RoleBinding's own
// namespace; a ClusterRoleBinding has none to default to.
func subjectRank(sa ServiceAccount, bindingNamespace string, subject Subject) int {
	switch subject.Kind {
	case "ServiceAccount":
		namespace := cmp.Or(subject.Namespace, bindingNamespace)
		if subject.Name == sa.Name && namespace == sa.Namespace {
			return direct
		}
	case "User":
		if subject.Name == sa.Username() {
			return byUsername
		}
	case "Group":
		return groupRank(sa, subject.Name)
	}
	return noMatch
}

func groupRank(sa ServiceAccount, group string) int {
	switch group {
	case "system:serviceaccounts:" + sa.Namespace:
		return byNamespaceGroup
	case "system:serviceaccounts":
		return byServiceAccountsGroup
	case authenticatedGroup:
		return byAuthenticatedGroup
	}
	return noMatch
}

const authenticatedGroup = "system:authenticated"

// defaultDiscoveryRoles are the ClusterRoles Kubernetes binds to every
// signed-in identity out of the box (the rbac-defaults bootstrap policy).
var defaultDiscoveryRoles = map[string]bool{
	"system:basic-user":         true,
	"system:discovery":          true,
	"system:public-info-viewer": true,
}

// isDefaultGrant is a built-in discovery role reached through
// system:authenticated. Any other grant to every signed-in identity is shown
// as the account's own, since it is a deliberate (and often risky) choice.
func isDefaultGrant(match Match) bool {
	return match.Via != nil && match.Via.Kind == "Group" && match.Via.Name == authenticatedGroup &&
		match.Role.Kind == "ClusterRole" && defaultDiscoveryRoles[match.Role.Name]
}

// RoleRefs lists the roles the matches name, each once, in first-seen order:
// the roles a caller reads before Resolve.
func RoleRefs(matches []Match) []resourcemodel.ResourceRef {
	refs := make([]resourcemodel.ResourceRef, 0, len(matches))
	seen := make(map[string]bool, len(matches))
	for _, match := range matches {
		if key := RoleKey(match.Role); !seen[key] {
			seen[key] = true
			refs = append(refs, match.Role)
		}
	}
	return refs
}

// RoleKey identifies a role read: its kind, namespace and name in one cluster.
func RoleKey(ref resourcemodel.ResourceRef) string {
	return refKey(ref)
}

// Resolve applies each matched binding's role: found rules become grants
// scoped to where the binding applies, and every other role becomes a
// problem. A role absent from roles was never read. Grants are ordered
// cluster-wide first, then by namespace, binding and the role's rule order.
func Resolve(matches []Match, roles map[string]Role, clusterScoped map[schema.GroupResource]bool) Result {
	grants := make([]Grant, 0)
	seen := make(map[string]bool)
	problems := make(map[string]*RoleProblem)
	for _, match := range matches {
		role, ok := roles[RoleKey(match.Role)]
		if !ok {
			role = Role{State: RoleNotLoaded}
		}
		if role.State != RoleFound {
			addProblem(problems, match, role.State)
			continue
		}
		for _, grant := range matchGrants(match, role.Rules, clusterScoped) {
			if key := grantKey(grant); !seen[key] {
				seen[key] = true
				grants = append(grants, grant)
			}
		}
	}
	slices.SortStableFunc(grants, compareGrants)
	return Result{Grants: grants, Problems: sortedProblems(problems)}
}

// matchGrants scopes a role's rules to where the binding applies. A
// RoleBinding grants inside its own namespace, even for a ClusterRole, and
// non-resource URLs never apply there.
func matchGrants(match Match, rules []Rule, clusterScoped map[schema.GroupResource]bool) []Grant {
	namespace := match.Binding.Namespace
	if namespace != "" {
		rules = namespaceRules(rules, namespace, clusterScoped)
	}
	isDefault := isDefaultGrant(match)
	grants := make([]Grant, 0, len(rules))
	for _, rule := range rules {
		grants = append(grants, Grant{Rule: rule, Namespace: namespace, Binding: match.Binding, Role: match.Role,
			Via: match.Via, Default: isDefault})
	}
	return grants
}

// The same plural may have different scopes in different groups. Filter each
// group's targets independently, preserving wildcard and undiscovered targets.
func namespaceRules(rules []Rule, namespace string, clusterScoped map[schema.GroupResource]bool) []Rule {
	var scoped []Rule
	for _, rule := range rules {
		if len(rule.Resources) == 0 {
			continue
		}
		rule.NonResourceURLs = nil
		scoped = append(scoped, filterRuleGroups(rule, namespace, clusterScoped)...)
	}
	return scoped
}

func filterRuleGroups(rule Rule, namespace string, clusterScoped map[schema.GroupResource]bool) []Rule {
	var filtered []Rule
	changed := false
	for _, group := range rule.APIGroups {
		resources, namespaceObjects := namespaceTargets(group, rule.Resources, clusterScoped)
		changed = changed || len(resources) != len(rule.Resources)
		scoped := rule
		scoped.APIGroups = []string{group}
		if len(resources) > 0 {
			scoped.Resources = resources
			filtered = append(filtered, scoped)
		}
		if grant, ok := namespaceObjectRule(scoped, namespace, namespaceObjects); ok {
			filtered = append(filtered, grant)
		}
	}
	if !changed {
		return []Rule{rule}
	}
	return filtered
}

// Kubernetes sets the request namespace for a named core Namespace and its
// two subresources. Their access is narrower than for ordinary resources.
func namespaceTargets(group string, resources []string, clusterScoped map[schema.GroupResource]bool) (namespaced, objects []string) {
	for _, resource := range resources {
		parent, _, _ := strings.Cut(resource, "/")
		if group == "" && parent == "namespaces" {
			switch resource {
			case "namespaces", "namespaces/status", "namespaces/finalize":
				objects = append(objects, resource)
			}
			continue
		}
		if !clusterScoped[schema.GroupResource{Group: group, Resource: parent}] {
			namespaced = append(namespaced, resource)
		}
	}
	return namespaced, objects
}

func namespaceObjectRule(rule Rule, namespace string, resources []string) (Rule, bool) {
	if len(resources) == 0 || (len(rule.ResourceNames) > 0 && !slices.Contains(rule.ResourceNames, namespace)) {
		return Rule{}, false
	}
	rule.Resources = resources
	rule.ResourceNames = []string{namespace}
	// Collection requests have no namespace for the authorizer to look up.
	rule.Verbs = slices.DeleteFunc(slices.Clone(rule.Verbs), func(verb string) bool {
		return verb == "list" || verb == "create" || verb == "deletecollection"
	})
	return rule, len(rule.Verbs) > 0
}

func addProblem(problems map[string]*RoleProblem, match Match, state RoleState) {
	key := RoleKey(match.Role)
	problem := problems[key]
	if problem == nil {
		problem = &RoleProblem{Role: match.Role, State: state}
		problems[key] = problem
	}
	problem.Bindings = append(problem.Bindings, match.Binding)
}

func sortedProblems(problems map[string]*RoleProblem) []RoleProblem {
	result := make([]RoleProblem, 0, len(problems))
	for _, problem := range problems {
		slices.SortFunc(problem.Bindings, compareRefs)
		result = append(result, *problem)
	}
	slices.SortFunc(result, func(a, b RoleProblem) int { return compareRefs(a.Role, b.Role) })
	return result
}

func compareGrants(a, b Grant) int {
	return cmp.Or(
		strings.Compare(a.Namespace, b.Namespace),
		compareRefs(a.Binding, b.Binding),
	)
}

func compareRefs(a, b resourcemodel.ResourceRef) int {
	return cmp.Or(
		strings.Compare(a.Kind, b.Kind),
		strings.Compare(a.Namespace, b.Namespace),
		strings.Compare(a.Name, b.Name),
	)
}

// refKey identifies an object by its complete identity; UIDs are left out
// so a reference read from a role ref and one read from the object agree.
func refKey(ref resourcemodel.ResourceRef) string {
	key, _ := json.Marshal([6]string{ref.ClusterID, ref.Group, ref.Version, ref.Kind, ref.Namespace, ref.Name})
	return string(key)
}

func grantKey(grant Grant) string {
	key, _ := json.Marshal(struct {
		Rule      Rule
		Namespace string
		Binding   string
		Role      string
	}{grant.Rule, grant.Namespace, refKey(grant.Binding), refKey(grant.Role)})
	return string(key)
}
