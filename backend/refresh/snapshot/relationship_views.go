package snapshot

import (
	"fmt"
	"strings"

	"github.com/luxury-yacht/app/backend/kind/streamrows"
	"github.com/luxury-yacht/app/backend/objectcatalog"
	"github.com/luxury-yacht/app/backend/refresh/ingest"
	"github.com/luxury-yacht/app/backend/resourcekind"
	"github.com/luxury-yacht/app/backend/resources/endpointslice"
	"github.com/luxury-yacht/app/backend/resources/hpa"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
)

// RelationshipViews belongs to one generation. Install the reductions before
// registering domain sinks, so each notification sees the committed counts.
type RelationshipViews struct {
	ServiceEndpoints *ingest.CountView
	ScaleTargets     *ingest.CountView
}

func RegisterRelationshipViews(m *ingest.IngestManager, clusterID string) (RelationshipViews, error) {
	views := RelationshipViews{
		ServiceEndpoints: ingest.NewCountView(sourceIdentity(clusterID, endpointslice.Identity), streamrows.EndpointSliceObservation, readyAddresses),
		ScaleTargets:     ingest.NewCountView(sourceIdentity(clusterID, hpa.Identity), hpa.TargetObservation, scaleTarget),
	}
	if !m.AddBundleSink(EndpointSliceGVR, views.ServiceEndpoints) || !m.AddBundleSink(HPAGVR, views.ScaleTargets) {
		return RelationshipViews{}, fmt.Errorf("missing EndpointSlice or HPA reflector for relationship views")
	}
	return views, nil
}

func sourceIdentity(clusterID string, kind resourcekind.Identity) func(ingest.Bundle) types.NamespacedName {
	return func(b ingest.Bundle) types.NamespacedName {
		catalog, ok := b.Catalog.(objectcatalog.Summary)
		ref := catalog.Ref
		if !ok || ref.ClusterID != clusterID || ref.Group != kind.Group || ref.Version != kind.Version || ref.Kind != kind.Kind {
			return types.NamespacedName{}
		}
		return types.NamespacedName{Namespace: ref.Namespace, Name: ref.Name}
	}
}

func readyAddresses(slice streamrows.EndpointSliceServiceFact) (string, int) {
	return slice.ServiceName, slice.ReadyEndpointCount
}

// The HPA controller follows group and kind across equivalent served versions.
// Multiple autoscalers on one target still count as managed after one leaves.
func scaleTarget(target hpa.ScaleTarget) (string, int) {
	gvk := schema.FromAPIVersionAndKind(target.APIVersion, target.Kind)
	if gvk.Empty() || strings.TrimSpace(target.Name) == "" {
		return "", 0
	}
	return hpa.TargetKey(target.Namespace, gvk.Group, gvk.Kind, target.Name), 1
}

type countSource interface {
	storeRevisioner
	Snapshot(namespace string) ingest.Counts
}

type indexedSource struct {
	*ingest.IngestManager
	*ingest.CountView
}
