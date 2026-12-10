package costdata

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/pricing"
	"github.com/aws/aws-sdk-go-v2/service/pricing/types"
	"github.com/aws/smithy-go"
)

// Pricing failures wrap one of these so callers can tell the user what to fix;
// the wrapped cause keeps the AWS detail for the application log.
var (
	// ErrCredentials means the provider's configuration or credentials could
	// not be loaded, or AWS rejected them.
	ErrCredentials = errors.New("AWS credentials are unavailable")
	// ErrAccessDenied means AWS authenticated the provider but denied the
	// pricing request.
	ErrAccessDenied = errors.New("AWS denied the pricing request")
	// ErrRateMissing means the price list returned no single usable hourly rate.
	ErrRateMissing = errors.New("the price list has no usable rate")
)

// credentialErrorCodes are the AWS codes for rejected credentials: the Price
// List API's JSON-protocol codes, and EC2's AuthFailure.
var credentialErrorCodes = []string{
	"UnrecognizedClientException", "InvalidSignatureException", "IncompleteSignature",
	"ExpiredTokenException", "InvalidClientTokenId", "SignatureDoesNotMatch", "AuthFailure",
}

// accessDeniedErrorCodes are the Price List API's and EC2's codes for a
// request the credentials may not make.
var accessDeniedErrorCodes = []string{"AccessDeniedException", "UnauthorizedOperation"}

// classifyPricingRequestError marks an AWS API error that the provider's
// credentials or permissions caused. Other errors (network, throttling, service
// failures) pass through unchanged.
func classifyPricingRequestError(err error) error {
	var apiErr smithy.APIError
	if !errors.As(err, &apiErr) {
		return err
	}
	switch {
	case slices.Contains(accessDeniedErrorCodes, apiErr.ErrorCode()):
		return fmt.Errorf("%w: %w", ErrAccessDenied, err)
	case slices.Contains(credentialErrorCodes, apiErr.ErrorCode()):
		return fmt.Errorf("%w: %w", ErrCredentials, err)
	default:
		return err
	}
}

type AWSAccessKey struct {
	AccessKeyID     string `json:"accessKeyId"`
	SecretAccessKey string `json:"secretAccessKey"`
	SessionToken    string `json:"sessionToken,omitempty"`
}

type AWSAuthentication struct {
	Profile   string
	AccessKey *AWSAccessKey
}

type AWSPriceLookup struct {
	client *pricing.Client
	// credentials sign EC2 Spot price requests.
	credentials aws.CredentialsProvider
	// httpClient sends EC2 Spot price requests: the config's client when the
	// profile sets one (a CA bundle, say), so they go out like the Price List
	// API's.
	httpClient aws.HTTPClient
	// ec2Endpoint is the EC2 endpoint of a region.
	ec2Endpoint func(region string) string
}

func NewAWSPriceLookup(ctx context.Context, auth AWSAuthentication) (*AWSPriceLookup, error) {
	options := []func(*config.LoadOptions) error{config.WithRegion("us-east-1")}
	switch {
	case auth.AccessKey != nil:
		key := auth.AccessKey
		options = append(options, config.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(key.AccessKeyID, key.SecretAccessKey, key.SessionToken)))
	case auth.Profile != "":
		options = append(options, config.WithSharedConfigProfile(auth.Profile))
	default:
		return nil, fmt.Errorf("AWS pricing requires a provider")
	}
	cfg, err := config.LoadDefaultConfig(ctx, options...)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCredentials, err)
	}
	// Retrieve once up front so an expired SSO session or a profile without
	// credentials reports as a credential failure. The config's credentials
	// cache keeps the result for the pricing requests.
	if cfg.Credentials == nil {
		return nil, fmt.Errorf("%w: the provider has no credentials", ErrCredentials)
	}
	if _, err := cfg.Credentials.Retrieve(ctx); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCredentials, err)
	}
	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	return &AWSPriceLookup{
		client:      pricing.NewFromConfig(cfg),
		credentials: cfg.Credentials,
		httpClient:  httpClient,
		ec2Endpoint: ec2Endpoint,
	}, nil
}

// VM returns the Linux shared-tenancy EC2 rate in USD per hour: the public
// on-demand list price, or the current Spot price in the VM's zone.
func (lookup *AWSPriceLookup) VM(ctx context.Context, vm VM) (float64, error) {
	if vm.Spot {
		return lookup.spotPrice(ctx, vm)
	}
	return ec2ListPrice(ctx, func(ctx context.Context, filters map[string]string) ([]string, error) {
		return lookup.queryProducts(ctx, "AmazonEC2", filters, "")
	}, vm.Region, vm.InstanceType)
}

func (lookup *AWSPriceLookup) queryProducts(ctx context.Context, service string, filters map[string]string, usageContains string) ([]string, error) {
	request := &pricing.GetProductsInput{ServiceCode: aws.String(service)}
	for _, key := range slices.Sorted(maps.Keys(filters)) {
		request.Filters = append(request.Filters, types.Filter{
			Type: types.FilterTypeTermMatch, Field: aws.String(key), Value: aws.String(filters[key]),
		})
	}
	if usageContains != "" {
		request.Filters = append(request.Filters, types.Filter{Type: types.FilterTypeContains, Field: aws.String("usagetype"), Value: aws.String(usageContains)})
	}
	pages := pricing.NewGetProductsPaginator(lookup.client, request, func(options *pricing.GetProductsPaginatorOptions) {
		options.StopOnDuplicateToken = true
	})
	var products []string
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return nil, classifyPricingRequestError(err)
		}
		products = append(products, page.PriceList...)
	}
	return products, nil
}

func ec2ListPrice(ctx context.Context, query func(context.Context, map[string]string) ([]string, error), region, instanceType string) (float64, error) {
	products, err := query(ctx, map[string]string{
		"regionCode": region, "instanceType": instanceType,
		"productFamily": "Compute Instance", "operation": "RunInstances",
		"operatingSystem": "Linux", "tenancy": "Shared", "preInstalledSw": "NA", "capacitystatus": "Used",
	})
	if err != nil {
		return 0, err
	}
	return hourlyPriceFromProducts(products)
}

func hourlyPriceFromProducts(products []string) (float64, error) {
	var rates []float64
	for _, product := range products {
		matches, err := ec2HourlyRates(product)
		if err != nil {
			return 0, err
		}
		rates = append(rates, matches...)
	}
	return singleHourlyRate(rates)
}

type priceDimension struct {
	Unit         string            `json:"unit"`
	BeginRange   string            `json:"beginRange"`
	EndRange     string            `json:"endRange"`
	PricePerUnit map[string]string `json:"pricePerUnit"`
}

func ec2HourlyRates(product string) ([]float64, error) {
	var entry struct {
		Terms struct {
			OnDemand map[string]struct {
				Dimensions map[string]priceDimension `json:"priceDimensions"`
			} `json:"OnDemand"`
		} `json:"terms"`
	}
	if err := json.Unmarshal([]byte(product), &entry); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRateMissing, err)
	}
	var hourly []float64
	for _, term := range entry.Terms.OnDemand {
		for _, dimension := range term.Dimensions {
			if !dimension.isHourly() {
				continue
			}
			price, err := dimension.hourlyUSD()
			if err != nil {
				return nil, err
			}
			hourly = append(hourly, price)
		}
	}
	return hourly, nil
}

func (p priceDimension) isHourly() bool {
	return (strings.EqualFold(p.Unit, "hrs") || strings.EqualFold(p.Unit, "hours")) && p.BeginRange == "0" && p.EndRange == "Inf"
}

func (p priceDimension) hourlyUSD() (float64, error) {
	price, err := strconv.ParseFloat(p.PricePerUnit["USD"], 64)
	if err != nil || price < 0 || math.IsNaN(price) || math.IsInf(price, 0) {
		return 0, fmt.Errorf("%w: the price list returned an invalid hourly USD rate", ErrRateMissing)
	}
	return price, nil
}

type FargateRates struct {
	CPU    float64
	Memory float64
}

func (lookup *AWSPriceLookup) Fargate(ctx context.Context, region string) (FargateRates, error) {
	cpu, err := lookup.fargateComponent(ctx, region, "-Fargate-vCPU-Hours:perCPU")
	if err != nil {
		return FargateRates{}, err
	}
	memory, err := lookup.fargateComponent(ctx, region, "-Fargate-GB-Hours")
	if err != nil {
		return FargateRates{}, err
	}
	return FargateRates{CPU: cpu, Memory: memory}, nil
}

func (lookup *AWSPriceLookup) fargateComponent(ctx context.Context, region, usage string) (float64, error) {
	products, err := lookup.queryProducts(ctx, "AmazonECS", map[string]string{"regionCode": region}, usage)
	if err != nil {
		return 0, err
	}
	return hourlyPriceFromProducts(products)
}
