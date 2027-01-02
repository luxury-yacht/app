package permissions

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	authorizationv1 "k8s.io/api/authorization/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"golang.org/x/sync/semaphore"

	"github.com/luxury-yacht/app/backend/internal/config"
	"github.com/luxury-yacht/app/backend/internal/errorstatus"
	"github.com/luxury-yacht/app/backend/internal/k8sretry"
)

// AccessReviewFunc issues a SelfSubjectAccessReview for the specified resource
// verb. namespace scopes the review to one namespace; empty means
// cluster-wide (exactly the pre-scope behavior).
type AccessReviewFunc func(ctx context.Context, group, resource, verb, namespace string) (bool, error)

// DecisionSource describes how a permission decision was obtained.
type DecisionSource string

const (
	DecisionSourceCache    DecisionSource = "cache"
	DecisionSourceFresh    DecisionSource = "fresh"
	DecisionSourceFallback DecisionSource = "fallback"
	DecisionSourceStale    DecisionSource = "stale"
)

// Decision reports the result of a permission check and how it was derived.
type Decision struct {
	Allowed   bool
	Source    DecisionSource
	CachedAt  time.Time
	ExpiresAt time.Time
}

type cacheEntry struct {
	allowed   bool
	cachedAt  time.Time
	expiresAt time.Time
}

func (e cacheEntry) decision(source DecisionSource) Decision {
	return Decision{
		Allowed:   e.allowed,
		Source:    source,
		CachedAt:  e.cachedAt,
		ExpiresAt: e.expiresAt,
	}
}

// Checker performs SSAR requests and caches the results per cluster selection.
type Checker struct {
	clusterID  string
	ttl        time.Duration
	staleGrace time.Duration // extra window beyond TTL where stale results are served
	review     AccessReviewFunc
	now        func() time.Time

	mu          sync.RWMutex
	cache       map[string]cacheEntry
	reviews     map[string]*pendingReview
	reviewSlots *semaphore.Weighted

	// scope + scopeApplies configure the cluster's namespace scope
	// (docs/architecture/namespace-scope.md); see SetScope.
	scope        []string
	scopeApplies func(group, resource string) bool
}

// NewChecker constructs a permission checker backed by the Kubernetes client.
func NewChecker(client kubernetes.Interface, clusterID string, ttl time.Duration) *Checker {
	if ttl <= 0 {
		ttl = config.PermissionCacheTTL
	}

	review := func(ctx context.Context, group, resource, verb, namespace string) (bool, error) {
		if client == nil {
			return false, fmt.Errorf("kubernetes client not initialized")
		}
		var resp *authorizationv1.SelfSubjectAccessReview
		err := k8sretry.Do(ctx, permissionReviewRetryPolicy(), func(callCtx context.Context) error {
			req := &authorizationv1.SelfSubjectAccessReview{
				Spec: authorizationv1.SelfSubjectAccessReviewSpec{
					ResourceAttributes: &authorizationv1.ResourceAttributes{
						Group:     group,
						Resource:  resource,
						Verb:      verb,
						Namespace: namespace,
					},
				},
			}
			var err error
			resp, err = client.AuthorizationV1().SelfSubjectAccessReviews().Create(callCtx, req, metav1.CreateOptions{})
			return err
		})
		if err != nil {
			return false, err
		}
		if resp == nil {
			return false, fmt.Errorf("permission review returned no response")
		}
		if !resp.Status.Allowed && resp.Status.EvaluationError != "" {
			return false, fmt.Errorf("permission review could not be evaluated")
		}
		return resp.Status.Allowed, nil
	}

	return NewCheckerWithReview(clusterID, ttl, review)
}

func permissionReviewRetryPolicy() k8sretry.Policy {
	return k8sretry.Policy{
		MaxAttempts:    config.PermissionReviewRetryMaxAttempts,
		InitialBackoff: config.PermissionReviewRetryInitialBackoff,
		MaxBackoff:     config.PermissionReviewRetryMaxBackoff,
	}
}

// NewCheckerWithReview constructs a checker with a custom review function.
func NewCheckerWithReview(clusterID string, ttl time.Duration, review AccessReviewFunc) *Checker {
	if ttl <= 0 {
		ttl = config.PermissionCacheTTL
	}
	if review == nil {
		review = func(context.Context, string, string, string, string) (bool, error) {
			return false, fmt.Errorf("permission review function not configured")
		}
	}
	return &Checker{
		clusterID:   strings.TrimSpace(clusterID),
		ttl:         ttl,
		staleGrace:  config.PermissionCacheStaleGracePeriod,
		review:      review,
		reviewSlots: semaphore.NewWeighted(ReviewConcurrency),
		now:         time.Now,
		cache:       make(map[string]cacheEntry),
		reviews:     make(map[string]*pendingReview),
	}
}

// SetScope configures the cluster's namespace scope
// (docs/architecture/namespace-scope.md). scopeApplies reports whether a resource's
// DATA PATH is namespace-scoped in this build — Can fans out over the scope
// only for those resources; every other resource keeps cluster-wide checks so
// a domain can never register against a cluster-wide source it cannot read.
// Call before the checker is shared across goroutines (subsystem build time).
func (c *Checker) SetScope(namespaces []string, scopeApplies func(group, resource string) bool) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.scope = append([]string(nil), namespaces...)
	c.scopeApplies = scopeApplies
	c.mu.Unlock()
}

// scopeFor returns the namespaces Can must fan out over for the resource:
// nil for a single cluster-wide check.
func (c *Checker) scopeFor(group, resource string) []string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if len(c.scope) == 0 || c.scopeApplies == nil || !c.scopeApplies(group, resource) {
		return nil
	}
	return c.scope
}

// Can checks a resource verb and caches the decision per cluster selection.
// Under a namespace scope, resources whose data path is scoped are allowed
// when ANY configured namespace allows the verb; the per-namespace results
// are cached individually so per-namespace consumers reuse them.
func (c *Checker) Can(ctx context.Context, group, resource, verb string) (Decision, error) {
	if c == nil {
		return Decision{}, fmt.Errorf("permission checker not initialized")
	}
	return checkAnyNamespace(c.scopeFor(group, resource), func(namespace string) (Decision, error) {
		return c.canInNamespace(ctx, group, resource, verb, namespace, true)
	})
}

func checkAnyNamespace(scope []string, check func(string) (Decision, error)) (Decision, error) {
	if len(scope) == 0 {
		return check("")
	}

	type outcome struct {
		decision Decision
		err      error
	}
	outcomes := make([]outcome, len(scope))
	var wg sync.WaitGroup
	for i, namespace := range scope {
		wg.Go(func() {
			decision, err := check(namespace)
			outcomes[i] = outcome{decision: decision, err: err}
		})
	}
	wg.Wait()

	var firstErr error
	denied := Decision{}
	for _, o := range outcomes {
		if o.err != nil {
			firstErr = cmp.Or(firstErr, o.err)
			continue
		}
		if o.decision.Allowed {
			return o.decision, nil
		}
		denied = o.decision
	}
	// A failed review could still admit the source. Only a denial from
	// every namespace can settle an any-namespace check.
	if firstErr != nil {
		return Decision{}, firstErr
	}
	return denied, nil
}

// CanInNamespace checks a resource verb in one namespace (empty =
// cluster-wide), bypassing the scope fan-out. Per-namespace surfaces use it
// directly; results share Can's cache.
func (c *Checker) CanInNamespace(ctx context.Context, group, resource, verb, namespace string) (Decision, error) {
	if c == nil {
		return Decision{}, fmt.Errorf("permission checker not initialized")
	}
	return c.canInNamespace(ctx, group, resource, verb, namespace, true)
}

// ConfirmInNamespace requires a current decision before a reflector can
// restore cached rows. A review failure leaves the partition unconfirmed.
func (c *Checker) ConfirmInNamespace(ctx context.Context, group, resource, verb, namespace string) (Decision, error) {
	if c == nil {
		return Decision{}, fmt.Errorf("permission checker not initialized")
	}
	return c.canInNamespace(ctx, group, resource, verb, namespace, false)
}

// PartitionAccess describes which verbs authorize each namespace of a source.
type PartitionAccess uint8

const (
	Unpartitioned PartitionAccess = iota
	PartitionList
	PartitionListWatch
	PartitionWatch // Additional check for a source that already requires LIST.
)

// ConfirmRead requires the same current verbs for a cluster-wide source
// (namespace "") as for a single partition of a scoped source.
func (c *Checker) ConfirmRead(ctx context.Context, group, resource, namespace string, access PartitionAccess) (Decision, error) {
	return checkRead(access, func(verb string) (Decision, error) {
		return c.ConfirmInNamespace(ctx, group, resource, verb, namespace)
	})
}

// A denied verb settles the feed even when the other review failed.
// A direct read needs only LIST.
func checkRead(access PartitionAccess, check func(verb string) (Decision, error)) (Decision, error) {
	if access == PartitionWatch {
		return check("watch")
	}
	list, listErr := check("list")
	if access != PartitionListWatch || listErr == nil && !list.Allowed {
		return list, listErr
	}
	watch, watchErr := check("watch")
	if watchErr == nil && !watch.Allowed {
		return watch, nil
	}
	if listErr != nil {
		return Decision{}, listErr
	}
	return watch, watchErr
}

// ScopedRead checks the same namespaces and verbs as the source.
// An expired grant cannot authorize a cached partition. A nil
// map means the resource has a single cluster-wide source. On a partial
// failure the caller still gets each confirmed decision and the first error.
func (c *Checker) ScopedRead(ctx context.Context, group, resource string, access PartitionAccess) (map[string]GrantDecision, error) {
	scope := c.scopeFor(group, resource)
	if access == Unpartitioned || len(scope) == 0 {
		return nil, nil
	}
	parts := make(map[string]GrantDecision, len(scope))
	var mu sync.Mutex
	var wg sync.WaitGroup
	var firstErr error
	for _, ns := range scope {
		wg.Go(func() {
			decision, err := c.ConfirmRead(ctx, group, resource, ns, access)
			mu.Lock()
			defer mu.Unlock()
			confirmed := errorstatus.ClusterAnswered(err)
			parts[ns] = GrantDecision{Allowed: err == nil && decision.Allowed, Confirmed: confirmed}
			if !confirmed && firstErr == nil {
				firstErr = err
			}
		})
	}
	wg.Wait()
	return parts, firstErr
}

func (c *Checker) canInNamespace(ctx context.Context, group, resource, verb, namespace string, allowStale bool) (Decision, error) {
	key, err := c.cacheKey(group, resource, verb, namespace)
	if err != nil {
		return Decision{}, err
	}

	now := c.now()
	entry, ok := c.getEntry(key)
	if ok && !now.After(entry.expiresAt) {
		return entry.decision(DecisionSourceCache), nil
	}

	// Stale-while-revalidate: if the entry is expired but within the grace window,
	// return the stale value immediately and trigger a background refresh.
	if allowStale && ok && c.staleGrace > 0 && !now.After(entry.expiresAt.Add(c.staleGrace)) {
		c.triggerBackgroundRefresh(ctx, key, group, resource, verb, namespace)
		return entry.decision(DecisionSourceStale), nil
	}

	decision, err := c.reviewOnce(ctx, key, group, resource, verb, namespace)
	if err != nil && allowStale && ok && isTransientPermissionError(err) {
		return entry.decision(DecisionSourceFallback), nil
	}
	return decision, err
}

// triggerBackgroundRefresh fires an async SSAR call (deduplicated via singleflight)
// to refresh an expired cache entry without blocking the caller.
func (c *Checker) triggerBackgroundRefresh(ctx context.Context, key, group, resource, verb, namespace string) {
	// Detach cancellation so stale-while-revalidate can finish after the caller
	// returns, while retaining context values and bounding the background work.
	refreshParentCtx := context.WithoutCancel(ensureContext(ctx))
	go func() {
		bgCtx, cancel := context.WithTimeout(refreshParentCtx, config.PermissionCheckTimeout)
		defer cancel()
		_, _ = c.reviewOnce(bgCtx, key, group, resource, verb, namespace)
	}()
}

type pendingReview struct {
	done     chan struct{}
	cancel   context.CancelFunc
	waiters  int
	decision Decision
	err      error
}

// The caller's deadline bounds its own wait, including time in the queue.
// The shared review stays alive until its last reader leaves.
func (c *Checker) reviewOnce(ctx context.Context, key, group, resource, verb, namespace string) (Decision, error) {
	ctx = ensureContext(ctx)
	if err := ctx.Err(); err != nil {
		return Decision{}, err
	}
	c.mu.Lock()
	if entry, ok := c.cache[key]; ok && !c.now().After(entry.expiresAt) {
		c.mu.Unlock()
		return entry.decision(DecisionSourceCache), nil
	}
	pending := c.reviews[key]
	if pending == nil {
		work, cancel := context.WithCancel(context.WithoutCancel(ctx))
		pending = &pendingReview{done: make(chan struct{}), cancel: cancel}
		c.reviews[key] = pending
		go c.runReview(work, key, pending, group, resource, verb, namespace)
	}
	pending.waiters++
	c.mu.Unlock()

	select {
	case <-ctx.Done():
		c.leaveReview(key, pending)
		return Decision{}, ctx.Err()
	case <-pending.done:
		return pending.decision, pending.err
	}
}

func (c *Checker) leaveReview(key string, pending *pendingReview) {
	c.mu.Lock()
	pending.waiters--
	abandoned := pending.waiters == 0 && c.reviews[key] == pending
	if abandoned {
		delete(c.reviews, key)
	}
	c.mu.Unlock()
	if abandoned {
		pending.cancel()
	}
}

func (c *Checker) runReview(ctx context.Context, key string, pending *pendingReview, group, resource, verb, namespace string) {
	defer pending.cancel()
	allowed, err := c.reviewWithSlot(ctx, group, resource, verb, namespace)
	c.mu.Lock()
	defer c.mu.Unlock()
	// A retired request can finish after this key has a new owner.
	if c.reviews[key] != pending {
		return
	}
	delete(c.reviews, key)
	pending.err = err
	if err == nil {
		now := c.now()
		entry := cacheEntry{allowed: allowed, cachedAt: now, expiresAt: now.Add(c.ttl)}
		c.cache[key] = entry
		pending.decision = entry.decision(DecisionSourceFresh)
	}
	close(pending.done)
}

func (c *Checker) reviewWithSlot(ctx context.Context, group, resource, verb, namespace string) (bool, error) {
	if err := c.reviewSlots.Acquire(ctx, 1); err != nil {
		return false, err
	}
	defer c.reviewSlots.Release(1)
	call, cancel := context.WithTimeout(ctx, config.PermissionCheckTimeout)
	defer cancel()
	return c.review(call, strings.TrimSpace(group), strings.TrimSpace(resource), strings.TrimSpace(verb), strings.TrimSpace(namespace))
}

func (c *Checker) cacheKey(group, resource, verb, namespace string) (string, error) {
	resource = strings.TrimSpace(resource)
	verb = strings.TrimSpace(verb)
	group = strings.TrimSpace(group)
	namespace = strings.TrimSpace(namespace)
	if resource == "" || verb == "" {
		return "", fmt.Errorf("permission key requires resource and verb")
	}
	key := fmt.Sprintf("%s/%s/%s", group, resource, verb)
	if namespace != "" {
		// Cluster-wide checks keep the pre-scope key shape.
		key = fmt.Sprintf("%s|ns=%s", key, namespace)
	}
	if c.clusterID == "" {
		return key, nil
	}
	return fmt.Sprintf("%s|%s", c.clusterID, key), nil
}

func (c *Checker) getEntry(key string) (cacheEntry, bool) {
	c.mu.RLock()
	entry, ok := c.cache[key]
	c.mu.RUnlock()
	return entry, ok
}

func ensureContext(ctx context.Context) context.Context {
	if ctx != nil {
		return ctx
	}
	return context.Background()
}

func isTransientPermissionError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return true
	}
	return k8sretry.IsRetryable(err)
}
