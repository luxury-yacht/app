package snapshot

import (
	"github.com/luxury-yacht/app/backend/kind/objectmap"
	"github.com/luxury-yacht/app/backend/kind/objectmapnode"
	"github.com/luxury-yacht/app/backend/kind/streamrows"
	"github.com/luxury-yacht/app/backend/objectcatalog"
	"github.com/luxury-yacht/app/backend/refresh/ingest"
	podres "github.com/luxury-yacht/app/backend/resources/pods"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// PodGVR / PodGVK are the pod kind's group/version/resource and group/version/kind,
// the keys the system wires the bespoke pod reflector under (RegisterReflector) and
// every cut-aware consumer reads the ingest store with.
var (
	PodGVR = schema.GroupVersionResource{Group: podres.Identity.Group, Version: podres.Identity.Version, Resource: podres.Identity.Resource}
	PodGVK = schema.GroupVersionKind{Group: podres.Identity.Group, Version: podres.Identity.Version, Kind: podres.Identity.Kind}
)

func NewPodIngestProjector(meta ClusterMeta) ingest.ProjectFunc {
	catalogProject := objectcatalog.SummaryProjector(meta.ClusterID, podres.Identity)
	nodeProject := objectmapnode.NewNodeProjector(
		nil, // Status comes from the same model as the table row.
		podres.ObjectMapNode.ActionFacts,
		podres.ObjectMapEdges,
	)
	return func(obj interface{}) (interface{}, error) {
		pod, ok := obj.(*corev1.Pod)
		if !ok {
			return nil, errNotPodObject
		}
		var metaObj metav1.Object = pod
		projection := podres.ProjectStream(meta, pod, nil, nil)
		aggregate := projectPodAggregateFromProjection(pod, projection, nil)
		node := nodeProject(meta.ClusterID, metaObj)
		node.Status = objectmap.FromResourceModel(projection.Model)
		return ingest.Bundle{
			Table:         projection.Summary,
			Facts:         streamrows.PodObservation.Store(streamrows.PodFacts{PodAggregate: aggregate, Checks: checkedPractices(pod)}),
			Catalog:       catalogProject(metaObj),
			Relationships: &node,
		}, nil
	}
}

// PodOwnerKeyIndexValues is the pod store's PodOwnerKeyIndexName index: a pod
// bundle is reachable through its retained fact's owner-workload key. Standalone
// pods (no owner key) are not indexed. The store derives the values from each
// stored bundle, so a rewrite that changes OwnerKey moves the pod in the index.
func PodOwnerKeyIndexValues(bundle ingest.Bundle) []string {
	aggregate, ok := streamrows.PodObservation.Read(bundle.Facts)
	if !ok || aggregate.OwnerKey == "" {
		return nil
	}
	return []string{aggregate.OwnerKey}
}

// errNotPodObject is returned when the reflector decodes a non-Pod into the pod store;
// the ProjectingStore logs it once and skips the object, matching the per-kind type
// guard every projection applies.
var errNotPodObject = podProjectionError("ingest: pod projector received a non-Pod object")

type podProjectionError string

func (e podProjectionError) Error() string { return string(e) }
