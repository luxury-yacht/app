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
	// NodeCostEstimateStatusPending: the cloud's price list is still loading
	// past the estimate's deadline; read the estimate again.
	NodeCostEstimateStatusPending NodeCostEstimateStatus = "pending"
)

// CostPricingIssue says why pricing failed, so the UI can say what to fix.
// The application log keeps the cloud's detail. Azure providers do not sign
// in, so only AWS and GCP providers report credentials or access-denied issues.
type CostPricingIssue string

const (
	// CostPricingIssueCredentials: the provider's AWS configuration or
	// credentials could not be loaded, or the cloud rejected its AWS
	// credentials or GCP API key.
	CostPricingIssueCredentials CostPricingIssue = "credentials"
	// CostPricingIssueAccessDenied: AWS denied the pricing calls, or the GCP
	// API key may not call the Cloud Billing API.
	CostPricingIssueAccessDenied CostPricingIssue = "access-denied"
	// CostPricingIssueRateMissing: the price list had no usable rate.
	CostPricingIssueRateMissing CostPricingIssue = "rate-missing"
	// CostPricingIssueRequestFailed: network, throttling, timeout, or a cloud
	// pricing service failure.
	CostPricingIssueRequestFailed CostPricingIssue = "request-failed"
)

type NodeCostEstimate struct {
	Status    NodeCostEstimateStatus `json:"status"`
	HourlyUSD *float64               `json:"hourlyUSD,omitempty"`
	Issue     CostPricingIssue       `json:"issue,omitempty"`
}

// nodeCostSources are the settings and cluster reads cost estimates depend on.
type nodeCostSources struct {
	resolveProvider func(clusterID string, cloud CostCloud) (costPricingProvider, error)
	readNode        func(context.Context, resourcemodel.ResourceRef) (*corev1.Node, error)
	readCostScope   func(string) ([]string, error)
	readCostNodes   func(context.Context, string) ([]corev1.Node, error)
	readCostPods    func(context.Context, string) (clusterCostPods, error)
}

type NodeCostService struct {
	nodeCostSources
	openComputeRates func(context.Context, costPricingProvider) (computeRates, error)
	logger           *Logger
	// loggedFailures keys each cluster, provider, and issue already logged.
	loggedFailures sync.Map
}

func newNodeCostService(sources nodeCostSources, logger *Logger) *NodeCostService {
	return &NodeCostService{
		nodeCostSources:  sources,
		openComputeRates: openComputeRates,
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
	cloud := listPriceCostClouds[nodes.ListPriceCloud(node)]
	if cloud == "" {
		return NodeCostEstimate{Status: NodeCostEstimateStatusUnsupported}, nil
	}
	return s.estimateVMNode(ctx, ref.ClusterID, cloud, node)
}

func (s *NodeCostService) estimateVMNode(ctx context.Context, clusterID string, cloud CostCloud, node *corev1.Node) (NodeCostEstimate, error) {
	provider, err := s.resolveProvider(clusterID, cloud)
	if err != nil {
		if !errors.Is(err, costdata.ErrCredentials) {
			return NodeCostEstimate{}, err
		}
		return s.unavailableEstimate(clusterID, provider, err), nil
	}
	if !provider.configured() {
		return NodeCostEstimate{Status: NodeCostEstimateStatusUnconfigured}, nil
	}
	vm := nodeVM(node)
	if vm.Region == "" || vm.InstanceType == "" {
		return NodeCostEstimate{Status: NodeCostEstimateStatusUnavailable}, nil
	}
	rates, err := s.openComputeRates(ctx, provider)
	if err != nil {
		return s.unavailableEstimate(clusterID, provider, err), nil
	}
	rate, err := rates.VM(ctx, vm)
	if errors.Is(err, costdata.ErrPricesLoading) {
		// The price list read runs on; the panel reads the estimate again.
		return NodeCostEstimate{Status: NodeCostEstimateStatusPending}, nil
	}
	if err != nil {
		return s.unavailableEstimate(clusterID, provider, err), nil
	}
	return NodeCostEstimate{Status: NodeCostEstimateStatusEstimated, HourlyUSD: &rate}, nil
}

func (s *NodeCostService) unavailableEstimate(clusterID string, provider costPricingProvider, err error) NodeCostEstimate {
	return NodeCostEstimate{Status: NodeCostEstimateStatusUnavailable, Issue: s.pricingFailure(clusterID, provider, err)}
}

// pricingFailure classifies a pricing failure and writes it to the
// application log once per cluster, provider, and issue for the session.
func (s *NodeCostService) pricingFailure(clusterID string, provider costPricingProvider, err error) CostPricingIssue {
	issue := costPricingIssue(err)
	key := strings.Join([]string{clusterID, provider.Name, string(issue)}, "\x00")
	if _, logged := s.loggedFailures.LoadOrStore(key, struct{}{}); !logged {
		s.logger.Warn(
			fmt.Sprintf("Pricing with %s provider %q failed (%s): %v", provider.Cloud, provider.Name, issue, err),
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
