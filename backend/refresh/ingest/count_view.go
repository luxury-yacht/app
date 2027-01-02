package ingest

import (
	"maps"
	"sync"

	"github.com/luxury-yacht/app/backend/kind/observation"
	"k8s.io/apimachinery/pkg/types"
)

// Counts is a point-in-time snapshot, indexed by namespace and target key.
// A missing target contributes zero. Only the source's readiness establishes
// whether that zero proves absence.
type Counts map[string]map[string]int

type contribution struct {
	target string
	weight int
}

// CountView reduces many sources to each target. A source update can retract
// its old contribution and add a new one without scanning any other row.
// Each view belongs to one source store in one cluster generation.
type CountView struct {
	identify  func(Bundle) types.NamespacedName
	project   func(observation.Value) contribution
	observers []func(namespace, target string)

	// The source store serializes all mutations. Readers only access the
	// published totals and baseline under mu. Never notify under mu.
	sources  map[types.NamespacedName]contribution
	pending  Counts
	mu       sync.RWMutex
	totals   Counts
	baseline map[string]bool
}

// NewCountView pairs a source's declared fact type with its group and weight.
// A missing observation, empty key or zero weight removes its contribution.
func NewCountView[T any](identify func(Bundle) types.NamespacedName, facts observation.Type[T], group func(T) (string, int)) *CountView {
	return &CountView{
		identify: identify, sources: make(map[types.NamespacedName]contribution),
		totals: make(Counts), baseline: make(map[string]bool),
		project: func(value observation.Value) contribution {
			if fact, ok := facts.Read(value); ok {
				target, weight := group(fact)
				if target != "" && weight != 0 {
					return contribution{target, weight}
				}
			}
			return contribution{}
		},
	}
}

// Observe attaches a consumer before restore and startup. A relist changes an
// entire namespace (empty target), including proof of an empty collection.
// Like a sink, the callback may read this view but must never enter a store.
func (v *CountView) Observe(fn func(namespace, target string)) {
	v.observers = append(v.observers, fn)
}

func (v *CountView) notify(namespace, target string) {
	for _, fn := range v.observers {
		fn(namespace, target)
	}
}

func (v *CountView) Lookup(namespace, target string) (int, bool) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return v.totals[namespace][target], v.baseline[""] || v.baseline[namespace]
}

func (v *CountView) Snapshot(namespace string) Counts {
	v.mu.RLock()
	defer v.mu.RUnlock()
	out := Counts{}
	if namespace != "" {
		if targets := v.totals[namespace]; len(targets) > 0 {
			out[namespace] = maps.Clone(targets)
		}
		return out
	}
	for ns, targets := range v.totals {
		out[ns] = maps.Clone(targets)
	}
	return out
}

func (v *CountView) UpsertBundle(b Bundle) { v.update(v.identify(b), v.project(b.Facts)) }
func (v *CountView) DeleteBundle(b Bundle) { v.update(v.identify(b), contribution{}) }

func (v *CountView) update(source types.NamespacedName, next contribution) {
	prev := v.sources[source]
	if source.Namespace == "" || source.Name == "" || prev == next {
		return
	}
	if next.target == "" {
		delete(v.sources, source)
	} else {
		v.sources[source] = next
	}
	ns := source.Namespace
	if v.pending != nil {
		v.pending.add(ns, prev.target, -prev.weight)
		v.pending.add(ns, next.target, next.weight)
		return
	}
	v.mu.Lock()
	v.totals.add(ns, prev.target, -prev.weight)
	v.totals.add(ns, next.target, next.weight)
	v.mu.Unlock()
	if prev.target != "" {
		v.notify(ns, prev.target)
	}
	if next.target != "" && prev.target != next.target {
		v.notify(ns, next.target)
	}
}

func (totals Counts) add(ns, target string, weight int) {
	if weight == 0 {
		return
	}
	targets := totals[ns]
	if targets == nil {
		targets = make(map[string]int)
		totals[ns] = targets
	}
	targets[target] += weight
	if targets[target] == 0 {
		delete(targets, target)
		if len(targets) == 0 {
			delete(totals, ns)
		}
	}
}

func (v *CountView) BeginRelist(string) { v.pending = make(Counts) }

func (v *CountView) EndRelist(namespace string) {
	v.commit([]string{namespace})
	v.notify(namespace, "")
}

func (v *CountView) commit(scopes []string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	for ns, targets := range v.pending {
		for key, delta := range targets {
			v.totals.add(ns, key, delta)
		}
	}
	v.pending = nil
	for _, ns := range scopes {
		v.baseline[ns] = true
	}
}

// A resumed watch never repeats unchanged rows. Permission-filtered restore
// must seed those contributions and only the partitions with a saved LIST.
func (v *CountView) SeedBundlesWithScope(bundles []Bundle, clusterWide bool, namespaces []string) {
	v.BeginRelist("")
	for _, b := range bundles {
		v.UpsertBundle(b)
	}
	if clusterWide {
		namespaces = []string{""}
	}
	v.commit(namespaces)
	v.notify("", "")
}
