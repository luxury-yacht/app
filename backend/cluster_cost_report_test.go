package backend

import (
	"context"
	"testing"

	"github.com/luxury-yacht/app/backend/costdata"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	cgofake "k8s.io/client-go/kubernetes/fake"
)

type fixtureComputeRates struct{}

func (fixtureComputeRates) EC2(context.Context, string, string) (float64, error) { return 1, nil }
func (fixtureComputeRates) Fargate(context.Context, string) (costdata.FargateRates, error) {
	return costdata.FargateRates{CPU: 1, Memory: 2}, nil
}

func TestClusterCostReportAllocatesLiveNodeRatesInBothModes(t *testing.T) {
	controller := true
	node := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "worker", Labels: map[string]string{corev1.LabelTopologyRegion: "us-east-1", corev1.LabelInstanceTypeStable: "c6a.large"}},
		Spec:       corev1.NodeSpec{ProviderID: "aws:///us-east-1a/i-123"},
		Status:     corev1.NodeStatus{NodeInfo: corev1.NodeSystemInfo{OperatingSystem: "linux"}, Allocatable: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("2"), corev1.ResourceMemory: resource.MustParse("4Gi")}},
	}
	rs := &appsv1.ReplicaSet{ObjectMeta: metav1.ObjectMeta{Name: "web-5", Namespace: "apps", OwnerReferences: []metav1.OwnerReference{{APIVersion: "apps/v1", Kind: "Deployment", Name: "web", Controller: &controller}}}}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "web-1", Namespace: "apps", OwnerReferences: []metav1.OwnerReference{{APIVersion: "apps/v1", Kind: "ReplicaSet", Name: rs.Name, Controller: &controller}}},
		Spec:       corev1.PodSpec{NodeName: "worker", Containers: []corev1.Container{{Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("1"), corev1.ResourceMemory: resource.MustParse("2Gi")}}}}},
		Status:     corev1.PodStatus{Phase: corev1.PodRunning},
	}
	clusterClient := cgofake.NewClientset(node, rs, pod)
	allowSelfSubjectAccessReviews(clusterClient)
	fixture := newResourceGatewayFixture()
	fixture.setCluster("config:aws", &clusterClients{client: clusterClient})
	service := NodeCostService{
		resolveProfile: func(id string) (costdata.AWSAuthentication, error) {
			require.Equal(t, "config:aws", id)
			return costdata.AWSAuthentication{Profile: "pricing"}, nil
		},
		readCostScope:    func(string) ([]string, error) { return nil, nil },
		readClusterCosts: fixture.gateway.readClusterCostInputs,
		openComputeRates: func(context.Context, costdata.AWSAuthentication) (computeRates, error) {
			return fixtureComputeRates{}, nil
		},
	}
	report, err := service.GetClusterCostReport(t.Context(), "config:aws")
	require.NoError(t, err)
	require.Equal(t, "ready", report.Status)
	require.Equal(t, 1, report.PricedNodes)
	require.Equal(t, 1.0, report.TotalHourlyUSD)
	require.Equal(t, 1.0, report.RequestBased.Pods[0].HourlyUSD)
	require.Equal(t, "config:aws", report.RequestBased.Pods[0].Ref.ClusterID)
	require.Equal(t, 0.5, report.CapacityBased.Workloads[0].HourlyUSD)
	require.Equal(t, "web", report.CapacityBased.Workloads[0].Ref.Name)
	require.Equal(t, "Deployment", report.CapacityBased.Workloads[0].Ref.Kind)
	require.Equal(t, 0.5, report.CapacityBased.IdleHourlyUSD)
}

func TestFargateCostUsesBilledSizeWithoutAllocatingIdleCapacity(t *testing.T) {
	const cluster = "config:eks"
	node := corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "fargate", Labels: map[string]string{
		"eks.amazonaws.com/compute-type": "fargate", corev1.LabelTopologyRegion: "us-east-1",
	}}}
	pod := corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "app", Namespace: "apps", Annotations: map[string]string{"CapacityProvisioned": "0.25vCPU 0.5GB"}},
		Spec:       corev1.PodSpec{NodeName: node.Name}, Status: corev1.PodStatus{Phase: corev1.PodRunning},
	}
	pods, billed := costPods(cluster, []corev1.Pod{pod}, nil)
	priced := priceComputeNodes(t.Context(), cluster, []corev1.Node{node}, billed, fixtureComputeRates{})
	require.Len(t, priced, 1)
	report, err := allocateClusterCostReport(ClusterCostReport{ClusterID: cluster}, priced, pods)
	require.NoError(t, err)
	require.Equal(t, 1.25, report.TotalHourlyUSD)
	require.Equal(t, 1.25, report.CapacityBased.Pods[0].HourlyUSD)
	require.Zero(t, report.CapacityBased.IdleHourlyUSD)
}

func TestClusterCostReportDoesNotReadOutsideUserNamespaceScope(t *testing.T) {
	service := NodeCostService{readCostScope: func(id string) ([]string, error) {
		require.Equal(t, "config:scoped", id)
		return []string{"team-a"}, nil
	}}
	report, err := service.GetClusterCostReport(t.Context(), "config:scoped")
	require.NoError(t, err)
	require.Equal(t, "scoped", report.Status)
}
