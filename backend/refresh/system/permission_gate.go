package system

import (
	"cmp"
	"context"
	"slices"

	"k8s.io/klog/v2"

	"github.com/luxury-yacht/app/backend/internal/errorstatus"
	"github.com/luxury-yacht/app/backend/refresh/domain"
	"github.com/luxury-yacht/app/backend/refresh/domainpermissions"
	"github.com/luxury-yacht/app/backend/refresh/permissions"
	"github.com/luxury-yacht/app/backend/refresh/snapshot"
)

// permissionGate wraps permission checks used to register refresh domains.
type permissionGate struct {
	registry    *domain.Registry
	grants      *permissions.Grants
	appendIssue func(domain, resource string, errs ...error)
	logSkip     func(domain, group, resource string)
}

// listCheck models a list-only permission check for a single resource.
type listCheck struct {
	group    string
	resource string
}

// listWatchCheck models a list+watch permission check for a single resource.
type listWatchCheck struct {
	group    string
	resource string
}

// listDomainConfig describes a list-only gated domain registration.
type listDomainConfig struct {
	name           string
	issueResource  string
	logGroup       string
	logResource    string
	checks         []listCheck
	allowAny       bool                                                   // When true, register if any check passes (not all).
	alwaysRegister bool                                                   // Optional sources may all be denied while another RBAC-aware source still serves the domain.
	register       func(allowed domainpermissions.AllowedResources) error // Callback receives per-resource allow map.
	deniedReason   string
}

// listWatchDomainConfig describes a list/watch gated domain registration with an optional list fallback.
type listWatchDomainConfig struct {
	name              string
	issueResource     string
	logGroup          string
	logResource       string
	checks            []listWatchCheck
	registerListWatch func() error
	fallbackChecks    []listCheck
	// fallbackAllowAny lets the list fallback register when ANY fallback check
	// passes (each resource qualifies on its own), instead of requiring all of
	// them. Used by ModeAny domains whose builder degrades per resource.
	fallbackAllowAny bool
	registerFallback func() error
	fallbackLog      string
	deniedReason     string
}

// newPermissionGate builds a permission gate wired to the refresh registry.
func newPermissionGate(
	registry *domain.Registry,
	grants *permissions.Grants,
	appendIssue func(domain, resource string, errs ...error),
	logSkip func(domain, group, resource string),
) *permissionGate {
	return &permissionGate{
		registry:    registry,
		grants:      grants,
		appendIssue: appendIssue,
		logSkip:     logSkip,
	}
}

type listCheckResult struct {
	check   listCheck
	allowed bool
	err     error
}

func (g *permissionGate) runListChecks(ctx context.Context, checks []listCheck) []listCheckResult {
	results := make([]listCheckResult, 0, len(checks))
	for _, check := range checks {
		allowed, err := g.grants.CanListResource(ctx, check.group, check.resource)
		results = append(results, listCheckResult{
			check:   check,
			allowed: allowed,
			err:     err,
		})
	}
	return results
}

func (g *permissionGate) runListWatchChecks(ctx context.Context, checks []listWatchCheck) []listCheckResult {
	results := make([]listCheckResult, 0, len(checks))
	for _, check := range checks {
		allowed, err := g.grants.CheckListWatchResource(ctx, check.group, check.resource)
		results = append(results, listCheckResult{check: listCheck(check), allowed: allowed, err: err})
	}
	return results
}

func (g *permissionGate) listErrors(results []listCheckResult) []error {
	errs := make([]error, 0, len(results))
	for _, result := range results {
		if result.err != nil {
			errs = append(errs, result.err)
		}
	}
	return errs
}

func (g *permissionGate) listErrFor(results []listCheckResult, group, resource string) error {
	for _, result := range results {
		if result.check.group == group && result.check.resource == resource {
			return result.err
		}
	}
	return nil
}

func (g *permissionGate) allListAllowed(results []listCheckResult) bool {
	for _, result := range results {
		if !result.allowed {
			return false
		}
	}
	return true
}

func (g *permissionGate) anyListAllowed(results []listCheckResult) bool {
	for _, result := range results {
		if result.allowed {
			return true
		}
	}
	return false
}

func (g *permissionGate) listAllowedByKey(results []listCheckResult) domainpermissions.AllowedResources {
	allowed := make(domainpermissions.AllowedResources, len(results))
	for _, result := range results {
		key := permissions.ResourceKey(result.check.group, result.check.resource)
		allowed[key] = result.allowed
	}
	return allowed
}

// registerListDomain enforces list-only permissions before registering a domain.
func (g *permissionGate) registerListDomain(ctx context.Context, cfg listDomainConfig) error {
	results := g.runListChecks(ctx, cfg.checks)
	errs := g.listErrors(results)
	g.appendIssue(cfg.name, cfg.issueResource, errs...)

	allowed := g.allListAllowed(results)
	if cfg.allowAny {
		allowed = g.anyListAllowed(results)
	}
	if cfg.alwaysRegister {
		return cfg.register(g.listAllowedByKey(results))
	}

	if allowed && (cfg.allowAny || len(errs) == 0) {
		return cfg.register(g.listAllowedByKey(results))
	}

	g.logSkip(cfg.name, cfg.logGroup, cfg.logResource)
	return g.registerRefused(cfg.name, cfg.deniedReason, unansweredCheck(cfg.allowAny, listOutcomes(results)))
}

// checkOutcome is one permission check as its domain needs it.
type checkOutcome struct {
	allowed bool
	err     error
}

func listOutcomes(results []listCheckResult) []checkOutcome {
	outcomes := make([]checkOutcome, 0, len(results))
	for _, result := range results {
		outcomes = append(outcomes, checkOutcome{allowed: result.allowed, err: result.err})
	}
	return outcomes
}

// fallbackOutcomes is each list fallback as its domain can use it. A resource
// whose list and watch check failed is not known to need the fallback.
func (g *permissionGate) fallbackOutcomes(results, fallbackResults []listCheckResult) []checkOutcome {
	outcomes := make([]checkOutcome, 0, len(fallbackResults))
	for _, fallback := range fallbackResults {
		err := cmp.Or(fallback.err, g.listErrFor(results, fallback.check.group, fallback.check.resource))
		outcomes = append(outcomes, checkOutcome{
			allowed: fallback.allowed && err == nil,
			err:     err,
		})
	}
	return outcomes
}

// registerRefused registers the placeholder of a domain that failed its checks.
// unanswered is the check whose answer could still admit it, if there is one.
func (g *permissionGate) registerRefused(name, deniedReason string, unanswered error) error {
	if unanswered != nil {
		return snapshot.RegisterUnansweredDomain(g.registry, name, unanswered)
	}
	return snapshot.RegisterPermissionDeniedDomain(g.registry, name, deniedReason)
}

// unansweredCheck returns the failure of a check whose answer could still admit
// the domain. Only the answer "no" is a denial: a cluster that did not respond
// said nothing about the user's access. A cluster that rejects the check itself
// has answered, so waiting for more would never end. One denial settles a domain
// that needs every check.
func unansweredCheck(anyAdmits bool, outcomes []checkOutcome) error {
	var unanswered error
	for _, outcome := range outcomes {
		switch {
		case outcome.allowed:
		case !errorstatus.ClusterAnswered(outcome.err):
			unanswered = cmp.Or(unanswered, outcome.err)
		case !anyAdmits:
			return nil
		}
	}
	return unanswered
}

// registerListWatchDomain enforces list+watch permissions before registering a domain.
func (g *permissionGate) registerListWatchDomain(ctx context.Context, cfg listWatchDomainConfig) error {
	results := g.runListWatchChecks(ctx, cfg.checks)
	errs := g.listErrors(results)
	g.appendIssue(cfg.name, cfg.issueResource, errs...)

	if len(errs) == 0 && g.allListAllowed(results) {
		return cfg.registerListWatch()
	}

	unanswered := unansweredCheck(false, listOutcomes(results))
	if cfg.registerFallback != nil && len(cfg.fallbackChecks) > 0 {
		outcomes := g.fallbackOutcomes(results, g.runListChecks(ctx, cfg.fallbackChecks))
		unanswered = cmp.Or(unanswered, unansweredCheck(cfg.fallbackAllowAny, outcomes))
		if fallbackEligible(cfg.fallbackAllowAny, outcomes) {
			if cfg.fallbackLog != "" {
				klog.V(2).Info(cfg.fallbackLog)
			}
			return cfg.registerFallback()
		}
	}

	g.logSkip(cfg.name, cfg.logGroup, cfg.logResource)
	return g.registerRefused(cfg.name, cfg.deniedReason, unanswered)
}

// fallbackEligible decides whether a domain's list fallback may register. By
// default every resource must be usable. With anyAdmits (ModeAny domains whose
// builder degrades per resource) one usable resource is enough, whatever the
// others' denials or errors.
func fallbackEligible(anyAdmits bool, outcomes []checkOutcome) bool {
	if anyAdmits {
		return slices.ContainsFunc(outcomes, func(outcome checkOutcome) bool { return outcome.allowed })
	}
	return !slices.ContainsFunc(outcomes, func(outcome checkOutcome) bool { return !outcome.allowed })
}
