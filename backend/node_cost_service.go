package backend

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/luxury-yacht/app/backend/costdata"
	"github.com/luxury-yacht/app/backend/internal/logsources"
	"github.com/luxury-yacht/app/backend/resourcemodel"
	"github.com/luxury-yacht/app/backend/resources/nodes"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// NodeCostEstimateStatus is the outcome of a node's hourly price lookup.
type NodeCostEstimateStatus string

const (
	NodeCostEstimateStatusEstimated    NodeCostEstimateStatus = "estimated"
	NodeCostEstimateStatusUnsupported  NodeCostEstimateStatus = "unsupported"
	NodeCostEstimateStatusUnconfigured NodeCostEstimateStatus = "unconfigured"
	NodeCostEstimateStatusUnavailable  NodeCostEstimateStatus = "unavailable"
)

// CostPricingIssue says why AWS pricing failed, so the UI can say what to fix.
// The application log keeps the AWS detail.
type CostPricingIssue string

const (
	// CostPricingIssueCredentials: the provider's AWS configuration or
	// credentials could not be loaded, or AWS rejected them.
	CostPricingIssueCredentials CostPricingIssue = "credentials"
	// CostPricingIssueAccessDenied: AWS denied pricing:GetProducts.
	CostPricingIssueAccessDenied CostPricingIssue = "access-denied"
	// CostPricingIssueRateMissing: the price list had no usable on-demand rate.
	CostPricingIssueRateMissing CostPricingIssue = "rate-missing"
	// CostPricingIssueRequestFailed: network, throttling, timeout, or an AWS
	// service failure.
	CostPricingIssueRequestFailed CostPricingIssue = "request-failed"
)

type NodeCostEstimate struct {
	Status    NodeCostEstimateStatus `json:"status"`
	HourlyUSD *float64               `json:"hourlyUSD,omitempty"`
	Issue     CostPricingIssue       `json:"issue,omitempty"`
}

// nodeCostSources are the settings and cluster reads cost estimates depend on.
type nodeCostSources struct {
	resolveProfile func(string) (costdata.AWSAuthentication, error)
	readNode       func(context.Context, resourcemodel.ResourceRef) (*corev1.Node, error)
	readCostScope  func(string) ([]string, error)
	readCostNodes  func(context.Context, string) ([]corev1.Node, error)
	readCostPods   func(context.Context, string) (clusterCostPods, error)
}

type NodeCostService struct {
	nodeCostSources
	lookupEC2        func(context.Context, costdata.AWSAuthentication, string, string) (float64, error)
	openComputeRates func(context.Context, costdata.AWSAuthentication) (computeRates, error)
	logger           *Logger
	// loggedFailures keys each cluster, provider, and issue already logged.
	loggedFailures sync.Map
}

func newNodeCostService(sources nodeCostSources, logger *Logger) *NodeCostService {
	return &NodeCostService{
		nodeCostSources:  sources,
		lookupEC2:        costdata.AWSOnDemandEC2Price,
		openComputeRates: openAWSComputeRates,
		logger:           logger,
	}
}

// canonicalCostClusterID is the one key every cost lookup uses. The Kubernetes
// reads trim the cluster ID (resolveClusterDependencies), so the saved
// namespace scope and provider lookups must use the same trimmed ID, or a
// padded ID would miss the cluster's settings while still reading it.
func canonicalCostClusterID(clusterID string) string {
	return strings.TrimSpace(clusterID)
}

func (s *NodeCostService) GetNodeCostEstimate(ctx context.Context, ref resourcemodel.ResourceRef) (NodeCostEstimate, error) {
	ref.ClusterID = canonicalCostClusterID(ref.ClusterID)
	if err := requireTargetIdentity(ref, nodes.Identity); err != nil {
		return NodeCostEstimate{}, err
	}
	if err := resourcemodel.ValidateResourceRef(ref); err != nil {
		return NodeCostEstimate{}, err
	}
	if ref.Namespace != "" {
		return NodeCostEstimate{}, fmt.Errorf("a node reference cannot have a namespace")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	node, err := s.readNode(ctx, ref)
	if err != nil {
		return NodeCostEstimate{}, err
	}
	if !nodes.SupportsEC2ListPrice(node) {
		return NodeCostEstimate{Status: NodeCostEstimateStatusUnsupported}, nil
	}
	return s.estimateEC2Node(ctx, ref.ClusterID, node)
}

func (s *NodeCostService) estimateEC2Node(ctx context.Context, clusterID string, node *corev1.Node) (NodeCostEstimate, error) {
	auth, err := s.resolveProfile(clusterID)
	if err != nil {
		if !errors.Is(err, costdata.ErrCredentials) {
			return NodeCostEstimate{}, err
		}
		return s.unavailableEstimate(clusterID, auth, err), nil
	}
	if !auth.Configured() {
		return NodeCostEstimate{Status: NodeCostEstimateStatusUnconfigured}, nil
	}
	region, instance := node.Labels[corev1.LabelTopologyRegion], node.Labels[corev1.LabelInstanceTypeStable]
	if region == "" || instance == "" {
		return NodeCostEstimate{Status: NodeCostEstimateStatusUnavailable}, nil
	}
	rate, err := s.lookupEC2(ctx, auth, region, instance)
	if err != nil {
		return s.unavailableEstimate(clusterID, auth, err), nil
	}
	return NodeCostEstimate{Status: NodeCostEstimateStatusEstimated, HourlyUSD: &rate}, nil
}

func (s *NodeCostService) unavailableEstimate(clusterID string, auth costdata.AWSAuthentication, err error) NodeCostEstimate {
	return NodeCostEstimate{Status: NodeCostEstimateStatusUnavailable, Issue: s.pricingFailure(clusterID, auth, err)}
}

// pricingFailure classifies an AWS pricing failure and writes it to the
// application log once per cluster, provider, and issue for the session.
func (s *NodeCostService) pricingFailure(clusterID string, auth costdata.AWSAuthentication, err error) CostPricingIssue {
	issue := costPricingIssue(err)
	key := strings.Join([]string{clusterID, auth.Name, string(issue)}, "\x00")
	if _, logged := s.loggedFailures.LoadOrStore(key, struct{}{}); !logged {
		s.logger.Warn(
			fmt.Sprintf("AWS pricing with provider %q failed (%s): %v", auth.Name, issue, err),
			logsources.CostData, clusterID,
		)
	}
	return issue
}

func costPricingIssue(err error) CostPricingIssue {
	switch {
	case errors.Is(err, costdata.ErrCredentials):
		return CostPricingIssueCredentials
	case errors.Is(err, costdata.ErrAccessDenied):
		return CostPricingIssueAccessDenied
	case errors.Is(err, costdata.ErrRateMissing):
		return CostPricingIssueRateMissing
	default:
		return CostPricingIssueRequestFailed
	}
}

func (g *ResourceGateway) nodeForPricing(ctx context.Context, ref resourcemodel.ResourceRef) (*corev1.Node, error) {
	deps, _, err := g.resolveClusterDependencies(ref.ClusterID)
	if err != nil {
		return nil, err
	}
	if err := requireResourcePermission(ctx, deps, resourcePermissionCheck{
		Version: ref.Version, Kind: ref.Kind, Name: ref.Name, Verb: "get",
	}); err != nil {
		return nil, err
	}
	return deps.KubernetesClient.CoreV1().Nodes().Get(ctx, ref.Name, metav1.GetOptions{})
}
