package snapshot

import (
	"slices"

	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/luxury-yacht/app/backend/bestpractices"
	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/doorbell"
)

// An empty partition name covers all namespaces, as in the source stores.
type bestPracticeNamespaces map[string]bool

// Only the join changed. The provider's cached check still describes the
// object, so let the next Details build rejoin it without evicting that read.
func (i *clusterBestPracticesIndex) ringJoinLocked(changed bestPracticeNamespaces, budgetsOnly bool) {
	if len(changed) == 0 {
		return
	}
	i.ringLocked()
	i.ringDetailsLocked(changed.matches(budgetsOnly))
}

func (changed bestPracticeNamespaces) matches(budgetsOnly bool) func(string) bool {
	kinds := make(map[string]bool)
	for _, source := range bestPracticeObjectSources() {
		if budgetsOnly && source.gvr != DeploymentGVR && source.gvr != StatefulSetGVR {
			continue
		}
		gvk := source.gvr.GroupVersion().WithKind(source.kind)
		kinds[objectDetailsGVKKey(gvk)] = true
	}
	return func(scope string) bool {
		id, err := refresh.ParseObjectScope(scope)
		return err == nil && (changed[""] || changed[id.Namespace]) && kinds[objectDetailsGVKKey(id.GVK)]
	}
}

func (i *clusterBestPracticesIndex) ringDetailsLocked(matches func(string) bool) {
	if i.bell != nil {
		i.bell.Ring(doorbell.Change{
			Domain: objectDetailsDomain,
			Source: doorbell.SourceObject,
			Target: doorbell.Matching(matches),
		})
	}
}

// Ignore rules are shared with Attention. Only a change in a Best Practices
// check's effective suppression can change the section in an open panel.
func (i *clusterBestPracticesIndex) ringIgnoreDetailsLocked(previous AttentionIgnoreRules) {
	before, after := newBestPracticeIgnores(previous), newBestPracticeIgnores(i.ignoreRules)
	for _, check := range bestpractices.Checks() {
		_, was := before.types[string(check.ID)]
		_, now := after.types[string(check.ID)]
		if was != now {
			i.ringDetailsLocked(bestPracticeNamespaces{"": true}.matches(false))
			return
		}
	}
	keys := make(map[string]struct{})
	for _, rule := range slices.Concat(previous.ObjectFindings, i.ignoreRules.ObjectFindings) {
		ref, id := rule.Ref, rule.FindingType
		if _, ok := bestpractices.Lookup(bestpractices.CheckID(id)); !ok || ref.ClusterID != i.meta.ClusterID {
			continue
		}
		if before.ignored(ref, id) != after.ignored(ref, id) {
			gvk := schema.GroupVersionKind{Group: ref.Group, Version: ref.Version, Kind: ref.Kind}
			keys[objectDetailsKey(gvk, ref.Namespace, ref.Name)] = struct{}{}
		}
	}
	if len(keys) != 0 {
		i.ringDetailsLocked(objectDetailsScopeMatcher(keys))
	}
}
