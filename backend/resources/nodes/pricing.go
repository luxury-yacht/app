package nodes

import (
	"strings"

	corev1 "k8s.io/api/core/v1"
)

// Clouds whose public Linux VM prices can price a node.
const (
	ListPriceCloudAWS   = "aws"
	ListPriceCloudAzure = "azure"
)

// ListPriceCapacity is how a list-priced node's VM is bought, which decides
// its rate.
type ListPriceCapacity string

const (
	ListPriceOnDemand ListPriceCapacity = "on-demand"
	ListPriceSpot     ListPriceCapacity = "spot"
)

// ListPriceCloud names the cloud whose public Linux VM prices cover the node:
// an EC2 instance, or an Azure VM that is not an AKS virtual node. EKS Fargate
// and every other node, which are billed another way or not at all, return "".
func ListPriceCloud(node *corev1.Node) string {
	if node.Status.NodeInfo.OperatingSystem != "linux" {
		return ""
	}
	providerID := node.Spec.ProviderID
	switch {
	case strings.HasPrefix(providerID, "aws://") && node.Labels["eks.amazonaws.com/compute-type"] != "fargate":
		return ListPriceCloudAWS
	case strings.HasPrefix(providerID, "azure://") && node.Labels["type"] != "virtual-kubelet":
		return ListPriceCloudAzure
	default:
		return ""
	}
}

// NodeListPriceCapacity is how a list-priced node's VM is bought: Spot when
// Karpenter, an EKS managed node group, or an AKS node pool labels it Spot,
// otherwise on demand. A Spot instance nothing labels is indistinguishable
// and counts as on demand. A node no list price covers has no capacity.
func NodeListPriceCapacity(node *corev1.Node) ListPriceCapacity {
	if ListPriceCloud(node) == "" {
		return ""
	}
	if strings.EqualFold(node.Labels["karpenter.sh/capacity-type"], "spot") ||
		strings.EqualFold(node.Labels["eks.amazonaws.com/capacityType"], "spot") ||
		strings.EqualFold(node.Labels["kubernetes.azure.com/scalesetpriority"], "spot") {
		return ListPriceSpot
	}
	return ListPriceOnDemand
}
