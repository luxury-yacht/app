package nodes

import (
	"strings"

	corev1 "k8s.io/api/core/v1"
)

// Clouds whose public Linux on-demand VM list price can price a node.
const (
	ListPriceCloudAWS   = "aws"
	ListPriceCloudAzure = "azure"
)

// ListPriceCloud names the cloud whose public Linux on-demand VM list price
// covers the node: an EC2 instance, or an Azure VM that is neither Spot
// capacity nor an AKS virtual node. EKS Fargate and every other node, which
// are billed another way or not at all, return "".
func ListPriceCloud(node *corev1.Node) string {
	if node.Status.NodeInfo.OperatingSystem != "linux" {
		return ""
	}
	providerID := node.Spec.ProviderID
	switch {
	case strings.HasPrefix(providerID, "aws://") && node.Labels["eks.amazonaws.com/compute-type"] != "fargate":
		return ListPriceCloudAWS
	case strings.HasPrefix(providerID, "azure://") &&
		node.Labels["kubernetes.azure.com/scalesetpriority"] != "spot" && node.Labels["type"] != "virtual-kubelet":
		return ListPriceCloudAzure
	default:
		return ""
	}
}
