package system

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/luxury-yacht/app/backend/internal/config"
	"github.com/luxury-yacht/app/backend/objectcatalog"
	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/permissions"
	"github.com/luxury-yacht/app/backend/resources/gatewayapi"
)

// gatewayInventory is a discovery that lists kinds at the Gateway client's version.
func gatewayInventory(kinds ...string) objectcatalog.APIResourceInventory {
	inventory := objectcatalog.APIResourceInventory{Ready: true, Resources: []objectcatalog.APIResource{
		{Version: "v1", Versions: []string{"v1"}, Kind: "Pod", Resource: "pods"},
		{Group: gatewayapi.Group, Version: "v1beta1", Versions: []string{"v1beta1"}, Kind: "TLSRoute", Resource: "tlsroutes"},
	}}
	for _, kind := range kinds {
		inventory.Resources = append(inventory.Resources, objectcatalog.APIResource{
			Group: gatewayapi.Group, Version: "v1beta1", Versions: []string{"v1beta1", "v1"}, Kind: kind,
		})
	}
	return inventory
}

// revalidatedGeneration runs a generation built when the cluster served kinds and
// counts how often it asks to be replaced.
func revalidatedGeneration(ctx context.Context, kinds ...string) (*Subsystem, *atomic.Int32) {
	return revalidatedBusyGeneration(ctx, 0, kinds...)
}

// revalidatedBusyGeneration is one whose first busy requests find the cluster at other work.
func revalidatedBusyGeneration(ctx context.Context, busy int32, kinds ...string) (*Subsystem, *atomic.Int32) {
	checker := permissions.NewCheckerWithReview("cluster-a", time.Minute, func(context.Context, string, string, string, string) (bool, error) { return true, nil })
	built, _ := gatewayKindsServed(gatewayInventory(kinds...))
	subsystem := &Subsystem{
		RuntimePerms: checker, PermissionGrants: permissions.NewGrants(checker), Manager: &refresh.Manager{},
		gatewayKinds: newGatewayKinds(built),
	}
	replacements := &atomic.Int32{}
	subsystem.StartRevalidation(ctx, func(context.Context) bool { return replacements.Add(1) > busy })
	return subsystem, replacements
}

// The app watches the Gateway kinds a cluster served when it connected. Kinds
// installed or removed later need a new generation, one for the whole install:
// applying its definitions reaches discovery a few kinds at a time.
func TestGatewayKindsChangedWhileConnectedReplaceTheGenerationOnce(t *testing.T) {
	for _, tc := range []struct {
		name  string
		built []string
		seen  [][]string
	}{
		{"installed in steps", nil, [][]string{{}, {"Gateway"}, {"Gateway", "HTTPRoute"}, {"Gateway", "HTTPRoute", "ReferenceGrant"}}},
		{"removed", []string{"Gateway", "HTTPRoute"}, [][]string{{"Gateway", "HTTPRoute"}, {}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				subsystem, replacements := revalidatedGeneration(t.Context(), tc.built...)
				for _, kinds := range tc.seen {
					subsystem.ObserveAPIResources(gatewayInventory(kinds...))
					time.Sleep(config.GatewayKindsSettleDelay / 2)
				}
				synctest.Wait()
				require.Zero(t, replacements.Load(), "the install may still be under way")
				time.Sleep(config.GatewayKindsSettleDelay)
				synctest.Wait()
				require.EqualValues(t, 1, replacements.Load())
			})
		})
	}
}

// Discovery that failed, or could not read the Gateway group, says nothing about
// what is installed, and a rebuild for it would drop every Gateway view.
func TestUnknownGatewayKindsNeverReplaceTheGeneration(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		subsystem, replacements := revalidatedGeneration(t.Context(), "Gateway")
		subsystem.ObserveAPIResources(gatewayInventory("Gateway"))
		failed, partial, unread := gatewayInventory(), gatewayInventory(), gatewayInventory()
		failed.DiscoveryFailure = errors.New("connection refused")
		partial.FailedGroupVersions = []string{"metrics.k8s.io/v1beta1", gatewayapi.Group + "/v1"}
		unread.Ready = false
		for _, inventory := range []objectcatalog.APIResourceInventory{failed, partial, unread, gatewayInventory("Gateway")} {
			subsystem.ObserveAPIResources(inventory)
		}
		time.Sleep(3 * config.PermissionCacheTTL)
		synctest.Wait()
		require.Zero(t, replacements.Load())
	})
}

// A generation can start out of date, such as one rebuilt from clients made
// before the install. It catches up at the periodic check, so two servers that
// disagree cannot make it rebuild back to back.
func TestGenerationThatStartsWithOtherGatewayKindsIsReplacedAtThePeriodicCheck(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		subsystem, replacements := revalidatedGeneration(t.Context())
		subsystem.ObserveAPIResources(gatewayInventory("Gateway"))
		time.Sleep(config.PermissionCacheTTL - time.Second)
		synctest.Wait()
		require.Zero(t, replacements.Load())
		time.Sleep(2 * time.Second)
		synctest.Wait()
		require.EqualValues(t, 1, replacements.Load())
	})
}

// Granted or revoked access must not wait for the next periodic check because the
// cluster was at other work when the change was found.
func TestPermissionChangeFoundWhileTheClusterIsBusyIsAppliedSoonAfter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var allowed atomic.Bool
		checker := permissions.NewCheckerWithReview("cluster-a", time.Minute, func(context.Context, string, string, string, string) (bool, error) {
			return allowed.Load(), nil
		})
		grants := permissions.NewGrants(checker)
		_, err := grants.CanListResource(t.Context(), "", "pods")
		require.NoError(t, err)
		subsystem := &Subsystem{RuntimePerms: checker, PermissionGrants: grants, Manager: &refresh.Manager{}, gatewayKinds: newGatewayKinds(nil)}
		var requests atomic.Int32
		subsystem.StartRevalidation(t.Context(), func(context.Context) bool { return requests.Add(1) > 2 })

		allowed.Store(true)
		time.Sleep(config.PermissionCacheTTL + 4*config.GatewayKindsSettleDelay)
		synctest.Wait()
		require.EqualValues(t, 3, requests.Load(), "asked again until the replacement ran, and not after")
	})
}

// A replacement does nothing while the cluster is at other work, such as a
// reconnect. The new kinds must not wait for the periodic check because of it.
func TestGatewayKindsInstalledWhileTheClusterIsBusyAreAppliedSoonAfter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		subsystem, requests := revalidatedBusyGeneration(t.Context(), 2)
		subsystem.ObserveAPIResources(gatewayInventory())
		subsystem.ObserveAPIResources(gatewayInventory("Gateway"))
		time.Sleep(4 * config.GatewayKindsSettleDelay)
		synctest.Wait()
		require.EqualValues(t, 3, requests.Load(), "asked again until the replacement ran, and not after")
	})
}
