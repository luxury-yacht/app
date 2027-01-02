package authstate

import (
	"errors"
	"net/http"
	"sync/atomic"

	"github.com/luxury-yacht/app/backend/internal/credentialerrors"
)

// ClientTransport belongs to one set of Kubernetes clients. Rebuilds share
// the tab's manager, but a retired client cannot invalidate its replacement.
type ClientTransport struct {
	manager *Manager
	retired atomic.Bool
}

func (m *Manager) NewClientTransport() *ClientTransport {
	return &ClientTransport{manager: m}
}

func (c *ClientTransport) Retire() {
	c.retired.Store(true)
}

// ReportRequestFailure handles credential errors detected above RoundTrip,
// such as a 403 or an exec plugin failure. An AuthInvalidError has already
// gone through the manager, which may even have recovered in the meantime.
func (c *ClientTransport) ReportRequestFailure(err error, diagnostic FailureDiagnostic) {
	if !errors.Is(err, &AuthInvalidError{}) {
		c.manager.reportFailureDiagnostic(diagnostic, c)
	}
}

type authAwareTransport struct {
	base   http.RoundTripper
	client *ClientTransport
}

// Wrap creates an auth-aware transport wrapper that intercepts HTTP
// requests to check authentication state and report auth-related responses.
//
// The returned transport:
//   - Blocks requests when auth state is Invalid or Recovering (returns AuthInvalidError)
//   - Allows requests when auth state is Valid
//   - Reports 401 responses as auth failures to the manager
//
// If base is nil, http.DefaultTransport is used.
func (c *ClientTransport) Wrap(base http.RoundTripper) http.RoundTripper {
	if base == nil {
		base = http.DefaultTransport
	}
	return &authAwareTransport{base: base, client: c}
}

// RoundTrip implements http.RoundTripper with auth state checks.
// It checks the current auth state before making the request and handles
// the response to report auth-related status codes.
func (t *authAwareTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	// Step 1: Check current auth state - block if Invalid or Recovering
	// We block during Recovering to prevent error spam. Recovery is handled
	// separately via the RecoveryTest callback, not via regular HTTP requests.
	state, reason := t.client.manager.State()
	if state == StateInvalid || state == StateRecovering {
		return nil, &AuthInvalidError{
			Reason: reason,
			State:  state,
		}
	}

	// Step 2: Execute the request using the base transport
	resp, err := t.base.RoundTrip(req)
	if err != nil {
		// Check if the error is a credential-related failure.
		// AWS SSO and other exec credential providers fail during RoundTrip
		// before an HTTP request is even made, returning an error rather than
		// an HTTP 401 response.
		if d := credentialerrors.Classify(err, credentialerrors.Context{}); d.IsAuth() {
			t.client.manager.reportFailureDiagnostic(NewFailureDiagnostic(err, d), t.client)
			return nil, &AuthInvalidError{
				Reason: err.Error(),
				State:  StateInvalid,
			}
		}
		// Other network/transport errors - pass through
		return nil, err
	}

	// Step 3: Check for 401 Unauthorized - report auth failure
	if resp.StatusCode == http.StatusUnauthorized {
		// Report the failure to the manager
		t.client.manager.reportFailureDiagnostic(FailureDiagnostic{Reason: "401 Unauthorized"}, t.client)

		// Close the response body to prevent resource leaks
		resp.Body.Close()

		// Return an AuthInvalidError
		return nil, &AuthInvalidError{
			Reason: "401 Unauthorized",
			State:  StateInvalid,
		}
	}

	// The request may predate a failure on another connection. Only the
	// current login probe can resume traffic after a credential rejection.
	return resp, nil
}
