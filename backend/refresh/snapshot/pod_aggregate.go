// Overview, Workloads and Nodes share the same Pod counters.
package snapshot

import (
	"github.com/luxury-yacht/app/backend/kind/streamrows"
	podres "github.com/luxury-yacht/app/backend/resources/pods"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
)

func projectPodAggregate(pod *corev1.Pod, parents map[string]podController) streamrows.PodAggregate {
	if pod == nil {
		return streamrows.PodAggregate{}
	}

	projection := podres.ProjectStream(streamrows.ClusterMeta{}, pod, nil, nil)
	return projectPodAggregateFromProjection(pod, projection, parents)
}

func projectPodAggregateFromProjection(pod *corev1.Pod, projection podres.StreamProjection, parents map[string]podController) streamrows.PodAggregate {
	ownerSummary := projection.Summary
	agg := streamrows.PodAggregate{
		Namespace: pod.Namespace,
		Name:      pod.Name,
		NodeName:  pod.Spec.NodeName,
		Phase:     string(pod.Status.Phase),
		AwaitingIPAllocation: pod.Spec.NodeName != "" && !pod.Spec.HostNetwork &&
			pod.DeletionTimestamp == nil && pod.Status.Phase == corev1.PodPending && pod.Status.PodIP == "",
		AwaitingVolumeSetup: podAwaitingVolumeSetup(pod),
		SchedulingFailure:   podSchedulingFailure(pod),
		ContainerCount:      len(pod.Spec.Containers),
		InitContainerCount:  len(pod.Spec.InitContainers),
		// Status presentation is derived once from the typed pod (overview reads
		// exactly this string via BuildResourceModel(...).Status.Presentation).
		StatusPresentation: ownerSummary.StatusPresentation,
	}
	if direct := metav1.GetControllerOfNoCopy(pod); direct != nil {
		var parent podController
		if len(parents) > 0 {
			gvk := schema.FromAPIVersionAndKind(direct.APIVersion, direct.Kind)
			parent = parents[WorkloadOwnerKey(gvk, pod.Namespace, direct.Name)]
			parent.apply(&ownerSummary, direct.UID)
		}
		agg.OwnerKey, agg.OwnerUID, agg.WorkloadKind = podWorkloadOwner(ownerSummary, direct.UID, parent.ownerUID)
	}
	if !podres.Finished(pod) {
		agg.CPURequestMilli, agg.CPULimitMilli = ownerSummary.CPURequestMilli, ownerSummary.CPULimitMilli
		agg.MemRequestBytes, agg.MemLimitBytes = ownerSummary.MemoryRequestBytes, ownerSummary.MemoryLimitBytes
	}

	// Readiness + the BuildFacts restart total (container + init + ephemeral).
	facts := projection.Facts
	agg.ReadyContainers = facts.ReadyContainers
	agg.TotalContainers = facts.TotalContainers
	agg.RestartCountFacts = facts.RestartCount

	// Container + init restart statuses only (the node/overview-hasRestarts sum,
	// which excludes ephemeral containers).
	agg.RestartCountContainersInit = sumContainerRestarts(pod.Status.ContainerStatuses) + sumContainerRestarts(pod.Status.InitContainerStatuses)

	return agg
}

// The Workloads table and Overview attribute usage to the same owner. A
// custom controller still owns its Pod but has no built-in Overview bucket.
func podWorkloadOwner(row streamrows.PodSummary, directUID, parentUID types.UID) (key, uid, bucket string) {
	gvk := schema.FromAPIVersionAndKind(row.OwnerAPIVersion, row.OwnerKind)
	direct := schema.FromAPIVersionAndKind(row.DirectOwnerAPIVersion, row.DirectOwnerKind)
	name := row.OwnerName
	// A CronJob's Pods contribute to the visible Job that launched them.
	if direct == JobGVK {
		gvk, name = JobGVK, row.DirectOwnerName
	}
	if gvk.Kind == "" || gvk.Kind == "None" || name == "" || name == "None" {
		return "", "", ""
	}
	uid = string(parentUID)
	if gvk == direct {
		uid = string(directUID)
	}
	switch gvk {
	case DeploymentGVK, DaemonSetGVK, StatefulSetGVK, JobGVK:
		bucket = gvk.Kind
	}
	return WorkloadOwnerKey(gvk, row.Ref.Namespace, name), uid, bucket
}

func sumContainerRestarts(statuses []corev1.ContainerStatus) int32 {
	var total int32
	for _, status := range statuses {
		total += status.RestartCount
	}
	return total
}
