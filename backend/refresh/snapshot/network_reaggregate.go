package snapshot

import "github.com/luxury-yacht/app/backend/resources/service"

// AppendEndpointsSegment copies the backing array. The shared table row must
// stay unchanged as readers join the current Service endpoint count.
func reaggregateServiceSummary(own NetworkSummary, readyEndpointCount int) NetworkSummary {
	summary := own
	summary.Details = service.AppendEndpointsSegment(own.Details, readyEndpointCount)
	return summary
}
