package nodes

import (
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// The cloud whose public VM list price covers a node decides whether the
// node is priced, and its capacity which rate: a Spot VM must be charged the
// Spot rate, never the on-demand one. Capacity billed another way (Fargate,
// virtual nodes) stays unpriced.
func TestListPriceCoversLinuxVMsAtTheirCapacity(t *testing.T) {
	node := func(providerID, os string, labels map[string]string) *corev1.Node {
		return &corev1.Node{
			ObjectMeta: metav1.ObjectMeta{Name: "worker", Labels: labels},
			Spec:       corev1.NodeSpec{ProviderID: providerID},
			Status:     corev1.NodeStatus{NodeInfo: corev1.NodeSystemInfo{OperatingSystem: os}},
		}
	}
	const aks = "azure:///subscriptions/sub/resourceGroups/mc_rg/providers/Microsoft.Compute/virtualMachineScaleSets/aks-pool-1/virtualMachines/0"
	const ec2 = "aws:///us-east-1a/i-123"
	for name, tc := range map[string]struct {
		node     *corev1.Node
		cloud    string
		capacity ListPriceCapacity
	}{
		"EC2 instance":            {node(ec2, "linux", nil), ListPriceCloudAWS, ListPriceOnDemand},
		"EKS managed Spot node":   {node(ec2, "linux", map[string]string{"eks.amazonaws.com/capacityType": "SPOT"}), ListPriceCloudAWS, ListPriceSpot},
		"Karpenter Spot node":     {node(ec2, "linux", map[string]string{"karpenter.sh/capacity-type": "spot"}), ListPriceCloudAWS, ListPriceSpot},
		"Karpenter on-demand":     {node(ec2, "linux", map[string]string{"karpenter.sh/capacity-type": "on-demand"}), ListPriceCloudAWS, ListPriceOnDemand},
		"EKS Fargate":             {node("aws:///us-east-1a/fargate-ip", "linux", map[string]string{"eks.amazonaws.com/compute-type": "fargate"}), "", ""},
		"Windows EC2":             {node("aws:///us-east-1a/i-456", "windows", nil), "", ""},
		"AKS VM":                  {node(aks, "linux", nil), ListPriceCloudAzure, ListPriceOnDemand},
		"AKS Spot VM":             {node(aks, "linux", map[string]string{"kubernetes.azure.com/scalesetpriority": "spot"}), ListPriceCloudAzure, ListPriceSpot},
		"AKS auto-provisioned VM": {node(aks, "linux", map[string]string{"karpenter.sh/capacity-type": "spot"}), ListPriceCloudAzure, ListPriceSpot},
		"AKS virtual node":        {node(aks, "linux", map[string]string{"type": "virtual-kubelet"}), "", ""},
		"Windows AKS VM":          {node(aks, "windows", nil), "", ""},
		"GKE VM":                  {node("gce://project/us-central1-a/gke-worker", "linux", nil), "", ""},
		"no provider at all":      {node("", "linux", nil), "", ""},
	} {
		require.Equal(t, tc.cloud, ListPriceCloud(tc.node), name)
		require.Equal(t, tc.capacity, NodeListPriceCapacity(tc.node), name)
	}
}
