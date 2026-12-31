// Service and EndpointSlice share a table. A Service contributes its own
// fields and Pod selection. EndpointSlice facts supply the endpoint count
// used by the network table and attention.
package snapshot

import (
	"maps"

	"github.com/luxury-yacht/app/backend/kind/objectmapnode"
	"github.com/luxury-yacht/app/backend/kind/streamrows"
	"github.com/luxury-yacht/app/backend/objectcatalog"
	"github.com/luxury-yacht/app/backend/refresh/ingest"
	"github.com/luxury-yacht/app/backend/resources/endpointslice"
	"github.com/luxury-yacht/app/backend/resources/ingress"
	"github.com/luxury-yacht/app/backend/resources/networkpolicy"
	"github.com/luxury-yacht/app/backend/resources/service"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// Service / EndpointSlice GVRs / GVKs are the keys the system wires each bespoke network
// reflector under (RegisterReflector) and every cut-aware consumer reads the ingest store
// with. IngressGVR / NetworkPolicyGVR are the generic-ingest (Stream-backed) cut kinds'
// resources, read by the namespace-network serve path and the version watermark.
var (
	ServiceGVR       = schema.GroupVersionResource{Group: service.Identity.Group, Version: service.Identity.Version, Resource: service.Identity.Resource}
	EndpointSliceGVR = schema.GroupVersionResource{Group: endpointslice.Identity.Group, Version: endpointslice.Identity.Version, Resource: endpointslice.Identity.Resource}
	IngressGVR       = schema.GroupVersionResource{Group: ingress.Identity.Group, Version: ingress.Identity.Version, Resource: ingress.Identity.Resource}
	NetworkPolicyGVR = schema.GroupVersionResource{Group: networkpolicy.Identity.Group, Version: networkpolicy.Identity.Version, Resource: networkpolicy.Identity.Resource}

	ServiceGVK       = schema.GroupVersionKind{Group: service.Identity.Group, Version: service.Identity.Version, Kind: service.Identity.Kind}
	EndpointSliceGVK = schema.GroupVersionKind{Group: endpointslice.Identity.Group, Version: endpointslice.Identity.Version, Kind: endpointslice.Identity.Kind}
)

// networkProjectionError is the typed guard error a network projector returns when the
// reflector decodes the wrong object type into its store; the ProjectingStore logs it once
// and skips the object, matching the per-kind type guard every projection applies.
type networkProjectionError string

func (e networkProjectionError) Error() string { return string(e) }

// The Service row contains only its own fields. Network reads the maintained
// endpoint count when serving so the result reflects current slice access.
func NewServiceIngestProjector(meta ClusterMeta) ingest.ProjectFunc {
	catalogProject := objectcatalog.SummaryProjector(meta.ClusterID, service.Identity)
	nodeProject := objectmapnode.NewNodeProjector(service.ObjectMapNode.Status, service.ObjectMapNode.ActionFacts, service.ObjectMapEdges)
	return func(obj interface{}) (interface{}, error) {
		svc, ok := obj.(*corev1.Service)
		if !ok {
			return nil, networkProjectionError("ingest: service projector received a non-Service object")
		}
		var metaObj metav1.Object = svc

		selection := streamrows.PodSelection{PublishNotReadyAddresses: svc.Spec.PublishNotReadyAddresses}
		if len(svc.Spec.Selector) > 0 && svc.Spec.Type != corev1.ServiceTypeExternalName && svc.DeletionTimestamp == nil {
			selection.Selector = &metav1.LabelSelector{MatchLabels: maps.Clone(svc.Spec.Selector)}
		}
		return ingest.Bundle{
			Table:         service.BuildStreamSummary(meta, svc, nil),
			Facts:         streamrows.SelectionObservation.Store(selection),
			Catalog:       catalogProject(metaObj),
			Relationships: new(nodeProject(meta.ClusterID, metaObj)),
		}, nil
	}
}

// A slice supplies its own table row and one contribution to its Service.
func NewEndpointSliceIngestProjector(meta ClusterMeta) ingest.ProjectFunc {
	catalogProject := objectcatalog.SummaryProjector(meta.ClusterID, endpointslice.Identity)
	nodeProject := objectmapnode.NewNodeProjector(endpointslice.ObjectMapNode.Status, endpointslice.ObjectMapNode.ActionFacts, endpointslice.ObjectMapEdges)
	return func(obj interface{}) (interface{}, error) {
		slice, ok := obj.(*discoveryv1.EndpointSlice)
		if !ok {
			return nil, networkProjectionError("ingest: endpointslice projector received a non-EndpointSlice object")
		}
		var metaObj metav1.Object = slice
		return ingest.Bundle{
			Table:         endpointslice.BuildStreamSummary(meta, slice),
			Facts:         streamrows.EndpointSliceObservation.Store(projectEndpointSliceServiceFact(slice)),
			Catalog:       catalogProject(metaObj),
			Relationships: new(nodeProject(meta.ClusterID, metaObj)),
		}, nil
	}
}

// The EndpointSlice label points to a Service in the same namespace.
func projectEndpointSliceServiceFact(slice *discoveryv1.EndpointSlice) streamrows.EndpointSliceServiceFact {
	return streamrows.EndpointSliceServiceFact{
		Namespace:          slice.Namespace,
		ServiceName:        slice.Labels[discoveryv1.LabelServiceName],
		ReadyEndpointCount: service.ReadyEndpointCount([]*discoveryv1.EndpointSlice{slice}),
	}
}
