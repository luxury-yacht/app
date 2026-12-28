package costdata

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"
)

// The EC2 Query API version DescribeSpotPriceHistory is called with.
const ec2APIVersion = "2016-11-15"

// maxEC2ReplyBytes bounds an EC2 reply; one zone, instance type, and product
// returns a few hundred bytes.
const maxEC2ReplyBytes = 1 << 20

// ec2Endpoint is a commercial or GovCloud region's EC2 endpoint.
func ec2Endpoint(region string) string {
	return "https://ec2." + region + ".amazonaws.com/"
}

// spotPriceHistoryReply is EC2's DescribeSpotPriceHistory reply.
type spotPriceHistoryReply struct {
	History []spotPriceChange `xml:"spotPriceHistorySet>item"`
}

// spotPriceChange is one Spot price and when it took effect.
type spotPriceChange struct {
	SpotPrice string    `xml:"spotPrice"`
	Timestamp time.Time `xml:"timestamp"`
}

// ec2ErrorReply is EC2's Query API error reply.
type ec2ErrorReply struct {
	Errors []struct {
		Code    string `xml:"Code"`
		Message string `xml:"Message"`
	} `xml:"Errors>Error"`
}

// spotPrice is the current Linux Spot price of the VM's instance type in its
// availability zone, which AWS sets per zone. The EC2 request is signed here
// rather than through the EC2 SDK module, which would add 27 MB to the app
// for this one call.
// It does not retry: the next report or estimate read asks again.
func (lookup *AWSPriceLookup) spotPrice(ctx context.Context, vm VM) (float64, error) {
	if vm.Zone == "" {
		return 0, fmt.Errorf("%w: a Spot price needs the node's availability zone", ErrRateMissing)
	}
	// The region names the endpoint's host, so a node label cannot send the
	// signed request anywhere else.
	if !smithyhttp.ValidHostLabel(vm.Region) {
		return 0, fmt.Errorf("%w: %q is not an AWS region", ErrRateMissing, vm.Region)
	}
	request, err := lookup.signedSpotPriceRequest(ctx, vm, time.Now().UTC())
	if err != nil {
		return 0, err
	}
	response, err := lookup.httpClient.Do(request)
	if err != nil {
		return 0, err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, maxEC2ReplyBytes))
	if err != nil {
		return 0, err
	}
	if response.StatusCode != http.StatusOK {
		return 0, classifyPricingRequestError(ec2ReplyError(response.Status, body))
	}
	var reply spotPriceHistoryReply
	if err := xml.Unmarshal(body, &reply); err != nil {
		return 0, fmt.Errorf("EC2 returned an unreadable Spot price history: %w", err)
	}
	return latestSpotPrice(reply.History)
}

// signedSpotPriceRequest asks for the VM's Linux Spot price over a range
// ending now, which includes the last price change before it: the price in
// effect now.
func (lookup *AWSPriceLookup) signedSpotPriceRequest(ctx context.Context, vm VM, now time.Time) (*http.Request, error) {
	body := []byte(url.Values{
		"Action":               {"DescribeSpotPriceHistory"},
		"Version":              {ec2APIVersion},
		"AvailabilityZone":     {vm.Zone},
		"InstanceType.1":       {vm.InstanceType},
		"ProductDescription.1": {"Linux/UNIX"},
		"StartTime":            {now.Format(time.RFC3339)},
		"EndTime":              {now.Format(time.RFC3339)},
	}.Encode())
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, lookup.ec2Endpoint(vm.Region), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=utf-8")
	credentials, err := lookup.credentials.Retrieve(ctx)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCredentials, err)
	}
	payloadHash := sha256.Sum256(body)
	if err := v4.NewSigner().SignHTTP(ctx, credentials, request, hex.EncodeToString(payloadHash[:]), "ec2", vm.Region, now); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCredentials, err)
	}
	return request, nil
}

// ec2ReplyError is the API error an EC2 error reply carries, so the shared
// classification can tell denied permissions and rejected credentials apart.
func ec2ReplyError(status string, body []byte) error {
	var reply ec2ErrorReply
	if xml.Unmarshal(body, &reply) == nil && len(reply.Errors) > 0 {
		return &smithy.GenericAPIError{Code: reply.Errors[0].Code, Message: reply.Errors[0].Message}
	}
	return fmt.Errorf("EC2 returned %s", status)
}

// latestSpotPrice is the most recent price change in the history.
func latestSpotPrice(history []spotPriceChange) (float64, error) {
	latest := -1
	for i, change := range history {
		if latest < 0 || change.Timestamp.After(history[latest].Timestamp) {
			latest = i
		}
	}
	if latest < 0 {
		return 0, fmt.Errorf("%w: no Spot price was returned", ErrRateMissing)
	}
	price, err := strconv.ParseFloat(history[latest].SpotPrice, 64)
	if err != nil {
		return 0, fmt.Errorf("%w: the Spot price is not a number: %w", ErrRateMissing, err)
	}
	return singleHourlyRate([]float64{price})
}
