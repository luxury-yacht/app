package costdata

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// GCPComputeSKUsURL lists Compute Engine's SKUs in the Cloud Billing Catalog.
const GCPComputeSKUsURL = "https://cloudbilling.googleapis.com/v1/services/6F81-5844-456A/skus"

const (
	gcpCatalogPageSize = 5000
	// gcpCatalogMaxPages bounds one read; the catalog is about seven pages.
	gcpCatalogMaxPages = 100
	// maxGCPCatalogPageBytes bounds one page; a full page is about 7 MB.
	maxGCPCatalogPageBytes = 64 << 20
	// gibPerGB converts a rate per GB (10^9 bytes) into a rate per GiB, the
	// unit machine type memory is sold in. Most memory SKUs bill per GiB.
	gibPerGB = float64(1<<30) / 1e9
)

// GCPAuthentication is what a GCP provider's price requests carry: an API key
// for the public Cloud Billing Catalog.
type GCPAuthentication struct {
	APIKey string
}

// GCPPriceLookup prices Compute Engine VMs at their public list prices.
type GCPPriceLookup struct {
	client   *http.Client
	endpoint string
	apiKey   string
	catalogs *GCPCatalogCache
}

// NewGCPPriceLookup reads the catalog at endpoint, normally
// GCPComputeSKUsURL, with client, keeping reads in catalogs. The lookup never
// follows a redirect: Go forwards the API key header to the new host.
func NewGCPPriceLookup(client *http.Client, endpoint string, auth GCPAuthentication, catalogs *GCPCatalogCache) *GCPPriceLookup {
	noRedirects := *client
	noRedirects.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &GCPPriceLookup{client: &noRedirects, endpoint: endpoint, apiKey: auth.APIKey, catalogs: catalogs}
}

// VM returns what Compute Engine bills a Linux VM of the machine type in the
// region per hour, in USD: on demand, or at the current Spot rates.
func (lookup *GCPPriceLookup) VM(ctx context.Context, vm VM) (float64, error) {
	if vm.Region == "" {
		return 0, fmt.Errorf("%w: a GCP price needs the node's region", ErrRateMissing)
	}
	charges, err := gcpMachineCharges(vm.InstanceType)
	if err != nil {
		return 0, err
	}
	rates, err := lookup.catalogs.rates(ctx, lookup.apiKey, lookup.readCatalog)
	if err != nil {
		return 0, err
	}
	return rates.price(charges, vm.Region, vm.Spot)
}

// LoadPrices reads the key's whole catalog, as any VM lookup would, so a
// caller can learn the catalog is still loading or refused before doing other
// work for it.
func (lookup *GCPPriceLookup) LoadPrices(ctx context.Context) error {
	_, err := lookup.catalogs.rates(ctx, lookup.apiKey, lookup.readCatalog)
	return err
}

// gcpRateKey names one hourly rate: a catalog resource such as "N2 Core" in a
// region, on demand or Spot.
type gcpRateKey struct {
	resource string
	region   string
	spot     bool
}

// gcpRates are the catalog's hourly USD rates per vCPU, GiB, or instance. A
// key the catalog lists at different rates keeps them all and prices nothing.
type gcpRates map[gcpRateKey][]float64

func (rates gcpRates) price(charges []gcpCharge, region string, spot bool) (float64, error) {
	total := 0.0
	for _, charge := range charges {
		rate, err := singleHourlyRate(rates[gcpRateKey{resource: charge.resource, region: region, spot: spot}])
		if err != nil {
			return 0, fmt.Errorf("%s in %s: %w", charge.resource, region, err)
		}
		total += charge.quantity * rate
	}
	return total, nil
}

type gcpCatalogPage struct {
	SKUs          []gcpCatalogSKU `json:"skus"`
	NextPageToken string          `json:"nextPageToken"`
}

type gcpCatalogSKU struct {
	Description string `json:"description"`
	Category    struct {
		ResourceFamily string `json:"resourceFamily"`
		UsageType      string `json:"usageType"`
	} `json:"category"`
	ServiceRegions []string `json:"serviceRegions"`
	PricingInfo    []struct {
		PricingExpression gcpPricingExpression `json:"pricingExpression"`
	} `json:"pricingInfo"`
}

type gcpPricingExpression struct {
	UsageUnit   string `json:"usageUnit"`
	TieredRates []struct {
		UnitPrice gcpMoney `json:"unitPrice"`
	} `json:"tieredRates"`
}

// gcpMoney is google.type.Money: whole units (an int64 as a JSON string) and
// billionths of a unit.
type gcpMoney struct {
	CurrencyCode string `json:"currencyCode"`
	Units        string `json:"units"`
	Nanos        int64  `json:"nanos"`
}

// add keeps a SKU's rate when it is a single-tier hourly USD rate for VM
// compute, on demand or Spot, in each region the SKU serves.
func (rates gcpRates) add(sku gcpCatalogSKU) {
	resource, named := gcpSKUResource(sku.Description)
	usage := sku.Category.UsageType
	if !named || sku.Category.ResourceFamily != "Compute" || (usage != "OnDemand" && usage != "Preemptible") || len(sku.PricingInfo) != 1 {
		return
	}
	rate, hourly := sku.PricingInfo[0].PricingExpression.hourlyRate()
	if !hourly {
		return
	}
	for _, region := range sku.ServiceRegions {
		key := gcpRateKey{resource: resource, region: region, spot: usage == "Preemptible"}
		rates[key] = append(rates[key], rate)
	}
}

// gcpSKUResource is the resource a SKU description bills, such as "N2 Core"
// for "Spot Preemptible N2 Instance Core running in Americas": without the
// capacity, the place, or the word "Instance", which the catalog spells
// inconsistently between on-demand and Spot SKUs.
func gcpSKUResource(description string) (string, bool) {
	name, _, placed := strings.Cut(description, " running in ")
	if !placed {
		return "", false
	}
	words := strings.Fields(strings.TrimPrefix(name, "Spot Preemptible "))
	return strings.Join(slices.DeleteFunc(words, func(word string) bool { return word == "Instance" }), " "), true
}

// hourlyRate is the USD rate per vCPU-, GiB-, or instance-hour.
func (expression gcpPricingExpression) hourlyRate() (float64, bool) {
	if len(expression.TieredRates) != 1 {
		return 0, false
	}
	price, ok := expression.TieredRates[0].UnitPrice.usd()
	if !ok {
		return 0, false
	}
	switch expression.UsageUnit {
	case "h", "GiBy.h":
		return price, true
	case "GBy.h":
		return price * gibPerGB, true
	default:
		return 0, false
	}
}

func (money gcpMoney) usd() (float64, bool) {
	if money.CurrencyCode != "USD" {
		return 0, false
	}
	units := int64(0)
	if money.Units != "" {
		var err error
		if units, err = strconv.ParseInt(money.Units, 10, 64); err != nil {
			return 0, false
		}
	}
	amount := float64(units) + float64(money.Nanos)/1e9
	return amount, amount >= 0 && !math.IsInf(amount, 0)
}

// readCatalog reads every page of the catalog into rates.
func (lookup *GCPPriceLookup) readCatalog(ctx context.Context) (gcpRates, error) {
	rates := gcpRates{}
	token := ""
	for range gcpCatalogMaxPages {
		page, err := lookup.readPage(ctx, token)
		if err != nil {
			return nil, err
		}
		for _, sku := range page.SKUs {
			rates.add(sku)
		}
		if page.NextPageToken == "" {
			return rates, nil
		}
		token = page.NextPageToken
	}
	return nil, fmt.Errorf("the Cloud Billing Catalog listed more than %d pages", gcpCatalogMaxPages)
}

// readPage reads one page from the fixed endpoint. The API key goes only in
// its header, so no URL in an error can carry it.
func (lookup *GCPPriceLookup) readPage(ctx context.Context, token string) (gcpCatalogPage, error) {
	endpoint, err := url.Parse(lookup.endpoint)
	if err != nil {
		return gcpCatalogPage{}, err
	}
	query := endpoint.Query()
	query.Set("pageSize", strconv.Itoa(gcpCatalogPageSize))
	if token != "" {
		query.Set("pageToken", token)
	}
	endpoint.RawQuery = query.Encode()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return gcpCatalogPage{}, err
	}
	request.Header.Set("X-Goog-Api-Key", lookup.apiKey)
	response, err := lookup.client.Do(request)
	if err != nil {
		return gcpCatalogPage{}, err
	}
	defer response.Body.Close()
	body := io.LimitReader(response.Body, maxGCPCatalogPageBytes)
	if response.StatusCode != http.StatusOK {
		return gcpCatalogPage{}, gcpCatalogError(response, body)
	}
	var page gcpCatalogPage
	if err := json.NewDecoder(body).Decode(&page); err != nil {
		return gcpCatalogPage{}, fmt.Errorf("the Cloud Billing Catalog returned an unreadable page: %w", err)
	}
	return page, nil
}

// googleAPIErrorReply is the error body Google APIs return.
type googleAPIErrorReply struct {
	Error struct {
		Message string            `json:"message"`
		Details []googleErrorInfo `json:"details"`
	} `json:"error"`
}

// googleErrorInfo is a google.rpc.ErrorInfo detail; Reason is machine-readable.
type googleErrorInfo struct {
	Reason string `json:"reason"`
}

// gcpCatalogError marks a reply the provider's API key caused: a key Google
// rejects is a credentials failure, and a key that may not call the Cloud
// Billing API (API disabled, or the key restricted) is denied access.
func gcpCatalogError(response *http.Response, body io.Reader) error {
	var reply googleAPIErrorReply
	_ = json.NewDecoder(body).Decode(&reply)
	err := fmt.Errorf("the Cloud Billing Catalog returned %s", response.Status)
	if reply.Error.Message != "" {
		err = fmt.Errorf("%w: %s", err, reply.Error.Message)
	}
	rejectedKey := slices.ContainsFunc(reply.Error.Details, func(detail googleErrorInfo) bool { return detail.Reason == "API_KEY_INVALID" })
	switch {
	case response.StatusCode == http.StatusUnauthorized || rejectedKey:
		return fmt.Errorf("%w: %w", ErrCredentials, err)
	case response.StatusCode == http.StatusForbidden:
		return fmt.Errorf("%w: %w", ErrAccessDenied, err)
	default:
		return err
	}
}
