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
	"k8s.io/apimachinery/pkg/types"
)

// ControllerOwners indexes one cluster's LIST of a single controller kind.
// A same-name replacement cannot establish the previous instance's ancestry.
type ControllerOwners map[controllerKey]metav1.OwnerReference

type controllerKey struct {
	namespace, name string
	uid             types.UID
}

func (owners ControllerOwners) Add(object metav1.Object) {
	if controller := metav1.GetControllerOfNoCopy(object); controller != nil {
		owners[controllerKey{object.GetNamespace(), object.GetName(), object.GetUID()}] = *controller
	}
}

func (owners ControllerOwners) Lookup(namespace, name string, uid types.UID) (metav1.OwnerReference, bool) {
	ref, ok := owners[controllerKey{namespace, name, uid}]
	return ref, ok
}

type ControllerOwnerLookup func(namespace, name string, uid types.UID) (metav1.OwnerReference, bool)

const appsAPIVersion = "apps/v1"

// BuildStreamSummary builds the pod row, resolving controller ancestry from the
// supplied ReplicaSet lister and Job lookup. The row carries no usage; the snapshot
// joins the current metrics sample onto served copies.
func BuildStreamSummary(meta streamrows.ClusterMeta, pod *corev1.Pod, rsOwners, jobOwnerLookup ControllerOwnerLookup) streamrows.PodSummary {
	return ProjectStream(meta, pod, rsOwners, jobOwnerLookup).Summary
}

// StreamProjection makes the same Pod observation available to its row,
// relationship and aggregate projectors. Only their reduced outputs are retained.
type StreamProjection struct {
	Summary streamrows.PodSummary
	Facts   Facts
	Model   resourcemodel.ResourceModel
}

// CostWorkloadOwner names the controller to which the pod's compute cost is
// attributed. A ReplicaSet contributes to its Deployment and a Job to its
// CronJob when that owner is known, as in the pod rows. ok is false for a pod
// without a controller. The owner's scope is the caller's to resolve: a
// mirror pod's controller is its cluster-scoped Node.
func CostWorkloadOwner(pod *corev1.Pod, rsOwners, jobOwners ControllerOwnerLookup) (gvk schema.GroupVersionKind, name string, ok bool) {
	owner := resolvePodOwner(pod, rsOwners, jobOwners)
	gv, err := schema.ParseGroupVersion(owner.apiVersion)
	if err != nil || owner.apiVersion == "" {
		return schema.GroupVersionKind{}, "", false
	}
	return gv.WithKind(owner.kind), owner.name, true
}

// BuildStreamSummaryFromRSMap builds the pod row with a pre-built ReplicaSet->
// Deployment owner map (the full-snapshot path shares one map across all pods).
func BuildStreamSummaryFromRSMap(meta streamrows.ClusterMeta, pod *corev1.Pod, rsMap ControllerOwners) streamrows.PodSummary {
	return ProjectStream(meta, pod, rsMap.Lookup, nil).Summary
}

func ProjectStream(meta streamrows.ClusterMeta, pod *corev1.Pod, rsOwners, jobOwnerLookup ControllerOwnerLookup) StreamProjection {
	if pod == nil {
		return StreamProjection{}
	}
	podFacts := BuildFacts(pod)
	model := resourceModelFromFacts(meta.ClusterID, pod, podFacts)
	owner := resolvePodOwner(pod, rsOwners, jobOwnerLookup)
	cpuReq, cpuLim, memReq, memLim := CalculatePodResources(*pod)
	row := streamrows.PodSummary{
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
		OwnerUID:              owner.uid,
		DirectOwnerUID:        owner.directUID,
		DirectOwnerKind:       owner.directKind,
		DirectOwnerName:       owner.directName,
		DirectOwnerAPIVersion: owner.directAPIVersion,
		CPURequestMilli:       cpuReq.MilliValue(),
		CPULimitMilli:         cpuLim.MilliValue(),
		MemoryRequestBytes:    memReq.Value(),
		MemoryLimitBytes:      memLim.Value(),
	}
	return StreamProjection{Summary: row, Facts: podFacts, Model: model}
}

// podOwner carries both owner identities a pod row stores: the direct
// controlling ownerRef as written on the pod, and the resolved owner with a
// ReplicaSet mapped to its Deployment or a Job mapped to its CronJob.
type podOwner struct {
	uid, directUID                           string
	kind, name, apiVersion                   string
	directKind, directName, directAPIVersion string
}

func resolvePodOwner(pod *corev1.Pod, rsOwners, jobOwnerLookup ControllerOwnerLookup) podOwner {
	owner := metav1.GetControllerOf(pod)
	if owner == nil {
		return podOwner{kind: "None", name: "None"}
	}
	resolved := podOwner{
		uid:              string(owner.UID),
		directUID:        string(owner.UID),
		kind:             owner.Kind,
		name:             owner.Name,
		apiVersion:       owner.APIVersion,
		directKind:       owner.Kind,
		directName:       owner.Name,
		directAPIVersion: owner.APIVersion,
	}
	if parent, ok := podControllerParent(pod.Namespace, owner, rsOwners, jobOwnerLookup); ok {
		resolved.uid = string(parent.UID)
		resolved.kind = parent.Kind
		resolved.name = parent.Name
		resolved.apiVersion = parent.APIVersion
	}
	return resolved
}

func podControllerParent(namespace string, owner *metav1.OwnerReference, rsOwners, jobOwners ControllerOwnerLookup) (metav1.OwnerReference, bool) {
	switch {
	case owner.APIVersion == appsAPIVersion && owner.Kind == "ReplicaSet" && rsOwners != nil:
		parent, ok := rsOwners(namespace, owner.Name, owner.UID)
		return parent, ok && isControllerKind(parent, appsAPIVersion, "Deployment")
	case owner.APIVersion == "batch/v1" && owner.Kind == "Job" && jobOwners != nil:
		parent, ok := jobOwners(namespace, owner.Name, owner.UID)
		return parent, ok && isControllerKind(parent, "batch/v1", "CronJob")
	default:
		return metav1.OwnerReference{}, false
	}
}

func isControllerKind(owner metav1.OwnerReference, apiVersion, kind string) bool {
	return owner.Controller != nil && *owner.Controller && owner.APIVersion == apiVersion && owner.Kind == kind
}
