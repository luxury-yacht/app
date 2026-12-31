package backend

import (
	"context"
	"sync/atomic"

	"github.com/luxury-yacht/app/backend/internal/lifecycle"
)

type applicationRuntimeSignals struct {
	appDone      atomic.Pointer[applicationDoneSignal]
	runtimeReady atomic.Bool
	eventEmitter func(context.Context, string, ...interface{})
}

type applicationDoneSignal struct {
	done <-chan struct{}
}

func newApplicationRuntimeSignals(
	eventEmitter func(context.Context, string, ...interface{}),
) *applicationRuntimeSignals {
	return &applicationRuntimeSignals{eventEmitter: eventEmitter}
}

// setApplicationContext retains only the cancellation signal supplied by the
// host. Event delivery waits for an explicit readiness transition.
func (s *applicationRuntimeSignals) setApplicationContext(ctx context.Context) {
	if s == nil {
		return
	}
	s.runtimeReady.Store(false)
	s.appDone.Store(&applicationDoneSignal{done: ctx.Done()})
}

func (s *applicationRuntimeSignals) clearApplicationContext() {
	if s == nil {
		return
	}
	s.runtimeReady.Store(false)
	s.appDone.Store(nil)
}

// markRuntimeReady enables event delivery exactly once per host lifecycle.
func (s *applicationRuntimeSignals) markRuntimeReady() bool {
	return s != nil && s.runtimeReady.CompareAndSwap(false, true)
}

// Keep the cancelled signal installed so retained clients cannot start
// work with a fresh background context after headless shutdown.
func (s *applicationRuntimeSignals) markRuntimeStopped() {
	s.runtimeReady.Store(false)
}

func (s *applicationRuntimeSignals) runtimeAvailable() bool {
	return s != nil && s.runtimeReady.Load()
}

// CtxOrBackground returns a context derived only from the application
// cancellation signal, so framework-owned context values do not leak into
// backend operations.
func (s *applicationRuntimeSignals) CtxOrBackground() context.Context {
	if s == nil {
		return context.Background()
	}
	done := s.appDone.Load()
	if done == nil {
		return context.Background()
	}
	return lifecycle.Context(done.done)
}

func (s *applicationRuntimeSignals) emitEvent(name string, args ...interface{}) {
	if s == nil || s.eventEmitter == nil || !s.runtimeAvailable() {
		return
	}
	s.eventEmitter(s.CtxOrBackground(), name, args...)
}
