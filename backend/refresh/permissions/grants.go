package permissions

import (
	"context"
	"fmt"
	"sync"

	"golang.org/x/sync/errgroup"

	"github.com/luxury-yacht/app/backend/internal/errorstatus"
)

// Grants answers a refresh generation's list and watch checks through a
// Checker and records each decision at the scope that produced it, so
// permission revalidation can tell when the generation's access changed.
type Grants struct {
	checker *Checker

	mu        sync.RWMutex
	decisions map[Grant]GrantDecision
}

// NewGrants returns grant tracking over checker, which must not be nil.
func NewGrants(checker *Checker) *Grants {
	return &Grants{checker: checker, decisions: make(map[Grant]GrantDecision)}
}

// GrantDecision distinguishes a denial from a review that never completed.
type GrantDecision struct {
	Allowed   bool
	Confirmed bool
}

type grantScope uint8

const (
	grantDefaultScope grantScope = iota
	grantExactNamespace
)

// Grant preserves the permission evaluator and scope that originally
// produced a decision so revalidation can repeat the same check.
type Grant struct {
	group     string
	resource  string
	verb      string
	namespace string
	scope     grantScope
}

// Revalidate needs a current answer. An expired result while a background
// review runs would defer a changed grant until the next revalidation tick.
func (g Grant) Revalidate(ctx context.Context, checker *Checker) (Decision, error) {
	confirm := func(namespace string) (Decision, error) {
		return checker.ConfirmInNamespace(ctx, g.group, g.resource, g.verb, namespace)
	}
	if g.scope == grantExactNamespace {
		return confirm(g.namespace)
	}
	return checkAnyNamespace(checker.scopeFor(g.group, g.resource), confirm)
}

// Identity returns the resource and verb used by the grant for diagnostics.
func (g Grant) Identity() (group, resource, verb string) {
	return g.group, g.resource, g.verb
}

// Request is one permission check to prime.
type Request struct {
	Group    string
	Resource string
	Verb     string
}

// CanListResource reports whether the current identity can list the supplied resource.
func (g *Grants) CanListResource(ctx context.Context, group, resource string) (bool, error) {
	return g.checkResourceVerb(ctx, group, resource, "list")
}

// CheckListWatchResource checks both verbs on the same reflector. Track
// each exact decision so revalidation can detect a changed partition.
func (g *Grants) CheckListWatchResource(ctx context.Context, group, resource string) (bool, error) {
	if g == nil || g.checker == nil {
		return false, fmt.Errorf("permission checker not configured")
	}
	decision, err := checkAnyNamespace(g.checker.scopeFor(group, resource), func(namespace string) (Decision, error) {
		return g.checkListWatchInNamespace(ctx, group, resource, namespace)
	})
	return decision.Allowed, err
}

// CanListWatchWithContext reports whether the current identity can both list and watch the resource.
// Returns false if either permission is denied or if checking fails.
func (g *Grants) CanListWatchWithContext(ctx context.Context, group, resource string) bool {
	allowed, err := g.CheckListWatchResource(ctx, group, resource)
	return err == nil && allowed
}

// CanListWatchInNamespace reports whether the current identity can both list
// and watch the resource in the exact namespace.
func (g *Grants) CanListWatchInNamespace(ctx context.Context, group, resource, namespace string) bool {
	decision, err := g.checkListWatchInNamespace(ctx, group, resource, namespace)
	return err == nil && decision.Allowed
}

func (g *Grants) checkListWatchInNamespace(ctx context.Context, group, resource, namespace string) (Decision, error) {
	return checkRead(PartitionListWatch, func(verb string) (Decision, error) {
		allowed, err := g.CheckResourceVerbInNamespace(ctx, group, resource, verb, namespace)
		return Decision{Allowed: allowed}, err
	})
}

// ReviewConcurrency limits simultaneous resource checks during warmup and runtime.
const ReviewConcurrency = 16

// Prime runs the requested checks concurrently, so later checks are served
// from the checker's cache. Independent grants are kept even if another review
// fails; caller cancellation stops the whole preflight.
func (g *Grants) Prime(ctx context.Context, requests []Request) error {
	if len(requests) == 0 {
		return nil
	}
	if g == nil || g.checker == nil {
		return fmt.Errorf("permission checker not configured")
	}
	unique := make(map[Request]struct{}, len(requests))
	for _, req := range requests {
		unique[req] = struct{}{}
	}
	group := new(errgroup.Group)
	group.SetLimit(ReviewConcurrency)
	for req := range unique {
		group.Go(func() error {
			if err := ctx.Err(); err != nil {
				return err
			}
			// A failed preflight has not skipped a source. Only a failure
			// during actual admission needs to trigger a rebuild on recovery.
			decision, err := g.checker.Can(ctx, req.Group, req.Resource, req.Verb)
			if err != nil {
				return err
			}
			_, err = g.record(Grant{group: req.Group, resource: req.Resource, verb: req.Verb}, decision, nil)
			return err
		})
	}
	return group.Wait()
}

// Snapshot returns recorded decisions at their original evaluation scopes, or
// nil when none were recorded.
func (g *Grants) Snapshot() map[Grant]GrantDecision {
	if g == nil {
		return nil
	}
	g.mu.RLock()
	defer g.mu.RUnlock()
	if len(g.decisions) == 0 {
		return nil
	}
	snapshot := make(map[Grant]GrantDecision, len(g.decisions))
	for grant, decision := range g.decisions {
		snapshot[grant] = decision
	}
	return snapshot
}

// Unanswered returns the admissions worth retrying before cached decisions
// expire. Keep only these scopes for the lifetime of the retry timer.
func (g *Grants) Unanswered() map[Grant]GrantDecision {
	g.mu.RLock()
	defer g.mu.RUnlock()
	pending := make(map[Grant]GrantDecision)
	for grant, decision := range g.decisions {
		if !decision.Confirmed {
			pending[grant] = decision
		}
	}
	return pending
}

func (g *Grants) checkResourceVerb(ctx context.Context, group, resource, verb string) (bool, error) {
	if g == nil || g.checker == nil {
		return false, fmt.Errorf("permission checker not configured")
	}
	decision, err := g.checker.Can(ctx, group, resource, verb)
	return g.record(Grant{group: group, resource: resource, verb: verb, scope: grantDefaultScope}, decision, err)
}

// CheckResourceVerbInNamespace tracks an exact partition, including a denial.
func (g *Grants) CheckResourceVerbInNamespace(ctx context.Context, group, resource, verb, namespace string) (bool, error) {
	if g == nil || g.checker == nil {
		return false, fmt.Errorf("permission checker not configured")
	}
	decision, err := g.checker.ConfirmInNamespace(ctx, group, resource, verb, namespace)
	grant := Grant{group: group, resource: resource, verb: verb, namespace: namespace, scope: grantExactNamespace}
	// A cluster-wide reflector and its unscoped preflight share one grant.
	if namespace == "" && len(g.checker.scopeFor(group, resource)) == 0 {
		grant.scope = grantDefaultScope
	}
	return g.record(grant, decision, err)
}

// Keep the generation's original decision. An unresolved admission needs
// a new generation on recovery, even if the next decision is a denial.
func (g *Grants) record(grant Grant, decision Decision, err error) (bool, error) {
	confirmed := errorstatus.ClusterAnswered(err)
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, recorded := g.decisions[grant]; !recorded || !confirmed {
		g.decisions[grant] = GrantDecision{Allowed: err == nil && decision.Allowed, Confirmed: confirmed}
	}
	return decision.Allowed, err
}
