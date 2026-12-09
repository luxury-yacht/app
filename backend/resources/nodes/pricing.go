package nodes

import (
	"strings"

	corev1 "k8s.io/api/core/v1"
)

// SupportsEC2ListPrice identifies nodes covered by the Linux EC2 list-rate estimate.
func SupportsEC2ListPrice(node *corev1.Node) bool {
	return strings.HasPrefix(node.Spec.ProviderID, "aws://") &&
		node.Labels["eks.amazonaws.com/compute-type"] != "fargate" &&
		node.Status.NodeInfo.OperatingSystem == "linux"
}
