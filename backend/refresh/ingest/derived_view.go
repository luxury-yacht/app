package ingest

import (
	"fmt"
	"sync"

	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/util/workqueue"
)

// DerivedView joins a target row to one related object in this cluster. Each
// source projects an immutable, comparable value keyed by its stable identity.
// A zero value means no relationship. Dependency must return the same key even
// after Apply changes the row, so reassignment and deletion remain addressable.
type DerivedView[T comparable] struct {
	Target     schema.GroupVersionResource
	Index      string
	Sources    map[schema.GroupVersionResource]func(Bundle) (string, T)
	Dependency func(Bundle) string
	Apply      func(Bundle, T) (Bundle, bool)
}

type viewLifecycle interface {
	reconcile()
	stop()
}

type materializedView[T comparable] struct {
	DerivedView[T]
	target *ProjectingStore
	mu     sync.RWMutex
	values map[string]T
	dirty  workqueue.TypedInterface[string]
	done   chan struct{}
}

// RegisterDerivedView runs at construction, before any store is restored or
// started. The only inputs are the manager's own permission-filtered stores.
func RegisterDerivedView[T comparable](m *IngestManager, definition DerivedView[T]) error {
	target := m.StoreFor(definition.Target)
	if target == nil || len(definition.Sources) == 0 || definition.Index == "" || definition.Dependency == nil || definition.Apply == nil {
		return fmt.Errorf("invalid derived view %q on %s", definition.Index, definition.Target)
	}
	sources := make(map[*ProjectingStore]func(Bundle) (string, T))
	for gvr, extract := range definition.Sources {
		source := m.StoreFor(gvr)
		if source == nil || source == target || extract == nil {
			return fmt.Errorf("invalid source %s for %q", gvr, definition.Index)
		}
		sources[source] = extract
	}
	v := &materializedView[T]{
		DerivedView: definition, target: target, values: make(map[string]T),
		dirty: workqueue.NewTyped[string](), done: make(chan struct{}),
	}
	target.AddIndex(v.Index, func(b Bundle) []string {
		if key := v.Dependency(b); key != "" {
			return []string{key}
		}
		return nil
	})
	target.project = v.project(target.project)
	for source, extract := range sources {
		source.AddBundleSink(viewSource[T]{view: v, extract: extract})
	}
	m.views = append(m.views, v)
	go v.run()
	return nil
}

func (v *materializedView[T]) project(base ProjectFunc) ProjectFunc {
	return func(obj any) (any, error) {
		row, err := base(obj)
		bundle, ok := row.(Bundle)
		if err != nil || !ok {
			return row, err
		}
		derived, _ := v.derive(bundle)
		return derived, nil
	}
}

// Both projection and queued invalidation read the latest relationship while
// holding the target store lock. The source only takes the index lock, never
// the target lock, so a target mutation cannot deadlock against a source.
func (v *materializedView[T]) derive(bundle Bundle) (Bundle, bool) {
	key := v.Dependency(bundle)
	if key == "" {
		return bundle, false
	}
	v.mu.RLock()
	value := v.values[key]
	v.mu.RUnlock()
	return v.Apply(bundle, value)
}

func (v *materializedView[T]) run() {
	defer close(v.done)
	for {
		key, stopped := v.dirty.Get()
		if stopped {
			return
		}
		v.target.RewriteBundlesByIndex(v.Index, []string{key}, v.derive)
		v.dirty.Done(key)
	}
}

func (v *materializedView[T]) stop() {
	v.dirty.ShutDown()
	<-v.done
}

// Restored targets can carry joins from an earlier generation, including a
// source no longer visible. Reconcile after all permitted sources have seeded,
// before the generation is published, without depending on a future watch.
func (v *materializedView[T]) reconcile() {
	v.target.mu.Lock()
	defer v.target.mu.Unlock()
	for key, row := range v.target.rows {
		if bundle, ok := row.(Bundle); ok {
			if next, changed := v.derive(bundle); changed {
				v.target.storeProjectedRow(key, next)
			}
		}
	}
}

type viewSource[T comparable] struct {
	view    *materializedView[T]
	extract func(Bundle) (string, T)
}

func (s viewSource[T]) UpsertBundle(b Bundle) {
	key, value := s.extract(b)
	s.view.update(key, value)
}

func (s viewSource[T]) DeleteBundle(b Bundle) {
	key, _ := s.extract(b)
	var zero T
	s.view.update(key, zero)
}

// The manager reconciles the target once after all sources are restored.
func (s viewSource[T]) SeedBundles(rows []Bundle) {
	s.view.mu.Lock()
	defer s.view.mu.Unlock()
	var zero T
	for _, row := range rows {
		if key, value := s.extract(row); key != "" && value != zero {
			s.view.values[key] = value
		}
	}
}

func (v *materializedView[T]) update(key string, value T) {
	if key == "" {
		return
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.values[key] == value {
		return
	}
	var zero T
	if value == zero {
		delete(v.values, key)
	} else {
		v.values[key] = value
	}
	// Coalesce changes by identity. Never queue full rows or stale values.
	v.dirty.Add(key)
}
