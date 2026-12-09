package costdata

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/pricing"
	"github.com/aws/aws-sdk-go-v2/service/pricing/types"
)

type AWSAccessKey struct {
	AccessKeyID     string `json:"accessKeyId"`
	SecretAccessKey string `json:"secretAccessKey"`
	SessionToken    string `json:"sessionToken,omitempty"`
}

type AWSAuthentication struct {
	Profile   string
	AccessKey *AWSAccessKey
}

func (auth AWSAuthentication) Configured() bool {
	return auth.Profile != "" || auth.AccessKey != nil
}

type AWSPriceLookup struct {
	client *pricing.Client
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
		return nil, err
	}
	return &AWSPriceLookup{client: pricing.NewFromConfig(cfg)}, nil
}

func AWSOnDemandEC2Price(ctx context.Context, auth AWSAuthentication, region, instanceType string) (float64, error) {
	lookup, err := NewAWSPriceLookup(ctx, auth)
	if err != nil {
		return 0, err
	}
	return lookup.EC2(ctx, region, instanceType)
}

// EC2 returns the public Linux shared-tenancy compute rate in USD per hour.
func (lookup *AWSPriceLookup) EC2(ctx context.Context, region, instanceType string) (float64, error) {
	return ec2ListPrice(ctx, func(ctx context.Context, filters map[string]string) ([]string, error) {
		return lookup.queryProducts(ctx, "AmazonEC2", filters, "")
	}, region, instanceType)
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
			return nil, err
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
	if len(rates) == 0 {
		return 0, fmt.Errorf("on-demand price is missing")
	}
	for _, rate := range rates[1:] {
		if rate != rates[0] {
			return 0, fmt.Errorf("price list returned conflicting on-demand rates")
		}
	}
	return rates[0], nil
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
		return nil, err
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
		return 0, fmt.Errorf("price list returned an invalid hourly USD rate")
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
