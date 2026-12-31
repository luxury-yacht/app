package snapshot

import (
	"github.com/luxury-yacht/app/backend/kind/streamrows"
	"github.com/luxury-yacht/app/backend/refresh/ingest"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
)

// PodOwnerKeyIndexName indexes the visible workload for usage rollups. The
// separate dependency index always follows the Pod's direct owner.
const PodOwnerKeyIndexName = podOwnerKeyIndexName
const podControllerIndexName = "pods:direct-controller"

type podController struct {
	sourceUID  string
	apiVersion string
	kind       string
	name       string
}

// RegisterPodControllerView derives ancestry from the same owner references
// used by the object map. Each key lives inside a single cluster generation.
func RegisterPodControllerView(m *ingest.IngestManager) error {
	return ingest.RegisterDerivedView(m, ingest.DerivedView[podController]{
		Target: PodGVR, Index: podControllerIndexName,
		Sources: map[schema.GroupVersionResource]func(ingest.Bundle) (string, podController){
			ReplicaSetGVR: controllerSource(ReplicaSetGVK, DeploymentGVK),
			JobGVR:        controllerSource(JobGVK, CronJobGVK),
		},
		Dependency: podControllerKey,
		Apply:      derivePodController,
	})
}

func controllerSource(child, parent schema.GroupVersionKind) func(ingest.Bundle) (string, podController) {
	return func(bundle ingest.Bundle) (string, podController) {
		node := bundle.Relationships
		if node == nil {
			return "", podController{}
		}
		key := WorkloadOwnerKey(child, node.Namespace, node.Name)
		return key, controllerParent(node.UID, node.Controller(), parent)
	}
}

func controllerParent(sourceUID string, owner metav1.OwnerReference, parent schema.GroupVersionKind) podController {
	if owner.Kind != parent.Kind || owner.APIVersion != parent.GroupVersion().String() || owner.Name == "" {
		return podController{}
	}
	return podController{sourceUID, owner.APIVersion, owner.Kind, owner.Name}
}

func podControllerKey(bundle ingest.Bundle) string {
	row, ok := bundle.Table.(PodSummary)
	if !ok || row.DirectOwnerName == "" {
		return ""
	}
	direct := schema.FromAPIVersionAndKind(row.DirectOwnerAPIVersion, row.DirectOwnerKind)
	switch direct {
	case ReplicaSetGVK, JobGVK:
		return WorkloadOwnerKey(direct, row.Ref.Namespace, row.DirectOwnerName)
	}
	return ""
}

// The Pod itself names its direct owner. Only the next hop depends on
// access to the ReplicaSet or Job, which may have changed since intake.
func restrictPodOwner(row *PodSummary, visible rowVisibility) bool {
	if row.DirectOwnerKind == "" || row.DirectOwnerKind == row.OwnerKind || visible(row.DirectOwnerKind, row.Ref.Namespace) {
		return false
	}
	return (podController{}).apply(row, "")
}

var replicaSetSource = typedTableResourceSource{Kind: ReplicaSetGVK.Kind, Group: ReplicaSetGVR.Group, Resource: ReplicaSetGVR.Resource}

func derivePodController(bundle ingest.Bundle, parent podController) (ingest.Bundle, bool) {
	row, ok := bundle.Table.(PodSummary)
	if !ok {
		return bundle, false
	}
	if !parent.apply(&row, bundle.Relationships.Controller().UID) {
		return bundle, false
	}
	bundle.Table = row
	if facts, ok := streamrows.PodObservation.Read(bundle.Facts); ok {
		facts.OwnerKey, facts.WorkloadKind = podWorkloadOwner(row)
		bundle.Facts = streamrows.PodObservation.Store(facts)
	}
	return bundle, true
}

// The list-only Overview path and the live view can both observe a controller
// and a Pod from different points in time. A new UID breaks the relationship.
func (parent podController) apply(row *PodSummary, directUID types.UID) bool {
	if parent.name == "" || (directUID != "" && parent.sourceUID != "" && string(directUID) != parent.sourceUID) {
		parent = podController{apiVersion: row.DirectOwnerAPIVersion, kind: row.DirectOwnerKind, name: row.DirectOwnerName}
	}
	if row.OwnerAPIVersion == parent.apiVersion && row.OwnerName == parent.name && row.OwnerKind == parent.kind {
		return false
	}
	row.OwnerAPIVersion, row.OwnerKind, row.OwnerName = parent.apiVersion, parent.kind, parent.name
	return true
}
