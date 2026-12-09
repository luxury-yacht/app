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
	require.NoError(t, preferences.AddAWSProfile("sandbox-blue"))
	require.NoError(t, preferences.AddAWSProfile("sandbox-green"))
	err := preferences.SetClusterAWSProfile("config:blue", "sandbox-blue")
	require.NoError(t, err)
	err = preferences.SetClusterAWSProfile("config:green", "sandbox-green")
	require.NoError(t, err)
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
	service := newNodeCostService(nodeCostSources{resolveProfile: preferences.resolveAWSAuth, readNode: fixture.gateway.nodeForPricing}, nil)
	service.lookupEC2 = func(_ context.Context, profile costdata.AWSAuthentication, region, instance string) (float64, error) {
		profiles = append(profiles, profile.Profile)
		require.Equal(t, "us-east-1", region)
		require.Equal(t, "m7i.large", instance)
		if profile.Profile == "sandbox-green" {
			return 0, errors.New("credentials expired")
		}
		return 0.10, nil
	}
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

	err = preferences.SetClusterAWSProfile("config:green", "")
	require.NoError(t, err)
	result, err = service.GetNodeCostEstimate(t.Context(), target)
	require.NoError(t, err)
	require.Equal(t, NodeCostEstimateStatusEstimated, result.Status)
	require.Equal(t, []string{"sandbox-blue", "sandbox-green", "sandbox-blue"}, profiles)

	require.Error(t, preferences.RemoveAWSProfile("sandbox-blue"))
	require.NoError(t, preferences.SetClusterAWSProfile("config:blue", ""))
	require.NoError(t, preferences.RemoveAWSProfile("sandbox-blue"))
	result, err = service.GetNodeCostEstimate(t.Context(), target)
	require.NoError(t, err)
	require.Equal(t, NodeCostEstimateStatusUnavailable, result.Status)
	require.Equal(t, "sandbox-green", profiles[len(profiles)-1])
	require.NoError(t, preferences.RemoveAWSProfile("sandbox-green"))
	result, err = service.GetNodeCostEstimate(t.Context(), target)
	require.NoError(t, err)
	require.Equal(t, NodeCostEstimateStatusUnconfigured, result.Status)
	require.Len(t, profiles, 4)
}

func TestNodeEstimateRequiresAReadableEC2Node(t *testing.T) {
	fixture := newResourceGatewayFixture()
	denied := cgofake.NewClientset(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker"}})
	denySelfSubjectAccessReviews(denied, "nodes are restricted")
	fixture.setCluster("config:denied", &clusterClients{client: denied})
	local := cgofake.NewClientset(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker"}})
	allowSelfSubjectAccessReviews(local)
	fixture.setCluster("config:local", &clusterClients{client: local})
	service := newNodeCostService(nodeCostSources{resolveProfile: func(string) (costdata.AWSAuthentication, error) {
		t.Fatal("an unreadable or unsupported node must not load AWS credentials")
		return costdata.AWSAuthentication{}, nil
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

func TestNodeEstimateExplainsCredentialAndPricingFailures(t *testing.T) {
	logger := NewLogger(100)
	fixture := newResourceGatewayFixture()
	client := cgofake.NewClientset(ec2CostNode("worker"))
	allowSelfSubjectAccessReviews(client)
	fixture.setCluster("config:prod", &clusterClients{client: client})
	resolveErr := fmt.Errorf("%w: %w", costdata.ErrCredentials, errAWSAccessKeyMissing)
	service := newNodeCostService(nodeCostSources{
		resolveProfile: func(string) (costdata.AWSAuthentication, error) {
			return costdata.AWSAuthentication{Name: "billing", Profile: "billing"}, resolveErr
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
	service.lookupEC2 = func(context.Context, costdata.AWSAuthentication, string, string) (float64, error) {
		return 0, fmt.Errorf("%w: no hourly rate for c6a.large", costdata.ErrRateMissing)
	}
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

func TestAWSProfileEditsPreserveTheClustersNamespaceScope(t *testing.T) {
	setTestConfigEnv(t)
	preferences := newSettingsEffectsTestFixture(t).Preferences
	const clusterID = "config:pricing"
	_, err := preferences.saveClusterAllowedNamespaces(clusterID, []string{"apps"})
	require.NoError(t, err)
	require.Error(t, preferences.SetClusterAWSProfile("", "sandbox"))
	require.Error(t, preferences.SetClusterAWSProfile(clusterID, "unsaved"))
	require.NoError(t, preferences.AddAWSProfile(" sandbox "))
	require.NoError(t, preferences.SetClusterAWSProfile(clusterID, "sandbox"))
	_, err = preferences.saveClusterAllowedNamespaces(clusterID, []string{"jobs"})
	require.NoError(t, err)
	settings, err := preferences.GetAWSProfileSettings(clusterID)
	require.NoError(t, err)
	require.Equal(t, "sandbox", settings.AssignedProfile)
	require.NoError(t, preferences.SetClusterAWSProfile(clusterID, ""))
	namespaces, err := preferences.clusterAllowedNamespaces(clusterID)
	require.NoError(t, err)
	require.Equal(t, []string{"jobs"}, namespaces)
}
