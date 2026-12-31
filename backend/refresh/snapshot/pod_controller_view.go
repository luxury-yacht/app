package snapshot

import (
	"github.com/luxury-yacht/app/backend/kind/streamrows"
	"github.com/luxury-yacht/app/backend/refresh/ingest"
	"k8s.io/apimachinery/pkg/runtime/schema"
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
		key := workloadOwnerKey(child.Kind, node.Namespace, node.Name)
		owner := node.Controller()
		if owner.Kind != parent.Kind || owner.APIVersion != parent.GroupVersion().String() || owner.Name == "" {
			return key, podController{}
		}
		return key, podController{node.UID, owner.APIVersion, owner.Kind, owner.Name}
	}
}

func podControllerKey(bundle ingest.Bundle) string {
	row, ok := bundle.Table.(PodSummary)
	if !ok || row.DirectOwnerName == "" {
		return ""
	}
	switch {
	case row.DirectOwnerKind == ReplicaSetGVK.Kind && row.DirectOwnerAPIVersion == ReplicaSetGVK.GroupVersion().String(),
		row.DirectOwnerKind == JobGVK.Kind && row.DirectOwnerAPIVersion == JobGVK.GroupVersion().String():
		return workloadOwnerKey(row.DirectOwnerKind, row.Ref.Namespace, row.DirectOwnerName)
	}
	return ""
}

func derivePodController(bundle ingest.Bundle, parent podController) (ingest.Bundle, bool) {
	row, ok := bundle.Table.(PodSummary)
	if !ok {
		return bundle, false
	}
	direct := bundle.Relationships.Controller()
	if parent.name == "" || (direct.UID != "" && parent.sourceUID != "" && string(direct.UID) != parent.sourceUID) {
		parent = podController{apiVersion: row.DirectOwnerAPIVersion, kind: row.DirectOwnerKind, name: row.DirectOwnerName}
	}
	if row.OwnerAPIVersion == parent.apiVersion && row.OwnerName == parent.name && row.OwnerKind == parent.kind {
		return bundle, false
	}
	row.OwnerAPIVersion, row.OwnerKind, row.OwnerName = parent.apiVersion, parent.kind, parent.name
	bundle.Table = row
	if facts, ok := streamrows.PodObservation.Read(bundle.Facts); ok {
		facts.OwnerKey = podAggregateOwnerKey(row)
		facts.WorkloadKind = podWorkloadKind(row)
		bundle.Facts = streamrows.PodObservation.Store(facts)
	}
	return bundle, true
}
