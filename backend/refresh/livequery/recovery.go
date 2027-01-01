package livequery

import (
	"context"
	"errors"
	"time"

	"github.com/luxury-yacht/app/backend/internal/errorstatus"
	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/doorbell"
)

// Preserve the original status for permission handling, diagnostics and
// errors.Is, while telling the watcher a live lease owns the next read.
type scheduledError struct{ error }

func (s scheduledError) Unwrap() error { return s.error }

func RetryScheduled(err error) bool {
	var queued scheduledError
	return errors.As(err, &queued)
}

type recovery struct {
	timer doorbell.Timer
	delay time.Duration
}

func Recoverable(err error) bool {
	switch errorstatus.Classify(err).Reason {
	case errorstatus.ReasonForbidden, errorstatus.ReasonUnauthorized, errorstatus.ReasonInvalid, errorstatus.ReasonBadRequest, errorstatus.ReasonNotFound:
		return false
	default:
		return true
	}
}

// Failures for pages that share a selector wake its readers together.
// Once promised to a reader, delivery survives other windows reading
// successfully. Only release or generation shutdown withdraws the promise.
func (e *Engine) settled(v version, value *refresh.Snapshot, err error) error {
	obs := v.owner
	if obs == nil || errors.Is(err, context.Canceled) {
		return err
	}
	// A partial page is publishable, but its unanswered reviews have no
	// source signal of their own. Reuse the selector's retry and backoff.
	retryNeeded := err == nil && v.PendingAccess || err != nil && Recoverable(err)
	recheck := v.needsRecheck(value, err)
	e.mu.Lock()
	defer e.mu.Unlock()
	// A different namespace can invalidate the domain cache without
	// waking this selector. Its readers still need their promised retry.
	if !e.currentObservation(v) {
		return err
	}
	if !retryNeeded {
		e.scheduleRecheckLocked(obs, recheck)
		if obs.retry != nil && obs.retry.timer == nil {
			obs.retry = nil
		}
		return err
	}
	e.scheduleRetryLocked(obs)
	if err != nil {
		return scheduledError{err}
	}
	return nil
}

func (e *Engine) scheduleRetryLocked(obs *Observation) {
	if obs.retry == nil {
		obs.retry = &recovery{}
	}
	retry := obs.retry
	if retry.timer == nil {
		retry.delay = min(time.Minute, max(time.Second, retry.delay*2))
		retry.timer = obs.delivery.After(retry.delay, func() { e.retryDue(obs, retry) })
	}
}

func (obs *Observation) stopRetry() {
	if obs.retry != nil && obs.retry.timer != nil {
		obs.retry.timer.Stop()
	}
	obs.retry = nil
}

func (e *Engine) retryDue(obs *Observation, retry *recovery) {
	e.mu.Lock()
	if e.active[obs.Key] != obs || obs.retry != retry {
		e.mu.Unlock()
		return
	}
	retry.timer = nil
	e.mu.Unlock()
	obs.delivery.Publish(obs)
}
