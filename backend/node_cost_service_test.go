package backend

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/luxury-yacht/app/backend/costdata"
	"github.com/luxury-yacht/app/backend/internal/logsources"
	"github.com/luxury-yacht/app/backend/resourcemodel"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	cgofake "k8s.io/client-go/kubernetes/fake"
)

func TestNodeCostUsesOnlyTheNodesClusterProfile(t *testing.T) {
	setTestConfigEnv(t)
	preferences := newSettingsEffectsTestFixture(t).Preferences
	blue := awsProfileProvider(t, preferences, "blue", "sandbox-blue", "config:blue")
	green := awsProfileProvider(t, preferences, "green", "sandbox-green", "config:green")
	node := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "worker", Labels: map[string]string{
			corev1.LabelTopologyRegion: "us-east-1", corev1.LabelInstanceTypeStable: "m7i.large",
		}},
		Spec:   corev1.NodeSpec{ProviderID: "aws:///us-east-1a/i-123"},
		Status: corev1.NodeStatus{NodeInfo: corev1.NodeSystemInfo{OperatingSystem: "linux"}},
	}
	fixture := newResourceGatewayFixture()
	for _, clusterID := range []string{"config:blue", "config:green"} {
		client := cgofake.NewClientset(node.DeepCopy())
		allowSelfSubjectAccessReviews(client)
		fixture.setCluster(clusterID, &clusterClients{client: client})
	}
	var profiles []string
	service := newNodeCostService(nodeCostSources{resolveProvider: preferences.resolveCostProvider, readNode: fixture.gateway.nodeForPricing}, nil)
	service.openComputeRates = pricedBy(func(provider costPricingProvider, vm costdata.VM) (float64, error) {
		profiles = append(profiles, provider.AWS.Profile)
		require.Equal(t, costdata.VM{Region: "us-east-1", InstanceType: "m7i.large"}, vm)
		if provider.AWS.Profile == "sandbox-green" {
			return 0, errors.New("credentials expired")
		}
		return 0.10, nil
	})
	target := resourcemodel.ResourceRef{ClusterID: "config:blue", Version: "v1", Kind: "Node", Name: "worker"}
	result, err := service.GetNodeCostEstimate(t.Context(), target)
	require.NoError(t, err)
	require.Equal(t, NodeCostEstimateStatusEstimated, result.Status)
	require.NotNil(t, result.HourlyUSD)
	require.Equal(t, 0.10, *result.HourlyUSD)

	target.ClusterID = "config:green"
	result, err = service.GetNodeCostEstimate(t.Context(), target)
	require.NoError(t, err)
	require.Equal(t, NodeCostEstimateStatusUnavailable, result.Status)
	require.Equal(t, CostPricingIssueRequestFailed, result.Issue)
	require.Nil(t, result.HourlyUSD)

	// Unassigned, the cluster uses the first AWS provider.
	require.NoError(t, preferences.SaveCostProvider(SaveCostProviderRequest{
		ID: green, Name: "green", Cloud: CostCloudAWS, Method: CostProviderMethodAWSProfile, Profile: "sandbox-green",
	}))
	result, err = service.GetNodeCostEstimate(t.Context(), target)
	require.NoError(t, err)
	require.Equal(t, NodeCostEstimateStatusEstimated, result.Status)
	require.Equal(t, []string{"sandbox-blue", "sandbox-green", "sandbox-blue"}, profiles)

	require.NoError(t, preferences.DeleteCostProvider(blue))
	result, err = service.GetNodeCostEstimate(t.Context(), target)
	require.NoError(t, err)
	require.Equal(t, NodeCostEstimateStatusUnavailable, result.Status)
	require.Equal(t, "sandbox-green", profiles[len(profiles)-1])
	require.NoError(t, preferences.DeleteCostProvider(green))
	result, err = service.GetNodeCostEstimate(t.Context(), target)
	require.NoError(t, err)
	require.Equal(t, NodeCostEstimateStatusUnconfigured, result.Status)
	require.Len(t, profiles, 4)
}

// A node reference whose cluster ID has surrounding whitespace still names
// that cluster, so the cluster's own provider prices the node, not the
// cloud default.
func TestNodeCostTrimsTheClusterIDForTheProviderLookup(t *testing.T) {
	setTestConfigEnv(t)
	preferences := newSettingsEffectsTestFixture(t).Preferences
	awsProfileProvider(t, preferences, "blue", "sandbox-blue", "config:blue")
	awsProfileProvider(t, preferences, "green", "sandbox-green", "config:green")
	node := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "worker", Labels: map[string]string{
			corev1.LabelTopologyRegion: "us-east-1", corev1.LabelInstanceTypeStable: "m7i.large",
		}},
		Spec:   corev1.NodeSpec{ProviderID: "aws:///us-east-1a/i-123"},
		Status: corev1.NodeStatus{NodeInfo: corev1.NodeSystemInfo{OperatingSystem: "linux"}},
	}
	client := cgofake.NewClientset(node)
	allowSelfSubjectAccessReviews(client)
	fixture := newResourceGatewayFixture()
	fixture.setCluster("config:green", &clusterClients{client: client})
	var profiles []string
	service := newNodeCostService(nodeCostSources{resolveProvider: preferences.resolveCostProvider, readNode: fixture.gateway.nodeForPricing}, nil)
	service.openComputeRates = pricedBy(func(provider costPricingProvider, _ costdata.VM) (float64, error) {
		profiles = append(profiles, provider.AWS.Profile)
		return 0.10, nil
	})
	target := resourcemodel.ResourceRef{ClusterID: " config:green ", Version: "v1", Kind: "Node", Name: "worker"}
	result, err := service.GetNodeCostEstimate(t.Context(), target)
	require.NoError(t, err)
	require.Equal(t, NodeCostEstimateStatusEstimated, result.Status)
	require.Equal(t, []string{"sandbox-green"}, profiles)
}

// A node estimate uses the provider for the node's own cloud: an AKS VM is
// priced by an Azure provider, never by an AWS one, and Spot capacity is
// estimated at the Spot rate.
func TestNodeEstimatePricesAzureVMsThroughAnAzureProvider(t *testing.T) {
	setTestConfigEnv(t)
	preferences := newSettingsEffectsTestFixture(t).Preferences
	client := cgofake.NewClientset(aksCostNode("aks-1", false), aksCostNode("aks-spot", true))
	allowSelfSubjectAccessReviews(client)
	fixture := newResourceGatewayFixture()
	fixture.setCluster("config:aks", &clusterClients{client: client})
	service := newNodeCostService(nodeCostSources{resolveProvider: preferences.resolveCostProvider, readNode: fixture.gateway.nodeForPricing}, nil)
	var clouds []CostCloud
	service.openComputeRates = pricedBy(func(provider costPricingProvider, vm costdata.VM) (float64, error) {
		clouds = append(clouds, provider.Cloud)
		require.Equal(t, "eastus", vm.Region)
		require.Equal(t, "Standard_D4s_v3", vm.InstanceType)
		if vm.Spot {
			return 0.038554, nil
		}
		return 0.192, nil
	})
	target := resourcemodel.ResourceRef{ClusterID: "config:aks", Version: "v1", Kind: "Node", Name: "aks-1"}

	awsProfileProvider(t, preferences, "billing", "billing-sso")
	estimate, err := service.GetNodeCostEstimate(t.Context(), target)
	require.NoError(t, err)
	require.Equal(t, NodeCostEstimateStatusUnconfigured, estimate.Status, "an AWS provider does not price Azure VMs")

	require.NoError(t, preferences.SaveCostProvider(SaveCostProviderRequest{Name: "public", Cloud: CostCloudAzure, Method: CostProviderMethodAzurePublic}))
	estimate, err = service.GetNodeCostEstimate(t.Context(), target)
	require.NoError(t, err)
	require.Equal(t, NodeCostEstimateStatusEstimated, estimate.Status)
	require.Equal(t, 0.192, *estimate.HourlyUSD)

	target.Name = "aks-spot"
	estimate, err = service.GetNodeCostEstimate(t.Context(), target)
	require.NoError(t, err)
	require.Equal(t, NodeCostEstimateStatusEstimated, estimate.Status)
	require.Equal(t, 0.038554, *estimate.HourlyUSD)
	require.Equal(t, []CostCloud{CostCloudAzure, CostCloudAzure}, clouds)
}

// A GKE node's estimate uses a GCP provider, never an AWS or Azure one.
func TestNodeEstimatePricesGKEVMsThroughAGCPProvider(t *testing.T) {
	setTestConfigEnv(t)
	preferences := newSettingsEffectsTestFixture(t).Preferences
	client := cgofake.NewClientset(gkeCostNode("gke-pool-1-a", false), gkeCostNode("gke-spot-1-a", true))
	allowSelfSubjectAccessReviews(client)
	fixture := newResourceGatewayFixture()
	fixture.setCluster("config:gke", &clusterClients{client: client})
	service := newNodeCostService(nodeCostSources{resolveProvider: preferences.resolveCostProvider, readNode: fixture.gateway.nodeForPricing}, nil)
	var clouds []CostCloud
	service.openComputeRates = pricedBy(func(provider costPricingProvider, vm costdata.VM) (float64, error) {
		clouds = append(clouds, provider.Cloud)
		require.Equal(t, "us-central1", vm.Region)
		require.Equal(t, "e2-standard-4", vm.InstanceType)
		if vm.Spot {
			return 0.080424, nil
		}
		return 0.13402284, nil
	})
	target := resourcemodel.ResourceRef{ClusterID: "config:gke", Version: "v1", Kind: "Node", Name: "gke-pool-1-a"}

	require.NoError(t, preferences.SaveCostProvider(SaveCostProviderRequest{Name: "public", Cloud: CostCloudAzure, Method: CostProviderMethodAzurePublic}))
	estimate, err := service.GetNodeCostEstimate(t.Context(), target)
	require.NoError(t, err)
	require.Equal(t, NodeCostEstimateStatusUnconfigured, estimate.Status, "an Azure provider does not price GKE VMs")

	gcpAPIKeyProvider(t, preferences, "pricing", "AIza-test")
	estimate, err = service.GetNodeCostEstimate(t.Context(), target)
	require.NoError(t, err)
	require.Equal(t, NodeCostEstimateStatusEstimated, estimate.Status)
	require.Equal(t, 0.13402284, *estimate.HourlyUSD)

	target.Name = "gke-spot-1-a"
	estimate, err = service.GetNodeCostEstimate(t.Context(), target)
	require.NoError(t, err)
	require.Equal(t, NodeCostEstimateStatusEstimated, estimate.Status)
	require.Equal(t, 0.080424, *estimate.HourlyUSD)
	require.Equal(t, []CostCloud{CostCloudGCP, CostCloudGCP}, clouds)
}

func TestNodeEstimateRequiresAReadableEC2Node(t *testing.T) {
	fixture := newResourceGatewayFixture()
	denied := cgofake.NewClientset(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker"}})
	denySelfSubjectAccessReviews(denied, "nodes are restricted")
	fixture.setCluster("config:denied", &clusterClients{client: denied})
	local := cgofake.NewClientset(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker"}})
	allowSelfSubjectAccessReviews(local)
	fixture.setCluster("config:local", &clusterClients{client: local})
	service := newNodeCostService(nodeCostSources{resolveProvider: func(string, CostCloud) (costPricingProvider, error) {
		t.Fatal("an unreadable or unsupported node must not load a provider")
		return costPricingProvider{}, nil
	}, readNode: fixture.gateway.nodeForPricing}, nil)
	target := resourcemodel.ResourceRef{ClusterID: "config:denied", Version: "v1", Kind: "Node", Name: "worker"}
	_, err := service.GetNodeCostEstimate(t.Context(), target)
	require.ErrorContains(t, err, "permission denied")
	for _, action := range denied.Actions() {
		require.False(t, action.Matches("get", "nodes"))
	}
	target.ClusterID = "config:unopened"
	_, err = service.GetNodeCostEstimate(t.Context(), target)
	require.Error(t, err)
	target.ClusterID = "config:local"
	result, err := service.GetNodeCostEstimate(t.Context(), target)
	require.NoError(t, err)
	require.Equal(t, NodeCostEstimateStatusUnsupported, result.Status)
}

// A price list still loading past the estimate's deadline leaves the
// estimate pending, so the panel reads it again; it is not a failure to log.
func TestNodeEstimateIsPendingWhileThePriceListLoads(t *testing.T) {
	logger := NewLogger(100)
	fixture := newResourceGatewayFixture()
	client := cgofake.NewClientset(gkeCostNode("gke-pool-1-a", false))
	allowSelfSubjectAccessReviews(client)
	fixture.setCluster("config:gke", &clusterClients{client: client})
	service := newNodeCostService(nodeCostSources{
		resolveProvider: func(string, CostCloud) (costPricingProvider, error) {
			return costPricingProvider{Name: "pricing", Cloud: CostCloudGCP, GCP: costdata.GCPAuthentication{APIKey: "AIza-test"}}, nil
		},
		readNode: fixture.gateway.nodeForPricing,
	}, logger)
	service.openComputeRates = pricedBy(func(costPricingProvider, costdata.VM) (float64, error) {
		return 0, fmt.Errorf("%w: %w", costdata.ErrPricesLoading, context.DeadlineExceeded)
	})
	estimate, err := service.GetNodeCostEstimate(t.Context(), resourcemodel.ResourceRef{ClusterID: "config:gke", Version: "v1", Kind: "Node", Name: "gke-pool-1-a"})
	require.NoError(t, err)
	require.Equal(t, NodeCostEstimate{Status: NodeCostEstimateStatusPending}, estimate)
	for _, entry := range logger.GetEntries() {
		require.NotEqual(t, logsources.CostData, entry.Source, "a loading price list is not a failure to log")
	}
}

func TestNodeEstimateExplainsCredentialAndPricingFailures(t *testing.T) {
	logger := NewLogger(100)
	fixture := newResourceGatewayFixture()
	client := cgofake.NewClientset(ec2CostNode("worker"))
	allowSelfSubjectAccessReviews(client)
	fixture.setCluster("config:prod", &clusterClients{client: client})
	resolveErr := fmt.Errorf("%w: %w", costdata.ErrCredentials, errCostProviderKeyMissing)
	service := newNodeCostService(nodeCostSources{
		resolveProvider: func(string, CostCloud) (costPricingProvider, error) {
			return costPricingProvider{Name: "billing", Cloud: CostCloudAWS, AWS: costdata.AWSAuthentication{Profile: "billing"}}, resolveErr
		},
		readNode: fixture.gateway.nodeForPricing,
	}, logger)
	target := resourcemodel.ResourceRef{ClusterID: "config:prod", Version: "v1", Kind: "Node", Name: "worker"}
	estimate, err := service.GetNodeCostEstimate(t.Context(), target)
	require.NoError(t, err)
	require.Equal(t, NodeCostEstimate{Status: NodeCostEstimateStatusUnavailable, Issue: CostPricingIssueCredentials}, estimate)

	resolveErr = errors.New("settings file is unreadable")
	_, err = service.GetNodeCostEstimate(t.Context(), target)
	require.ErrorContains(t, err, "settings file is unreadable")

	resolveErr = nil
	service.openComputeRates = pricedBy(func(costPricingProvider, costdata.VM) (float64, error) {
		return 0, fmt.Errorf("%w: no hourly rate for c6a.large", costdata.ErrRateMissing)
	})
	for range 2 {
		estimate, err = service.GetNodeCostEstimate(t.Context(), target)
		require.NoError(t, err)
		require.Equal(t, CostPricingIssueRateMissing, estimate.Issue)
	}
	var messages []string
	for _, entry := range logger.GetEntries() {
		if entry.Source == logsources.CostData && entry.ClusterID == "config:prod" {
			messages = append(messages, entry.Message)
		}
	}
	require.Len(t, messages, 2, "each provider failure is logged once per session")
	require.Contains(t, messages[1], "no hourly rate for c6a.large")
}
