package gatewayapi

import (
	"context"
	"errors"
	"testing"

	"github.com/luxury-yacht/app/backend/resources/common"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"
	gatewayfake "sigs.k8s.io/gateway-api/pkg/client/clientset/versioned/fake"
)

type partialDiscovery struct {
	discovery.DiscoveryInterface
	resources []*metav1.APIResourceList
	err       error
}

func (d partialDiscovery) ServerGroupsAndResources() ([]*metav1.APIGroup, []*metav1.APIResourceList, error) {
	return nil, d.resources, d.err
}

func TestDiscoveryRetainsInstalledKindsWhenAnotherAPIGroupFails(t *testing.T) {
	failure := errors.New("unavailable API group")
	presence, err := DiscoverViaDiscovery(context.Background(), partialDiscovery{
		err: failure,
		resources: []*metav1.APIResourceList{
			nil,
			{GroupVersion: "example.com/v1", APIResources: []metav1.APIResource{{Name: "gateways", Kind: "Gateway"}}},
			{GroupVersion: Group + "/v1beta1", APIResources: []metav1.APIResource{
				{Name: "httproutes", Kind: "HTTPRoute"},
				{Name: "gateways/status", Kind: "Gateway"},
				{Name: "unknowns", Kind: "Unknown"},
			}},
			{GroupVersion: Group + "/v1", APIResources: []metav1.APIResource{{Name: "httproutes", Kind: "HTTPRoute"}}},
			{GroupVersion: Group + "/", APIResources: []metav1.APIResource{{Name: "gateways", Kind: "Gateway"}}},
			{GroupVersion: Group + "/v1/invalid", APIResources: []metav1.APIResource{{Name: "gateways", Kind: "Gateway"}}},
		},
	})
	require.ErrorIs(t, err, failure)
	require.True(t, presence.AnyPresent())
	require.True(t, presence.Has(" HTTPRoute "))
	require.False(t, presence.Has("Gateway"))
	require.False(t, presence.Has("Unknown"))
	deps := common.Dependencies{GatewayClient: gatewayfake.NewSimpleClientset(), GatewayAPIPresence: presence}
	require.NoError(t, EnsureKindInstalled(deps, "HTTPRoute"))
	require.ErrorIs(t, EnsureKindInstalled(deps, "Gateway"), ErrGatewayAPINotInstalled)
	require.ErrorIs(t, EnsureKindInstalled(common.Dependencies{GatewayAPIPresence: presence}, "HTTPRoute"), ErrGatewayAPINotInstalled)
	require.NoError(t, EnsureKindInstalled(common.Dependencies{GatewayClient: deps.GatewayClient}, "HTTPRoute"))
}

// The app reads Gateway kinds with the v1 client. A kind an older install serves
// only at another version is confirmed absent at v1, so nothing waits for it.
func TestPresenceCountsOnlyKindsServedAtTheClientVersion(t *testing.T) {
	presence, err := DiscoverViaDiscovery(context.Background(), partialDiscovery{resources: []*metav1.APIResourceList{
		{GroupVersion: Group + "/v1", APIResources: []metav1.APIResource{{Name: "gateways", Kind: "Gateway"}}},
		{GroupVersion: Group + "/v1beta1", APIResources: []metav1.APIResource{{Name: "gateways", Kind: "Gateway"}, {Name: "referencegrants", Kind: "ReferenceGrant"}}},
		{GroupVersion: Group + "/v1alpha3", APIResources: []metav1.APIResource{{Name: "tlsroutes", Kind: "TLSRoute"}}},
	}})
	require.NoError(t, err)
	require.True(t, presence.Has("Gateway"))
	for _, kind := range []string{"ReferenceGrant", "TLSRoute"} {
		require.False(t, presence.Has(kind), kind)
		require.True(t, presence.Absent(kind), kind)
	}

	older, err := DiscoverViaDiscovery(context.Background(), partialDiscovery{resources: []*metav1.APIResourceList{
		{GroupVersion: Group + "/v1beta1", APIResources: []metav1.APIResource{{Name: "gateways", Kind: "Gateway"}}},
	}})
	require.NoError(t, err)
	require.False(t, older.AnyPresent())
}

func TestDiscoveryCancellationAndMissingClientDoNotAdmitGatewayKinds(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	presence, err := DiscoverViaDiscovery(ctx, nil)
	require.ErrorIs(t, err, context.Canceled)
	require.False(t, presence.AnyPresent())
	presence, err = DiscoverViaDiscovery(context.Background(), nil)
	require.NoError(t, err)
	require.False(t, presence.AnyPresent())
	require.False(t, presence.Has("Gateway"))
	var absent *Presence
	require.False(t, absent.AnyPresent())
	require.False(t, absent.Has("Gateway"))
}

// A Gateway kind is confirmed absent only when discovery completed for the
// Gateway API group and did not list it. A failed discovery of that group, or an
// error that does not say which group failed, proves nothing.
func TestPresenceConfirmsAbsentKindsOnlyAfterTheGatewayGroupWasDiscovered(t *testing.T) {
	ctx := context.Background()
	installed := &metav1.APIResourceList{GroupVersion: Group + "/v1", APIResources: []metav1.APIResource{{Name: "gatewayclasses", Kind: "GatewayClass"}}}
	failedGroup := func(group string) error {
		return &discovery.ErrGroupDiscoveryFailed{Groups: map[schema.GroupVersion]error{{Group: group, Version: "v1"}: errors.New("unavailable")}}
	}

	partial, err := DiscoverViaDiscovery(ctx, partialDiscovery{resources: []*metav1.APIResourceList{installed}})
	require.NoError(t, err)
	require.True(t, partial.Absent("HTTPRoute"))
	require.False(t, partial.Absent("GatewayClass"))
	removed, err := DiscoverViaDiscovery(ctx, partialDiscovery{})
	require.NoError(t, err)
	require.False(t, LostTrack(partial, removed), "a confirmed removal is not lost track of")
	require.False(t, LostTrack(partial, partial))

	notInstalled, _ := DiscoverViaDiscovery(ctx, partialDiscovery{err: failedGroup("metrics.k8s.io")})
	require.True(t, notInstalled.Absent("GatewayClass"))

	for _, discoveryErr := range []error{failedGroup(Group), errors.New("connection refused")} {
		unknown, _ := DiscoverViaDiscovery(ctx, partialDiscovery{err: discoveryErr})
		require.False(t, unknown.Absent("GatewayClass"), "after %v", discoveryErr)
		require.True(t, LostTrack(partial, unknown), "after %v", discoveryErr)
		require.False(t, LostTrack(removed, unknown), "no kind was in use")
	}
	noClient, _ := DiscoverViaDiscovery(ctx, nil)
	require.False(t, noClient.Absent("GatewayClass"))
	require.False(t, EmptyPresence().Absent("GatewayClass"))
	var none *Presence
	require.False(t, none.Absent("GatewayClass"))
}
