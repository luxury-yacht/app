package costdata

// GCPAuthentication is what a GCP provider's price requests carry: an API key
// for the public Cloud Billing Catalog.
type GCPAuthentication struct {
	APIKey string
}
