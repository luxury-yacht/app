// ReplicaSet intake keeps the catalog summary and the relationship node
// shared by the object map and Pod controller view.
package snapshot

import (
	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/luxury-yacht/app/backend/kind/objectmapnode"
	"github.com/luxury-yacht/app/backend/objectcatalog"
	"github.com/luxury-yacht/app/backend/refresh/ingest"
	"github.com/luxury-yacht/app/backend/resources/replicaset"
)

// ReplicaSetGVR / ReplicaSetGVK key the owned ReplicaSet reflector.
var (
	ReplicaSetGVR = schema.GroupVersionResource{Group: replicaset.Identity.Group, Version: replicaset.Identity.Version, Resource: replicaset.Identity.Resource}
	ReplicaSetGVK = schema.GroupVersionKind{Group: replicaset.Identity.Group, Version: replicaset.Identity.Version, Kind: replicaset.Identity.Kind}
)

// NewReplicaSetIngestProjector returns the ProjectFunc for the owned ReplicaSet
// reflector. ReplicaSets have no table, so the bundle carries no Table half.
func NewReplicaSetIngestProjector(meta ClusterMeta) ingest.ProjectFunc {
	catalogProject := objectcatalog.SummaryProjector(meta.ClusterID, replicaset.Identity)
	nodeProject := objectmapnode.NewNodeProjector(replicaset.ObjectMapNode.Status, replicaset.ObjectMapNode.ActionFacts, replicaset.ObjectMapEdges)
	return func(obj interface{}) (interface{}, error) {
		rs, ok := obj.(*appsv1.ReplicaSet)
		if !ok {
			return nil, workloadProjectionError("ingest: replicaset projector received a non-ReplicaSet object")
		}
		var metaObj metav1.Object = rs
		return ingest.Bundle{
			Catalog:       catalogProject(metaObj),
			Relationships: new(nodeProject(meta.ClusterID, metaObj)),
		}, nil
	}
}
