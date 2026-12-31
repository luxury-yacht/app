// backend/refresh/snapshot/pod_aggregate.go
//
// projectPodAggregate reduces a typed Pod to the small streamrows.PodAggregate
// row that the cluster-overview, namespace-workloads, and node domains consume.
// It is the SINGLE place those domains' pod aggregation reads raw Pod spec/status
// fields, so a later ingest step can feed PodAggregate rows from a reflector
// without those domains ever touching a typed Pod.
//
// Every aggregate here reproduces the exact math the three domains used inline
// before this projector existed (see the per-field comments), so the re-pointed
// domains stay byte-equivalent.
package snapshot

import (
	"github.com/luxury-yacht/app/backend/kind/streamrows"
	daemonsetpkg "github.com/luxury-yacht/app/backend/resources/daemonset"
	deploymentpkg "github.com/luxury-yacht/app/backend/resources/deployment"
	jobpkg "github.com/luxury-yacht/app/backend/resources/job"
	podres "github.com/luxury-yacht/app/backend/resources/pods"
	statefulsetpkg "github.com/luxury-yacht/app/backend/resources/statefulset"
	corev1 "k8s.io/api/core/v1"
)

// PodOwnerSources supplies the ReplicaSet lookup for typed list projections.
type PodOwnerSources struct {
	ReplicaSetOwner podres.ReplicaSetOwnerLookup
}

// projectPodAggregate computes the per-pod aggregation row from a typed Pod.
// A nil pod yields the zero PodAggregate (matching the nil-skip guards the
// callers already apply before aggregating). The owner sources resolve
// controller ancestry through actual owner references. A nil ReplicaSet source
// leaves a ReplicaSet-owned Pod's WorkloadKind empty, matching the overview
// metrics-bucketing behavior when that relationship source is unavailable.
func projectPodAggregate(pod *corev1.Pod, sources PodOwnerSources) streamrows.PodAggregate {
	if pod == nil {
		return streamrows.PodAggregate{}
	}

	return projectPodAggregateFromProjection(pod, podres.ProjectStream(streamrows.ClusterMeta{}, pod, sources.ReplicaSetOwner, nil))
}

func projectPodAggregateFromProjection(pod *corev1.Pod, projection podres.StreamProjection) streamrows.PodAggregate {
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
		// The grouping key attributes metrics to the visible owning workload.
		OwnerKey: podAggregateOwnerKey(ownerSummary),
		// WorkloadKind is cluster-overview's metrics-bucketing kind: the controlling
		// owner's kind, with a ReplicaSet resolved to Deployment via the RS index
		// (the actual RS owner ref), matching clusterOverviewWorkloadKind exactly.
		WorkloadKind: podWorkloadKind(ownerSummary),
		// Status presentation is derived once from the typed pod (overview reads
		// exactly this string via BuildResourceModel(...).Status.Presentation).
		StatusPresentation: ownerSummary.StatusPresentation,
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

func podAggregateOwnerKey(summary streamrows.PodSummary) string {
	ownerKey := ""
	if summary.OwnerKind != "" && summary.OwnerKind != "None" && summary.OwnerName != "" && summary.OwnerName != "None" {
		ownerKey = workloadOwnerKey(summary.OwnerKind, summary.Ref.Namespace, summary.OwnerName)
	}
	// Jobs are visible workload rows, so their Pods remain attributed to the direct Job.
	if summary.DirectOwnerKind == "Job" && summary.DirectOwnerName != "" {
		ownerKey = workloadOwnerKey(summary.DirectOwnerKind, summary.Ref.Namespace, summary.DirectOwnerName)
	}
	return ownerKey
}

func sumContainerRestarts(statuses []corev1.ContainerStatus) int32 {
	var total int32
	for _, status := range statuses {
		total += status.RestartCount
	}
	return total
}

func podWorkloadKind(row streamrows.PodSummary) string {
	if row.DirectOwnerKind == jobpkg.Identity.Kind {
		return row.DirectOwnerKind
	}
	switch row.OwnerKind {
	case deploymentpkg.Identity.Kind, daemonsetpkg.Identity.Kind, statefulsetpkg.Identity.Kind:
		return row.OwnerKind
	}
	return ""
}
