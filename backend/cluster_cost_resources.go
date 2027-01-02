package backend

import (
	"context"

	"github.com/luxury-yacht/app/backend/resourcemodel"
	"github.com/luxury-yacht/app/backend/resources/common"
	podres "github.com/luxury-yacht/app/backend/resources/pods"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/tools/pager"
)

func (g *ResourceGateway) nodeForPricing(ctx context.Context, ref resourcemodel.ResourceRef) (*corev1.Node, error) {
	deps, _, err := g.resolveClusterDependencies(ref.ClusterID)
	if err != nil {
		return nil, err
	}
	if err := requireResourcePermission(ctx, deps, resourcePermissionCheck{
		Version: ref.Version, Kind: ref.Kind, Name: ref.Name, Verb: "get",
	}); err != nil {
		return nil, err
	}
	return deps.KubernetesClient.CoreV1().Nodes().Get(ctx, ref.Name, metav1.GetOptions{})
}

// readClusterCostNodes lists the selected cluster's nodes for an on-demand
// report. The cost service checks namespace scope before this read.
func (g *ResourceGateway) readClusterCostNodes(ctx context.Context, clusterID string) ([]corev1.Node, error) {
	deps, _, err := g.resolveClusterDependencies(clusterID)
	if err != nil {
		return nil, err
	}
	if err := requireResourcePermission(ctx, deps, resourcePermissionCheck{Version: "v1", Kind: "Node", Verb: "list"}); err != nil {
		return nil, err
	}
	return readCostList[corev1.Node](ctx, metav1.ListOptions{}, func(ctx context.Context, opts metav1.ListOptions) (runtime.Object, error) {
		return deps.KubernetesClient.CoreV1().Nodes().List(ctx, opts)
	})
}

// readClusterCostPods lists running pods across all namespaces, so hidden pod
// requests cannot distort either allocation mode, plus the ReplicaSet and Job
// owners that attribute them to Deployments and CronJobs.
func (g *ResourceGateway) readClusterCostPods(ctx context.Context, clusterID string) (clusterCostPods, error) {
	deps, _, err := g.resolveClusterDependencies(clusterID)
	if err != nil {
		return clusterCostPods{}, err
	}
	if err := requireResourcePermission(ctx, deps, resourcePermissionCheck{Version: "v1", Kind: "Pod", Verb: "list"}); err != nil {
		return clusterCostPods{}, err
	}
	podOptions := metav1.ListOptions{FieldSelector: fields.OneTermEqualSelector("status.phase", string(corev1.PodRunning)).String()}
	pods, err := readCostList[corev1.Pod](ctx, podOptions, func(ctx context.Context, opts metav1.ListOptions) (runtime.Object, error) {
		return deps.KubernetesClient.CoreV1().Pods(corev1.NamespaceAll).List(ctx, opts)
	})
	if err != nil {
		return clusterCostPods{}, err
	}
	inputs := clusterCostPods{pods: pods, ownerScope: catalogKindScope(ctx, deps.ResourceResolver)}
	if costPodsHaveController(pods, "apps/v1", "ReplicaSet") {
		owners, err := readCostControllerOwners[appsv1.ReplicaSet](ctx, deps, resourcePermissionCheck{Group: "apps", Version: "v1", Kind: "ReplicaSet", Verb: "list"},
			func(ctx context.Context, opts metav1.ListOptions) (runtime.Object, error) {
				return deps.KubernetesClient.AppsV1().ReplicaSets(corev1.NamespaceAll).List(ctx, opts)
			})
		inputs.ownerResolutionLimited = err != nil
		inputs.replicaSetOwner = owners.Lookup
	}
	if costPodsHaveController(pods, "batch/v1", "Job") {
		owners, err := readCostControllerOwners[batchv1.Job](ctx, deps, resourcePermissionCheck{Group: "batch", Version: "v1", Kind: "Job", Verb: "list"},
			func(ctx context.Context, opts metav1.ListOptions) (runtime.Object, error) {
				return deps.KubernetesClient.BatchV1().Jobs(corev1.NamespaceAll).List(ctx, opts)
			})
		inputs.ownerResolutionLimited = inputs.ownerResolutionLimited || err != nil
		inputs.jobOwner = owners.Lookup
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

func costPodsHaveController(pods []corev1.Pod, apiVersion, kind string) bool {
	for i := range pods {
		owner := metav1.GetControllerOfNoCopy(&pods[i])
		if owner != nil && owner.Kind == kind && owner.APIVersion == apiVersion {
			return true
		}
	}
	return false
}

// readCostControllerOwners maps each listed controller instance to its
// controller. Objects without a controller are left out.
func readCostControllerOwners[T any, PT interface {
	*T
	metav1.Object
}](ctx context.Context, deps common.Dependencies, check resourcePermissionCheck, list pager.ListPageFunc) (podres.ControllerOwners, error) {
	if err := requireResourcePermission(ctx, deps, check); err != nil {
		return nil, err
	}
	items, err := readCostList[T](ctx, metav1.ListOptions{}, list)
	if err != nil {
		return nil, err
	}
	owners := make(podres.ControllerOwners, len(items))
	for i := range items {
		owners.Add(PT(&items[i]))
	}
	return owners, nil
}

// catalogKindScope reports whether a kind is namespaced, as the cluster's
// catalog says, resolving each kind once. It holds the request's context, so
// it serves only the report being built.
func catalogKindScope(ctx context.Context, resolver common.ResourceResolver) func(schema.GroupVersionKind) (bool, bool) {
	type kindScope struct{ namespaced, known bool }
	scopes := make(map[schema.GroupVersionKind]kindScope)
	return func(gvk schema.GroupVersionKind) (bool, bool) {
		scope, cached := scopes[gvk]
		if !cached && resolver != nil {
			resolved, ok, err := resolver.ResolveResourceForGVK(ctx, gvk)
			scope = kindScope{namespaced: resolved.Namespaced, known: ok && err == nil}
		}
		scopes[gvk] = scope
		return scope.namespaced, scope.known
	}
}
