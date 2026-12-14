package snapshot

import (
	"context"
	"sort"
	"strings"

	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/domainpermissions"
	"github.com/luxury-yacht/app/backend/refresh/ingest"
)

// Coverage of the ingest stores a serve-time join reads: whether each store
// has synced and may be read, as a whole or per namespace. Best Practices,
// Identities and service account Permissions use it to report gaps.

// storeState is the state of a store a join reads. The states are ordered, so
// the lower of two is the one that can be trusted less.
type storeState int

const (
	// storeUnreadable: the store can't be listed, so nothing it holds is known.
	// It is the zero state, so a store nothing reported on is never trusted.
	storeUnreadable storeState = iota
	// storePending: the store has not synced, so what depends on it is withheld.
	storePending
	// storeKnown: the store has synced.
	storeKnown
)

func registeredState(registered bool) storeState {
	if registered {
		return storeKnown
	}
	return storeUnreadable
}

// storeCoverage is a store's state in each namespace for one read:
// one state for every namespace when a cluster-wide partition feeds the
// store, otherwise each scoped partition's own. A permission-skipped
// partition is unreadable. The zero coverage is unreadable everywhere.
type storeCoverage struct {
	all         storeState
	byNamespace map[string]storeState
}

func coverageOf(parts []ingest.PartitionReadiness) storeCoverage {
	if len(parts) == 0 {
		return storeCoverage{}
	}
	byNamespace := make(map[string]storeState, len(parts))
	for _, part := range parts {
		if part.Namespace == "" {
			return storeCoverage{all: storeStateOf(part.State)}
		}
		byNamespace[part.Namespace] = storeStateOf(part.State)
	}
	return storeCoverage{byNamespace: byNamespace}
}

// storeStateOf maps a partition's readiness: loading or degraded past its
// sync deadline is pending; skipped for permissions is unreadable.
func storeStateOf(readiness refresh.ResourceReadiness) storeState {
	switch readiness {
	case refresh.ResourceReadinessReady:
		return storeKnown
	case refresh.ResourceReadinessPending, refresh.ResourceReadinessDegraded:
		return storePending
	default:
		return storeUnreadable
	}
}

// in is the store's state in namespace; a namespace no partition reads is
// unreadable.
func (c storeCoverage) in(namespace string) storeState {
	if c.byNamespace == nil {
		return c.all
	}
	if state, ok := c.byNamespace[namespace]; ok {
		return state
	}
	return storeUnreadable
}

// namespacesIn lists the namespaces in state, sorted; every is true when
// all of them are, so the notice need not name any.
func (c storeCoverage) namespacesIn(state storeState) (names []string, every bool) {
	if c.byNamespace == nil {
		return nil, c.all == state
	}
	for namespace, current := range c.byNamespace {
		if current == state {
			names = append(names, namespace)
		}
	}
	sort.Strings(names)
	return names, len(names) == len(c.byNamespace)
}

func (c storeCoverage) objectIssues(kind string) []ResourceQueryIssue {
	var notes []string
	if denied, _ := c.namespacesIn(storeUnreadable); len(denied) > 0 {
		notes = append(notes, "unavailable in "+strings.Join(denied, ", "))
	}
	if pending, _ := c.namespacesIn(storePending); len(pending) > 0 {
		notes = append(notes, "still syncing in "+strings.Join(pending, ", "))
	}
	if len(notes) == 0 {
		return nil
	}
	return []ResourceQueryIssue{{Kind: kind, Message: strings.Join(notes, "; ")}}
}

type storeAccess func(schema.GroupVersionResource, string) storeState

// currentStoreAccess is the domain's current access decision for each source. No
// decision (no permission checker) restricts nothing. It may ask the API
// server, so it is never called under a store lock.
func currentStoreAccess(ctx context.Context, domain string, check func(context.Context) (domainpermissions.AccessDecision, error)) storeAccess {
	allowed, ok := domainpermissions.AllowedResourcesFromContext(ctx, domain)
	if !ok && check != nil {
		decision, err := check(ctx)
		if err != nil {
			return func(schema.GroupVersionResource, string) storeState { return storePending }
		}
		allowed, ok = decision.AllowedResources, !decision.Allowed || len(decision.AllowedResources) > 0
	}
	return func(gvr schema.GroupVersionResource, namespace string) storeState {
		if allowed.UnconfirmedInNamespace(gvr.Group, gvr.Resource, namespace) {
			return storePending
		}
		return registeredState(!ok || allowed.AllowsInNamespace(gvr.Group, gvr.Resource, namespace))
	}
}

// restrict applies the current access check separately to each partition of a fresh coverage snapshot.
func (coverage storeCoverage) restrict(gvr schema.GroupVersionResource, access storeAccess) storeCoverage {
	if coverage.byNamespace == nil {
		coverage.all = min(coverage.all, access(gvr, ""))
	}
	for namespace, state := range coverage.byNamespace {
		coverage.byNamespace[namespace] = min(state, access(gvr, namespace))
	}
	return coverage
}
