package snapshot

import (
	"context"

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
	// readable is false when the identity can't list the kind or the cluster
	// has no store for it.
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

// putLocked stores or removes one object's selector, reporting whether the
// pods it selects changed.
func (s *bestPracticeSelectors) putLocked(key string, next *bestPracticeSelector) bool {
	previous, existed := s.byKey[key]
	if next == nil {
		delete(s.byKey, key)
		return existed
	}
	s.byKey[key] = *next
	return !existed || previous.namespace != next.namespace || previous.selector.String() != next.selector.String()
}

func (i *clusterBestPracticesIndex) putSelector(selectors *bestPracticeSelectors, bundle ingest.Bundle, deleting bool) {
	key, selector := i.selectorFromBundle(bundle)
	if key == "" {
		return
	}
	if deleting {
		selector = nil
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	if selectors.putLocked(key, selector) {
		i.ringLocked()
	}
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
	changed := false
	for key := range selectors.byKey {
		if _, kept := next[key]; !kept {
			changed = selectors.putLocked(key, nil) || changed
		}
	}
	for key, selector := range next {
		changed = selectors.putLocked(key, selector) || changed
	}
	if changed {
		i.ringLocked()
	}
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
}

func (s bestPracticesSelectorSink) UpsertBundle(bundle ingest.Bundle) {
	s.index.putSelector(s.selectors, bundle, false)
}
func (s bestPracticesSelectorSink) DeleteBundle(bundle ingest.Bundle) {
	s.index.putSelector(s.selectors, bundle, true)
}
func (s bestPracticesSelectorSink) ReplaceBundles(bundles []ingest.Bundle) {
	s.index.replaceSelectors(s.selectors, bundles)
}

// SeedBundles installs the selectors restored from spill: the Practices half
// is retained and spilled with the store.
func (s bestPracticesSelectorSink) SeedBundles(bundles []ingest.Bundle) {
	s.index.replaceSelectors(s.selectors, bundles)
}

func (i *clusterBestPracticesIndex) serviceSink() bestPracticesSelectorSink {
	return bestPracticesSelectorSink{index: i, selectors: &i.services}
}

func (i *clusterBestPracticesIndex) budgetSink() bestPracticesSelectorSink {
	return bestPracticesSelectorSink{index: i, selectors: &i.budgets}
}

// selectorState is a selecting store's state for one read. A store that is
// loading or degraded past its sync deadline is pending; one that can't be
// listed, or whose access was lost, is unreadable.
func (i *clusterBestPracticesIndex) selectorState(ctx context.Context, selectors *bestPracticeSelectors) bestPracticeStoreState {
	if !selectors.readable || i.readiness == nil ||
		!runtimeResourceAllowed(ctx, clusterBestPracticesDomainName, selectors.gvr.Group, selectors.gvr.Resource) {
		return bestPracticeStoreUnreadable
	}
	switch i.readiness(selectors.gvr) {
	case refresh.ResourceReadinessReady:
		return bestPracticeStoreKnown
	case refresh.ResourceReadinessPending, refresh.ResourceReadinessDegraded:
		return bestPracticeStorePending
	default:
		return bestPracticeStoreUnreadable
	}
}

// bestPracticeJoinSet is one selecting kind's selectors for one read.
type bestPracticeJoinSet struct {
	kind, check string
	state       bestPracticeStoreState
	byNamespace map[string][]labels.Selector
}

func (s bestPracticeJoinSet) known() bool { return s.state == bestPracticeStoreKnown }

func (s bestPracticeJoinSet) selects(namespace string, podLabels map[string]string) bool {
	set := labels.Set(podLabels)
	for _, selector := range s.byNamespace[namespace] {
		if selector.Matches(set) {
			return true
		}
	}
	return false
}

// issue says, in the table's notice, why the join check is missing. The
// notice prefixes the kind ("Service: ...").
func (s bestPracticeJoinSet) issue() []ResourceQueryIssue {
	switch s.state {
	case bestPracticeStorePending:
		return []ResourceQueryIssue{{Kind: s.kind, Message: "still syncing; the " + s.check + " check runs once they load"}}
	case bestPracticeStoreUnreadable:
		return []ResourceQueryIssue{{Kind: s.kind, Message: "can't be listed, so the " + s.check + " check is skipped"}}
	default:
		return nil
	}
}

// bestPracticeJoin is the Services and budgets one read joins objects with.
// The view and Details both join through it, so they agree.
type bestPracticeJoin struct {
	services, budgets bestPracticeJoinSet
}

func (i *clusterBestPracticesIndex) joinFor(ctx context.Context, view bestPracticesView) bestPracticeJoin {
	return bestPracticeJoin{
		services: bestPracticeJoinSet{kind: i.services.kind, check: i.services.check,
			state: i.selectorState(ctx, &i.services), byNamespace: view.services},
		budgets: bestPracticeJoinSet{kind: i.budgets.kind, check: i.budgets.check,
			state: i.selectorState(ctx, &i.budgets), byNamespace: view.budgets},
	}
}

// failures is the object's failures with the join checks decided.
func (j bestPracticeJoin) failures(namespace string, result bestpractices.Result) []bestpractices.Failure {
	answers := bestpractices.JoinAnswers{ServicesKnown: j.services.known(), BudgetsKnown: j.budgets.known()}
	if answers.ServicesKnown && result.Join.NeedsServiceJoin() {
		answers.SelectedByService = j.services.selects(namespace, result.Join.PodLabels)
	}
	if answers.BudgetsKnown && result.Join.NeedsBudgetJoin() {
		answers.CoveredByBudget = j.budgets.selects(namespace, result.Join.PodLabels)
	}
	return result.Joined(answers)
}

func (j bestPracticeJoin) issues() []ResourceQueryIssue {
	return append(j.services.issue(), j.budgets.issue()...)
}
