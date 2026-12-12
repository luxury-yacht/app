package snapshot

import (
	"strings"

	"github.com/luxury-yacht/app/backend/bestpractices"
)

// FindingIgnoreTargets applies one cluster's persisted ignore rules to every
// view that reads them. Attention and Best Practices share one ignore store,
// so the ignore service keeps one target per cluster that reaches both.
type FindingIgnoreTargets struct {
	Attention     *ClusterAttentionIndex
	BestPractices *ClusterBestPracticesIndex
}

func (t *FindingIgnoreTargets) SetIgnoreRules(rules AttentionIgnoreRules) {
	if t == nil {
		return
	}
	t.Attention.SetIgnoreRules(rules)
	t.BestPractices.SetIgnoreRules(rules)
}

// IsIgnorableFindingType reports whether id is a finding type of either view.
// The two vocabularies never overlap, so one persisted rule names one type.
func IsIgnorableFindingType(id string) bool {
	if IsAttentionFindingType(id) {
		return true
	}
	_, ok := bestpractices.Lookup(bestpractices.CheckID(strings.TrimSpace(id)))
	return ok
}
