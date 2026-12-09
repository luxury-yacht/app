package backend

import (
	"context"
	"fmt"
	"time"

	"github.com/luxury-yacht/app/backend/costdata"
	"github.com/luxury-yacht/app/backend/resourcemodel"
	"github.com/luxury-yacht/app/backend/resources/nodes"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type NodeCostEstimate struct {
	Status    string   `json:"status"`
	HourlyUSD *float64 `json:"hourlyUSD,omitempty"`
}

type NodeCostService struct {
	resolveProfile   func(string) (costdata.AWSAuthentication, error)
	readNode         func(context.Context, resourcemodel.ResourceRef) (*corev1.Node, error)
	lookupEC2        func(context.Context, costdata.AWSAuthentication, string, string) (float64, error)
	readCostScope    func(string) ([]string, error)
	readClusterCosts func(context.Context, string) (clusterCostInputs, error)
	openComputeRates func(context.Context, costdata.AWSAuthentication) (computeRates, error)
}

func newNodeCostService(
	resolveProfile func(string) (costdata.AWSAuthentication, error),
	readNode func(context.Context, resourcemodel.ResourceRef) (*corev1.Node, error),
	readScope func(string) ([]string, error),
	readCluster func(context.Context, string) (clusterCostInputs, error),
) *NodeCostService {
	return &NodeCostService{
		resolveProfile: resolveProfile, readNode: readNode, lookupEC2: costdata.AWSOnDemandEC2Price,
		readCostScope: readScope, readClusterCosts: readCluster, openComputeRates: openAWSComputeRates,
	}
}

func (s *NodeCostService) GetNodeCostEstimate(ctx context.Context, ref resourcemodel.ResourceRef) (NodeCostEstimate, error) {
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
		return NodeCostEstimate{Status: "unsupported"}, nil
	}
	return s.estimateEC2Node(ctx, ref.ClusterID, node)
}

func (s *NodeCostService) estimateEC2Node(ctx context.Context, clusterID string, node *corev1.Node) (NodeCostEstimate, error) {
	profile, err := s.resolveProfile(clusterID)
	if err != nil {
		return NodeCostEstimate{}, err
	}
	if !profile.Configured() {
		return NodeCostEstimate{Status: "unconfigured"}, nil
	}
	region, instance := node.Labels[corev1.LabelTopologyRegion], node.Labels[corev1.LabelInstanceTypeStable]
	if region == "" || instance == "" {
		return NodeCostEstimate{Status: "unavailable"}, nil
	}
	rate, err := s.lookupEC2(ctx, profile, region, instance)
	if err != nil {
		return NodeCostEstimate{Status: "unavailable"}, nil
	}
	return NodeCostEstimate{Status: "estimated", HourlyUSD: &rate}, nil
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
