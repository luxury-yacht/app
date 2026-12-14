package system

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	authorizationv1 "k8s.io/api/authorization/v1"
	"k8s.io/apimachinery/pkg/runtime"
	kubernetesfake "k8s.io/client-go/kubernetes/fake"
	cgotesting "k8s.io/client-go/testing"

	"github.com/luxury-yacht/app/backend/refresh/domain"
	"github.com/luxury-yacht/app/backend/refresh/domainpermissions"
	"github.com/luxury-yacht/app/backend/refresh/permissions"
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
