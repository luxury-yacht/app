package snapshot

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/domain"
	"github.com/luxury-yacht/app/backend/refresh/domainpermissions"
)

type typedTableResourceSource struct {
	Kind       string
	Group      string
	Resource   string
	State      typedTableResourceState
	QueryKinds []string
	Impact     string
}

type typedTableResourceState uint8

const (
	typedTableResourceAvailable typedTableResourceState = iota
	typedTableResourceUnavailable
	// An unanswered review preserves the kind filter, but never admits rows.
	typedTableResourceUnconfirmed
	typedTableResourceSyncing
	typedTableResourceDegraded
	// typedTableResourceNotServed is a kind discovery confirmed the cluster does
	// not serve: it has no rows and no kind option, and no data is missing.
	typedTableResourceNotServed
)

func typedTableSourceState(available bool) typedTableResourceState {
	if available {
		return typedTableResourceAvailable
	}
	return typedTableResourceUnavailable
}

func (state typedTableResourceState) servesRows() bool {
	return state != typedTableResourceUnavailable && state != typedTableResourceNotServed && state != typedTableResourceUnconfirmed
}

func withTypedTableResourceReadiness(ctx context.Context, domainName string, sources []typedTableResourceSource) []typedTableResourceSource {
	grants, checked := domainpermissions.AllowedResourcesFromContext(ctx, domainName)
	result := append([]typedTableResourceSource(nil), sources...)
	for index := range result {
		source := &result[index]
		if source.State == typedTableResourceNotServed {
			continue
		}
		if source.State == typedTableResourceUnavailable || checked && !grants.Allows(source.Group, source.Resource) {
			source.State = source.blockedState(grants)
			continue
		}
		switch resourceReadinessFor(ctx, source.Group, source.Resource) {
		case refresh.ResourceReadinessPending:
			source.State = typedTableResourceSyncing
		case refresh.ResourceReadinessDegraded:
			source.State = typedTableResourceDegraded
		case refresh.ResourceReadinessUnavailable:
			source.State = typedTableResourceUnavailable
		default:
			source.State = typedTableResourceAvailable
		}
	}
	return result
}

func (source typedTableResourceSource) blockedState(grants domainpermissions.AllowedResources) typedTableResourceState {
	if grants.UnconfirmedInNamespace(source.Group, source.Resource, "") {
		return typedTableResourceUnconfirmed
	}
	for _, ns := range grants.ScopedNamespaces(source.Group, source.Resource) {
		if grants.UnconfirmedInNamespace(source.Group, source.Resource, ns) {
			return typedTableResourceUnconfirmed
		}
	}
	return typedTableResourceUnavailable
}

// typedTableQueryResourceIssues reports the sources the current query needs
// that can't be read, or have not loaded, in any namespace it covers. It is
// computed for both the backend-query path and the local-window path: a blocked
// source silently reduces the rows in either mode, so both must surface it
// rather than present a partial table as complete.
func typedTableQueryResourceIssues(ctx context.Context, domainName string, query typedTableQuery, sources []typedTableResourceSource) []ResourceQueryIssue {
	namespaces := typedTableQueryNamespaces(domainName, query)
	var gaps []sourceGap
	for _, source := range withTypedTableResourceReadiness(ctx, domainName, sources) {
		if source.State == typedTableResourceNotServed || !typedTableQueryNeedsSource(query, source) {
			continue
		}
		coverage := typedTableSourceCoverage(ctx, domainName, source)
		gaps = append(gaps, sourceGap{source: source, coverage: coverage.forNamespaces(namespaces)})
	}
	return sourceGapIssues(gaps, countNamespaces)
}

// typedTableQueryNamespaces lists the namespaces the query covers, or none when
// it covers them all.
func typedTableQueryNamespaces(domainName string, query typedTableQuery) []string {
	// The builder has already rejected a malformed scope.
	selector, _ := domain.ParseDomainSelector(domainName, query.BaseScope)
	for _, namespace := range []string{selector.Namespace, selector.Object.Namespace} {
		if namespace != "" {
			return []string{namespace}
		}
	}
	return query.Request.Namespaces
}

func (state typedTableResourceState) coverage() storeCoverage {
	switch state {
	case typedTableResourceUnavailable:
		return storeCoverage{all: storeUnreadable}
	case typedTableResourceSyncing, typedTableResourceDegraded, typedTableResourceUnconfirmed:
		return storeCoverage{all: storePending}
	default:
		return storeCoverage{all: storeKnown}
	}
}

// typedTableSourceCoverage is the source's state in each namespace. A source
// serves rows while some namespaces can't be read, so its own state hides them.
func typedTableSourceCoverage(ctx context.Context, domainName string, source typedTableResourceSource) storeCoverage {
	readiness := namespaceReadinessFor(ctx, source.Group, source.Resource)
	if !source.State.servesRows() && source.State != typedTableResourceUnconfirmed {
		return source.State.coverage()
	}
	coverage := storeCoverage{byNamespace: make(map[string]storeState, len(readiness))}
	for namespace, state := range readiness {
		coverage.byNamespace[namespace] = storeStateOf(state)
	}
	// A cooled hub no longer reports partition readiness. Its retained
	// table still has to report which namespaces this request cannot read.
	if len(readiness) == 0 || source.State == typedTableResourceUnconfirmed {
		grants, _ := domainpermissions.AllowedResourcesFromContext(ctx, domainName)
		for _, namespace := range grants.ScopedNamespaces(source.Group, source.Resource) {
			coverage.byNamespace[namespace] = source.State.coverage().all
		}
		if len(coverage.byNamespace) == 0 {
			return source.State.coverage()
		}
	}
	gvr := schema.GroupVersionResource{Group: source.Group, Resource: source.Resource}
	return coverage.restrict(gvr, currentStoreAccess(ctx, domainName, nil))
}

type rowVisibility func(kind, namespace string) bool

// A read can lose access to one namespace while the same kind remains
// visible in another. Memoize each partition's decision for the table and
// any values it contributes to a different kind's row.
func tableVisibility(ctx context.Context, domainName string, sources []typedTableResourceSource) rowVisibility {
	access := currentStoreAccess(ctx, domainName, nil)
	perKind := make(map[string]func(string) bool, len(sources))
	for _, source := range sources {
		if !source.State.servesRows() {
			continue
		}
		coverage := typedTableSourceCoverage(ctx, domainName, source)
		gvr := schema.GroupVersionResource{Group: source.Group, Resource: source.Resource}
		seen := make(map[string]bool)
		perKind[source.Kind] = func(namespace string) bool {
			if allowed, ok := seen[namespace]; ok {
				return allowed
			}
			allowed := coverage.in(namespace) != storeUnreadable && access(gvr, namespace) == storeKnown
			seen[namespace] = allowed
			return allowed
		}
		// The maintained index stores its kind facet in lower case.
		perKind[normalizeTypedTableKind(source.Kind)] = perKind[source.Kind]
	}
	return func(kind, namespace string) bool {
		canRead := perKind[kind]
		return canRead != nil && canRead(namespace)
	}
}

// sourceGap is what a table lacks from one source it needs.
type sourceGap struct {
	source   typedTableResourceSource
	coverage storeCoverage
}

// describeNamespaces words the affected namespaces in a message, out of total.
type describeNamespaces func(names []string, total int) string

// countNamespaces is for ordinary tables, which say how many namespaces are
// affected and never which.
func countNamespaces(names []string, total int) string {
	return fmt.Sprintf("%d of %d namespaces", len(names), total)
}

// nameNamespaces is for views whose findings depend on which they are.
func nameNamespaces(names []string, _ int) string {
	return strings.Join(names, ", ")
}

func sourceGapIssues(gaps []sourceGap, describe describeNamespaces) []ResourceQueryIssue {
	wholeNamespaces := whollyMissingNamespaces(gaps)
	var issues []ResourceQueryIssue
	for _, gap := range gaps {
		issues = append(issues, gap.issue(wholeNamespaces, describe)...)
	}
	return issues
}

// Only sources that supply rows determine whether entire namespaces are
// missing. A join may have a separate gap in otherwise visible namespaces.
func whollyMissingNamespaces(gaps []sourceGap) []string {
	var missing []string
	for _, gap := range gaps {
		if !gap.source.listsItsKind() {
			continue
		}
		names, every := gap.coverage.namespacesIn(storeUnreadable)
		if every || len(names) == 0 || (missing != nil && !slices.Equal(names, missing)) {
			return nil
		}
		missing = names
	}
	return missing
}

// issue is the source's one issue, or none when nothing is missing.
func (g sourceGap) issue(wholeNamespaces []string, describe describeNamespaces) []ResourceQueryIssue {
	kinds, total := pluralKind(g.source.Kind), len(g.coverage.byNamespace)
	denied, allDenied := g.coverage.namespacesIn(storeUnreadable)
	pending, allPending := g.coverage.namespacesIn(storePending)

	var messages []string
	switch {
	case allDenied:
		messages = append(messages, kinds+" can't be read, so this table is incomplete.")
	case len(denied) > 0:
		messages = append(messages, fmt.Sprintf("You don't have permission to read %s in %s.", kinds, describe(denied, total)))
	}
	switch {
	case allPending:
		messages = append(messages, kinds+" are still loading. This table is incomplete until that finishes.")
	case len(pending) > 0:
		messages = append(messages, fmt.Sprintf("%s are still loading in %s.", kinds, describe(pending, total)))
	}
	if len(messages) == 0 {
		return nil
	}
	if g.source.Impact != "" {
		messages = append(messages, g.source.Impact)
	}

	summary := kinds + " still loading"
	if allDenied || len(denied) > 0 {
		summary = g.deniedSummary(kinds, wholeNamespaces, denied, total)
	}
	return []ResourceQueryIssue{{
		Kind: g.source.Kind, Summary: summary, Message: strings.Join(messages, " "),
		pending: allPending || len(pending) > 0,
	}}
}

func (g sourceGap) deniedSummary(kinds string, wholeNamespaces, denied []string, total int) string {
	if len(wholeNamespaces) > 0 && slices.Equal(wholeNamespaces, denied) {
		return countNamespaces(denied, total) + " not shown"
	}
	summary := kinds + " not shown"
	if !g.source.listsItsKind() {
		// The rows are another kind and only lack what this one adds to them.
		summary = kinds + " can't be read"
	}
	if len(denied) > 0 && len(denied) < total {
		summary += " in " + countNamespaces(denied, total)
	}
	return summary
}

// listsItsKind reports whether the table has rows of the source's own kind,
// rather than only using it to fill in rows of another.
func (source typedTableResourceSource) listsItsKind() bool {
	return len(source.QueryKinds) == 0 || slices.Contains(source.QueryKinds, source.Kind)
}

// pluralKind is the plural of a kind in a sentence.
func pluralKind(kind string) string {
	lower := strings.ToLower(kind)
	if stem, ok := strings.CutSuffix(kind, "y"); ok && !strings.HasSuffix(lower, "ay") && !strings.HasSuffix(lower, "ey") {
		return stem + "ies"
	}
	for _, suffix := range []string{"s", "x", "ch", "sh"} {
		if strings.HasSuffix(lower, suffix) {
			return kind + "es"
		}
	}
	return kind + "s"
}

func typedTableQueryNeedsSource(query typedTableQuery, source typedTableResourceSource) bool {
	kinds := source.QueryKinds
	if len(kinds) == 0 {
		kinds = []string{source.Kind}
	}
	if len(query.Request.Kinds) == 0 {
		return true
	}
	requested := make(map[string]struct{}, len(query.Request.Kinds))
	for _, kind := range query.Request.Kinds {
		normalized := normalizeTypedTableKind(kind)
		if normalized != "" {
			requested[normalized] = struct{}{}
		}
	}
	for _, kind := range kinds {
		if _, ok := requested[normalizeTypedTableKind(kind)]; ok {
			return true
		}
	}
	return false
}

func normalizeTypedTableKind(kind string) string {
	return strings.ToLower(strings.TrimSpace(kind))
}

// capabilitiesWithAvailableKinds narrows the published kind vocabulary to the
// kinds that can currently produce rows, using the same source list the issues
// channel reports on: a source that is unavailable (the cluster does not serve
// the resource, or this user cannot list it) drops its kind from the Kinds
// dropdown options. Vocabulary kinds without a source entry are unconditional
// for the family and stay. The static capability helpers keep publishing the
// FULL family vocabulary (pinned by conformance); this narrowing applies where
// result envelopes are built, with the builder's live source state in hand.
func capabilitiesWithAvailableKinds(capabilities ResourceQueryCapabilities, sources []typedTableResourceSource) ResourceQueryCapabilities {
	if len(capabilities.KindVocabulary) == 0 || len(sources) == 0 {
		return capabilities
	}
	unavailable := make(map[string]bool, len(sources))
	for _, source := range sources {
		if source.State == typedTableResourceUnavailable || source.State == typedTableResourceNotServed {
			unavailable[normalizeTypedTableKind(source.Kind)] = true
		}
	}
	if len(unavailable) == 0 {
		return capabilities
	}
	kinds := make([]string, 0, len(capabilities.KindVocabulary))
	for _, kind := range capabilities.KindVocabulary {
		if !unavailable[normalizeTypedTableKind(kind)] {
			kinds = append(kinds, kind)
		}
	}
	capabilities.KindVocabulary = kinds
	return capabilities
}
