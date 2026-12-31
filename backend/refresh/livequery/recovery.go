package livequery

import (
	"context"
	"errors"
	"time"

	"github.com/luxury-yacht/app/backend/internal/errorstatus"
	"github.com/luxury-yacht/app/backend/refresh/doorbell"
)

// Preserve the original status for permission handling, diagnostics and
// errors.Is, while telling the API a live lease owns the next read.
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
func (e *Engine) settled(v version, err error) error {
	obs := v.owner
	if obs == nil || errors.Is(err, context.Canceled) {
		return err
	}
	failed := err != nil && Recoverable(err)
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.current(v) {
		return err
	}
	if !failed {
		if obs.retry != nil && obs.retry.timer == nil {
			obs.retry = nil
		}
		return err
	}
	if obs.retry == nil {
		obs.retry = &recovery{}
	}
	retry := obs.retry
	if retry.timer == nil {
		retry.delay = min(time.Minute, max(time.Second, retry.delay*2))
		retry.timer = obs.delivery.After(retry.delay, func() { e.retryDue(obs, retry) })
	}
	return scheduledError{err}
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
