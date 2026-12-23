package system

import (
	"cmp"
	"context"
	"errors"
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

type listWatchCheckResult struct {
	check        listWatchCheck
	listAllowed  bool
	watchAllowed bool
	listErr      error
	watchErr     error
}

func (r listWatchCheckResult) err() error {
	return errors.Join(r.listErr, r.watchErr)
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

func (g *permissionGate) runListWatchChecks(ctx context.Context, checks []listWatchCheck) []listWatchCheckResult {
	results := make([]listWatchCheckResult, 0, len(checks))
	for _, check := range checks {
		listAllowed, listErr := g.grants.CanListResource(ctx, check.group, check.resource)
		watchAllowed, watchErr := g.grants.CanWatchResource(ctx, check.group, check.resource)
		results = append(results, listWatchCheckResult{
			check:        check,
			listAllowed:  listAllowed,
			watchAllowed: watchAllowed,
			listErr:      listErr,
			watchErr:     watchErr,
		})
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

func (g *permissionGate) listWatchErrors(results []listWatchCheckResult) []error {
	errs := make([]error, 0, len(results))
	for _, result := range results {
		if err := result.err(); err != nil {
			errs = append(errs, err)
		}
	}
	return errs
}

func listWatchResultFor(results []listWatchCheckResult, check listCheck) listWatchCheckResult {
	for _, result := range results {
		if result.check.group == check.group && result.check.resource == check.resource {
			return result
		}
	}
	return listWatchCheckResult{}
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

func (g *permissionGate) allListWatchAllowed(results []listWatchCheckResult) (bool, bool) {
	listOK := true
	watchOK := true
	for _, result := range results {
		if !result.listAllowed {
			listOK = false
		}
		if !result.watchAllowed {
			watchOK = false
		}
	}
	return listOK, watchOK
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

func listWatchOutcomes(results []listWatchCheckResult) []checkOutcome {
	outcomes := make([]checkOutcome, 0, len(results))
	for _, result := range results {
		outcomes = append(outcomes, result.outcome())
	}
	return outcomes
}

// outcome combines the two checks of a resource that needs both.
func (r listWatchCheckResult) outcome() checkOutcome {
	return checkOutcome{
		allowed: r.listAllowed && r.watchAllowed,
		err: unansweredCheck(false, []checkOutcome{
			{allowed: r.listAllowed, err: r.listErr},
			{allowed: r.watchAllowed, err: r.watchErr},
		}),
	}
}

// fallbackOutcomes is each list fallback as its domain can use it. A resource
// whose list and watch check failed is not known to need the fallback.
func fallbackOutcomes(results []listWatchCheckResult, fallbackResults []listCheckResult) []checkOutcome {
	outcomes := make([]checkOutcome, 0, len(fallbackResults))
	for _, fallback := range fallbackResults {
		listWatch := listWatchResultFor(results, fallback.check)
		outcomes = append(outcomes, checkOutcome{
			allowed: fallback.allowed && fallback.err == nil && listWatch.err() == nil,
			err:     cmp.Or(fallback.err, listWatch.outcome().err),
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
	errs := g.listWatchErrors(results)
	g.appendIssue(cfg.name, cfg.issueResource, errs...)

	listOK, watchOK := g.allListWatchAllowed(results)
	if len(errs) == 0 && listOK && watchOK {
		return cfg.registerListWatch()
	}

	unanswered := unansweredCheck(false, listWatchOutcomes(results))
	if cfg.registerFallback != nil && len(cfg.fallbackChecks) > 0 {
		outcomes := fallbackOutcomes(results, g.runListChecks(ctx, cfg.fallbackChecks))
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
