package domainpermissions

import (
	"context"
	"maps"
	"slices"
	"sort"
	"strings"

	"golang.org/x/sync/errgroup"

	"github.com/luxury-yacht/app/backend/internal/config"
	"github.com/luxury-yacht/app/backend/internal/errorstatus"
	"github.com/luxury-yacht/app/backend/refresh/permissions"
)

type allowedResourcesContextKey struct{}

// AccessDecision is the result of evaluating runtime access for a refresh domain.
type AccessDecision struct {
	Allowed          bool
	DeniedReason     string
	AllowedResources AllowedResources
}

// AllowedResources reports which resources passed registration-time access checks.
type AllowedResources map[string]bool

// Allows reports whether a resource was allowed, using the same canonical key
// format as Policy requirements.
func (a AllowedResources) Allows(group, resource string) bool {
	return a[permissions.ResourceKey(group, resource)]
}

// AllowsInNamespace narrows a resource decision to its partition. The @
// marker distinguishes a scoped source from a cluster-wide one, so an
// absent namespace (including a failed check) never inherits another grant.
// All keys participate in the snapshot cache and singleflight fingerprint.
func (a AllowedResources) AllowsInNamespace(group, resource, namespace string) bool {
	key := permissions.ResourceKey(group, resource)
	return a[key] && (!a[key+"@"] || namespace != "" && a[key+"@"+namespace])
}

// AllowsWatchInNamespace is the additional grant for a domain with an
// optional reflector. Its independent keys also partition cached results.
func (a AllowedResources) AllowsWatchInNamespace(group, resource, namespace string) bool {
	key := permissions.RequirementKey(permissions.WatchRequirement(group, resource))
	if a[key+"@"] {
		key += "@" + namespace
	}
	return a.AllowsInNamespace(group, resource, namespace) && a[key]
}

// ScopedNamespaces includes failed reviews and denials. A cluster-wide
// source has no namespace partitions.
func (a AllowedResources) ScopedNamespaces(group, resource string) []string {
	prefix := permissions.ResourceKey(group, resource) + "@"
	if !a[prefix] {
		return nil
	}
	var names []string
	for key := range a {
		if name, ok := strings.CutPrefix(key, prefix); ok && name != "" {
			names = append(names, strings.TrimSuffix(name, "?"))
		}
	}
	return names
}

// UnconfirmedInNamespace distinguishes a failed review from a denial at
// the same scope as the grant. Missing and out-of-scope partitions stay denied.
func (a AllowedResources) UnconfirmedInNamespace(group, resource, namespace string) bool {
	key := permissions.ResourceKey(group, resource)
	if a[key+"@"] {
		key += "@" + namespace
	}
	return a[key+"?"]
}

// HasUnconfirmed reports whether a partial result needs another review even
// when its readable sources never change.
func (a AllowedResources) HasUnconfirmed() bool {
	for key, pending := range a {
		if pending && strings.HasSuffix(key, "?") {
			return true
		}
	}
	return false
}

// WithAllowedResources stores the per-resource runtime permission decision for
// one domain on the request context so snapshot builders can omit revoked
// resource families without re-running their own SSAR checks.
func WithAllowedResources(ctx context.Context, domain string, allowed AllowedResources) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	domain = strings.TrimSpace(domain)
	if domain == "" || len(allowed) == 0 {
		return ctx
	}
	existing, _ := ctx.Value(allowedResourcesContextKey{}).(map[string]AllowedResources)
	next := make(map[string]AllowedResources, len(existing)+1)
	for key, resources := range existing {
		next[key] = copyAllowedResources(resources)
	}
	next[domain] = copyAllowedResources(allowed)
	return context.WithValue(ctx, allowedResourcesContextKey{}, next)
}

// AllowedResourcesFromContext returns the runtime permission map for a domain
// when the snapshot service has evaluated one for this request.
func AllowedResourcesFromContext(ctx context.Context, domain string) (AllowedResources, bool) {
	if ctx == nil {
		return nil, false
	}
	byDomain, _ := ctx.Value(allowedResourcesContextKey{}).(map[string]AllowedResources)
	allowed, ok := byDomain[strings.TrimSpace(domain)]
	if !ok {
		return nil, false
	}
	return copyAllowedResources(allowed), true
}

// AllowedResourcesFingerprint returns a deterministic cache-key suffix for a
// per-resource runtime permission map.
func AllowedResourcesFingerprint(allowed AllowedResources) string {
	if len(allowed) == 0 {
		return ""
	}
	keys := make([]string, 0, len(allowed))
	for key := range allowed {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		value := "0"
		if allowed[key] {
			value = "1"
		}
		parts = append(parts, key+"="+value)
	}
	return strings.Join(parts, ",")
}

func copyAllowedResources(src AllowedResources) AllowedResources {
	if len(src) == 0 {
		return nil
	}
	out := make(AllowedResources, len(src))
	for key, allowed := range src {
		out[key] = allowed
	}
	return out
}

// RegistrationAccessPlan is the registration-time view of a domain policy.
type RegistrationAccessPlan struct {
	Domain       string
	Mode         Mode
	DeniedReason string
	Requirements []permissions.ResourceRequirement
}

// AllowAny reports whether the plan allows partial registration when any
// requirement is permitted.
func (p RegistrationAccessPlan) AllowAny() bool {
	return p.Mode == ModeAny
}

// RuntimeAccess evaluates refresh-domain runtime permission policies.
type RuntimeAccess struct {
	policies map[string]Policy
}

// NewRuntimeAccess returns the default runtime access adapter.
func NewRuntimeAccess() RuntimeAccess {
	return RuntimeAccess{policies: RuntimePoliciesByDomain()}
}

// IsEmpty reports whether the adapter has no runtime policies configured.
func (a RuntimeAccess) IsEmpty() bool {
	return len(a.policies) == 0
}

// Policies returns the runtime permission policies keyed by domain.
func (a RuntimeAccess) Policies() map[string]Policy {
	result := make(map[string]Policy, len(a.policies))
	for domain, policy := range a.policies {
		result[domain] = copyPolicy(policy)
	}
	return result
}

// DeniedReason returns the runtime denial reason for a domain.
func (a RuntimeAccess) DeniedReason(domainName string) (string, bool) {
	policy, ok := a.policies[domainName]
	if !ok || len(policy.Runtime) == 0 {
		return "", false
	}
	return deniedReason(policy), true
}

// RegistrationPlan returns the registration-time access policy for a domain.
func (a RuntimeAccess) RegistrationPlan(domainName string) (RegistrationAccessPlan, bool) {
	policy, ok := a.policies[domainName]
	if !ok || len(policy.Runtime) == 0 {
		return RegistrationAccessPlan{}, false
	}
	return RegistrationAccessPlan{
		Domain:       policy.Domain,
		Mode:         policy.Mode,
		DeniedReason: deniedReason(policy),
		Requirements: append([]permissions.ResourceRequirement(nil), policy.Runtime...),
	}, true
}

// Check evaluates whether the current identity has runtime access to a domain.
func (a RuntimeAccess) Check(ctx context.Context, domainName string, checker *permissions.Checker) (AccessDecision, error) {
	return evaluatePolicy(ctx, a.policies[domainName], checker)
}

// CheckDirectList admits a readable primary source without requiring a
// reflector. Kubernetes authorizes each namespace when the builder lists it.
func (a RuntimeAccess) CheckDirectList(ctx context.Context, domainName string, checker *permissions.Checker) (AccessDecision, error) {
	policy := a.policies[domainName]
	policy.Partitions = permissions.PartitionList
	return evaluatePolicy(ctx, policy, checker)
}

func evaluatePolicy(ctx context.Context, policy Policy, checker *permissions.Checker) (AccessDecision, error) {
	if checker == nil || len(policy.Runtime) == 0 {
		return AccessDecision{Allowed: true}, nil
	}
	allowedResources, allowed, err := runtimePolicyAllows(ctx, checker, policy)
	if err != nil {
		return AccessDecision{}, err
	}
	if allowed {
		return AccessDecision{Allowed: true, AllowedResources: allowedResources}, nil
	}
	return AccessDecision{
		Allowed:          false,
		DeniedReason:     deniedReason(policy),
		AllowedResources: allowedResources,
	}, nil
}

type resourceReview struct {
	grants  AllowedResources
	allowed bool
	err     error
}

// Optional joins get one review budget from the start of admission, shared
// across all their namespaces and verbs. Primary checks keep the caller's
// deadline. An unanswered review cannot cancel a readable sibling.
func reviewSources(ctx context.Context, checker *permissions.Checker, policy Policy) (AllowedResources, []resourceReview) {
	optionalCtx := ctx
	if len(policy.Optional) > 0 {
		var cancel context.CancelFunc
		optionalCtx, cancel = context.WithTimeout(ctx, config.PermissionCheckTimeout)
		defer cancel()
	}
	var group errgroup.Group
	group.SetLimit(permissions.ReviewConcurrency)
	requirements := slices.Concat(policy.Runtime, policy.Optional)
	results := make([]resourceReview, len(requirements))
	for i, req := range requirements {
		reviewCtx := ctx
		if i >= len(policy.Runtime) {
			reviewCtx = optionalCtx
		}
		group.Go(func() error {
			grants := make(AllowedResources)
			allowed, err := grants.check(reviewCtx, checker, req, policy.Partitions)
			grants[permissions.ResourceKey(req.Group, req.Resource)] = allowed
			if policy.OptionalWatch && allowed {
				grants.checkWatch(reviewCtx, checker, req)
			}
			results[i] = resourceReview{grants, allowed, err}
			return nil
		})
	}
	group.Wait()
	// Every decision partitions the cache, but only primary sources gate admission.
	grants := make(AllowedResources, len(results))
	for _, result := range results {
		maps.Copy(grants, result.grants)
	}
	return grants, results[:len(policy.Runtime)]
}

// Keep the LIST permission when WATCH is denied or unavailable. A failed
// WATCH review must never admit a retained row.
func (a AllowedResources) checkWatch(ctx context.Context, checker *permissions.Checker, req permissions.ResourceRequirement) {
	key := permissions.RequirementKey(permissions.WatchRequirement(req.Group, req.Resource))
	parts, _ := checker.ScopedRead(ctx, req.Group, req.Resource, permissions.PartitionWatch)
	if parts != nil {
		a.recordPartitions(key, parts)
		return
	}
	watch, err := checker.ConfirmInNamespace(ctx, req.Group, req.Resource, "watch", "")
	a[key] = err == nil && watch.Allowed
}

func runtimePolicyAllows(ctx context.Context, checker *permissions.Checker, policy Policy) (AllowedResources, bool, error) {
	allowedResources, primary := reviewSources(ctx, checker, policy)
	var reviewErr error
	anyAllowed, allAllowed := false, true
	for _, result := range primary {
		if result.err != nil && (policy.Mode == ModeAll || ctx.Err() != nil) {
			return nil, false, result.err
		}
		if result.err != nil {
			reviewErr = result.err
		}
		anyAllowed = anyAllowed || result.allowed
		allAllowed = allAllowed && result.allowed
	}
	switch policy.Mode {
	case ModeOptional:
		return allowedResources, true, nil
	case ModeAny:
		if anyAllowed {
			return allowedResources, true, nil
		}
		return allowedResources, false, reviewErr
	default:
		return allowedResources, allAllowed, nil
	}
}

func (a AllowedResources) check(ctx context.Context, checker *permissions.Checker, req permissions.ResourceRequirement, partitions permissions.PartitionAccess) (bool, error) {
	var decision permissions.Decision
	var err error
	if partitions != permissions.Unpartitioned {
		parts, reviewErr := checker.ScopedRead(ctx, req.Group, req.Resource, partitions)
		if parts != nil {
			// A confirmed partition can serve its own rows even if a
			// sibling's review failed. Keep the unconfirmed marker for it.
			if a.recordPartitions(permissions.ResourceKey(req.Group, req.Resource), parts) {
				return true, ctx.Err()
			}
			return false, reviewErr
		}
		// A cluster-wide store also needs a current grant before serving cached rows.
		decision, err = checker.ConfirmRead(ctx, req.Group, req.Resource, "", partitions)
	} else {
		decision, err = checker.Can(ctx, req.Group, req.Resource, req.Verb)
	}
	if !errorstatus.ClusterAnswered(err) {
		a[permissions.ResourceKey(req.Group, req.Resource)+"?"] = true
		return false, err
	}
	return decision.Allowed, nil
}

func (a AllowedResources) recordPartitions(key string, parts map[string]permissions.GrantDecision) bool {
	prefix := key + "@"
	a[prefix] = true
	anyAllowed := false
	for namespace, part := range parts {
		if !part.Confirmed {
			a[prefix+namespace+"?"] = true
			continue
		}
		a[prefix+namespace] = part.Allowed
		anyAllowed = anyAllowed || part.Allowed
	}
	return anyAllowed
}

func deniedReason(policy Policy) string {
	if reason := strings.TrimSpace(policy.Reason); reason != "" {
		return reason
	}
	return permissionResourceList(policy.Runtime)
}

func permissionResourceList(reqs []permissions.ResourceRequirement) string {
	if len(reqs) == 0 {
		return ""
	}
	parts := make([]string, 0, len(reqs))
	for _, req := range reqs {
		if req.Resource == "" {
			continue
		}
		parts = append(parts, permissions.ResourceKey(req.Group, req.Resource))
	}
	return strings.Join(parts, ",")
}
