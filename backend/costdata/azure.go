package costdata

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// AzureRetailPricesURL is Microsoft's public Retail Prices API, which needs
// no sign-in.
const AzureRetailPricesURL = "https://prices.azure.com/api/retail/prices"

const azureRetailPricesAPIVersion = "2023-01-01-preview"

// azureExcludedProducts are products whose rows share VM size names with
// pay-as-you-go VMs but bill other capacity.
var azureExcludedProducts = []string{"Windows", "Cloud Services", "CloudServices", "Dedicated Host", "DedicatedHost"}

// azureExcludedSKUs are discounted, evictable capacity.
var azureExcludedSKUs = []string{"Spot", "Low Priority"}

// AzurePriceLookup reads Azure's public retail prices.
type AzurePriceLookup struct {
	client   *http.Client
	endpoint string
}

// NewAzurePriceLookup reads prices from endpoint, normally
// AzureRetailPricesURL, with client.
func NewAzurePriceLookup(client *http.Client, endpoint string) *AzurePriceLookup {
	return &AzurePriceLookup{client: client, endpoint: endpoint}
}

type azureRetailPage struct {
	Items        []azureRetailPrice `json:"Items"`
	NextPageLink string             `json:"NextPageLink"`
}

type azureRetailPrice struct {
	CurrencyCode  string  `json:"currencyCode"`
	RetailPrice   float64 `json:"retailPrice"`
	ArmRegionName string  `json:"armRegionName"`
	ArmSkuName    string  `json:"armSkuName"`
	ProductName   string  `json:"productName"`
	SkuName       string  `json:"skuName"`
	Type          string  `json:"type"`
	UnitOfMeasure string  `json:"unitOfMeasure"`
}

// linuxPayAsYouGo reports whether the row is the Linux pay-as-you-go hourly
// USD rate of the VM size in the region.
func (price azureRetailPrice) linuxPayAsYouGo(region, size string) bool {
	return price.Type == "Consumption" && price.UnitOfMeasure == "1 Hour" && price.CurrencyCode == "USD" &&
		strings.EqualFold(price.ArmRegionName, region) && strings.EqualFold(price.ArmSkuName, size) &&
		!slices.ContainsFunc(azureExcludedProducts, func(product string) bool { return strings.Contains(price.ProductName, product) }) &&
		!slices.ContainsFunc(azureExcludedSKUs, func(sku string) bool { return strings.Contains(price.SkuName, sku) })
}

// VM returns the public Linux pay-as-you-go rate of an Azure VM size in a
// region, in USD per hour.
func (lookup *AzurePriceLookup) VM(ctx context.Context, region, size string) (float64, error) {
	endpoint, err := url.Parse(lookup.endpoint)
	if err != nil {
		return 0, err
	}
	query := endpoint.Query()
	query.Set("api-version", azureRetailPricesAPIVersion)
	query.Set("$filter", fmt.Sprintf(
		"serviceName eq 'Virtual Machines' and priceType eq 'Consumption' and armRegionName eq '%s' and armSkuName eq '%s'",
		odataString(region), odataString(size)))
	page := *endpoint
	page.RawQuery = query.Encode()
	var rates []float64
	for next := &page; next != nil; {
		result, err := lookup.readPage(ctx, next)
		if err != nil {
			return 0, err
		}
		for _, price := range result.Items {
			if price.linuxPayAsYouGo(region, size) {
				rates = append(rates, price.RetailPrice)
			}
		}
		if next, err = nextAzurePage(endpoint, result.NextPageLink); err != nil {
			return 0, err
		}
	}
	return singleHourlyRate(rates)
}

func (lookup *AzurePriceLookup) readPage(ctx context.Context, page *url.URL) (azureRetailPage, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, page.String(), nil)
	if err != nil {
		return azureRetailPage{}, err
	}
	response, err := lookup.client.Do(request)
	if err != nil {
		return azureRetailPage{}, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return azureRetailPage{}, fmt.Errorf("the Azure retail price list returned %s", response.Status)
	}
	var result azureRetailPage
	if err := json.NewDecoder(response.Body).Decode(&result); err != nil {
		return azureRetailPage{}, fmt.Errorf("the Azure retail price list returned an unreadable page: %w", err)
	}
	return result, nil
}

// nextAzurePage follows a page link only on the endpoint itself, so a reply
// cannot send the lookup to another host.
func nextAzurePage(endpoint *url.URL, link string) (*url.URL, error) {
	if link == "" {
		return nil, nil
	}
	next, err := url.Parse(link)
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(next.Scheme, endpoint.Scheme) || !strings.EqualFold(next.Hostname(), endpoint.Hostname()) ||
		urlPort(next) != urlPort(endpoint) || next.Path != endpoint.Path {
		return nil, fmt.Errorf("the Azure retail price list linked a page outside %s", endpoint.Redacted())
	}
	return next, nil
}

// urlPort is the URL's port, with the scheme's default when it names none:
// Azure's page links spell out :443.
func urlPort(u *url.URL) string {
	if port := u.Port(); port != "" {
		return port
	}
	if strings.EqualFold(u.Scheme, "https") {
		return "443"
	}
	return "80"
}

// odataString escapes a value for an OData string literal.
func odataString(value string) string {
	return strings.ReplaceAll(value, "'", "''")
}

// singleHourlyRate is the one rate the rows agree on.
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
