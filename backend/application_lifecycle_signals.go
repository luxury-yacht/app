//go:build !headless

package backend

import "context"

func (a *ApplicationLifecycle) signalState() *applicationRuntimeSignals {
	if a == nil {
		return nil
	}
	if a.signals == nil {
		a.signals = newApplicationRuntimeSignals(nil)
	}
	return a.signals
}

func (a *ApplicationLifecycle) setApplicationContext(ctx context.Context) {
	a.signalState().setApplicationContext(ctx)
}

func (a *ApplicationLifecycle) clearApplicationContext() {
	a.signalState().clearApplicationContext()
}

func (a *ApplicationLifecycle) markRuntimeReady() bool {
	return a.signalState().markRuntimeReady()
}

func (a *ApplicationLifecycle) runtimeAvailable() bool {
	return a.signalState().runtimeAvailable()
}

func (a *ApplicationLifecycle) CtxOrBackground() context.Context {
	return a.signalState().CtxOrBackground()
}

func (a *ApplicationLifecycle) emitEvent(name string, args ...interface{}) {
	a.signalState().emitEvent(name, args...)
}
