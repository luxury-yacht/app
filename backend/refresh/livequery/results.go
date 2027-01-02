package livequery

import (
	"container/list"
	"context"
	"time"

	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/domain"
)

// A renderer can issue arbitrarily many different filters, anchors and
// page windows within one TTL. Bound retained results per generation too.
const maxResults = 128

// Request partitions identical pages by the access and readiness decisions
// made before this read. These are independent fields, never delimiters in a
// user-supplied selector or filter.
type Request struct {
	Domain, Scope     string
	Access, Readiness string
	PendingAccess     bool
	DirectList        bool
}

type version struct {
	Request
	key        Key
	owner      *Observation
	revision   uint64
	generation uint64
	period     uint64
}

// A manual read starts a new group for just this page. Retired groups
// can still answer their own callers but cannot repopulate the cache.
type readGroup struct {
	readers int
	fresh   bool
}

type flightKey struct {
	group *readGroup
	version
	serial uint64
}

type result struct {
	version
	value   *refresh.Snapshot
	expires time.Time
}

// SelectorKey maps a page read onto the identity observed on the stream.
func (r Request) SelectorKey() Key {
	_, tail := refresh.SplitClusterScope(r.Scope)
	if !ObservesParameters(r.Domain) {
		if selector, _, err := domain.ParseDomainScopeTail(r.Domain, tail); err == nil {
			tail = selector.String()
		}
	}
	return Key{Domain: r.Domain, Scope: tail}
}

func ObservesParameters(name string) bool {
	policy, ok := domain.LookupPolicy(name)
	return ok && policy.Timing.Periodic && len(policy.SourceClocks) == 0
}

func (e *Engine) plan(ctx context.Context, r Request) flightKey {
	key := r.SelectorKey()
	e.mu.Lock()
	defer e.mu.Unlock()
	v := version{Request: r, key: key, owner: e.active[key], revision: e.revisions[r.Domain], generation: e.generation}
	if v.owner != nil {
		v.period = v.owner.period
	}
	bypass := refresh.HasCacheBypass(ctx)
	group := e.readers[r]
	if bypass || group == nil {
		group = &readGroup{fresh: bypass}
		e.readers[r] = group
	}
	if bypass {
		if elem := e.results[r]; elem != nil {
			e.remove(elem)
		}
	}
	group.readers++
	plan := flightKey{version: v, group: group}
	if domain.BypassesSingleflight(r.Domain) {
		e.serial++
		plan.serial = e.serial
	}
	return plan
}

func (e *Engine) detach(plan flightKey) {
	e.mu.Lock()
	defer e.mu.Unlock()
	plan.group.readers--
	if plan.group.readers == 0 && e.readers[plan.Request] == plan.group {
		delete(e.readers, plan.Request)
	}
}

// Read coalesces work for the same observed version. Cancellation detaches
// individual readers. A release or invalidation fences off the old builder
// even when its last consumer is still waiting for an answer.
func (e *Engine) Read(ctx context.Context, r Request, ttl time.Duration, build func(context.Context) (*refresh.Snapshot, error), admit func(*refresh.Snapshot) bool) (*refresh.Snapshot, error) {
	plan := e.plan(ctx, r)
	defer e.detach(plan)
	if r.PendingAccess || domain.BypassesSnapshotCache(r.Domain) {
		ttl = 0
	}
	if cached := e.cached(plan, ttl); cached != nil {
		return cached, nil
	}
	// A viewer arriving between plan and join may become the builder.
	// The group's freshness requirement belongs to whichever viewer wins.
	if plan.group.fresh {
		ctx = refresh.WithCacheBypass(ctx)
	}
	flight := e.flights.join(plan, ctx, func(work context.Context) (*refresh.Snapshot, error) {
		if cached := e.cached(plan, ttl); cached != nil {
			return cached, nil
		}
		value, err := build(work)
		if err == nil && ttl > 0 && admit != nil && admit(value) {
			e.store(work, plan, value, ttl)
		}
		if work.Err() != nil {
			return nil, work.Err()
		}
		return value, e.settled(plan.version, value, err)
	})
	defer e.flights.leave(plan, flight)
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-flight.done:
		return flight.snapshot, flight.err
	}
}

func (e *Engine) cached(plan flightKey, ttl time.Duration) *refresh.Snapshot {
	if ttl <= 0 {
		return nil
	}
	v := plan.version
	e.mu.Lock()
	defer e.mu.Unlock()
	elem := e.results[v.Request]
	if elem == nil {
		return nil
	}
	cached := elem.Value.(result)
	if cached.version != v || !e.current(v) || e.readers[v.Request] != plan.group {
		return nil
	}
	if !time.Now().Before(cached.expires) {
		e.remove(elem)
		return nil
	}
	e.order.MoveToFront(elem)
	return cached.value
}

func (e *Engine) current(v version) bool {
	return e.revisions[v.Domain] == v.revision && e.currentObservation(v)
}

func (e *Engine) currentObservation(v version) bool {
	return e.generation == v.generation && e.active[v.key] == v.owner && (v.owner == nil || v.owner.period == v.period)
}

func (e *Engine) store(ctx context.Context, plan flightKey, value *refresh.Snapshot, ttl time.Duration) {
	e.mu.Lock()
	defer e.mu.Unlock()
	v := plan.version
	if ctx.Err() != nil || !e.current(v) || e.readers[v.Request] != plan.group {
		return
	}
	if previous := e.results[v.Request]; previous != nil {
		e.remove(previous)
	}
	e.results[v.Request] = e.order.PushFront(result{version: v, value: value, expires: time.Now().Add(ttl)})
	if e.order.Len() > maxResults {
		e.remove(e.order.Back())
	}
}

func (e *Engine) remove(elem *list.Element) {
	delete(e.results, e.order.Remove(elem).(result).Request)
}

// Invalidate precedes publication. A reader triggered by a notification
// cannot join a pre-change flight or load its cached page.
func (e *Engine) Invalidate(name string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.revisions[name]++
	for r, elem := range e.results {
		if r.Domain == name {
			e.remove(elem)
		}
	}
}

func (e *Engine) CancelInFlight() {
	e.mu.Lock()
	e.generation++
	e.flights.cancelAll()
	e.mu.Unlock()
}

func (e *Engine) ClearResults() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.generation++
	clear(e.results)
	e.order.Init()
}

func (e *Engine) SetPanicReporter(report func(any)) { e.flights.reportPanic = report }
