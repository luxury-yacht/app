package costdata

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const gcpTestKey = "test-api-key"

// gcpSKU is one Compute Engine SKU as the Cloud Billing Catalog returns it,
// with a single-tier USD rate of nanos billionths of a dollar per unit.
func gcpSKU(description, group, usage, unit string, nanos int64, regions ...string) map[string]any {
	if len(regions) == 0 {
		regions = []string{"us-central1", "us-east1", "us-west1"}
	}
	return map[string]any{
		"description":    description,
		"category":       map[string]any{"serviceDisplayName": "Compute Engine", "resourceFamily": "Compute", "resourceGroup": group, "usageType": usage},
		"serviceRegions": regions,
		"pricingInfo": []any{map[string]any{"pricingExpression": map[string]any{
			"usageUnit": unit,
			"tieredRates": []any{map[string]any{
				"startUsageAmount": 0,
				"unitPrice":        map[string]any{"currencyCode": "USD", "units": "0", "nanos": nanos},
			}},
		}}},
	}
}

// gcpUSCentral1SKUs are real us-central1 Compute Engine rates from the Cloud
// Billing Catalog, split over two pages, with a European rate that shares a
// description.
var gcpUSCentral1SKUs = [][]map[string]any{{
	gcpSKU("N2 Instance Core running in Americas", "CPU", "OnDemand", "h", 31611000),
	gcpSKU("N2 Instance Ram running in Americas", "RAM", "OnDemand", "GiBy.h", 4237000),
	gcpSKU("Spot Preemptible N2 Instance Core running in Americas", "CPU", "Preemptible", "h", 18960000),
	gcpSKU("Spot Preemptible N2 Instance Ram running in Americas", "RAM", "Preemptible", "GiBy.h", 2542000),
	gcpSKU("N2 Instance Core running in Belgium", "CPU", "OnDemand", "h", 34783000, "europe-west1"),
	gcpSKU("N1 Predefined Instance Core running in Americas", "N1Standard", "OnDemand", "h", 31611000),
	gcpSKU("N1 Predefined Instance Ram running in Americas", "N1Standard", "OnDemand", "GiBy.h", 4237000),
	gcpSKU("E2 Instance Core running in Americas", "CPU", "OnDemand", "h", 21811590),
	gcpSKU("E2 Instance Ram running in Americas", "RAM", "OnDemand", "GiBy.h", 2923530),
}, {
	gcpSKU("C4D Instance Core running in Americas", "CPU", "OnDemand", "h", 32703500),
	gcpSKU("C4D Instance Ram running in Americas", "RAM", "OnDemand", "GBy.h", 3495578),
	gcpSKU("Micro Instance with burstable CPU running in Americas", "F1Micro", "OnDemand", "h", 7600000),
	gcpSKU("N2 Custom Instance Core running in Americas", "CPU", "OnDemand", "h", 33191550),
	gcpSKU("N2 Custom Instance Ram running in Americas", "RAM", "OnDemand", "GiBy.h", 4448850),
	gcpSKU("N2 Custom Extended Instance Ram running in Americas", "RAM", "OnDemand", "GiBy.h", 9550000),
	gcpSKU("Custom Instance Core running in Americas", "CPU", "OnDemand", "h", 33191550),
	gcpSKU("Custom Instance Ram running in Americas", "RAM", "OnDemand", "GiBy.h", 4446000),
	gcpSKU("Custom Extended Instance Ram running in Americas", "RAM", "OnDemand", "GiBy.h", 9550000),
	gcpSKU("N2D AMD Instance Core running in Americas", "CPU", "OnDemand", "h", 27502000),
	gcpSKU("N2D AMD Instance Core running in Iowa", "CPU", "OnDemand", "h", 27000000, "us-central1"),
	gcpSKU("N2D AMD Instance Ram running in Americas", "RAM", "OnDemand", "GiBy.h", 3686000),
}}

// gcpCatalogServer answers the Cloud Billing Catalog's SKU list for the
// Compute Engine service from pages of SKUs. It counts catalog reads (first
// pages), and refuses requests that do not carry the API key in its header.
type gcpCatalogServer struct {
	*httptest.Server
	mu        sync.Mutex
	pages     [][]map[string]any
	reads     int
	requests  []*http.Request
	failWith  func(w http.ResponseWriter)
	holdReads chan struct{}
}

func newGCPCatalogServer(t *testing.T, pages [][]map[string]any) *gcpCatalogServer {
	t.Helper()
	catalog := &gcpCatalogServer{pages: pages}
	catalog.Server = httptest.NewServer(http.HandlerFunc(catalog.serve))
	t.Cleanup(catalog.Close)
	return catalog
}

func (catalog *gcpCatalogServer) serve(w http.ResponseWriter, r *http.Request) {
	catalog.mu.Lock()
	catalog.requests = append(catalog.requests, r)
	token := r.URL.Query().Get("pageToken")
	if token == "" {
		catalog.reads++
	}
	failWith, hold, pages := catalog.failWith, catalog.holdReads, catalog.pages
	catalog.mu.Unlock()
	if hold != nil {
		<-hold
	}
	if r.URL.Path != "/v1/services/6F81-5844-456A/skus" || r.Header.Get("X-Goog-Api-Key") != gcpTestKey || r.URL.Query().Has("key") {
		http.Error(w, "unexpected request", http.StatusBadRequest)
		return
	}
	if failWith != nil {
		failWith(w)
		return
	}
	page := 0
	if token != "" {
		page = len(token)
	}
	body := map[string]any{"skus": pages[page], "nextPageToken": ""}
	if page+1 < len(pages) {
		body["nextPageToken"] = token + "p"
	}
	_ = json.NewEncoder(w).Encode(body)
}

func (catalog *gcpCatalogServer) set(update func(*gcpCatalogServer)) {
	catalog.mu.Lock()
	defer catalog.mu.Unlock()
	update(catalog)
}

func (catalog *gcpCatalogServer) readCount() int {
	catalog.mu.Lock()
	defer catalog.mu.Unlock()
	return catalog.reads
}

func (catalog *gcpCatalogServer) lookup(cache *GCPCatalogCache) *GCPPriceLookup {
	return NewGCPPriceLookup(catalog.Client(), catalog.URL+"/v1/services/6F81-5844-456A/skus", GCPAuthentication{APIKey: gcpTestKey}, cache)
}

// googleAPIError is the error body Google APIs return.
func googleAPIError(status int, code, message, reason string) func(w http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{
			"code": status, "message": message, "status": code,
			"details": []any{map[string]any{"@type": "type.googleapis.com/google.rpc.ErrorInfo", "reason": reason, "domain": "googleapis.com"}},
		}})
	}
}

// A GKE node's rate is what Compute Engine bills its machine type: vCPUs and
// GiB at the series' rates for the region and capacity, a fraction of a vCPU
// for E2 shared-core types, one instance for f1-micro, and memory above a
// custom type's per-vCPU maximum at the extended rate. The expected rates are
// Google's published us-central1 prices for the predefined types.
func TestGCPVMPriceIsWhatComputeEngineBillsTheMachineType(t *testing.T) {
	catalog := newGCPCatalogServer(t, gcpUSCentral1SKUs)
	lookup := catalog.lookup(NewGCPCatalogCache(time.Hour))

	for _, tc := range []struct {
		machineType string
		spot        bool
		want        float64
	}{
		{"n2-standard-4", false, 0.194236},
		{"n2-standard-4", true, 0.116512},
		{"n1-standard-4", false, 0.189999},
		{"e2-micro", false, 0.008376428},
		{"c4d-standard-8", false, 0.377981797},
		{"f1-micro", false, 0.0076},
		// 2 vCPUs and 16 GiB at the custom rates, 4 GiB above 8 GiB per vCPU
		// at the extended rate.
		{"n2-custom-2-20480-ext", false, 2*0.03319155 + 16*0.00444885 + 4*0.00955},
		// N1 custom types have no series prefix and 6.5 GiB per vCPU.
		{"custom-2-15360-ext", false, 2*0.03319155 + 13*0.004446 + 2*0.00955},
	} {
		rate, err := lookup.VM(t.Context(), VM{Region: "us-central1", InstanceType: tc.machineType, Spot: tc.spot})
		require.NoError(t, err, tc.machineType)
		require.InDelta(t, tc.want, rate, 1e-9, "%s spot=%t", tc.machineType, tc.spot)
	}

	europe, err := lookup.VM(t.Context(), VM{Region: "europe-west1", InstanceType: "n2-standard-4"})
	require.ErrorIs(t, err, ErrRateMissing, "Belgium has a core rate but no memory rate")
	require.Zero(t, europe)
	for _, vm := range []VM{
		{Region: "us-central1", InstanceType: "n2d-standard-2"},     // two core rates for the region
		{Region: "us-central1", InstanceType: "c3-standard-4-lssd"}, // Local SSD is billed apart
		{Region: "us-central1", InstanceType: "m1-ultramem-40"},
		{Region: "us-central1", InstanceType: "e2-custom-micro-2048"},
		{InstanceType: "n2-standard-4"},
	} {
		_, err := lookup.VM(t.Context(), vm)
		require.ErrorIs(t, err, ErrRateMissing, "%+v", vm)
	}
	require.Equal(t, 1, catalog.readCount(), "one catalog read serves every machine type")
	catalog.set(func(c *gcpCatalogServer) {
		require.Len(t, c.requests, 2, "the catalog's two pages")
		for _, request := range c.requests {
			require.NotContains(t, request.URL.String(), gcpTestKey, "the API key travels only in its header")
		}
	})
}

// The catalog reports a rejected API key as a credentials failure and a key
// that may not call the Cloud Billing API as access denied, so the UI can say
// what to fix; the key never appears in the error.
func TestGCPCatalogFailuresSayWhetherTheKeyOrItsAccessFailed(t *testing.T) {
	for _, tc := range []struct {
		name     string
		fail     func(http.ResponseWriter)
		want     error
		wantText string
	}{
		{"invalid key", googleAPIError(http.StatusBadRequest, "INVALID_ARGUMENT", "API key not valid. Please pass a valid API key.", "API_KEY_INVALID"), ErrCredentials, "API key not valid"},
		{"API disabled", googleAPIError(http.StatusForbidden, "PERMISSION_DENIED", "Cloud Billing API has not been used in project 123 before or it is disabled.", "SERVICE_DISABLED"), ErrAccessDenied, "Cloud Billing API has not been used"},
		{"key restricted to other APIs", googleAPIError(http.StatusForbidden, "PERMISSION_DENIED", "Requests to this API cloudbilling.googleapis.com method are blocked.", "API_KEY_SERVICE_BLOCKED"), ErrAccessDenied, "are blocked"},
		{"service failure", googleAPIError(http.StatusServiceUnavailable, "UNAVAILABLE", "The service is currently unavailable.", ""), nil, "currently unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			catalog := newGCPCatalogServer(t, gcpUSCentral1SKUs)
			catalog.set(func(c *gcpCatalogServer) { c.failWith = tc.fail })
			_, err := catalog.lookup(NewGCPCatalogCache(time.Hour)).VM(t.Context(), VM{Region: "us-central1", InstanceType: "n2-standard-4"})
			require.Error(t, err)
			require.ErrorContains(t, err, tc.wantText)
			require.NotContains(t, err.Error(), gcpTestKey)
			if tc.want != nil {
				require.ErrorIs(t, err, tc.want)
				return
			}
			require.NotErrorIs(t, err, ErrCredentials)
			require.NotErrorIs(t, err, ErrAccessDenied)
		})
	}
}

// Go forwards custom headers when it follows a redirect to another host, so a
// redirect must not be followed: it would hand the API key to that host.
func TestGCPCatalogFollowsNoRedirect(t *testing.T) {
	var elsewhere atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { elsewhere.Add(1) }))
	t.Cleanup(other.Close)
	catalog := newGCPCatalogServer(t, gcpUSCentral1SKUs)
	catalog.set(func(c *gcpCatalogServer) {
		c.failWith = func(w http.ResponseWriter) {
			w.Header().Set("Location", other.URL+"/v1/services/6F81-5844-456A/skus")
			w.WriteHeader(http.StatusFound)
		}
	})

	_, err := catalog.lookup(NewGCPCatalogCache(time.Hour)).VM(t.Context(), VM{Region: "us-central1", InstanceType: "n2-standard-4"})
	require.Error(t, err)
	require.Zero(t, elsewhere.Load(), "the API key must not reach another host")
}

// The catalog has no filter, so each read is the whole Compute Engine price
// list: one read serves every lookup for the same key until it is stale, and
// a stale catalog keeps serving while a newer read runs.
func TestGCPCatalogIsReadOncePerKeyAndRefreshedBehindStaleRates(t *testing.T) {
	catalog := newGCPCatalogServer(t, gcpUSCentral1SKUs)
	cache := NewGCPCatalogCache(time.Hour)
	now := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	var clock sync.Mutex
	cache.now = func() time.Time { clock.Lock(); defer clock.Unlock(); return now }
	advance := func(d time.Duration) { clock.Lock(); defer clock.Unlock(); now = now.Add(d) }
	vm := VM{Region: "us-central1", InstanceType: "f1-micro"}

	for range 3 {
		rate, err := catalog.lookup(cache).VM(t.Context(), vm)
		require.NoError(t, err)
		require.InDelta(t, 0.0076, rate, 1e-12)
	}
	require.Equal(t, 1, catalog.readCount())

	// Another key reads its own catalog, which the server refuses.
	other := NewGCPPriceLookup(catalog.Client(), catalog.URL+"/v1/services/6F81-5844-456A/skus", GCPAuthentication{APIKey: "other-key"}, cache)
	_, err := other.VM(t.Context(), vm)
	require.Error(t, err, "another key is not served this key's catalog")
	require.Equal(t, 2, catalog.readCount())

	// The price changes, and the saved catalog goes stale: the stale rate
	// answers at once while one newer read runs, and then the new rate answers.
	catalog.set(func(c *gcpCatalogServer) {
		c.pages = [][]map[string]any{{gcpSKU("Micro Instance with burstable CPU running in Americas", "F1Micro", "OnDemand", "h", 8000000)}}
	})
	advance(time.Hour)
	rate, err := catalog.lookup(cache).VM(t.Context(), vm)
	require.NoError(t, err)
	require.InDelta(t, 0.0076, rate, 1e-12, "the stale rate answers while the refresh runs")
	require.Eventually(t, func() bool {
		rate, err := catalog.lookup(cache).VM(t.Context(), vm)
		return err == nil && rate == 0.008
	}, 5*time.Second, 10*time.Millisecond)
	require.Equal(t, 3, catalog.readCount())

	// A refresh the key is refused for drops the saved rates, so the failure
	// reaches the next lookup instead of rates the key can no longer read.
	catalog.set(func(c *gcpCatalogServer) {
		c.failWith = googleAPIError(http.StatusForbidden, "PERMISSION_DENIED", "Permission denied on the service.", "SERVICE_DISABLED")
	})
	advance(time.Hour)
	rate, err = catalog.lookup(cache).VM(t.Context(), vm)
	require.NoError(t, err)
	require.InDelta(t, 0.008, rate, 1e-12, "the stale rate answers while the refresh runs")
	require.Eventually(t, func() bool {
		_, err := catalog.lookup(cache).VM(t.Context(), vm)
		return err != nil
	}, 5*time.Second, 10*time.Millisecond)
	_, err = catalog.lookup(cache).VM(t.Context(), vm)
	require.ErrorIs(t, err, ErrAccessDenied)
}

// A failed read is not retried for a minute, even before any read has
// succeeded: a report looks up each machine type in turn, and each lookup
// must not send the whole catalog request again.
func TestGCPCatalogWaitsBeforeReadingAgainAfterAFailedRead(t *testing.T) {
	catalog := newGCPCatalogServer(t, gcpUSCentral1SKUs)
	cache := NewGCPCatalogCache(time.Hour)
	now := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	var clock sync.Mutex
	cache.now = func() time.Time { clock.Lock(); defer clock.Unlock(); return now }
	advance := func(d time.Duration) { clock.Lock(); defer clock.Unlock(); now = now.Add(d) }
	machines := []VM{{Region: "us-central1", InstanceType: "n2-standard-4"}, {Region: "us-central1", InstanceType: "e2-micro"}}

	catalog.set(func(c *gcpCatalogServer) {
		c.failWith = googleAPIError(http.StatusServiceUnavailable, "UNAVAILABLE", "The service is currently unavailable.", "")
	})
	for _, vm := range machines {
		_, err := catalog.lookup(cache).VM(t.Context(), vm)
		require.ErrorContains(t, err, "currently unavailable")
		require.NotErrorIs(t, err, ErrPricesLoading)
	}
	require.Equal(t, 1, catalog.readCount(), "a failed read is not repeated for the next machine type")

	// A key the catalog refuses waits too.
	catalog.set(func(c *gcpCatalogServer) {
		c.failWith = googleAPIError(http.StatusBadRequest, "INVALID_ARGUMENT", "API key not valid. Please pass a valid API key.", "API_KEY_INVALID")
	})
	advance(time.Minute)
	for _, vm := range machines {
		_, err := catalog.lookup(cache).VM(t.Context(), vm)
		require.ErrorIs(t, err, ErrCredentials)
	}
	require.Equal(t, 2, catalog.readCount())

	catalog.set(func(c *gcpCatalogServer) { c.failWith = nil })
	advance(time.Minute)
	rate, err := catalog.lookup(cache).VM(t.Context(), VM{Region: "us-central1", InstanceType: "f1-micro"})
	require.NoError(t, err)
	require.InDelta(t, 0.0076, rate, 1e-12)
	require.Equal(t, 3, catalog.readCount())
}

// A caller's deadline (10 s for a node estimate) is shorter than a full
// catalog read can take, so the read runs on after the caller gives up, and
// the next lookup uses it instead of starting over.
// The cost report loads a GCP key's whole catalog before listing pods: a
// catalog still loading is pending, and once loaded it prices every VM
// without another read.
func TestGCPPriceListLoadsAheadOfItsVMLookups(t *testing.T) {
	catalog := newGCPCatalogServer(t, gcpUSCentral1SKUs)
	hold := make(chan struct{})
	var release sync.Once
	t.Cleanup(func() { release.Do(func() { close(hold) }) })
	catalog.set(func(c *gcpCatalogServer) { c.holdReads = hold })
	cache := NewGCPCatalogCache(time.Hour)

	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	require.ErrorIs(t, catalog.lookup(cache).LoadPrices(ctx), ErrPricesLoading)

	release.Do(func() { close(hold) })
	require.NoError(t, catalog.lookup(cache).LoadPrices(t.Context()))
	rate, err := catalog.lookup(cache).VM(t.Context(), VM{Region: "us-central1", InstanceType: "f1-micro"})
	require.NoError(t, err)
	require.InDelta(t, 0.0076, rate, 1e-12)
	require.Equal(t, 1, catalog.readCount())
}

func TestGCPCatalogReadOutlivesTheCallerThatStartedIt(t *testing.T) {
	catalog := newGCPCatalogServer(t, gcpUSCentral1SKUs)
	hold := make(chan struct{})
	var release sync.Once
	t.Cleanup(func() { release.Do(func() { close(hold) }) })
	catalog.set(func(c *gcpCatalogServer) { c.holdReads = hold })
	cache := NewGCPCatalogCache(time.Hour)
	vm := VM{Region: "us-central1", InstanceType: "f1-micro"}

	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	_, err := catalog.lookup(cache).VM(ctx, vm)
	require.ErrorIs(t, err, ErrPricesLoading, "a read still running is pending, not a failure")
	require.ErrorIs(t, err, context.DeadlineExceeded)

	release.Do(func() { close(hold) })
	rate, err := catalog.lookup(cache).VM(t.Context(), vm)
	require.NoError(t, err)
	require.InDelta(t, 0.0076, rate, 1e-12)
	require.Equal(t, 1, catalog.readCount(), "the second lookup waits for the read already running")
}
