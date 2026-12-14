package snapshot

import (
	"context"
	"slices"
	"sort"
	"time"

	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes"

	"github.com/luxury-yacht/app/backend/internal/config"
	"github.com/luxury-yacht/app/backend/internal/parallel"
	"github.com/luxury-yacht/app/backend/kind/objectmapnode"
	"github.com/luxury-yacht/app/backend/kind/objectmapspec"
	"github.com/luxury-yacht/app/backend/objectcatalog"
	"github.com/luxury-yacht/app/backend/rbacaccess"
	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/domainpermissions"
	"github.com/luxury-yacht/app/backend/refresh/doorbell"
	"github.com/luxury-yacht/app/backend/refresh/ingest"
	"github.com/luxury-yacht/app/backend/resourcekind"
	"github.com/luxury-yacht/app/backend/resourcemodel"
	"github.com/luxury-yacht/app/backend/resources/clusterrole"
	"github.com/luxury-yacht/app/backend/resources/clusterrolebinding"
	"github.com/luxury-yacht/app/backend/resources/role"
	"github.com/luxury-yacht/app/backend/resources/rolebinding"
	"github.com/luxury-yacht/app/backend/resources/serviceaccount"
)

// ObjectPermissions is a service account's Permissions section: what RBAC
// grants it and why, the bindings that name it, and how much of each binding
// source this read could see.
type ObjectPermissions struct {
	Grants   []rbacaccess.Grant        `json:"grants"`
	Problems []rbacaccess.RoleProblem  `json:"problems"`
	Bindings []rbacaccess.Match        `json:"bindings"`
	Sources  []ObjectPermissionsSource `json:"sources"`
}

// ObjectPermissionsSourceState is how much of a binding source a read saw.
type ObjectPermissionsSourceState string

const (
	// ObjectPermissionsSourceReady: every partition the source reads has synced.
	ObjectPermissionsSourceReady ObjectPermissionsSourceState = "ready"
	// ObjectPermissionsSourceSyncing: a partition has not synced yet, or the
	// access check could not be evaluated, so what is missing may still load.
	ObjectPermissionsSourceSyncing ObjectPermissionsSourceState = "syncing"
	// ObjectPermissionsSourceUnreadable: the identity can't list the source.
	ObjectPermissionsSourceUnreadable ObjectPermissionsSourceState = "unreadable"
)

// ObjectPermissionsSource is one binding source's coverage. Scope lists the
// namespaces it reads when a namespace scope is set, so RoleBindings outside
// them are never seen; Unreadable and Syncing name the scoped namespaces
// that can't be listed or have not synced.
type ObjectPermissionsSource struct {
	Kind       string                       `json:"kind"`
	State      ObjectPermissionsSourceState `json:"state"`
	Scope      []string                     `json:"scope,omitempty"`
	Unreadable []string                     `json:"unreadable,omitempty"`
	Syncing    []string                     `json:"syncing,omitempty"`
}

// ObjectPermissionsJoiner builds a service account's Permissions section.
type ObjectPermissionsJoiner interface {
	JoinServiceAccountPermissions(ctx context.Context, namespace, name string) ObjectPermissions
}

// permissionsBindingSources are the stores Identities reads bindings from.
var permissionsBindingSources = []resourcekind.Identity{rolebinding.Identity, clusterrolebinding.Identity}

// permissionsSignalSources change what a service account's section shows:
// its bindings, and the roles whose rules it reads live.
var permissionsSignalSources = []resourcekind.Identity{
	rolebinding.Identity, clusterrolebinding.Identity, role.Identity, clusterrole.Identity,
}

// roleReadLimit bounds the role reads one section runs at once.
const roleReadLimit = 8

// ServiceAccountPermissions joins a service account's bindings, read from the
// ingest projections Identities reads, with the rules of the roles they name,
// read live. It rings open service account Details when bindings or roles
// change.
type ServiceAccountPermissions struct {
	clusterID  string
	rows       func(schema.GroupVersionResource) []interface{}
	partitions func(schema.GroupVersionResource) []ingest.PartitionReadiness
	// access is the current access decision for the binding sources: the
	// runtime check of the domain that lists them. Nil restricts nothing.
	access  func(context.Context) (domainpermissions.AccessDecision, error)
	client  kubernetes.Interface
	timeout time.Duration
	signals changeKeyDebouncer
}

// NewServiceAccountPermissions reads bindings from manager's stores and roles
// through client. It must be called before manager starts, so its change
// sinks see every mutation. It returns nil without a manager.
func NewServiceAccountPermissions(
	meta ClusterMeta,
	manager *ingest.IngestManager,
	client kubernetes.Interface,
	bell doorbell.Bell,
	access func(context.Context) (domainpermissions.AccessDecision, error),
) *ServiceAccountPermissions {
	if manager == nil {
		return nil
	}
	permissions := &ServiceAccountPermissions{
		clusterID:  meta.ClusterID,
		rows:       manager.ObjectMapRows,
		partitions: manager.PartitionReadinessFor,
		access:     access,
		client:     client,
		timeout:    config.ObjectDetailsOptionalReadsTimeout,
	}
	if bell != nil {
		permissions.signals = newChangeKeyDebouncer(bell, "sa-permissions", eventDoorbellDebounce, permissions.ringDetails(bell))
		sink := permissionsSignalSink{permissions: permissions}
		for _, source := range permissionsSignalSources {
			manager.AddCatalogSink(source.GVR(), sink)
		}
	}
	return permissions
}

// JoinServiceAccountPermissions resolves what the account's bindings grant.
func (p *ServiceAccountPermissions) JoinServiceAccountPermissions(ctx context.Context, namespace, name string) ObjectPermissions {
	sources, bindings := p.readBindings(p.currentAccess(ctx))
	matches := rbacaccess.MatchServiceAccount(rbacaccess.ServiceAccount{Namespace: namespace, Name: name}, bindings)
	result := rbacaccess.Resolve(matches, p.readRoles(ctx, rbacaccess.RoleRefs(matches)))
	return ObjectPermissions{Grants: result.Grants, Problems: result.Problems, Bindings: matches, Sources: sources}
}

// currentAccess is each binding source's access state for this read. A failed
// check defers rather than denies; no decision restricts nothing.
func (p *ServiceAccountPermissions) currentAccess(ctx context.Context) func(resourcekind.Identity) storeState {
	if p.access == nil {
		return func(resourcekind.Identity) storeState { return storeKnown }
	}
	decision, err := p.access(ctx)
	if err != nil {
		return func(resourcekind.Identity) storeState { return storePending }
	}
	allowed := decision.AllowedResources
	return func(source resourcekind.Identity) storeState {
		if allowed.UnconfirmedInNamespace(source.Group, source.Resource, "") {
			return storePending
		}
		return registeredState(len(allowed) == 0 || allowed.Allows(source.Group, source.Resource))
	}
}

// readBindings reads each source's coverage, then the bindings in the
// namespaces it can read.
func (p *ServiceAccountPermissions) readBindings(access func(resourcekind.Identity) storeState) ([]ObjectPermissionsSource, []rbacaccess.Binding) {
	sources := make([]ObjectPermissionsSource, 0, len(permissionsBindingSources))
	var bindings []rbacaccess.Binding
	for _, source := range permissionsBindingSources {
		coverage := coverageOf(p.partitions(source.GVR())).capped(access(source))
		sources = append(sources, permissionsSource(source.Kind, coverage))
		for _, value := range p.rows(source.GVR()) {
			node, ok := value.(objectmapnode.Node)
			if !ok || node.Name == "" || coverage.in(node.Namespace) == storeUnreadable {
				continue
			}
			if binding, ok := permissionsBinding(p.clusterID, source, node); ok {
				bindings = append(bindings, binding)
			}
		}
	}
	return sources, bindings
}

func permissionsSource(kind string, coverage storeCoverage) ObjectPermissionsSource {
	source := ObjectPermissionsSource{Kind: kind}
	if coverage.byNamespace == nil {
		source.State = permissionsSourceState(coverage.all)
		return source
	}
	for namespace := range coverage.byNamespace {
		source.Scope = append(source.Scope, namespace)
	}
	sort.Strings(source.Scope)
	unreadable, every := coverage.namespacesIn(storeUnreadable)
	syncing, _ := coverage.namespacesIn(storePending)
	source.Unreadable, source.Syncing = unreadable, syncing
	switch {
	case every:
		source.State = ObjectPermissionsSourceUnreadable
	case len(syncing) > 0:
		source.State = ObjectPermissionsSourceSyncing
	default:
		source.State = ObjectPermissionsSourceReady
	}
	return source
}

func permissionsSourceState(state storeState) ObjectPermissionsSourceState {
	switch state {
	case storeKnown:
		return ObjectPermissionsSourceReady
	case storePending:
		return ObjectPermissionsSourceSyncing
	default:
		return ObjectPermissionsSourceUnreadable
	}
}

// permissionsBinding reads a binding's projection: its role reference and the
// subjects it names. A binding whose role isn't an RBAC role grants nothing.
func permissionsBinding(clusterID string, source resourcekind.Identity, node objectmapnode.Node) (rbacaccess.Binding, bool) {
	binding := rbacaccess.Binding{Ref: resourcemodel.ResourceRef{
		ClusterID: clusterID, Group: source.Group, Version: source.Version, Kind: source.Kind,
		Resource: source.Resource, Namespace: node.Namespace, Name: node.Name, UID: node.UID,
	}}
	hasRole := false
	for _, edge := range node.Edges {
		switch edge.Type {
		case objectmapspec.EdgeGrants:
			if ref := edge.Link.Ref; ref != nil && ref.ClusterID == clusterID {
				binding.Role, hasRole = *ref, true
			}
		case objectmapspec.EdgeBinds:
			if subject, ok := permissionsSubject(edge.Link); ok {
				binding.Subjects = append(binding.Subjects, subject)
			}
		}
	}
	return binding, hasRole
}

// permissionsSubject reads a subject link: a ServiceAccount links its object,
// with a RoleBinding's namespace filled in; a User or Group is display-only.
func permissionsSubject(link resourcemodel.ResourceLink) (rbacaccess.Subject, bool) {
	if ref := link.Ref; ref != nil && ref.Kind == serviceaccount.Identity.Kind {
		return rbacaccess.Subject{Kind: ref.Kind, Name: ref.Name, Namespace: ref.Namespace}, true
	}
	if display := link.Display; display != nil && (display.Kind == "User" || display.Kind == "Group") {
		return rbacaccess.Subject{Kind: display.Kind, Name: display.Name}, true
	}
	return rbacaccess.Subject{}, false
}

// readRoles reads every role in parallel under one deadline, so a slow read
// can't hold Details; a read it cuts short leaves that role not loaded.
func (p *ServiceAccountPermissions) readRoles(ctx context.Context, refs []resourcemodel.ResourceRef) map[string]rbacaccess.Role {
	roles := make(map[string]rbacaccess.Role, len(refs))
	if p.client == nil || len(refs) == 0 {
		return roles
	}
	ctx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	results := make([]rbacaccess.Role, len(refs))
	tasks := make([]func(context.Context) error, len(refs))
	for index, ref := range refs {
		tasks[index] = func(ctx context.Context) error {
			results[index] = readRole(ctx, p.client, ref)
			return nil
		}
	}
	_ = parallel.RunLimited(ctx, roleReadLimit, tasks...)
	for index, ref := range refs {
		roles[rbacaccess.RoleKey(ref)] = results[index]
	}
	return roles
}

func readRole(ctx context.Context, client kubernetes.Interface, ref resourcemodel.ResourceRef) rbacaccess.Role {
	switch ref.Kind {
	case role.Identity.Kind:
		found, err := client.RbacV1().Roles(ref.Namespace).Get(ctx, ref.Name, metav1.GetOptions{})
		if err != nil {
			return roleRead(nil, err)
		}
		return roleRead(found.Rules, nil)
	case clusterrole.Identity.Kind:
		found, err := client.RbacV1().ClusterRoles().Get(ctx, ref.Name, metav1.GetOptions{})
		if err != nil {
			return roleRead(nil, err)
		}
		return roleRead(found.Rules, nil)
	}
	return rbacaccess.Role{State: rbacaccess.RoleNotLoaded}
}

// roleRead maps a role GET: 404 means the role is missing and its bindings
// grant nothing; a denial means it can't be read; anything else, including
// the deadline, leaves it not loaded.
func roleRead(rules []rbacv1.PolicyRule, err error) rbacaccess.Role {
	switch {
	case err == nil:
		return rbacaccess.Role{State: rbacaccess.RoleFound, Rules: accessRules(rules)}
	case apierrors.IsNotFound(err):
		return rbacaccess.Role{State: rbacaccess.RoleMissing}
	case apierrors.IsForbidden(err):
		return rbacaccess.Role{State: rbacaccess.RoleUnreadable}
	default:
		return rbacaccess.Role{State: rbacaccess.RoleNotLoaded}
	}
}

func accessRules(rules []rbacv1.PolicyRule) []rbacaccess.Rule {
	converted := make([]rbacaccess.Rule, 0, len(rules))
	for _, rule := range rules {
		converted = append(converted, rbacaccess.Rule{
			APIGroups: slices.Clone(rule.APIGroups), Resources: slices.Clone(rule.Resources),
			ResourceNames: slices.Clone(rule.ResourceNames), Verbs: slices.Clone(rule.Verbs),
			NonResourceURLs: slices.Clone(rule.NonResourceURLs),
		})
	}
	return converted
}

// ringDetails rings every open service account's Details: a binding or role
// change can reach any account through its groups.
func (p *ServiceAccountPermissions) ringDetails(bell doorbell.Bell) func(string, map[string]struct{}) {
	return func(version string, _ map[string]struct{}) {
		bell.Ring(doorbell.Change{
			Domain:  objectDetailsDomain,
			Source:  doorbell.SourceObject,
			Target:  doorbell.Matching(isServiceAccountDetailsScope),
			Version: version,
		})
	}
}

func isServiceAccountDetailsScope(scope string) bool {
	identity, err := refresh.ParseObjectScope(scope)
	return err == nil && identity.GVK == serviceaccount.Identity.GVK()
}

// permissionsSignalSink records binding and role changes from their stores'
// catalog halves: a real change, a delete, and each relist's end, which an
// empty partition marks with no row. Calls run under the store's lock, so it
// only records into the debouncer.
type permissionsSignalSink struct {
	permissions *ServiceAccountPermissions
}

const permissionsSignalKey = "rbac"

func (s permissionsSignalSink) Upsert(row interface{}) { s.UpsertChange(nil, row) }

func (s permissionsSignalSink) UpsertChange(previous, row interface{}) {
	current, ok := row.(objectcatalog.Summary)
	if !ok {
		return
	}
	if prior, ok := previous.(objectcatalog.Summary); ok && ResourceVersionUnchanged(prior.ResourceVersion, current.ResourceVersion) {
		return
	}
	s.permissions.signals.record(permissionsSignalKey)
}

func (s permissionsSignalSink) Delete(interface{}) {
	s.permissions.signals.record(permissionsSignalKey)
}

func (s permissionsSignalSink) BeginRelist(string) {}

func (s permissionsSignalSink) EndRelist(string) { s.permissions.signals.record(permissionsSignalKey) }
