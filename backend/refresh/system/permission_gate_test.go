package system

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	authorizationv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	kubernetesfake "k8s.io/client-go/kubernetes/fake"
	cgotesting "k8s.io/client-go/testing"

	"github.com/luxury-yacht/app/backend/refresh/domain"
	"github.com/luxury-yacht/app/backend/refresh/domainpermissions"
	"github.com/luxury-yacht/app/backend/refresh/permissions"
	"github.com/luxury-yacht/app/backend/refresh/snapshot"
)

// permissionGateFixture wires a gate against a fake clientset whose SSAR
// responses are controlled per "resource/verb" key: entries in errOn fail the
// review, entries in allow grant it, everything else is denied.
func permissionGateFixture(t *testing.T, allow map[string]bool, errOn map[string]bool) (*permissionGate, *domain.Registry) {
	t.Helper()

	client := kubernetesfake.NewClientset()
	client.PrependReactor("create", "selfsubjectaccessreviews", func(action cgotesting.Action) (bool, runtime.Object, error) {
		create, ok := action.(cgotesting.CreateAction)
		require.True(t, ok)
		review, ok := create.GetObject().(*authorizationv1.SelfSubjectAccessReview)
		require.True(t, ok)
		attrs := review.Spec.ResourceAttributes
		require.NotNil(t, attrs)
		key := attrs.Resource + "/" + attrs.Verb
		if errOn[key] {
			return true, nil, errors.New("ssar unavailable")
		}
		review = review.DeepCopy()
		review.Status.Allowed = allow[key]
		return true, review, nil
	})

	checker := permissions.NewChecker(client, "test-cluster", time.Minute)
	registry := domain.New()
	gate := newPermissionGate(registry, permissions.NewGrants(checker),
		func(domain, resource string, errs ...error) {},
		func(domain, group, resource string) {})
	return gate, registry
}

// A ModeAny domain's list fallback must register when ANY fallback resource is
// list-allowed, so an identity with only one readable primary resource still
// gets a (partial) snapshot instead of a permission-denied placeholder.
func TestRegisterListWatchDomainFallbackAllowAnyRegistersOnSingleAllowedResource(t *testing.T) {
	gate, registry := permissionGateFixture(t,
		map[string]bool{"pods/list": true},
		nil,
	)

	listWatchRegistered := false
	fallbackRegistered := false
	err := gate.registerListWatchDomain(context.Background(), listWatchDomainConfig{
		name:   "test-overview",
		checks: []listWatchCheck{{group: "", resource: "namespaces"}},
		registerListWatch: func() error {
			listWatchRegistered = true
			return nil
		},
		fallbackChecks: []listCheck{
			{group: "", resource: "nodes"},
			{group: "", resource: "pods"},
			{group: "", resource: "namespaces"},
		},
		fallbackAllowAny: true,
		registerFallback: func() error {
			fallbackRegistered = true
			return nil
		},
		deniedReason: "test denied",
	})

	require.NoError(t, err)
	require.False(t, listWatchRegistered)
	require.True(t, fallbackRegistered, "one allowed fallback resource must be enough with fallbackAllowAny")
	require.False(t, registry.IsPermissionDenied("test-overview"))
}

// An SSAR error on one fallback resource must not disqualify the others under
// fallbackAllowAny: each resource qualifies (or not) on its own checks.
func TestRegisterListWatchDomainFallbackAllowAnyToleratesOtherResourceErrors(t *testing.T) {
	gate, registry := permissionGateFixture(t,
		map[string]bool{"pods/list": true},
		map[string]bool{"nodes/list": true, "nodes/watch": true},
	)

	fallbackRegistered := false
	err := gate.registerListWatchDomain(context.Background(), listWatchDomainConfig{
		name:   "test-overview",
		checks: []listWatchCheck{{group: "", resource: "namespaces"}},
		registerListWatch: func() error {
			return nil
		},
		fallbackChecks: []listCheck{
			{group: "", resource: "nodes"},
			{group: "", resource: "pods"},
		},
		fallbackAllowAny: true,
		registerFallback: func() error {
			fallbackRegistered = true
			return nil
		},
		deniedReason: "test denied",
	})

	require.NoError(t, err)
	require.True(t, fallbackRegistered, "pods qualifies on its own despite the nodes SSAR error")
	require.False(t, registry.IsPermissionDenied("test-overview"))
}

// With no fallback resource allowed the domain still lands on the
// permission-denied placeholder.
func TestRegisterListWatchDomainFallbackAllowAnyDeniesWhenNothingAllowed(t *testing.T) {
	gate, registry := permissionGateFixture(t, nil, nil)

	fallbackRegistered := false
	err := gate.registerListWatchDomain(context.Background(), listWatchDomainConfig{
		name:   "test-overview",
		checks: []listWatchCheck{{group: "", resource: "namespaces"}},
		registerListWatch: func() error {
			return nil
		},
		fallbackChecks: []listCheck{
			{group: "", resource: "nodes"},
			{group: "", resource: "pods"},
			{group: "", resource: "namespaces"},
		},
		fallbackAllowAny: true,
		registerFallback: func() error {
			fallbackRegistered = true
			return nil
		},
		deniedReason: "test denied",
	})

	require.NoError(t, err)
	require.False(t, fallbackRegistered)
	require.True(t, registry.IsPermissionDenied("test-overview"))
}

func TestRegisterListDomainKeepsCatalogBackedDomainWhenOptionalSourcesAreDenied(t *testing.T) {
	gate, registry := permissionGateFixture(t, nil, nil)
	registered := false

	err := gate.registerListDomain(context.Background(), listDomainConfig{
		name:           "catalog-backed",
		checks:         []listCheck{{group: "", resource: "pods"}, {group: "apps", resource: "deployments"}},
		alwaysRegister: true,
		register: func(allowed domainpermissions.AllowedResources) error {
			registered = true
			require.False(t, allowed.Allows("", "pods"))
			require.False(t, allowed.Allows("apps", "deployments"))
			return nil
		},
		deniedReason: "optional health sources",
	})

	require.NoError(t, err)
	require.True(t, registered)
	require.False(t, registry.IsPermissionDenied("catalog-backed"))
}

func TestDeniedWatchSettlesARequiredFeedEvenWhenListReviewFails(t *testing.T) {
	gate, registry := permissionGateFixture(t, nil, map[string]bool{"namespaces/list": true})
	err := gate.registerListWatchDomain(t.Context(), listWatchDomainConfig{
		name: "namespaces", checks: []listWatchCheck{{resource: "namespaces"}},
		registerListWatch: func() error { return errors.New("unexpected feed registration") },
		deniedReason:      "core/namespaces",
	})
	require.NoError(t, err)
	require.True(t, registry.IsPermissionDenied("namespaces"))
}

// The default (all-of) fallback semantics are unchanged: a partially allowed
// fallback set stays denied without fallbackAllowAny.
func TestRegisterListWatchDomainFallbackDefaultStillRequiresAllResources(t *testing.T) {
	gate, registry := permissionGateFixture(t,
		map[string]bool{"pods/list": true},
		nil,
	)

	fallbackRegistered := false
	err := gate.registerListWatchDomain(context.Background(), listWatchDomainConfig{
		name:   "test-nodes",
		checks: []listWatchCheck{{group: "", resource: "nodes"}, {group: "", resource: "pods"}},
		registerListWatch: func() error {
			return nil
		},
		fallbackChecks: []listCheck{
			{group: "", resource: "nodes"},
			{group: "", resource: "pods"},
		},
		registerFallback: func() error {
			fallbackRegistered = true
			return nil
		},
		deniedReason: "test denied",
	})

	require.NoError(t, err)
	require.False(t, fallbackRegistered)
	require.True(t, registry.IsPermissionDenied("test-nodes"))
}

// A failed WATCH review may leave the reflector unavailable for this
// generation. A subsequent WATCH denial must not deny an authorized LIST.
func TestDirectListsSurviveWatchEvaluationFailureAtRegistration(t *testing.T) {
	for _, tc := range []struct{ domain, resource string }{
		{"nodes", "nodes"},
		{"cluster-overview", "namespaces"},
	} {
		t.Run(tc.domain, func(t *testing.T) {
			var recovered atomic.Bool
			h := newUnstartedIngestHarness(t, func(a authorizationv1.ResourceAttributes) authorizationv1.SubjectAccessReviewStatus {
				if a.Resource == tc.resource && a.Verb == "watch" && !recovered.Load() {
					return authorizationv1.SubjectAccessReviewStatus{EvaluationError: "authorizer unavailable"}
				}
				return authorizationv1.SubjectAccessReviewStatus{Allowed: a.Resource == tc.resource && a.Verb == "list"}
			})
			recovered.Store(true)
			require.NoError(t, h.kube.Tracker().Add(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker"}}))
			require.NoError(t, h.kube.Tracker().Add(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "prod"}}))
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			page, err := h.subsystem.SnapshotService.Build(ctx, tc.domain, "c1|")
			require.NoError(t, err)
			if tc.domain == "nodes" {
				rows := page.Payload.(snapshot.NodeSnapshot).Rows
				require.Len(t, rows, 1)
				require.Equal(t, "worker", rows[0].Ref.Name)
			} else {
				require.Equal(t, 1, page.Payload.(snapshot.ClusterOverviewSnapshot).Overview.TotalNamespaces)
			}
			for _, issue := range h.subsystem.PermissionIssues {
				require.NotEqual(t, tc.domain, issue.Domain, "a served domain must not be reported as unavailable")
			}
		})
	}
}

func TestBestPracticesRegistrationSurvivesFailedOptionalReview(t *testing.T) {
	gate, registry := permissionGateFixture(t, map[string]bool{"pods/list": true}, map[string]bool{"services/list": true})
	var registered domainpermissions.AllowedResources
	cfg := accessListRegistration(domainpermissions.NewRuntimeAccess(), listDomainConfig{
		name:     "cluster-best-practices",
		register: func(allowed domainpermissions.AllowedResources) error { registered = allowed; return nil },
	})
	require.NoError(t, gate.registerListDomain(t.Context(), *cfg.list))
	require.True(t, registered.Allows("", "pods"))
	require.False(t, registered.Allows("", "services"))
	require.False(t, registry.IsPermissionDenied(cfg.name))
}

// Direct LIST builders must work for RoleBindings without watch, even if
// another configured namespace rejects the list after its access review.
func TestScopedListFallbacksRespectNamespaceBoundaries(t *testing.T) {
	for _, domain := range []string{"cluster-overview", "nodes"} {
		t.Run(domain, func(t *testing.T) {
			h := newIngestHarnessReviewing(t, func(attrs authorizationv1.ResourceAttributes) bool {
				if attrs.Verb != "list" {
					return false
				}
				if attrs.Resource == "nodes" {
					return domain == "nodes"
				}
				return attrs.Namespace != ""
			}, "team-a", "team-b", "denied")
			require.NoError(t, h.kube.Tracker().Add(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker"}}))
			for _, ns := range []string{"team-a", "team-b", "denied", "outside"} {
				meta := metav1.ObjectMeta{Name: "work", Namespace: ns}
				require.NoError(t, h.kube.Tracker().Add(&corev1.Pod{ObjectMeta: meta, Spec: corev1.PodSpec{NodeName: "worker"}}))
				require.NoError(t, h.kube.Tracker().Add(&appsv1.Deployment{ObjectMeta: meta}))
			}
			h.kube.PrependReactor("list", "*", func(a cgotesting.Action) (bool, runtime.Object, error) {
				if a.GetNamespace() == "denied" {
					return true, nil, apierrors.NewForbidden(a.GetResource().GroupResource(), "", nil)
				}
				return false, nil, nil
			})
			h.kube.ClearActions()
			result, err := h.subsystem.SnapshotService.Build(t.Context(), domain, "c1|")
			require.NoError(t, err)
			if domain == "nodes" {
				rows := result.Payload.(snapshot.NodeSnapshot).Rows
				require.Len(t, rows, 1)
				require.Equal(t, "2", rows[0].Pods)
			} else {
				overview := result.Payload.(snapshot.ClusterOverviewSnapshot).Overview
				require.Equal(t, 2, overview.TotalPods)
				require.Equal(t, 2, overview.TotalDeployments)
			}
			for _, action := range h.kube.Actions() {
				resource := action.GetResource().Resource
				if action.GetVerb() == "list" && resource != "nodes" && resource != "namespaces" {
					require.Contains(t, []string{"team-a", "team-b", "denied"}, action.GetNamespace(), resource)
				}
			}
		})
	}
}

func TestNodesListPodsWhenNoNamespaceAllowsBothListAndWatch(t *testing.T) {
	h := newIngestHarnessReviewing(t, func(attrs authorizationv1.ResourceAttributes) bool {
		if attrs.Resource == "nodes" {
			return true
		}
		return attrs.Resource == "pods" && (attrs.Namespace == "east" && attrs.Verb == "list" ||
			attrs.Namespace == "west" && attrs.Verb == "watch")
	}, "east", "west")
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker"}}
	require.NoError(t, h.kube.Tracker().Add(node))
	require.NoError(t, h.store(t, nodeGVR).Add(node))
	require.NoError(t, h.kube.Tracker().Add(&corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "app", Namespace: "east"}, Spec: corev1.PodSpec{NodeName: node.Name},
	}))
	h.kube.PrependReactor("list", "pods", func(a cgotesting.Action) (bool, runtime.Object, error) {
		if a.GetNamespace() != "east" {
			return true, nil, apierrors.NewForbidden(a.GetResource().GroupResource(), "", nil)
		}
		return false, nil, nil
	})
	page, err := h.subsystem.SnapshotService.Build(t.Context(), "nodes", "c1|")
	require.NoError(t, err)
	nodes := page.Payload.(snapshot.NodeSnapshot)
	require.Len(t, nodes.Rows, 1)
	require.Equal(t, "1", nodes.Rows[0].Pods)
	require.Len(t, nodes.Issues, 1)
}
