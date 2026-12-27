package errorcapture

import "errors"

// telemetryHandledError marks an error whose telemetry disposition has already
// been decided by a more specific boundary. The marker changes neither the
// rendered message nor the original error chain.
type telemetryHandledError struct {
	err error
}

func (e telemetryHandledError) Error() string { return e.err.Error() }
func (e telemetryHandledError) Unwrap() error { return e.err }
func (telemetryHandledError) telemetryHandled() {
	// This method is intentionally behaviorless; its presence is the marker.
}

type telemetryHandled interface {
	error
	telemetryHandled()
}

// MarkTelemetryHandled records that telemetry was decided for err, by reporting it or
// by deliberately not doing so, as for an expected cancellation. Nothing reports an
// unmarked error later, so the producer must report it.
func MarkTelemetryHandled(err error) error {
	if err == nil || IsTelemetryHandled(err) {
		return err
	}
	return telemetryHandledError{err: err}
}

// IsTelemetryHandled reports whether err or anything in its unwrap chain has
// already had its telemetry disposition decided.
func IsTelemetryHandled(err error) bool {
	var handled telemetryHandled
	return errors.As(err, &handled)
}
