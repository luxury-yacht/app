// Package livequery owns demand for one cluster generation. An observation
// starts with the first reader and ends with the last. The transport only
// fans out notifications. No renderer, mux, or Kubernetes client lives here.
package livequery

import (
	"container/list"
	"context"
	"sync"
	"time"

	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/domain"
	"github.com/luxury-yacht/app/backend/refresh/doorbell"
)

// Key is a canonical scope tail within this generation. Table pages follow
// their selector, while a snapshot's parameters are part of its identity.
type Key struct{ Domain, Scope string }

// Observations is the stream's side of the generation's query engine.
type Observations interface {
	Observe(Key, Delivery) *Observation
	Release(Key)
	Invalidate(string)
}

type Engine struct {
	flights    snapshotBuildFlights
	readers    map[Request]*readGroup
	results    map[Request]*list.Element
	order      list.List
	revisions  map[string]uint64
	serial     uint64
	generation uint64
	mu         sync.Mutex
	active     map[Key]*Observation
}

type Delivery struct {
	After   func(time.Duration, func()) doorbell.Timer
	Publish func(*Observation)
}

type Observation struct {
	delivery Delivery
	Key      Key
	interval time.Duration
	period   uint64
	timer    doorbell.Timer
	retry    *recovery
}

func New() *Engine {
	return &Engine{
		readers:   make(map[Request]*readGroup),
		active:    make(map[Key]*Observation),
		results:   make(map[Request]*list.Element),
		revisions: make(map[string]uint64),
	}
}

type readTimeoutKey struct{}

// WithReadTimeout carries the query budget through admission without starting
// its clock. Internal builds for manual jobs, readiness and Cold preparation
// keep their own operation deadlines.
func WithReadTimeout(ctx context.Context, name string) context.Context {
	policy, ok := domain.LookupPolicy(name)
	if !ok {
		return ctx
	}
	return context.WithValue(ctx, readTimeoutKey{}, time.Duration(policy.Timing.Timeout)*time.Second)
}

func ReadTimeout(ctx context.Context) time.Duration {
	timeout, _ := ctx.Value(readTimeoutKey{}).(time.Duration)
	return timeout
}

// Overview's metric source can be absent and some object types have no
// detail eviction source. Neither may depend on change notifications alone.
func cadence(name string) time.Duration {
	policy, ok := domain.LookupPolicy(name)
	if !ok {
		return 0
	}
	if policy.Timing.Periodic {
		return time.Duration(policy.Timing.Interval) * time.Millisecond
	}
	return 0
}

// Observe and Release are serialized with the transport's first/last reader.
func (e *Engine) Observe(key Key, delivery Delivery) *Observation {
	e.mu.Lock()
	defer e.mu.Unlock()
	if current := e.active[key]; current != nil {
		return current
	}
	obs := &Observation{delivery: delivery, Key: key, interval: cadence(key.Domain)}
	e.active[key] = obs
	if obs.interval > 0 {
		e.schedule(obs, obs.interval)
	}
	return obs
}

func (e *Engine) Release(key Key) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if current := e.active[key]; current != nil {
		current.stopRetry()
		if current.timer != nil {
			current.timer.Stop()
		}
	}
	delete(e.active, key)
	for _, elem := range e.results {
		if elem.Value.(result).key == key {
			e.remove(elem)
		}
	}
}

// A source with no change signal can request one more read at the
// domain's cadence. The replacement decides whether to request another.
func (r Request) needsRecheck(value *refresh.Snapshot, err error) bool {
	if err != nil || value == nil {
		return false
	}
	if r.DirectList {
		return true
	}
	source, ok := value.Payload.(interface{ NeedsRecheck() bool })
	return ok && source.NeedsRecheck()
}

func (e *Engine) scheduleRecheckLocked(obs *Observation, needed bool) {
	if !needed || obs.timer != nil {
		return
	}
	policy, ok := domain.LookupPolicy(obs.Key.Domain)
	if ok && policy.Timing.Interval > 0 {
		e.schedule(obs, time.Duration(policy.Timing.Interval)*time.Millisecond)
	}
}

func (e *Engine) schedule(obs *Observation, delay time.Duration) {
	obs.timer = obs.delivery.After(delay, func() {
		e.mu.Lock()
		if e.active[obs.Key] != obs {
			e.mu.Unlock()
			return
		}
		// The first read might have finished just before its TTL. A new
		// period advances this selector only, fencing the previous flight.
		obs.period++
		obs.timer = nil
		if obs.interval > 0 {
			e.schedule(obs, obs.interval)
		}
		e.mu.Unlock()
		// Release can race this call. The recipient checks the observation
		// identity under its own lock before publishing.
		obs.delivery.Publish(obs)
	})
}
