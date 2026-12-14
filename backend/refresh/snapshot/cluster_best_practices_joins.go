package snapshot

import (
	"fmt"
	"sort"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/luxury-yacht/app/backend/bestpractices"
	"github.com/luxury-yacht/app/backend/objectcatalog"
	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/ingest"
)

// bestPracticeSelectors is one selecting kind's pod selectors by object key:
// Services for the readiness probe check, PodDisruptionBudgets for the
// disruption budget check. Fields other than byKey are fixed at registration.
type bestPracticeSelectors struct {
	gvr  schema.GroupVersionResource
	kind string
	// check names the join check in the table's notice.
	check string
	// readable is false when, at registration, the identity couldn't list the
	// kind or the cluster had no store for it. Each read also applies the
	// current access check (clusterBestPracticesIndex.readable).
	readable bool
	byKey    map[string]bestPracticeSelector
}

type bestPracticeSelector struct {
	namespace string
	selector  labels.Selector
}

func newBestPracticeSelectors(gvr schema.GroupVersionResource, kind, check string) bestPracticeSelectors {
	return bestPracticeSelectors{gvr: gvr, kind: kind, check: check, byKey: make(map[string]bestPracticeSelector)}
}

// selectorFromBundle reads a selecting object's pod selector. key is empty for
// a bundle without this cluster's complete identity; selector is nil for an
// object that selects no pods.
func (i *clusterBestPracticesIndex) selectorFromBundle(bundle ingest.Bundle) (string, *bestPracticeSelector) {
	catalog, ok := bundle.Catalog.(objectcatalog.Summary)
	if !ok || !attentionRefBelongsToCluster(catalog.Ref, i.meta.ClusterID) {
		return "", nil
	}
	key := attentionRefKey(catalog.Ref)
	podSelector, ok := bundle.Practices.(bestpractices.PodSelector)
	if !ok {
		return key, nil
	}
	parsed, err := metav1.LabelSelectorAsSelector(&podSelector.Selector)
	if err != nil {
		// The API server rejects invalid selectors; one that slips through
		// selects nothing.
		return key, nil
	}
	return key, &bestPracticeSelector{namespace: catalog.Ref.Namespace, selector: parsed}
}

// putLocked collects the namespaces affected by a selector change, including
// the old namespace when an object stops selecting pods.
func (s *bestPracticeSelectors) putLocked(key string, next *bestPracticeSelector, changed bestPracticeNamespaces) {
	previous, existed := s.byKey[key]
	if existed && next != nil && previous.namespace == next.namespace && previous.selector.String() == next.selector.String() {
		return
	}
	if existed {
		changed[previous.namespace] = true
		delete(s.byKey, key)
	}
	if next != nil {
		changed[next.namespace] = true
		s.byKey[key] = *next
	}
}

func (s *bestPracticesSelectorSink) putSelector(bundle ingest.Bundle, deleting bool) {
	key, selector := s.index.selectorFromBundle(bundle)
	if key == "" {
		return
	}
	if deleting {
		selector = nil
	}
	if s.pending != nil {
		s.pending[key] = selector
		return
	}
	s.index.mu.Lock()
	defer s.index.mu.Unlock()
	changed := bestPracticeNamespaces{}
	s.selectors.putLocked(key, selector, changed)
	s.index.ringJoinLocked(changed, s.selectors == &s.index.budgets)
}

// replaceSelectors installs the store's full set of selectors.
func (i *clusterBestPracticesIndex) replaceSelectors(selectors *bestPracticeSelectors, bundles []ingest.Bundle) {
	next := make(map[string]*bestPracticeSelector, len(bundles))
	for _, bundle := range bundles {
		if key, selector := i.selectorFromBundle(bundle); selector != nil {
			next[key] = selector
		}
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	changed := bestPracticeNamespaces{}
	for key := range selectors.byKey {
		if _, kept := next[key]; !kept {
			selectors.putLocked(key, nil, changed)
		}
	}
	for key, selector := range next {
		selectors.putLocked(key, selector, changed)
	}
	i.ringJoinLocked(changed, selectors == &i.budgets)
}

// byNamespaceLocked groups the selectors by namespace; a non-empty namespace
// keeps only that namespace's.
func (s *bestPracticeSelectors) byNamespaceLocked(namespace string) map[string][]labels.Selector {
	grouped := make(map[string][]labels.Selector)
	for _, selector := range s.byKey {
		if namespace == "" || selector.namespace == namespace {
			grouped[selector.namespace] = append(grouped[selector.namespace], selector.selector)
		}
	}
	return grouped
}

type bestPracticesSelectorSink struct {
	index     *clusterBestPracticesIndex
	selectors *bestPracticeSelectors
	// The source store serializes sink calls. Readers use the published
	// selectors until the scoped LIST has delivered all deletes and upserts.
	pending map[string]*bestPracticeSelector
}

func (s *bestPracticesSelectorSink) UpsertBundle(bundle ingest.Bundle) {
	s.putSelector(bundle, false)
}
func (s *bestPracticesSelectorSink) DeleteBundle(bundle ingest.Bundle) {
	s.putSelector(bundle, true)
}
func (s *bestPracticesSelectorSink) ReplaceBundles(bundles []ingest.Bundle) {
	s.index.replaceSelectors(s.selectors, bundles)
}
func (s *bestPracticesSelectorSink) BeginRelist(namespace string) {
	if namespace != "" {
		s.pending = make(map[string]*bestPracticeSelector)
	}
}

// EndRelist rings a partition's first sync, which an empty store marks with
// no row change.
func (s *bestPracticesSelectorSink) EndRelist(namespace string) {
	s.index.mu.Lock()
	defer s.index.mu.Unlock()
	changed := bestPracticeNamespaces{}
	for key, selector := range s.pending {
		s.selectors.putLocked(key, selector, changed)
	}
	s.pending = nil
	first := s.index.firstRelistLocked(s.selectors.gvr.String(), namespace)
	if first {
		// Store readiness changes the notice for all checked kinds.
		changed[namespace] = true
	}
	s.index.ringJoinLocked(changed, !first && s.selectors == &s.index.budgets)
}

// SeedBundles installs the selectors restored from spill: the Practices half
// is retained and spilled with the store.
func (s *bestPracticesSelectorSink) SeedBundles(bundles []ingest.Bundle) {
	s.index.replaceSelectors(s.selectors, bundles)
}

func (i *clusterBestPracticesIndex) serviceSink() *bestPracticesSelectorSink {
	return &bestPracticesSelectorSink{index: i, selectors: &i.services}
}

func (i *clusterBestPracticesIndex) budgetSink() *bestPracticesSelectorSink {
	return &bestPracticesSelectorSink{index: i, selectors: &i.budgets}
}

// bestPracticeCoverage is a store's state in each namespace for one read:
// one state for every namespace when a cluster-wide partition feeds the
// store, otherwise each scoped partition's own. A permission-skipped
// partition is unreadable. The zero coverage is unreadable everywhere.
type bestPracticeCoverage struct {
	all         bestPracticeStoreState
	byNamespace map[string]bestPracticeStoreState
}

func coverageOf(parts []ingest.PartitionReadiness) bestPracticeCoverage {
	if len(parts) == 0 {
		return bestPracticeCoverage{}
	}
	byNamespace := make(map[string]bestPracticeStoreState, len(parts))
	for _, part := range parts {
		if part.Namespace == "" {
			return bestPracticeCoverage{all: storeStateOf(part.State)}
		}
		byNamespace[part.Namespace] = storeStateOf(part.State)
	}
	return bestPracticeCoverage{byNamespace: byNamespace}
}

// storeStateOf maps a partition's readiness: loading or degraded past its
// sync deadline is pending; skipped for permissions is unreadable.
func storeStateOf(readiness refresh.ResourceReadiness) bestPracticeStoreState {
	switch readiness {
	case refresh.ResourceReadinessReady:
		return bestPracticeStoreKnown
	case refresh.ResourceReadinessPending, refresh.ResourceReadinessDegraded:
		return bestPracticeStorePending
	default:
		return bestPracticeStoreUnreadable
	}
}

// in is the store's state in namespace; a namespace no partition reads is
// unreadable.
func (c bestPracticeCoverage) in(namespace string) bestPracticeStoreState {
	if c.byNamespace == nil {
		return c.all
	}
	if state, ok := c.byNamespace[namespace]; ok {
		return state
	}
	return bestPracticeStoreUnreadable
}

// within narrows the coverage to one namespace, as Details explain only
// what affects their object.
func (c bestPracticeCoverage) within(namespace string) bestPracticeCoverage {
	return bestPracticeCoverage{all: c.in(namespace)}
}

func (c bestPracticeCoverage) forNamespaces(namespaces []string) bestPracticeCoverage {
	if len(namespaces) == 0 || c.byNamespace == nil {
		return c
	}
	selected := make(map[string]bestPracticeStoreState, len(namespaces))
	for _, ns := range namespaces {
		selected[ns] = c.in(ns)
	}
	return bestPracticeCoverage{byNamespace: selected}
}

func (c bestPracticeCoverage) objectIssues(kind string) []ResourceQueryIssue {
	var notes []string
	if denied, _ := c.namespacesIn(bestPracticeStoreUnreadable); len(denied) > 0 {
		notes = append(notes, "unavailable in "+strings.Join(denied, ", "))
	}
	if pending, _ := c.namespacesIn(bestPracticeStorePending); len(pending) > 0 {
		notes = append(notes, "still syncing in "+strings.Join(pending, ", "))
	}
	if len(notes) == 0 {
		return nil
	}
	return []ResourceQueryIssue{{Kind: kind, Message: strings.Join(notes, "; ")}}
}

// namespacesIn lists the namespaces in state, sorted; every is true when
// all of them are, so the notice need not name any.
func (c bestPracticeCoverage) namespacesIn(state bestPracticeStoreState) (names []string, every bool) {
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

// coverage reads a store's partitions. It takes the store's lock, so it is
// never called under the index's.
func (i *clusterBestPracticesIndex) coverage(gvr schema.GroupVersionResource) bestPracticeCoverage {
	if i.partitions == nil {
		return bestPracticeCoverage{}
	}
	return coverageOf(i.partitions(gvr))
}

// Read readiness before copying the selectors. A concurrent initial LIST
// may make this read conservative, but cannot turn an older empty copy into
// proof that no selector matched. Each partition also needs current access.
func (i *clusterBestPracticesIndex) selectorCoverage(selectors *bestPracticeSelectors, access bestPracticeAccess) bestPracticeCoverage {
	if !selectors.readable {
		return bestPracticeCoverage{}
	}
	return i.sourceCoverage(selectors.gvr, access)
}

func (i *clusterBestPracticesIndex) sourceCoverage(gvr schema.GroupVersionResource, access bestPracticeAccess) bestPracticeCoverage {
	coverage := i.coverage(gvr)
	if coverage.byNamespace == nil {
		coverage.all = min(coverage.all, access(gvr, ""))
	}
	for namespace, state := range coverage.byNamespace {
		coverage.byNamespace[namespace] = min(state, access(gvr, namespace))
	}
	return coverage
}

// bestPracticeJoinSet is one selecting kind's selectors for one read.
type bestPracticeJoinSet struct {
	kind, check string
	coverage    bestPracticeCoverage
	byNamespace map[string][]labels.Selector
}

func (s bestPracticeJoinSet) knownIn(namespace string) bool {
	return s.coverage.in(namespace) == bestPracticeStoreKnown
}

func (s bestPracticeJoinSet) selects(namespace string, podLabels map[string]string) bool {
	set := labels.Set(podLabels)
	for _, selector := range s.byNamespace[namespace] {
		if selector.Matches(set) {
			return true
		}
	}
	return false
}

// joinNotes word the notice for a join store that is not known everywhere:
// where (" in a, b"), the check, and " there" when only some namespaces.
var joinNotes = []struct {
	state  bestPracticeStoreState
	format string
}{
	{bestPracticeStoreUnreadable, "can't be listed%s, so the %s check is skipped%s"},
	{bestPracticeStorePending, "still syncing%s; the %s check runs%s once they load"},
}

// issue says, in the table's notice, why the join check is missing and, when
// only some namespaces are affected, which. The notice prefixes the kind
// ("Service: ..."), and Details key notices by kind, so it is one issue.
func (s bestPracticeJoinSet) issue() []ResourceQueryIssue {
	var notes []string
	for _, note := range joinNotes {
		names, every := s.coverage.namespacesIn(note.state)
		switch {
		case every:
			notes = append(notes, fmt.Sprintf(note.format, "", s.check, ""))
		case len(names) > 0:
			notes = append(notes, fmt.Sprintf(note.format, " in "+strings.Join(names, ", "), s.check, " there"))
		}
	}
	if len(notes) == 0 {
		return nil
	}
	return []ResourceQueryIssue{{Kind: s.kind, Message: strings.Join(notes, "; ")}}
}

// bestPracticeJoin is the Services and budgets one read joins objects with.
// The view and Details both join through it, so they agree.
type bestPracticeJoin struct {
	services, budgets bestPracticeJoinSet
}

func (i *clusterBestPracticesIndex) joinFor(view bestPracticesView, readable bestPracticeReadable) bestPracticeJoin {
	return bestPracticeJoin{
		services: bestPracticeJoinSet{kind: i.services.kind, check: i.services.check,
			coverage: readable.services, byNamespace: view.services},
		budgets: bestPracticeJoinSet{kind: i.budgets.kind, check: i.budgets.check,
			coverage: readable.budgets, byNamespace: view.budgets},
	}
}

// within narrows both join sets to one namespace.
func (j bestPracticeJoin) within(namespace string) bestPracticeJoin {
	j.services.coverage = j.services.coverage.within(namespace)
	j.budgets.coverage = j.budgets.coverage.within(namespace)
	return j
}

// failures is the object's failures with the join checks decided, each by
// its store's state in the object's namespace.
func (j bestPracticeJoin) failures(namespace string, result bestpractices.Result) []bestpractices.Failure {
	answers := bestpractices.JoinAnswers{ServicesKnown: j.services.knownIn(namespace), BudgetsKnown: j.budgets.knownIn(namespace)}
	if answers.ServicesKnown && result.Join.NeedsServiceJoin() {
		answers.SelectedByService = j.services.selects(namespace, result.Join.PodLabels)
	}
	if answers.BudgetsKnown && result.Join.NeedsBudgetJoin() {
		answers.CoveredByBudget = j.budgets.selects(namespace, result.Join.PodLabels)
	}
	return result.Joined(answers)
}

func (j bestPracticeJoin) forNamespaces(namespaces []string) bestPracticeJoin {
	j.services.coverage = j.services.coverage.forNamespaces(namespaces)
	j.budgets.coverage = j.budgets.coverage.forNamespaces(namespaces)
	return j
}

func (j bestPracticeJoin) issues() []ResourceQueryIssue {
	return append(j.services.issue(), j.budgets.issue()...)
}
