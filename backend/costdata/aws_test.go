package costdata

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// awsVMPrice opens a lookup for the provider and prices one EC2 instance
// type, as a node estimate does.
func awsVMPrice(ctx context.Context, auth AWSAuthentication, region, instanceType string) (float64, error) {
	lookup, err := NewAWSPriceLookup(ctx, auth)
	if err != nil {
		return 0, err
	}
	return lookup.VM(ctx, VM{Region: region, InstanceType: instanceType})
}

// TestAWSSpotPriceIsTheZonesCurrentLinuxPrice asks the node's own region for
// the current Linux Spot price in its availability zone, signed with the
// provider's temporary credentials.
func TestAWSSpotPriceIsTheZonesCurrentLinuxPrice(t *testing.T) {
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(t.TempDir(), "config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(t.TempDir(), "credentials"))
	var forms []url.Values
	var formsMu sync.Mutex
	denied := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		err := r.ParseForm()
		formsMu.Lock()
		forms = append(forms, r.PostForm)
		formsMu.Unlock()
		if err != nil || r.Method != http.MethodPost ||
			!strings.Contains(r.Header.Get("Authorization"), "Credential=TESTKEY/") ||
			!strings.Contains(r.Header.Get("Authorization"), "/us-west-2/ec2/aws4_request") ||
			!strings.Contains(r.Header.Get("Authorization"), "x-amz-security-token") ||
			r.Header.Get("X-Amz-Security-Token") != "fixture-session" {
			http.Error(w, "unsigned, wrong region, or no session token", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "text/xml")
		if denied {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`<Response><Errors><Error><Code>UnauthorizedOperation</Code><Message>You are not authorized to perform: ec2:DescribeSpotPriceHistory</Message></Error></Errors><RequestID>r</RequestID></Response>`))
			return
		}
		_, _ = w.Write([]byte(`<DescribeSpotPriceHistoryResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><requestId>r</requestId><spotPriceHistorySet>` +
			`<item><availabilityZone>us-west-2a</availabilityZone><instanceType>m5.large</instanceType><productDescription>Linux/UNIX</productDescription><spotPrice>0.041000</spotPrice><timestamp>2026-12-09T08:00:00.000Z</timestamp></item>` +
			`<item><availabilityZone>us-west-2a</availabilityZone><instanceType>m5.large</instanceType><productDescription>Linux/UNIX</productDescription><spotPrice>0.035400</spotPrice><timestamp>2026-12-10T07:00:00.000Z</timestamp></item>` +
			`</spotPriceHistorySet><nextToken/></DescribeSpotPriceHistoryResponse>`))
	}))
	t.Cleanup(server.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	lookup, err := NewAWSPriceLookup(ctx, AWSAuthentication{AccessKey: &AWSAccessKey{
		AccessKeyID: "TESTKEY", SecretAccessKey: "fixture-secret", SessionToken: "fixture-session",
	}})
	require.NoError(t, err)
	lookup.ec2Endpoint = func(string) string { return server.URL }

	price, err := lookup.VM(ctx, VM{Region: "us-west-2", Zone: "us-west-2a", InstanceType: "m5.large", Spot: true})
	require.NoError(t, err)
	require.Equal(t, 0.0354, price, "the latest price change is the current price")
	require.Len(t, forms, 1)
	require.Equal(t, "DescribeSpotPriceHistory", forms[0].Get("Action"))
	require.Equal(t, "us-west-2a", forms[0].Get("AvailabilityZone"))
	require.Equal(t, "m5.large", forms[0].Get("InstanceType.1"))
	require.Equal(t, "Linux/UNIX", forms[0].Get("ProductDescription.1"))

	_, err = lookup.VM(ctx, VM{Region: "us-west-2", InstanceType: "m5.large", Spot: true})
	require.ErrorIs(t, err, ErrRateMissing, "a Spot node without a zone has no Spot price")
	require.Len(t, forms, 1, "no request is made without a zone")

	// The region label names the endpoint's host, so a label that is not a
	// host label must not send the signed request anywhere.
	_, err = lookup.VM(ctx, VM{Region: "evil.example/x", Zone: "us-west-2a", InstanceType: "m5.large", Spot: true})
	require.ErrorIs(t, err, ErrRateMissing)
	require.Len(t, forms, 1, "no request is made for a region that is not a host label")

	denied = true
	_, err = lookup.VM(ctx, VM{Region: "us-west-2", Zone: "us-west-2a", InstanceType: "m5.large", Spot: true})
	require.ErrorIs(t, err, ErrAccessDenied)
	require.ErrorContains(t, err, "ec2:DescribeSpotPriceHistory")
}

func TestAWSOnDemandEC2PriceSignsPagedQueriesWithTheNamedProfile(t *testing.T) {
	credentials := filepath.Join(t.TempDir(), "credentials")
	require.NoError(t, os.WriteFile(credentials, []byte("[test-pricing]\naws_access_key_id = TESTPRICINGKEY\naws_secret_access_key = test-only-secret\n"), 0o600))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", credentials)
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(t.TempDir(), "config"))
	var queries []string
	var queriesMu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			ServiceCode string
			NextToken   string
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		if request.ServiceCode != "AmazonEC2" || !strings.Contains(r.Header.Get("Authorization"), "Credential=TESTPRICINGKEY/") {
			http.Error(w, "missing EC2 service or profile signature", http.StatusForbidden)
			return
		}
		queriesMu.Lock()
		queries = append(queries, request.NextToken)
		queriesMu.Unlock()
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")
		if request.NextToken == "" {
			_, _ = w.Write([]byte(`{"PriceList":[],"NextToken":"page-two"}`))
			return
		}
		_, _ = w.Write([]byte(`{"PriceList":["{\"terms\":{\"OnDemand\":{\"term\":{\"priceDimensions\":{\"rate\":{\"unit\":\"Hrs\",\"beginRange\":\"0\",\"endRange\":\"Inf\",\"pricePerUnit\":{\"USD\":\"0.0416\"}}}}}}}"]}`))
	}))
	t.Cleanup(server.Close)
	t.Setenv("AWS_ENDPOINT_URL_PRICING", server.URL)

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	price, err := awsVMPrice(ctx, AWSAuthentication{Profile: "test-pricing"}, "us-east-1", "c6a.large")
	require.NoError(t, err)
	require.Equal(t, 0.0416, price)
	queriesMu.Lock()
	defer queriesMu.Unlock()
	require.Equal(t, []string{"", "page-two"}, queries)
}

func TestEC2ListPriceLooksUpRegionalHourlyOnDemandCompute(t *testing.T) {
	var received map[string]string
	query := func(_ context.Context, filters map[string]string) ([]string, error) {
		received = filters
		return []string{`{"terms":{"Reserved":{"term":{"priceDimensions":{"rate":{"unit":"Hrs","pricePerUnit":{"USD":"0.005"}}}}},"OnDemand":{"term":{"priceDimensions":{"storage":{"unit":"GB-Mo","beginRange":"0","endRange":"Inf","pricePerUnit":{"USD":"0.12"}},"compute":{"unit":"Hrs","beginRange":"0","endRange":"Inf","pricePerUnit":{"USD":"0.0416"}}}}}}}`}, nil
	}
	price, err := ec2ListPrice(t.Context(), query, "us-west-2", "t3.medium")
	require.NoError(t, err)
	require.Equal(t, 0.0416, price)
	require.Subset(t, received, map[string]string{
		"regionCode": "us-west-2", "instanceType": "t3.medium", "tenancy": "Shared", "operatingSystem": "Linux",
	})
}

func TestEC2ListPriceReportsMissingRate(t *testing.T) {
	query := func(context.Context, map[string]string) ([]string, error) { return nil, nil }
	_, err := ec2ListPrice(t.Context(), query, "us-west-2", "t3.medium")
	require.ErrorIs(t, err, ErrRateMissing)
}

func TestPricingFailuresSayWhetherCredentialsOrPermissionsFailed(t *testing.T) {
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(t.TempDir(), "config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(t.TempDir(), "credentials"))
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")
		w.Header().Set("X-Amzn-ErrorType", "AccessDeniedException")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"__type":"AccessDeniedException","message":"not authorized to perform: pricing:GetProducts"}`))
	}))
	t.Cleanup(server.Close)
	t.Setenv("AWS_ENDPOINT_URL_PRICING", server.URL)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	_, err := awsVMPrice(ctx, AWSAuthentication{Profile: "missing"}, "us-east-1", "c6a.large")
	require.ErrorIs(t, err, ErrCredentials)
	require.Zero(t, requests.Load(), "a provider without credentials must not reach AWS")

	key := &AWSAccessKey{AccessKeyID: "TESTKEY", SecretAccessKey: "fixture-secret"}
	_, err = awsVMPrice(ctx, AWSAuthentication{AccessKey: key}, "us-east-1", "c6a.large")
	require.ErrorIs(t, err, ErrAccessDenied)
	require.ErrorContains(t, err, "pricing:GetProducts")
	require.NotErrorIs(t, err, ErrCredentials)
}

func TestStaticAccessKeySignsFargatePricingWithSessionToken(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Authorization"), "Credential=TESTKEY/") || r.Header.Get("X-Amz-Security-Token") != "fixture-session" {
			http.Error(w, "request did not use the chosen temporary AWS credentials", http.StatusForbidden)
			return
		}
		var request struct {
			ServiceCode string
			Filters     []struct{ Field, Value string }
		}
		if json.NewDecoder(r.Body).Decode(&request) != nil || request.ServiceCode != "AmazonECS" {
			http.Error(w, "expected Fargate pricing query", http.StatusBadRequest)
			return
		}
		var rate string
		for _, filter := range request.Filters {
			switch filter.Value {
			case "-Fargate-vCPU-Hours:perCPU":
				rate = "0.04048"
			case "-Fargate-GB-Hours":
				rate = "0.004445"
			}
		}
		if rate == "" {
			http.Error(w, "missing Fargate usage filter", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")
		product := `{"terms":{"OnDemand":{"term":{"priceDimensions":{"rate":{"unit":"hours","beginRange":"0","endRange":"Inf","pricePerUnit":{"USD":"` + rate + `"}}}}}}}`
		_ = json.NewEncoder(w).Encode(map[string][]string{"PriceList": {product}})
	}))
	t.Cleanup(server.Close)
	t.Setenv("AWS_ENDPOINT_URL_PRICING", server.URL)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	lookup, err := NewAWSPriceLookup(ctx, AWSAuthentication{AccessKey: &AWSAccessKey{AccessKeyID: "TESTKEY", SecretAccessKey: "fixture-secret", SessionToken: "fixture-session"}})
	require.NoError(t, err)
	rates, err := lookup.Fargate(ctx, "us-east-1")
	require.NoError(t, err)
	require.Equal(t, FargateRates{CPU: 0.04048, Memory: 0.004445}, rates)
}
