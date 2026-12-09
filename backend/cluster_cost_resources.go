package backend

import (
	"context"

	"github.com/luxury-yacht/app/backend/resources/common"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/pager"
)

// readClusterCostInputs serves an on-demand report from the selected cluster.
// The cost service requires cluster-wide namespace scope before this read so
// hidden pod requests cannot distort either allocation mode.
func (g *ResourceGateway) readClusterCostInputs(ctx context.Context, clusterID string) (clusterCostInputs, error) {
	deps, _, err := g.resolveClusterDependencies(clusterID)
	if err != nil {
		return clusterCostInputs{}, err
	}
	for _, kind := range []string{"Node", "Pod"} {
		if err := requireResourcePermission(ctx, deps, resourcePermissionCheck{Version: "v1", Kind: kind, Verb: "list"}); err != nil {
			return clusterCostInputs{}, err
		}
	}
	client := deps.KubernetesClient
	nodes, err := readCostList[corev1.Node](ctx, metav1.ListOptions{}, func(ctx context.Context, opts metav1.ListOptions) (runtime.Object, error) {
		return client.CoreV1().Nodes().List(ctx, opts)
	})
	if err != nil {
		return clusterCostInputs{}, err
	}
	podOptions := metav1.ListOptions{FieldSelector: fields.OneTermEqualSelector("status.phase", string(corev1.PodRunning)).String()}
	pods, err := readCostList[corev1.Pod](ctx, podOptions, func(ctx context.Context, opts metav1.ListOptions) (runtime.Object, error) {
		return client.CoreV1().Pods(corev1.NamespaceAll).List(ctx, opts)
	})
	if err != nil {
		return clusterCostInputs{}, err
	}
	inputs := clusterCostInputs{nodes: nodes, pods: pods}
	if costPodsHaveReplicaSets(pods) {
		owners, err := readCostReplicaSetOwners(ctx, deps)
		inputs.ownerResolutionLimited = err != nil
		inputs.replicaSetOwner = func(namespace, name string) (metav1.OwnerReference, bool) {
			owner, ok := owners[namespace+"/"+name]
			return owner, ok
		}
	}
	return inputs, nil
}

func readCostList[T any](ctx context.Context, opts metav1.ListOptions, list pager.ListPageFunc) ([]T, error) {
	var items []T
	err := pager.New(list).EachListItem(ctx, opts, func(item runtime.Object) error {
		items = append(items, *any(item).(*T))
		return nil
	})
	return items, err
}

func costPodsHaveReplicaSets(pods []corev1.Pod) bool {
	for i := range pods {
		owner := metav1.GetControllerOfNoCopy(&pods[i])
		if owner != nil && owner.Kind == "ReplicaSet" && owner.APIVersion == "apps/v1" {
			return true
		}
	}
	return false
}

func readCostReplicaSetOwners(ctx context.Context, deps common.Dependencies) (map[string]metav1.OwnerReference, error) {
	if err := requireResourcePermission(ctx, deps, resourcePermissionCheck{Group: "apps", Version: "v1", Kind: "ReplicaSet", Verb: "list"}); err != nil {
		return nil, err
	}
	replicaSets, err := readCostList[appsv1.ReplicaSet](ctx, metav1.ListOptions{}, func(ctx context.Context, opts metav1.ListOptions) (runtime.Object, error) {
		return deps.KubernetesClient.AppsV1().ReplicaSets(corev1.NamespaceAll).List(ctx, opts)
	})
	if err != nil {
		return nil, err
	}
	owners := make(map[string]metav1.OwnerReference, len(replicaSets))
	for i := range replicaSets {
		rs := &replicaSets[i]
		if owner := metav1.GetControllerOfNoCopy(rs); owner != nil {
			owners[rs.Namespace+"/"+rs.Name] = *owner
		}
	}
	return owners, nil
}
