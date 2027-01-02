package permissions

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/luxury-yacht/app/backend/internal/config"
	"github.com/stretchr/testify/require"
	authorizationv1 "k8s.io/api/authorization/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	cgotesting "k8s.io/client-go/testing"
)

func TestCheckerUsesCacheUntilExpiry(t *testing.T) {
	callCount := 0
	checker := NewCheckerWithReview("cluster-a", time.Minute, func(context.Context, string, string, string, string) (bool, error) {
		callCount++
		return true, nil
	})

	now := time.Date(2024, 5, 1, 10, 0, 0, 0, time.UTC)
	checker.now = func() time.Time { return now }

	decision, err := checker.Can(context.Background(), "", "pods", "list")
	require.NoError(t, err)
	require.Equal(t, DecisionSourceFresh, decision.Source)
	require.Equal(t, 1, callCount)

	decision, err = checker.Can(context.Background(), "", "pods", "list")
	require.NoError(t, err)
	require.Equal(t, DecisionSourceCache, decision.Source)
	require.Equal(t, 1, callCount)

	now = now.Add(2 * time.Minute)
	decision, err = checker.Can(context.Background(), "", "pods", "list")
	require.NoError(t, err)
	require.Equal(t, DecisionSourceFresh, decision.Source)
	require.Equal(t, 2, callCount)
}

func TestCheckerFallsBackOnTransientError(t *testing.T) {
	callCount := 0
	checker := NewCheckerWithReview("cluster-a", time.Minute, func(context.Context, string, string, string, string) (bool, error) {
		callCount++
		if callCount == 1 {
			return true, nil
		}
		return false, context.DeadlineExceeded
	})

	now := time.Date(2024, 5, 1, 11, 0, 0, 0, time.UTC)
	checker.now = func() time.Time { return now }

	decision, err := checker.Can(context.Background(), "", "pods", "list")
	require.NoError(t, err)
	require.Equal(t, DecisionSourceFresh, decision.Source)

	now = now.Add(2 * time.Minute)
	decision, err = checker.Can(context.Background(), "", "pods", "list")
	require.NoError(t, err)
	require.Equal(t, DecisionSourceFallback, decision.Source)
	require.True(t, decision.Allowed)
}

func TestCheckerReturnsErrorWithoutCacheOnTransient(t *testing.T) {
	checker := NewCheckerWithReview("cluster-a", time.Minute, func(context.Context, string, string, string, string) (bool, error) {
		return false, context.DeadlineExceeded
	})

	_, err := checker.Can(context.Background(), "", "pods", "list")
	require.Error(t, err)
}

func TestCheckerRetriesTransientAuthorizationError(t *testing.T) {
	client := fake.NewClientset()
	calls := 0
	client.Fake.PrependReactor("create", "selfsubjectaccessreviews", func(action cgotesting.Action) (bool, runtime.Object, error) {
		calls++
		if calls == 1 {
			return true, nil, apierrors.NewTooManyRequests("busy", 0)
		}
		review := action.(cgotesting.CreateAction).GetObject().(*authorizationv1.SelfSubjectAccessReview)
		review.Status = authorizationv1.SubjectAccessReviewStatus{Allowed: true}
		return true, review, nil
	})

	checker := NewChecker(client, "cluster-a", time.Minute)
	decision, err := checker.Can(context.Background(), "", "pods", "get")
	require.NoError(t, err)
	require.True(t, decision.Allowed)
	require.Equal(t, DecisionSourceFresh, decision.Source)
	require.Equal(t, 2, calls)
}

func TestCheckerCacheKeyIncludesClusterID(t *testing.T) {
	checker := NewCheckerWithReview("cluster-a", time.Minute, func(context.Context, string, string, string, string) (bool, error) {
		return true, nil
	})

	key, err := checker.cacheKey("", "pods", "list", "")
	require.NoError(t, err)
	require.Equal(t, "cluster-a|/pods/list", key)

	key, err = checker.cacheKey("", "pods", "list", "prod")
	require.NoError(t, err)
	require.Equal(t, "cluster-a|/pods/list|ns=prod", key)
}

// Delay a caller at its cancellation check while a peer confirms the same grant.
type delayedReviewContext struct {
	context.Context
	resume <-chan struct{}
}

func (c delayedReviewContext) Err() error {
	<-c.resume
	return c.Context.Err()
}

func TestReflectorAndTableShareOneDecisionWhenTheFirstCallerIsDelayed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var reviews atomic.Int64
		checker := NewCheckerWithReview("cluster-a", time.Minute, func(context.Context, string, string, string, string) (bool, error) {
			reviews.Add(1)
			return true, nil
		})
		resume := make(chan struct{})
		request := delayedReviewContext{t.Context(), resume}
		first := make(chan Decision, 1)
		go func() {
			decision, err := checker.ConfirmInNamespace(request, "", "resourcequotas", "list", "dev")
			if err != nil {
				t.Error(err)
			}
			first <- decision
		}()
		synctest.Wait()
		time.Sleep(time.Second)
		second, err := checker.CanInNamespace(t.Context(), "", "resourcequotas", "list", "dev")
		close(resume)
		got := <-first
		require.NoError(t, err)
		require.True(t, second.Allowed && got.Allowed)
		require.Equal(t, int64(1), reviews.Load())
		require.Equal(t, second.ExpiresAt, got.ExpiresAt)
	})
}

func TestCheckerDeduplicatesConcurrentCalls(t *testing.T) {
	// Track how many actual SSAR review calls occur.
	var reviewCalls int64
	// Use a barrier to ensure all goroutines call Can() concurrently.
	ready := make(chan struct{})

	checker := NewCheckerWithReview("cluster-b", time.Minute, func(ctx context.Context, group, resource, verb, _ string) (bool, error) {
		atomic.AddInt64(&reviewCalls, 1)
		// Small delay to widen the singleflight window.
		time.Sleep(50 * time.Millisecond)
		return true, nil
	})

	const goroutines = 20
	var wg sync.WaitGroup
	wg.Add(goroutines)
	errs := make([]error, goroutines)

	for i := 0; i < goroutines; i++ {
		go func(idx int) {
			defer wg.Done()
			<-ready
			_, err := checker.Can(context.Background(), "", "pods", "list")
			errs[idx] = err
		}(i)
	}

	// Release all goroutines at once.
	close(ready)
	wg.Wait()

	for i, err := range errs {
		require.NoError(t, err, fmt.Sprintf("goroutine %d returned error", i))
	}
	// Singleflight should collapse all concurrent callers into a single review call.
	actual := atomic.LoadInt64(&reviewCalls)
	require.Equal(t, int64(1), actual, "expected singleflight to deduplicate concurrent SSAR calls, got %d", actual)
}

func TestCheckerStaleWhileRevalidate(t *testing.T) {
	var callCount int64
	checker := NewCheckerWithReview("cluster-a", time.Minute, func(context.Context, string, string, string, string) (bool, error) {
		atomic.AddInt64(&callCount, 1)
		return true, nil
	})

	now := time.Date(2024, 5, 1, 10, 0, 0, 0, time.UTC)
	checker.now = func() time.Time { return now }

	// First call: fresh.
	decision, err := checker.Can(context.Background(), "", "pods", "list")
	require.NoError(t, err)
	require.Equal(t, DecisionSourceFresh, decision.Source)
	require.Equal(t, int64(1), atomic.LoadInt64(&callCount))

	// Advance past TTL but within stale grace window (TTL=1m, grace=30s -> within 1m30s).
	now = now.Add(time.Minute + 15*time.Second)
	decision, err = checker.Can(context.Background(), "", "pods", "list")
	require.NoError(t, err)
	require.Equal(t, DecisionSourceStale, decision.Source)
	require.True(t, decision.Allowed)

	// Wait a moment for the background refresh to fire.
	time.Sleep(100 * time.Millisecond)
	require.Equal(t, int64(2), atomic.LoadInt64(&callCount))

	// Next call should get the freshly cached value.
	decision, err = checker.Can(context.Background(), "", "pods", "list")
	require.NoError(t, err)
	require.Equal(t, DecisionSourceCache, decision.Source)
}

func TestCheckerExpiredRequestJoinsBackgroundRefresh(t *testing.T) {
	// Wait makes the review overlap deterministic without delaying the real test clock.
	synctest.Test(t, func(t *testing.T) {
		releaseReview := make(chan struct{})
		calls := 0
		checker := NewCheckerWithReview("cluster-a", time.Minute, func(context.Context, string, string, string, string) (bool, error) {
			calls++
			if calls == 1 {
				return true, nil
			}
			<-releaseReview
			return false, nil
		})
		now := time.Date(2024, 5, 1, 10, 0, 0, 0, time.UTC)
		checker.now = func() time.Time { return now }
		decision, err := checker.Can(context.Background(), "", "pods", "list")
		require.NoError(t, err)
		require.True(t, decision.Allowed)

		now = now.Add(time.Minute + 15*time.Second)
		decision, err = checker.Can(context.Background(), "", "pods", "list")
		require.NoError(t, err)
		require.Equal(t, DecisionSourceStale, decision.Source)
		synctest.Wait()

		// The stale grace expires while its background authorization review is pending.
		now = now.Add(time.Minute)
		type outcome struct {
			decision Decision
			err      error
			panic    interface{}
		}
		result := make(chan outcome, 1)
		go func() {
			var got outcome
			defer func() {
				got.panic = recover()
				result <- got
			}()
			got.decision, got.err = checker.Can(context.Background(), "", "pods", "list")
		}()
		synctest.Wait()
		close(releaseReview)
		synctest.Wait()

		got := <-result
		require.Nil(t, got.panic, "joining a background review must not panic")
		require.NoError(t, got.err)
		require.False(t, got.decision.Allowed, "the expired request must observe the new denial")
		require.Equal(t, DecisionSourceFresh, got.decision.Source)
		require.Equal(t, 2, calls, "both callers must share the pending authorization review")
		cached, err := checker.Can(context.Background(), "", "pods", "list")
		require.NoError(t, err)
		require.False(t, cached.Allowed)
		require.Equal(t, DecisionSourceCache, cached.Source)
	})
}

func TestCheckerStaleRefreshPreservesContextValuesAndAddsDeadline(t *testing.T) {
	type contextKey string
	type observedContext struct {
		value       string
		hasDeadline bool
	}

	var callCount atomic.Int64
	observed := make(chan observedContext, 1)
	checker := NewCheckerWithReview("cluster-a", time.Minute, func(ctx context.Context, _, _, _, _ string) (bool, error) {
		if callCount.Add(1) == 1 {
			return true, nil
		}
		_, hasDeadline := ctx.Deadline()
		value, _ := ctx.Value(contextKey("request-id")).(string)
		observed <- observedContext{
			value:       value,
			hasDeadline: hasDeadline,
		}
		return true, nil
	})

	now := time.Date(2024, 5, 1, 10, 0, 0, 0, time.UTC)
	checker.now = func() time.Time { return now }
	_, err := checker.Can(context.Background(), "", "pods", "list")
	require.NoError(t, err)

	now = now.Add(time.Minute + 15*time.Second)
	requestCtx := context.WithValue(context.Background(), contextKey("request-id"), "stale-refresh")
	decision, err := checker.Can(requestCtx, "", "pods", "list")
	require.NoError(t, err)
	require.Equal(t, DecisionSourceStale, decision.Source)

	select {
	case got := <-observed:
		require.Equal(t, "stale-refresh", got.value)
		require.True(t, got.hasDeadline)
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for stale permission refresh")
	}
}

func TestCheckerStaleGracePeriodExpired(t *testing.T) {
	callCount := 0
	checker := NewCheckerWithReview("cluster-a", time.Minute, func(context.Context, string, string, string, string) (bool, error) {
		callCount++
		return true, nil
	})

	now := time.Date(2024, 5, 1, 10, 0, 0, 0, time.UTC)
	checker.now = func() time.Time { return now }

	// First call: fresh.
	decision, err := checker.Can(context.Background(), "", "pods", "list")
	require.NoError(t, err)
	require.Equal(t, DecisionSourceFresh, decision.Source)
	require.Equal(t, 1, callCount)

	// Advance past TTL + stale grace (1m + 30s + 1s = 1m31s): should block and fetch fresh.
	now = now.Add(time.Minute + 31*time.Second)
	decision, err = checker.Can(context.Background(), "", "pods", "list")
	require.NoError(t, err)
	require.Equal(t, DecisionSourceFresh, decision.Source)
	require.Equal(t, 2, callCount)
}

func TestGrantsCanListWatchWithContext(t *testing.T) {
	t.Run("both allowed", func(t *testing.T) {
		checker := NewCheckerWithReview("cluster-c", time.Minute, func(_ context.Context, _, _, verb, _ string) (bool, error) {
			return true, nil
		})
		require.True(t, NewGrants(checker).CanListWatchWithContext(t.Context(), "", "pods"))
	})

	t.Run("list denied", func(t *testing.T) {
		checker := NewCheckerWithReview("cluster-c", time.Minute, func(_ context.Context, _, _, verb, _ string) (bool, error) {
			if verb == "list" {
				return false, nil
			}
			return true, nil
		})
		require.False(t, NewGrants(checker).CanListWatchWithContext(t.Context(), "", "pods"))
	})

	t.Run("watch denied", func(t *testing.T) {
		checker := NewCheckerWithReview("cluster-c", time.Minute, func(_ context.Context, _, _, verb, _ string) (bool, error) {
			if verb == "watch" {
				return false, nil
			}
			return true, nil
		})
		require.False(t, NewGrants(checker).CanListWatchWithContext(t.Context(), "", "pods"))
	})

	t.Run("list error", func(t *testing.T) {
		checker := NewCheckerWithReview("cluster-c", time.Minute, func(_ context.Context, _, _, verb, _ string) (bool, error) {
			if verb == "list" {
				return false, fmt.Errorf("connection refused")
			}
			return true, nil
		})
		require.False(t, NewGrants(checker).CanListWatchWithContext(t.Context(), "", "pods"))
	})

	t.Run("nil checker", func(t *testing.T) {
		var checker *Checker
		require.False(t, NewGrants(checker).CanListWatchWithContext(t.Context(), "", "pods"))
	})
}

// --- Namespace scope (docs/architecture/namespace-scope.md) ---

func scopeAppliesToPods(group, resource string) bool {
	return group == "" && resource == "pods"
}

func TestCheckerScopedAllowsWhenAnyNamespaceAllows(t *testing.T) {
	var mu sync.Mutex
	seen := map[string]bool{}
	checker := NewCheckerWithReview("cluster-a", time.Minute, func(_ context.Context, _, _, _ string, namespace string) (bool, error) {
		mu.Lock()
		defer mu.Unlock()
		seen[namespace] = true
		return namespace == "dev", nil
	})
	checker.SetScope([]string{"prod", "dev"}, scopeAppliesToPods)

	decision, err := checker.Can(context.Background(), "", "pods", "list")
	require.NoError(t, err)
	require.True(t, decision.Allowed)
	mu.Lock()
	defer mu.Unlock()
	require.True(t, seen["prod"] && seen["dev"], "both scope namespaces must be checked (and cached), got %v", seen)
	require.False(t, seen[""], "no cluster-wide SSAR for a scoped resource")
}

func TestListWatchRequiresBothVerbsInOneNamespace(t *testing.T) {
	for _, common := range []bool{false, true} {
		checker := NewCheckerWithReview("cluster-a", time.Minute, func(_ context.Context, _, _, verb, namespace string) (bool, error) {
			return namespace == "dev" && (common || verb == "list") || namespace == "prod" && verb == "watch", nil
		})
		checker.SetScope([]string{"dev", "prod"}, scopeAppliesToPods)
		require.Equal(t, common, NewGrants(checker).CanListWatchWithContext(t.Context(), "", "pods"))
	}
}

func TestCheckerScopedDeniesWhenAllNamespacesDeny(t *testing.T) {
	checker := NewCheckerWithReview("cluster-a", time.Minute, func(_ context.Context, _, _, _ string, _ string) (bool, error) {
		return false, nil
	})
	checker.SetScope([]string{"prod", "dev"}, scopeAppliesToPods)

	decision, err := checker.Can(context.Background(), "", "pods", "list")
	require.NoError(t, err)
	require.False(t, decision.Allowed)
}

func TestScopedDenialDoesNotSettleAnUnansweredSiblingReview(t *testing.T) {
	checker := NewCheckerWithReview("cluster-a", time.Minute, func(_ context.Context, _, _, _, namespace string) (bool, error) {
		if namespace == "prod" {
			return false, context.DeadlineExceeded
		}
		return false, nil
	})
	checker.SetScope([]string{"dev", "prod"}, scopeAppliesToPods)
	_, err := checker.Can(t.Context(), "", "pods", "list")
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestCheckerScopeOnlyAppliesToPredicateResources(t *testing.T) {
	var namespaces []string
	var mu sync.Mutex
	checker := NewCheckerWithReview("cluster-a", time.Minute, func(_ context.Context, _, _, _ string, namespace string) (bool, error) {
		mu.Lock()
		defer mu.Unlock()
		namespaces = append(namespaces, namespace)
		return true, nil
	})
	checker.SetScope([]string{"prod"}, scopeAppliesToPods)

	// events is not covered by the predicate: its data source is
	// cluster-wide, so the check must stay cluster-wide.
	_, err := checker.Can(context.Background(), "", "events", "list")
	require.NoError(t, err)
	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, []string{""}, namespaces)
}

func TestCheckerCanInNamespaceCachesPerNamespace(t *testing.T) {
	callCount := 0
	checker := NewCheckerWithReview("cluster-a", time.Minute, func(_ context.Context, _, _, _ string, _ string) (bool, error) {
		callCount++
		return true, nil
	})
	now := time.Date(2024, 5, 1, 10, 0, 0, 0, time.UTC)
	checker.now = func() time.Time { return now }

	_, err := checker.CanInNamespace(context.Background(), "", "pods", "list", "prod")
	require.NoError(t, err)
	_, err = checker.CanInNamespace(context.Background(), "", "pods", "list", "dev")
	require.NoError(t, err)
	require.Equal(t, 2, callCount, "distinct namespaces are distinct cache entries")

	_, err = checker.CanInNamespace(context.Background(), "", "pods", "list", "prod")
	require.NoError(t, err)
	require.Equal(t, 2, callCount, "repeat per-namespace check must hit the cache")
}

func TestCheckerScopedFanOutUsesSuccessesDespitePartialErrors(t *testing.T) {
	checker := NewCheckerWithReview("cluster-a", time.Minute, func(_ context.Context, _, _, _ string, namespace string) (bool, error) {
		if namespace == "prod" {
			return false, context.DeadlineExceeded
		}
		return true, nil
	})
	checker.SetScope([]string{"prod", "dev"}, scopeAppliesToPods)

	decision, err := checker.Can(context.Background(), "", "pods", "list")
	require.NoError(t, err)
	require.True(t, decision.Allowed, "one namespace erroring must not mask another namespace's allow")
}

// hungAccessReviewTransport is an API server that accepts access reviews but
// never answers them; only the request context ends the call.
type hungAccessReviewTransport struct{}

func (hungAccessReviewTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	<-req.Context().Done()
	return nil, req.Context().Err()
}

// Long caller budgets (the two-minute selection operation, the preflight
// window) must not let one hung review consume them: every review stays
// bounded by PermissionCheckTimeout while the caller's context remains live.
func TestCheckerBoundsReviewInsideLongerCallerDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client, err := kubernetes.NewForConfig(&rest.Config{Host: "https://hung.invalid", Transport: hungAccessReviewTransport{}, QPS: -1})
		require.NoError(t, err)
		checker := NewChecker(client, "cluster-a", time.Minute)
		callerCtx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
		defer cancel()

		start := time.Now()
		_, err = checker.Can(callerCtx, "", "pods", "list")

		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.Equal(t, config.PermissionCheckTimeout, time.Since(start))
		require.NoError(t, callerCtx.Err(), "the caller's own budget must remain available")
	})
}

// Ordinary reads may reuse stale cache entries during a transient outage.
// A cached partition needs a current decision for both verbs.
func TestScopedListWatchWithholdsExpiredGrantsUntilConfirmed(t *testing.T) {
	now := time.Now()
	outage := false
	checker := NewCheckerWithReview("cluster-a", time.Minute, func(_ context.Context, _, _, verb, ns string) (bool, error) {
		if outage && ns == "dev" && verb == "watch" {
			return false, context.DeadlineExceeded
		}
		return true, nil
	})
	checker.now = func() time.Time { return now }
	checker.SetScope([]string{"prod", "dev"}, scopeAppliesToPods)
	read := func() (map[string]GrantDecision, error) {
		return checker.ScopedRead(t.Context(), "", "pods", PartitionListWatch)
	}
	granted := GrantDecision{Allowed: true, Confirmed: true}
	parts, err := read()
	require.NoError(t, err)
	require.Equal(t, map[string]GrantDecision{"prod": granted, "dev": granted}, parts)
	outage = true
	for _, elapsed := range []time.Duration{time.Minute + time.Nanosecond, checker.staleGrace + time.Minute} {
		now = now.Add(elapsed)
		parts, err = read()
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.Equal(t, map[string]GrantDecision{"prod": granted, "dev": {}}, parts)
	}
	outage = false
	parts, err = read()
	require.NoError(t, err)
	require.Equal(t, granted, parts["dev"])
}

func TestRestoreCanStopWaitingForASharedPermissionReview(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		checker := NewCheckerWithReview("cluster-a", time.Minute, func(context.Context, string, string, string, string) (bool, error) {
			<-release
			return true, nil
		})
		original := make(chan Decision, 1)
		go func() {
			granted, _ := checker.Can(t.Context(), "", "pods", "list")
			original <- granted
		}()
		synctest.Wait()
		ctx, cancel := context.WithCancel(t.Context())
		result := make(chan error, 1)
		go func() {
			_, err := checker.ConfirmInNamespace(ctx, "", "pods", "list", "")
			result <- err
		}()
		synctest.Wait()
		cancel()
		synctest.Wait()
		select {
		case err := <-result:
			require.ErrorIs(t, err, context.Canceled)
		default:
			t.Error("cancelled restore is waiting for another caller's review")
		}
		close(release)
		require.True(t, (<-original).Allowed)
	})
}

func TestFailedEvaluationIsRetriedInsteadOfCachingADenial(t *testing.T) {
	client := fake.NewClientset()
	calls := 0
	client.Fake.PrependReactor("create", "selfsubjectaccessreviews", func(action cgotesting.Action) (bool, runtime.Object, error) {
		calls++
		review := action.(cgotesting.CreateAction).GetObject().(*authorizationv1.SelfSubjectAccessReview)
		review.Status = authorizationv1.SubjectAccessReviewStatus{Allowed: calls > 1, EvaluationError: "authorizer unavailable"}
		return true, review, nil
	})
	checker := NewChecker(client, "cluster-a", time.Minute)
	_, err := checker.ConfirmInNamespace(t.Context(), "", "services", "list", "prod")
	require.Error(t, err)
	decision, err := checker.ConfirmInNamespace(t.Context(), "", "services", "list", "prod")
	require.NoError(t, err)
	require.True(t, decision.Allowed)
}

func TestOptionalBudgetDoesNotCancelSharedPartitionReview(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		calls := 0
		checker := NewCheckerWithReview("cluster-a", time.Minute, func(ctx context.Context, _, _, _, _ string) (bool, error) {
			calls++
			select {
			case <-ctx.Done():
				return false, ctx.Err()
			case <-release:
				return true, nil
			}
		})
		optional, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		first := make(chan error, 1)
		go func() {
			_, err := checker.CanInNamespace(optional, "", "pods", "list", "dev")
			first <- err
		}()
		synctest.Wait()
		live := make(chan Decision, 1)
		go func() {
			decision, _ := checker.ConfirmInNamespace(t.Context(), "", "pods", "list", "dev")
			live <- decision
		}()
		synctest.Wait()
		require.ErrorIs(t, <-first, context.DeadlineExceeded)
		synctest.Wait()
		close(release)
		require.True(t, (<-live).Allowed)
		cached, err := checker.ConfirmInNamespace(t.Context(), "", "pods", "list", "dev")
		require.NoError(t, err)
		require.True(t, cached.Allowed)
		require.Equal(t, DecisionSourceCache, cached.Source)
		require.Equal(t, 1, calls)
	})
}

func TestAbandonedPermissionReviewCannotAnswerANewReader(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		calls := 0
		release := make(chan struct{})
		checker := NewCheckerWithReview("cluster-a", time.Minute, func(ctx context.Context, _, _, _, _ string) (bool, error) {
			calls++
			if calls == 1 {
				<-ctx.Done()
				<-release
				return true, nil
			}
			return false, nil
		})
		ctx, cancel := context.WithCancel(t.Context())
		go checker.ConfirmInNamespace(ctx, "", "pods", "list", "one")
		synctest.Wait()
		cancel()
		synctest.Wait()
		next := make(chan Decision, 1)
		go func() {
			d, _ := checker.ConfirmInNamespace(t.Context(), "", "pods", "list", "one")
			next <- d
		}()
		synctest.Wait()
		close(release)
		synctest.Wait()
		require.False(t, (<-next).Allowed)
		cached, err := checker.ConfirmInNamespace(t.Context(), "", "pods", "list", "one")
		require.NoError(t, err)
		require.Equal(t, DecisionSourceCache, cached.Source)
		require.False(t, cached.Allowed)
		require.Equal(t, 2, calls)
	})
}
