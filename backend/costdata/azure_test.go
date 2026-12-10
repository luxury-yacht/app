package costdata

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

// azureRetailRow is one row of the Retail Prices API as prices.azure.com
// returns it for a VM size in a region.
func azureRetailRow(product, sku string, price float64) map[string]any {
	return map[string]any{
		"currencyCode": "USD", "retailPrice": price, "unitPrice": price,
		"armRegionName": "eastus", "armSkuName": "Standard_D4s_v3",
		"productName": product, "skuName": sku, "meterName": sku,
		"serviceName": "Virtual Machines", "type": "Consumption", "unitOfMeasure": "1 Hour",
	}
}

// azureRetailServer answers the Retail Prices API from pages of rows. Each
// page but the last links to the next page on the same endpoint.
func azureRetailServer(t *testing.T, pages ...[]map[string]any) (*httptest.Server, *[]string) {
	t.Helper()
	var filters []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		if r.URL.Path != "/api/retail/prices" || query.Get("api-version") == "" {
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		filters = append(filters, query.Get("$filter"))
		page := 0
		if skip := query.Get("$skip"); skip != "" {
			page = len(skip)
		}
		body := map[string]any{"Items": pages[page], "NextPageLink": nil}
		if page+1 < len(pages) {
			next := *r.URL
			next.Scheme, next.Host = "http", r.Host
			values := next.Query()
			values.Set("$skip", values.Get("$skip")+"1")
			next.RawQuery = values.Encode()
			body["NextPageLink"] = next.String()
		}
		_ = json.NewEncoder(w).Encode(body)
	}))
	t.Cleanup(server.Close)
	return server, &filters
}

func TestAzureVMPriceIsTheLinuxRateForTheCapacityAcrossPages(t *testing.T) {
	server, filters := azureRetailServer(t,
		[]map[string]any{
			azureRetailRow("Virtual Machines DSv3 Series Windows", "D4s v3", 0.376),
			azureRetailRow("Virtual Machines DSv3 Series Windows", "D4s v3 Spot", 0.075501),
			azureRetailRow("Virtual Machines DSv3 Series", "D4s v3 Spot", 0.038554),
		},
		[]map[string]any{
			azureRetailRow("Virtual Machines DSv3 Series", "D4s v3 Low Priority", 0.038),
			azureRetailRow("DSv3 Series Cloud Services", "D4s v3", 0.25),
			azureRetailRow("DSv3 Series Dedicated Host", "D4s v3", 0.5),
			azureRetailRow("Virtual Machines DSv3 Series", "D4s v3", 0.192),
		},
	)
	lookup := NewAzurePriceLookup(server.Client(), server.URL+"/api/retail/prices")

	price, err := lookup.VM(t.Context(), VM{Region: "eastus", InstanceType: "Standard_D4s_v3"})
	require.NoError(t, err)
	require.Equal(t, 0.192, price)
	require.Len(t, *filters, 2, "the second page must be read")
	require.Equal(t,
		"serviceName eq 'Virtual Machines' and priceType eq 'Consumption' and armRegionName eq 'eastus' and armSkuName eq 'Standard_D4s_v3'",
		(*filters)[0])

	// Spot capacity is the Linux Spot row of the same size and region.
	price, err = lookup.VM(t.Context(), VM{Region: "eastus", InstanceType: "Standard_D4s_v3", Spot: true})
	require.NoError(t, err)
	require.Equal(t, 0.038554, price)
}

func TestAzureVMPriceNeedsOneLinuxPayAsYouGoRate(t *testing.T) {
	for name, rows := range map[string][]map[string]any{
		"only Windows and Spot rows": {
			azureRetailRow("Virtual Machines DSv3 Series Windows", "D4s v3", 0.376),
			azureRetailRow("Virtual Machines DSv3 Series", "D4s v3 Spot", 0.038554),
		},
		"conflicting rates": {
			azureRetailRow("Virtual Machines DSv3 Series", "D4s v3", 0.192),
			azureRetailRow("Virtual Machines DSv3 Series Linux", "D4s v3", 0.2),
		},
		"a negative rate": {
			azureRetailRow("Virtual Machines DSv3 Series", "D4s v3", -1),
		},
	} {
		server, _ := azureRetailServer(t, rows)
		_, err := NewAzurePriceLookup(server.Client(), server.URL+"/api/retail/prices").VM(t.Context(), VM{Region: "eastus", InstanceType: "Standard_D4s_v3"})
		require.ErrorIs(t, err, ErrRateMissing, name)
	}
}

func TestAzureVMPriceFollowsNoPageLinkOffTheEndpoint(t *testing.T) {
	var elsewhere atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		elsewhere.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{"Items": []map[string]any{azureRetailRow("Virtual Machines DSv3 Series", "D4s v3", 0.01)}})
	}))
	t.Cleanup(other.Close)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"Items": []map[string]any{}, "NextPageLink": other.URL + "/api/retail/prices?$skip=1000"})
	}))
	t.Cleanup(server.Close)

	_, err := NewAzurePriceLookup(server.Client(), server.URL+"/api/retail/prices").VM(t.Context(), VM{Region: "eastus", InstanceType: "Standard_D4s_v3"})
	require.Error(t, err)
	require.NotErrorIs(t, err, ErrRateMissing, "a bad page link is a failed request, not a missing rate")
	require.Zero(t, elsewhere.Load())

	failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "busy", http.StatusTooManyRequests)
	}))
	t.Cleanup(failing.Close)
	_, err = NewAzurePriceLookup(failing.Client(), failing.URL+"/api/retail/prices").VM(t.Context(), VM{Region: "eastus", InstanceType: "Standard_D4s_v3"})
	require.Error(t, err)
	require.NotErrorIs(t, err, ErrRateMissing)
}
