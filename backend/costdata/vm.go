package costdata

import (
	"fmt"
	"math"
)

// VM names the compute a VM rate is for.
type VM struct {
	Region string
	// Zone is the availability zone, set only for AWS Spot capacity: the one
	// price that varies by zone.
	Zone         string
	InstanceType string
	// Spot is evictable capacity, billed at its cloud's Spot rate.
	Spot bool
}

// singleHourlyRate is the one hourly USD rate the price list's rows agree on.
func singleHourlyRate(rates []float64) (float64, error) {
	if len(rates) == 0 {
		return 0, fmt.Errorf("%w: no hourly rate was returned", ErrRateMissing)
	}
	for _, rate := range rates {
		if rate != rates[0] {
			return 0, fmt.Errorf("%w: the price list returned conflicting rates", ErrRateMissing)
		}
		if rate < 0 || math.IsNaN(rate) || math.IsInf(rate, 0) {
			return 0, fmt.Errorf("%w: the price list returned an invalid hourly USD rate", ErrRateMissing)
		}
	}
	return rates[0], nil
}
