package nodes

import (
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// The cloud whose on-demand list price covers a node decides whether the
// node is priced. Capacity billed another way (Fargate, Spot, virtual nodes)
// must stay unpriced rather than be charged the on-demand VM rate.
func TestListPriceCloudCoversOnlyOnDemandLinuxVMs(t *testing.T) {
	node := func(providerID, os string, labels map[string]string) *corev1.Node {
		return &corev1.Node{
			ObjectMeta: metav1.ObjectMeta{Name: "worker", Labels: labels},
			Spec:       corev1.NodeSpec{ProviderID: providerID},
			Status:     corev1.NodeStatus{NodeInfo: corev1.NodeSystemInfo{OperatingSystem: os}},
		}
	}
	const aks = "azure:///subscriptions/sub/resourceGroups/mc_rg/providers/Microsoft.Compute/virtualMachineScaleSets/aks-pool-1/virtualMachines/0"
	for name, tc := range map[string]struct {
		node *corev1.Node
		want string
	}{
		"EC2 instance":       {node("aws:///us-east-1a/i-123", "linux", nil), ListPriceCloudAWS},
		"EKS Fargate":        {node("aws:///us-east-1a/fargate-ip", "linux", map[string]string{"eks.amazonaws.com/compute-type": "fargate"}), ""},
		"Windows EC2":        {node("aws:///us-east-1a/i-456", "windows", nil), ""},
		"AKS VM":             {node(aks, "linux", nil), ListPriceCloudAzure},
		"AKS Spot VM":        {node(aks, "linux", map[string]string{"kubernetes.azure.com/scalesetpriority": "spot"}), ""},
		"AKS virtual node":   {node(aks, "linux", map[string]string{"type": "virtual-kubelet"}), ""},
		"Windows AKS VM":     {node(aks, "windows", nil), ""},
		"GKE VM":             {node("gce://project/us-central1-a/gke-worker", "linux", nil), ""},
		"no provider at all": {node("", "linux", nil), ""},
	} {
		require.Equal(t, tc.want, ListPriceCloud(tc.node), name)
	}
}
