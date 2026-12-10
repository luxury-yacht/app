package costdata

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
	return lookup.VM(ctx, region, instanceType)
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
