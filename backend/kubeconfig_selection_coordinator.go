package backend

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/luxury-yacht/app/backend/internal/lifecycle"
)

// selectionMutation carries metadata for a coordinated cluster mutation
// operation and keeps execution serialized across generation-aware boundaries.
type selectionMutation struct {
	generation uint64
	reason     string
	startedAt  time.Time
	done       <-chan struct{}
	phases     selectionMutationPhases
	// Ownership-only changes keep the current clients alive. Allocate a new
	// connection generation only if this mutation changes process selections.
	generationPending bool
	// Closing presentation windows releases runtime demand without erasing the next launch.
	preserveRestartSelection bool
}

func (m *selectionMutation) context() context.Context {
	if m == nil || m.done == nil {
		return context.Background()
	}
	return lifecycle.Context(m.done)
}

type selectionMutationPhases struct {
	intent        time.Duration
	commit        time.Duration
	clientSync    time.Duration
	refresh       time.Duration
	objectCatalog time.Duration
}

// selectionQueuePolicy is how a command treats the others in the queue.
type selectionQueuePolicy uint8

const (
	// selectionReplaced cancels the connection in progress, and a newer command
	// of this policy drops it from the queue: only the last tab set counts.
	selectionReplaced selectionQueuePolicy = iota
	// selectionPreempting cancels the connection in progress and always runs.
	selectionPreempting
	// selectionOrdered waits its turn and always runs. The connection in progress
	// goes on outside the queue, because it can wait minutes for a login.
	selectionOrdered
	// selectionTabChange is ordered too, but cancels the connection in progress,
	// which is for the tab set it changes.
	selectionTabChange
	// selectionConnect is ordered too, but waits for the connection in progress,
	// which may leave it nothing to connect.
	selectionConnect
)

// makeWayFor ends the queue's wait for the connection in progress.
func (a *WorkspaceCoordinator) makeWayFor(policy selectionQueuePolicy) {
	switch policy {
	case selectionOrdered:
		a.moveConnectionOutOfQueue()
	case selectionReplaced, selectionPreempting, selectionTabChange:
		// Preempt work from previous generations immediately, even before this
		// mutation acquires the serialized mutation slot.
		a.cancelActiveSelectionGeneration()
	}
}

// startsGeneration reports whether a command makes everything before it obsolete.
func (p selectionQueuePolicy) startsGeneration() bool {
	return p == selectionReplaced || p == selectionPreempting
}

// runSelectionMutation replaces the process tab set. It starts a selection
// generation, and only a newer replacement may drop it while it is queued.
func (a *WorkspaceCoordinator) runSelectionMutation(reason string, fn func(*selectionMutation) error) error {
	return a.runSelectionMutationWithQueuePolicy(reason, selectionReplaced, fn)
}

// runPreemptingSelectionMutation runs a command without waiting for a slow
// connection. The connection it cancels continues afterwards.
func (a *WorkspaceCoordinator) runPreemptingSelectionMutation(reason string, fn func(*selectionMutation) error) error {
	return a.runSelectionMutationWithQueuePolicy(reason, selectionPreempting, fn)
}

// runOrderedSelectionMutation preserves every queued mutation. Peer windows
// own independent tab sets, so a later command from one peer must not supersede
// an earlier command from another peer. Ownership bookkeeping does not cancel
// connections; setSelectedKubeconfigs starts a generation when clients change.
func (a *WorkspaceCoordinator) runOrderedSelectionMutation(reason string, fn func(*selectionMutation) error) error {
	return a.runSelectionMutationWithQueuePolicy(reason, selectionOrdered, fn)
}

func (a *WorkspaceCoordinator) runSelectionMutationWithQueuePolicy(
	reason string,
	policy selectionQueuePolicy,
	fn func(*selectionMutation) error,
) error {
	if a == nil {
		return fmt.Errorf("app is nil")
	}
	if fn == nil {
		return fmt.Errorf("selection mutation callback is nil")
	}
	finishDrain := a.beginSelectionMutationDrain()
	defer finishDrain()

	host := a.CtxOrBackground()
	requestStarted := time.Now()
	a.selectionDiagnosticsEnqueue()

	var generation, replacement uint64
	if policy == selectionReplaced {
		replacement = a.selectionReplacements.Add(1)
	}
	if policy.startsGeneration() {
		generation = a.selectionGeneration.Add(1)
	}
	// Count as waiting first. A queued connection that starts in between then
	// either makes way or sees that it must.
	a.selectionWaiting.Add(1)
	a.makeWayFor(policy)

	// Keep coordinated mutations sequential while allowing generation preemption.
	a.selectionMutationMu.Lock()
	a.selectionWaiting.Add(-1)
	queueWait := time.Since(requestStarted)
	defer a.selectionMutationMu.Unlock()

	// Shutdown can overtake a command while it waits. Do not commit a new
	// membership or persist it to the retired host's profile.
	if err := host.Err(); err != nil {
		a.selectionDiagnosticsFinalize(selectionMutationSample{
			queueMs: queueWait.Milliseconds(), totalMs: time.Since(requestStarted).Milliseconds(),
			reason: reason, canceled: true,
		})
		return err
	}

	// Skip only for a newer replacement. Generations also advance for tab
	// changes ahead in the queue, which say nothing about this command.
	if policy == selectionReplaced && replacement != a.selectionReplacements.Load() {
		a.selectionDiagnosticsFinalize(selectionMutationSample{
			queueMs:    queueWait.Milliseconds(),
			totalMs:    time.Since(requestStarted).Milliseconds(),
			reason:     reason,
			superseded: true,
		})
		return nil
	}
	if !policy.startsGeneration() {
		generation = a.selectionGeneration.Load()
	} else if !a.isSelectionGenerationCurrent(generation) {
		generation = a.selectionGeneration.Add(1)
	}

	mutation := a.newSelectionMutation(reason, generation, policy.startsGeneration())

	a.logger.Debug(
		fmt.Sprintf("Selection mutation start (reason=%s generation=%d)", mutation.reason, mutation.generation),
		"KubeconfigManager",
	)

	err := fn(&mutation)
	canceled := errors.Is(err, context.Canceled)
	sample := selectionMutationSample{
		queueMs:      queueWait.Milliseconds(),
		totalMs:      time.Since(requestStarted).Milliseconds(),
		intentMs:     mutation.phases.intent.Milliseconds(),
		commitMs:     mutation.phases.commit.Milliseconds(),
		clientSyncMs: mutation.phases.clientSync.Milliseconds(),
		refreshMs:    mutation.phases.refresh.Milliseconds(),
		catalogMs:    mutation.phases.objectCatalog.Milliseconds(),
		reason:       reason,
		failed:       err != nil && !canceled,
		canceled:     canceled,
	}
	if err != nil {
		sample.errorText = err.Error()
	}
	a.selectionDiagnosticsFinalize(sample)
	a.logSelectionMutationCompletion(mutation, sample)

	if canceled {
		return nil
	}
	return err
}

func (a *WorkspaceCoordinator) logSelectionMutationCompletion(mutation selectionMutation, sample selectionMutationSample) {
	if a.logger != nil {
		status := "ok"
		if sample.superseded {
			status = "superseded"
		} else if sample.canceled {
			status = "canceled"
		} else if sample.failed {
			status = "failed"
		}
		a.logger.Debug(
			fmt.Sprintf(
				"Selection mutation complete (reason=%s generation=%d status=%s queueMs=%d totalMs=%d intentMs=%d clientSyncMs=%d refreshMs=%d catalogMs=%d)",
				mutation.reason,
				mutation.generation,
				status,
				sample.queueMs,
				sample.totalMs,
				sample.intentMs,
				sample.clientSyncMs,
				sample.refreshMs,
				sample.catalogMs,
			),
			"KubeconfigManager",
		)
	}

}

func (a *WorkspaceCoordinator) newSelectionMutation(reason string, generation uint64, startGeneration bool) selectionMutation {
	mutation := selectionMutation{
		generation: generation, reason: reason, startedAt: time.Now(),
		done: a.CtxOrBackground().Done(), generationPending: !startGeneration,
	}
	if startGeneration {
		a.withKubeconfigStateTransition(func() {
			mutation.done = a.activateSelectionGeneration().Done()
		})
	}
	return mutation
}

func (a *WorkspaceCoordinator) beginDeferredSelectionGeneration(mutation *selectionMutation) {
	if !mutation.generationPending {
		return
	}
	a.withKubeconfigStateTransition(func() {
		mutation.generation = a.selectionGeneration.Add(1)
		mutation.done = a.activateSelectionGeneration().Done()
		mutation.generationPending = false
	})
}

// runSelectionWorkInBackground runs work outside the queue. The work is pending for
// the shutdown drain as soon as this returns.
func (a *WorkspaceCoordinator) runSelectionWorkInBackground(reason string, work func() error) {
	finish := a.beginSelectionMutationDrain()
	go func() {
		defer finish()
		if err := work(); err != nil {
			a.logger.Warn(
				fmt.Sprintf("Background cluster work failed (reason=%s): %v", reason, err),
				"KubeconfigManager",
			)
		}
	}()
}

func (a *WorkspaceCoordinator) selectionMutationDrainCondLocked() *sync.Cond {
	if a.selectionMutationDrainCond == nil {
		a.selectionMutationDrainCond = sync.NewCond(&a.selectionMutationDrainMu)
	}
	return a.selectionMutationDrainCond
}

func (a *WorkspaceCoordinator) beginSelectionMutationDrain() func() {
	a.selectionMutationDrainMu.Lock()
	a.selectionMutationPending++
	a.selectionMutationDrainCondLocked()
	a.selectionMutationDrainMu.Unlock()

	return func() {
		a.selectionMutationDrainMu.Lock()
		if a.selectionMutationPending > 0 {
			a.selectionMutationPending--
		}
		if a.selectionMutationPending == 0 {
			a.selectionMutationDrainCondLocked().Broadcast()
		}
		a.selectionMutationDrainMu.Unlock()
	}
}

func (a *WorkspaceCoordinator) waitForSelectionMutationIdle(timeout time.Duration) bool {
	if a == nil {
		return true
	}

	done := make(chan struct{})
	go func() {
		a.selectionMutationDrainMu.Lock()
		cond := a.selectionMutationDrainCondLocked()
		for a.selectionMutationPending > 0 {
			cond.Wait()
		}
		a.selectionMutationDrainMu.Unlock()
		close(done)
	}()

	if timeout <= 0 {
		<-done
		return true
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
		return true
	case <-timer.C:
		return false
	}
}

// isSelectionGenerationCurrent reports whether expected generation is still current.
func (a *WorkspaceCoordinator) isSelectionGenerationCurrent(expected uint64) bool {
	if a == nil {
		return false
	}
	return a.selectionGeneration.Load() == expected
}

func (a *WorkspaceCoordinator) cancelActiveSelectionGeneration() {
	if a == nil {
		return
	}
	a.selectionGenCtxMu.Lock()
	cancel := a.selectionGenCancel
	a.selectionGenCancel = nil
	a.selectionGenCtxMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// moveConnectionOutOfQueue lets the next command run while the connection goes on.
func (a *WorkspaceCoordinator) moveConnectionOutOfQueue() {
	a.selectionGenCtxMu.Lock()
	defer a.selectionGenCtxMu.Unlock()
	if a.selectionLeaveQueue != nil {
		a.selectionLeaveQueue()
	}
}

// connectionMayLeaveQueue returns a context that ends when the connection that is
// about to start in the queue must go on outside it.
func (a *WorkspaceCoordinator) connectionMayLeaveQueue() (leave context.Context, stop func()) {
	leave, cancel := context.WithCancel(context.Background())
	a.selectionGenCtxMu.Lock()
	defer a.selectionGenCtxMu.Unlock()
	a.selectionLeaveQueue = cancel
	return leave, cancel
}

func (a *WorkspaceCoordinator) activateSelectionGeneration() context.Context {
	if a == nil {
		return context.Background()
	}

	ctx, cancel := context.WithCancel(a.CtxOrBackground())

	a.selectionGenCtxMu.Lock()
	if prev := a.selectionGenCancel; prev != nil {
		prev()
	}
	a.selectionGenDone, a.selectionGenCancel = ctx.Done(), cancel
	a.selectionGenCtxMu.Unlock()

	return ctx
}

// selectionGenerationContext ends when the current connections do: once a command
// changes the tab set or needs the queue.
func (a *WorkspaceCoordinator) selectionGenerationContext() context.Context {
	a.selectionGenCtxMu.Lock()
	defer a.selectionGenCtxMu.Unlock()
	if a.selectionGenDone == nil {
		return a.CtxOrBackground()
	}
	return lifecycle.Context(a.selectionGenDone)
}

// withKubeconfigStateTransition runs a short state-transition critical section.
func (a *WorkspaceCoordinator) withKubeconfigStateTransition(fn func()) {
	if a == nil || fn == nil {
		return
	}
	a.kubeconfigChangeMu.Lock()
	defer a.kubeconfigChangeMu.Unlock()
	fn()
}
