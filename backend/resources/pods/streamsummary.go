/*
 * backend/resources/pods/streamsummary.go
 *
 * Pod's stream-summary builder, owned by the kind's package. Produces the neutral
 * streamrows.PodSummary row without usage: refresh/metrics transitively imports
 * resourcecontract, which imports every kind package, so a metrics import here
 * would cycle. The snapshot joins usage onto served copies.
 *
 * BuildStreamSummary resolves the pod's ReplicaSet->Deployment owner map from a
 * lister (the streaming path); BuildStreamSummaryFromRSMap takes a pre-built map
 * (the full-snapshot path builds one map for all pods).
 */

package pods

import (
	"fmt"

	"github.com/luxury-yacht/app/backend/kind/streamrows"
	"github.com/luxury-yacht/app/backend/resourcemodel"
	"github.com/luxury-yacht/app/backend/resources/common"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// JobControllerOwnerLookup resolves a directly owning Job to its controlling
// CronJob. It reports the complete parent identity so callers never infer the
// CronJob from a generated Job name.
type JobControllerOwnerLookup func(namespace, jobName string) (apiVersion, kind, name string, ok bool)

const appsAPIVersion = "apps/v1"

// BuildStreamSummary builds the pod row, resolving controller ancestry from the
// supplied ReplicaSet lister and Job lookup. The row carries no usage; the snapshot
// joins the current metrics sample onto served copies.
func BuildStreamSummary(meta streamrows.ClusterMeta, pod *corev1.Pod, rsOwners ReplicaSetOwnerLookup, jobOwnerLookup JobControllerOwnerLookup) streamrows.PodSummary {
	if pod == nil {
		return streamrows.PodSummary{}
	}
	return buildPodRow(meta, pod, buildReplicaSetDeploymentMapForPod(pod, rsOwners), jobOwnerLookup)
}

// ReplicaSetOwnerLookup returns a ReplicaSet's controlling owner reference, and
// whether the ReplicaSet is known. A known ReplicaSet with no controller
// returns a zero reference.
type ReplicaSetOwnerLookup func(namespace, name string) (metav1.OwnerReference, bool)

// CostWorkloadRef identifies the controller to which the pod's compute cost is
// attributed. A ReplicaSet contributes to its Deployment and a Job to its
// CronJob when that owner is known, as in the pod rows.
func CostWorkloadRef(clusterID string, pod *corev1.Pod, rsOwners ReplicaSetOwnerLookup, jobOwners JobControllerOwnerLookup) *resourcemodel.ResourceRef {
	owner := resolvePodOwner(pod, buildReplicaSetDeploymentMapForPod(pod, rsOwners), jobOwners)
	gv, err := schema.ParseGroupVersion(owner.apiVersion)
	if err != nil {
		return nil
	}
	ref := resourcemodel.ResourceRef{ClusterID: clusterID, Group: gv.Group, Version: gv.Version, Kind: owner.kind, Namespace: pod.Namespace, Name: owner.name}
	if resourcemodel.ValidateResourceRef(ref) != nil {
		return nil
	}
	return &ref
}

// BuildStreamSummaryFromRSMap builds the pod row with a pre-built ReplicaSet->
// Deployment owner map (the full-snapshot path shares one map across all pods).
func BuildStreamSummaryFromRSMap(meta streamrows.ClusterMeta, pod *corev1.Pod, rsMap map[string]string) streamrows.PodSummary {
	if pod == nil {
		return streamrows.PodSummary{}
	}
	return buildPodRow(meta, pod, rsMap, nil)
}

func buildPodRow(meta streamrows.ClusterMeta, pod *corev1.Pod, rsMap map[string]string, jobOwnerLookup JobControllerOwnerLookup) streamrows.PodSummary {
	model := BuildResourceModel(meta.ClusterID, pod)
	podFacts := BuildFacts(pod)
	owner := resolvePodOwner(pod, rsMap, jobOwnerLookup)
	cpuReq, cpuLim, memReq, memLim := computeResourceTotals(pod)
	return streamrows.PodSummary{
		Ref:                   model.Ref,
		Metadata:              streamrows.NewResourceMetadata(pod),
		Node:                  pod.Spec.NodeName,
		Status:                model.Status.Label,
		StatusState:           model.Status.State,
		StatusPresentation:    model.Status.Presentation,
		StatusReason:          model.Status.Reason,
		Ready:                 fmt.Sprintf("%d/%d", podFacts.ReadyContainers, podFacts.TotalContainers),
		Restarts:              podFacts.RestartCount,
		Age:                   streamrows.FormatAge(pod.CreationTimestamp.Time),
		AgeTimestamp:          streamrows.CreationMillis(pod),
		OwnerKind:             owner.kind,
		OwnerName:             owner.name,
		PortForwardAvailable:  common.HasForwardableContainerPorts(pod.Spec.Containers),
		OwnerAPIVersion:       owner.apiVersion,
		DirectOwnerKind:       owner.directKind,
		DirectOwnerName:       owner.directName,
		DirectOwnerAPIVersion: owner.directAPIVersion,
		CPURequestMilli:       cpuReq,
		CPULimitMilli:         cpuLim,
		MemoryRequestBytes:    memReq,
		MemoryLimitBytes:      memLim,
	}
}

// podOwner carries both owner identities a pod row stores: the direct
// controlling ownerRef as written on the pod, and the resolved owner with a
// ReplicaSet mapped to its Deployment or a Job mapped to its CronJob.
type podOwner struct {
	kind, name, apiVersion                   string
	directKind, directName, directAPIVersion string
}

func resolvePodOwner(pod *corev1.Pod, rsMap map[string]string, jobOwnerLookup JobControllerOwnerLookup) podOwner {
	owner := metav1.GetControllerOf(pod)
	if owner == nil {
		return podOwner{kind: "None", name: "None"}
	}
	resolved := podOwner{
		kind:             owner.Kind,
		name:             owner.Name,
		apiVersion:       owner.APIVersion,
		directKind:       owner.Kind,
		directName:       owner.Name,
		directAPIVersion: owner.APIVersion,
	}
	if owner.APIVersion == appsAPIVersion && owner.Kind == "ReplicaSet" {
		if deployment, ok := rsMap[owner.Name]; ok {
			resolved.kind = "Deployment"
			resolved.name = deployment
			resolved.apiVersion = appsAPIVersion
		}
	}
	if owner.APIVersion == "batch/v1" && owner.Kind == "Job" && jobOwnerLookup != nil {
		if apiVersion, kind, name, ok := jobOwnerLookup(pod.Namespace, owner.Name); ok {
			resolved.kind = kind
			resolved.name = name
			resolved.apiVersion = apiVersion
		}
	}
	return resolved
}

func computeResourceTotals(pod *corev1.Pod) (cpuReq, cpuLim, memReq, memLim int64) {
	if pod == nil {
		return 0, 0, 0, 0
	}
	for _, container := range pod.Spec.Containers {
		if cpu := container.Resources.Requests.Cpu(); cpu != nil {
			cpuReq += cpu.MilliValue()
		}
		if cpu := container.Resources.Limits.Cpu(); cpu != nil {
			cpuLim += cpu.MilliValue()
		}
		if mem := container.Resources.Requests.Memory(); mem != nil {
			memReq += mem.Value()
		}
		if mem := container.Resources.Limits.Memory(); mem != nil {
			memLim += mem.Value()
		}
	}
	return cpuReq, cpuLim, memReq, memLim
}

func buildReplicaSetDeploymentMapForPod(pod *corev1.Pod, rsOwners ReplicaSetOwnerLookup) map[string]string {
	result := make(map[string]string)
	if pod == nil || rsOwners == nil {
		return result
	}
	for _, owner := range pod.OwnerReferences {
		if !isControllerKind(owner, appsAPIVersion, "ReplicaSet") {
			continue
		}
		rsController, known := rsOwners(pod.Namespace, owner.Name)
		if !known {
			continue
		}
		if name, ok := deploymentControllerName([]metav1.OwnerReference{rsController}); ok {
			result[owner.Name] = name
		}
	}
	return result
}

func deploymentControllerName(owners []metav1.OwnerReference) (string, bool) {
	for _, owner := range owners {
		if isControllerKind(owner, appsAPIVersion, "Deployment") {
			return owner.Name, true
		}
	}
	return "", false
}

func isControllerKind(owner metav1.OwnerReference, apiVersion, kind string) bool {
	return owner.Controller != nil && *owner.Controller && owner.APIVersion == apiVersion && owner.Kind == kind
}
