package costdata

import "errors"

// Pricing failures wrap one of these so callers can tell the user what to fix;
// the wrapped cause keeps the cloud's detail for the application log.
var (
	// ErrCredentials means the provider's configuration or credentials could
	// not be loaded, or the cloud rejected its AWS credentials or GCP API key.
	ErrCredentials = errors.New("the provider's credentials are unavailable or were rejected")
	// ErrAccessDenied means the cloud accepted the provider's credentials but
	// denied the pricing request.
	ErrAccessDenied = errors.New("the cloud denied the pricing request")
	// ErrRateMissing means the price list returned no single usable hourly rate.
	ErrRateMissing = errors.New("the price list has no usable rate")
	// ErrPricesLoading means the lookup's deadline ended while a shared price
	// list read was still running. It is not a failure: the read continues,
	// and a later lookup gets its result.
	ErrPricesLoading = errors.New("the price list is still loading")
)
