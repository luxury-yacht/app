package system

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/luxury-yacht/app/backend/internal/config"
	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/permissions"
)

func TestPermissionRevalidationBoundsReviewsAndStopsQueuedWork(t *testing.T) {
	for _, changed := range []bool{true, false} {
		t.Run(fmt.Sprintf("changed=%t", changed), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				grants := permissions.NewGrants(permissions.NewCheckerWithReview("cluster-a", time.Minute,
					func(context.Context, string, string, string, string) (bool, error) { return true, nil }))
				for i := range 2 * permissions.ReviewConcurrency {
					_, err := grants.CanListResource(t.Context(), "example.com", fmt.Sprintf("widgets-%d", i))
					require.NoError(t, err)
				}
				release := make(chan struct{})
				var reviews atomic.Int32
				checker := permissions.NewCheckerWithReview("cluster-a", time.Minute,
					func(ctx context.Context, _, _, _, _ string) (bool, error) {
						if reviews.Add(1) == 2 {
							select {
							case <-release:
								return false, nil
							case <-ctx.Done():
							}
						}
						<-ctx.Done()
						return false, ctx.Err()
					})
				subsystem := &Subsystem{RuntimePerms: checker, PermissionGrants: grants}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				done := make(chan bool, 1)
				go func() { done <- subsystem.permissionsChanged(ctx) }()
				synctest.Wait()
				require.EqualValues(t, permissions.ReviewConcurrency, reviews.Load())
				if changed {
					close(release)
				} else {
					cancel()
				}
				synctest.Wait()
				require.Len(t, done, 1)
				require.Equal(t, changed, <-done)
				require.EqualValues(t, permissions.ReviewConcurrency, reviews.Load())
			})
		})
	}
}

func TestScopedPermissionReviewLimitAppliesAcrossResourcesAndNamespaces(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		release := make(chan struct{})
		checker := permissions.NewCheckerWithReview("cluster-a", time.Minute,
			func(_ context.Context, _, _, _, namespace string) (bool, error) {
				calls.Add(1)
				<-release
				return namespace == "dev", nil
			})
		checker.SetScope([]string{"dev", "prod"}, func(_, _ string) bool { return true })
		grants := permissions.NewGrants(checker)
		var requests []permissions.Request
		for i := range permissions.ReviewConcurrency {
			requests = append(requests, permissions.Request{Resource: fmt.Sprintf("kind-%d", i), Verb: "list"})
		}
		warmed := make(chan error, 1)
		go func() { warmed <- grants.Prime(t.Context(), requests) }()
		synctest.Wait()
		assert.EqualValues(t, permissions.ReviewConcurrency, calls.Load())
		close(release)
		require.NoError(t, <-warmed)
		require.EqualValues(t, 2*len(requests), calls.Load())

		// Expired grants must repeat both namespace checks without multiplying
		// the number of simultaneous requests to this cluster.
		time.Sleep(2 * time.Minute)
		release = make(chan struct{})
		calls.Store(0)
		subsystem := &Subsystem{RuntimePerms: checker, PermissionGrants: grants}
		changed := make(chan bool, 1)
		go func() { changed <- subsystem.permissionsChanged(t.Context()) }()
		synctest.Wait()
		assert.EqualValues(t, permissions.ReviewConcurrency, calls.Load())
		close(release)
		require.False(t, <-changed)
		require.EqualValues(t, 2*len(requests), calls.Load())
	})
}

func TestPermissionRevalidationObservesAnExpiredGrantOnTheFirstPass(t *testing.T) {
	for _, initial := range []bool{true, false} {
		t.Run(fmt.Sprintf("initiallyAllowed=%t", initial), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				allowed, checks := initial, 0
				checker := permissions.NewCheckerWithReview("cluster-a", time.Minute, func(context.Context, string, string, string, string) (bool, error) {
					checks++
					return allowed, nil
				})
				grants := permissions.NewGrants(checker)
				got, err := grants.CanListResource(t.Context(), "", "events")
				require.NoError(t, err)
				require.Equal(t, initial, got)
				subsystem := &Subsystem{RuntimePerms: checker, PermissionGrants: grants}
				allowed = !initial
				require.False(t, subsystem.permissionsChanged(t.Context()))
				require.Equal(t, 1, checks)

				// The timer runs just after the construction checks expire.
				time.Sleep(time.Minute + time.Millisecond)
				require.True(t, subsystem.permissionsChanged(t.Context()))
				require.True(t, subsystem.permissionsChanged(t.Context()))
				require.Equal(t, 2, checks)
			})
		})
	}
}

func TestPermissionRevalidationSkipsFailedReviewsWithoutHidingOtherChanges(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		outage, revoked := false, false
		checker := permissions.NewCheckerWithReview("cluster-a", time.Minute, func(_ context.Context, _, resource, _, _ string) (bool, error) {
			if resource == "events" && outage {
				return false, context.DeadlineExceeded
			}
			return !revoked, nil
		})
		grants := permissions.NewGrants(checker)
		for _, resource := range []string{"events", "pods"} {
			allowed, err := grants.CanListResource(t.Context(), "", resource)
			require.NoError(t, err)
			require.True(t, allowed)
		}
		subsystem := &Subsystem{RuntimePerms: checker, PermissionGrants: grants}
		outage = true
		time.Sleep(time.Minute + time.Millisecond)
		require.False(t, subsystem.permissionsChanged(t.Context()))
		synctest.Wait()
		revoked = true
		time.Sleep(time.Minute + time.Millisecond)
		require.True(t, subsystem.permissionsChanged(t.Context()))
	})
}

func TestPermissionRevalidationUsesRecordedNamespace(t *testing.T) {
	checker := permissions.NewCheckerWithReview("cluster-a", time.Minute, func(_ context.Context, _, _, _, namespace string) (bool, error) {
		return namespace == "team-a", nil
	})
	// Discovery-backed CRDs are intentionally absent from the static scope
	// predicate, so a generic Can call would check them cluster-wide.
	checker.SetScope([]string{"team-a"}, func(_, _ string) bool { return false })
	grants := permissions.NewGrants(checker)

	require.True(t, grants.CanListWatchInNamespace(context.Background(), "example.com", "widgets", "team-a"))

	subsystem := &Subsystem{
		RuntimePerms:     checker,
		PermissionGrants: grants,
	}
	require.False(t, subsystem.permissionsChanged(context.Background()),
		"a namespace-scoped grant must not be rechecked cluster-wide")
}

func TestPermissionRevalidationPreservesDefaultScopeEvaluation(t *testing.T) {
	checker := permissions.NewCheckerWithReview("cluster-a", time.Minute, func(_ context.Context, _, _, _, namespace string) (bool, error) {
		return namespace == "team-a", nil
	})
	checker.SetScope([]string{"team-a"}, func(group, resource string) bool {
		return group == "apps" && resource == "deployments"
	})
	grants := permissions.NewGrants(checker)

	require.True(t, grants.CanListWatchWithContext(context.Background(), "apps", "deployments"))

	subsystem := &Subsystem{
		RuntimePerms:     checker,
		PermissionGrants: grants,
	}
	require.False(t, subsystem.permissionsChanged(context.Background()),
		"a default permission grant must retain the checker's configured scope fan-out")
}

func TestPermissionRevalidationDetectsRevocationAtRecordedNamespace(t *testing.T) {
	initialChecker := permissions.NewCheckerWithReview("cluster-a", time.Minute, func(_ context.Context, _, _, _, namespace string) (bool, error) {
		return namespace == "team-a", nil
	})
	grants := permissions.NewGrants(initialChecker)
	require.True(t, grants.CanListWatchInNamespace(context.Background(), "example.com", "widgets", "team-a"))

	revalidationChecker := permissions.NewCheckerWithReview("cluster-a", time.Minute, func(_ context.Context, group, resource, _, namespace string) (bool, error) {
		// Only the recorded namespace lost access. A cluster-wide check
		// or a different namespace would miss the revocation.
		return group != "example.com" || resource != "widgets" || namespace != "team-a", nil
	})
	subsystem := &Subsystem{
		RuntimePerms:     revalidationChecker,
		PermissionGrants: grants,
	}

	require.True(t, subsystem.permissionsChanged(context.Background()))
}

func TestPermissionRevalidationDetectsRestoredGrant(t *testing.T) {
	denied := permissions.NewCheckerWithReview("cluster-a", time.Minute, func(context.Context, string, string, string, string) (bool, error) { return false, nil })
	grants := permissions.NewGrants(denied)
	require.False(t, grants.CanListWatchInNamespace(context.Background(), "example.com", "widgets", "team-a"))
	allowed := permissions.NewCheckerWithReview("cluster-a", time.Minute, func(context.Context, string, string, string, string) (bool, error) { return true, nil })
	subsystem := &Subsystem{RuntimePerms: allowed, PermissionGrants: grants}
	require.True(t, subsystem.permissionsChanged(context.Background()), "restoring a denied scope must trigger reconstruction too")
}

func TestDeniedPermissionRevalidationReviewsEachScopeOncePerCacheWindow(t *testing.T) {
	denied := permissions.NewCheckerWithReview("cluster-a", time.Minute, func(context.Context, string, string, string, string) (bool, error) { return false, nil })
	grants := permissions.NewGrants(denied)
	const namespaces = 100
	for range 5 {
		for i := range namespaces {
			require.False(t, grants.CanListWatchInNamespace(context.Background(), "example.com", "widgets", fmt.Sprintf("team-%d", i)))
		}
	}
	for window := range 2 {
		var reviews atomic.Int32
		// A fresh checker models an empty/expired cache without timing a TTL.
		checker := permissions.NewCheckerWithReview("cluster-a", time.Minute, func(_ context.Context, group, resource, verb, namespace string) (bool, error) {
			if group == "example.com" && resource == "widgets" {
				reviews.Add(1)
				assert.Equal(t, "list", verb, "a denied LIST must not introduce a WATCH review")
				assert.NotEmpty(t, namespace)
			}
			return false, nil
		})
		subsystem := &Subsystem{RuntimePerms: checker, PermissionGrants: grants}
		require.False(t, subsystem.permissionsChanged(context.Background()))
		require.EqualValues(t, namespaces, reviews.Load())
		require.False(t, subsystem.permissionsChanged(context.Background()))
		require.EqualValues(t, namespaces, reviews.Load(), "repeated decisions must reuse the permission cache")
		t.Logf("window %d: %d denied namespaces, %d reviews across two revalidation passes", window+1, namespaces, reviews.Load())
	}
}

type fakeFeedHub struct {
	synced bool
}

func (h fakeFeedHub) Start(context.Context) error { return nil }

func (h fakeFeedHub) HasSynced(context.Context) bool { return h.synced }

func (h fakeFeedHub) ResourcesSettled([]string) bool { return h.synced }

func (fakeFeedHub) Shutdown() error { return nil }

type permissionRevalidationHub struct {
	fakeFeedHub
	stopped chan struct{}
}

func (h *permissionRevalidationHub) Shutdown() error { close(h.stopped); return nil }

func TestPermissionChangesDelegateReplacementBeforeStoppingProducers(t *testing.T) {
	allowed := permissions.NewCheckerWithReview("cluster-a", time.Minute, func(context.Context, string, string, string, string) (bool, error) { return true, nil })
	grants := permissions.NewGrants(allowed)
	require.True(t, grants.CanListWatchWithContext(context.Background(), "", "pods"))
	denied := permissions.NewCheckerWithReview("cluster-a", time.Minute, func(context.Context, string, string, string, string) (bool, error) { return false, nil })
	hub := &permissionRevalidationHub{stopped: make(chan struct{})}
	manager := refresh.NewManager(nil, hub, nil, nil, nil)
	require.NoError(t, manager.Start(context.Background()))
	defer manager.Shutdown(context.Background())
	s := &Subsystem{RuntimePerms: denied, PermissionGrants: grants, Manager: manager, gatewayKinds: newGatewayKinds(nil)}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	notified := make(chan struct{}, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.runRevalidation(ctx, time.Millisecond, func(context.Context) bool {
			select {
			case notified <- struct{}{}:
			default:
			}
			return true
		})
	}()
	select {
	case <-notified:
	case <-time.After(time.Second):
		t.Fatal("owner was not notified")
	}
	cancel()
	<-done
	select {
	case <-hub.stopped:
		t.Fatal("producers stopped before the owner could publish replacement routing")
	default:
	}
}

// While a namespace is unavailable, a recheck must not fan out to
// confirmed siblings or replace the generation until it has a decision.
func TestPermissionRevalidationRetriesOnlyUnansweredAdmissions(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var recovered atomic.Bool
		var attempts, unrelated, replacements atomic.Int32
		checker := permissions.NewCheckerWithReview("a", time.Second, func(_ context.Context, _, resource, verb, ns string) (bool, error) {
			if resource == "pods" && ns == "west" && verb == "watch" {
				attempts.Add(1)
				if !recovered.Load() {
					return false, context.DeadlineExceeded
				}
			} else {
				unrelated.Add(1)
				if ns == "blocked" {
					return false, apierrors.NewForbidden(podGVR.GroupResource(), "", nil)
				}
			}
			return true, nil
		})
		grants := permissions.NewGrants(checker)
		require.True(t, grants.CanListWatchInNamespace(t.Context(), "", "pods", "east"))
		require.False(t, grants.CanListWatchInNamespace(t.Context(), "", "pods", "blocked"))
		require.False(t, grants.CanListWatchInNamespace(t.Context(), "", "pods", "west"))
		unrelated.Store(0)
		attempts.Store(0)
		s := &Subsystem{RuntimePerms: checker, PermissionGrants: grants, Manager: &refresh.Manager{}, gatewayKinds: newGatewayKinds(nil)}
		s.StartRevalidation(t.Context(), func(context.Context) bool { replacements.Add(1); return true })
		time.Sleep(4 * config.PermissionCheckTimeout)
		synctest.Wait()
		require.EqualValues(t, 2, attempts.Load(), "the outage must back off")
		require.Zero(t, replacements.Load())
		recovered.Store(true)
		time.Sleep(8 * config.PermissionCheckTimeout)
		synctest.Wait()
		require.EqualValues(t, 1, replacements.Load())
		require.EqualValues(t, 3, attempts.Load())
		require.Zero(t, unrelated.Load())
	})
}

func TestPermissionRevalidationRecoversUnresolvedSources(t *testing.T) {
	outage := true
	checker := permissions.NewCheckerWithReview("test", time.Minute, func(context.Context, string, string, string, string) (bool, error) {
		if outage {
			return false, context.DeadlineExceeded
		}
		return true, nil
	})
	grants := permissions.NewGrants(checker)
	_, err := grants.CanListResource(t.Context(), "", "services")
	require.Error(t, err)
	s := &Subsystem{RuntimePerms: checker, PermissionGrants: grants}
	require.False(t, s.permissionsChanged(t.Context()), "a continuing outage must not cause a rebuild loop")
	outage = false
	require.True(t, s.permissionsChanged(t.Context()), "the first confirmed grant must rebuild the missing source")
}
