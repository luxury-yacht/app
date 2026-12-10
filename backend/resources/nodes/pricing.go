package nodes

import (
	"strings"

	corev1 "k8s.io/api/core/v1"
)

// Clouds whose public Linux VM prices can price a node.
const (
	ListPriceCloudAWS   = "aws"
	ListPriceCloudAzure = "azure"
	ListPriceCloudGCP   = "gcp"
)

// ListPriceCapacity is how a list-priced node's VM is bought, which decides
// its rate.
type ListPriceCapacity string

const (
	ListPriceOnDemand ListPriceCapacity = "on-demand"
	ListPriceSpot     ListPriceCapacity = "spot"
)

// ListPriceCloud names the cloud whose public Linux VM prices cover the node:
// an EC2 instance, an Azure VM that is not an AKS virtual node, or a GKE
// Standard VM without GPUs. EKS Fargate, GKE Autopilot, GPUs billed apart from
// their VM, and every other node return "".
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
	case strings.HasPrefix(providerID, "gce://") && gkeStandardVMWithoutGPUs(node):
		return ListPriceCloudGCP
	default:
		return ""
	}
}

// gkeStandardVMWithoutGPUs reports whether a GKE node is billed as its VM
// alone: Autopilot bills its pods' requests instead (Google marks its nodes
// with the gk3- name prefix), and attached GPUs are billed separately.
func gkeStandardVMWithoutGPUs(node *corev1.Node) bool {
	return !strings.HasPrefix(node.Name, "gk3-") && node.Labels["cloud.google.com/gke-accelerator"] == ""
}

// spotLabels are the labels that mark a node's VM as Spot capacity, with
// their Spot value: Karpenter, EKS managed node groups, AKS node pools, and
// GKE (whose preemptible VMs are billed at Spot prices).
var spotLabels = map[string]string{
	"karpenter.sh/capacity-type":            "spot",
	"eks.amazonaws.com/capacityType":        "spot",
	"kubernetes.azure.com/scalesetpriority": "spot",
	"cloud.google.com/gke-spot":             "true",
	"cloud.google.com/gke-preemptible":      "true",
	"cloud.google.com/gke-provisioning":     "spot",
}

// NodeListPriceCapacity is how a list-priced node's VM is bought: Spot when
// its platform labels it Spot, otherwise on demand. A Spot instance nothing
// labels is indistinguishable and counts as on demand. A node no list price
// covers has no capacity.
func NodeListPriceCapacity(node *corev1.Node) ListPriceCapacity {
	if ListPriceCloud(node) == "" {
		return ""
	}
	for label, spot := range spotLabels {
		if strings.EqualFold(node.Labels[label], spot) {
			return ListPriceSpot
		}
	}
	return ListPriceOnDemand
}
