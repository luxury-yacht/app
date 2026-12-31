package streamrows

import (
	"github.com/luxury-yacht/app/backend/bestpractices"
	"github.com/luxury-yacht/app/backend/kind/observation"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

var PodObservation = observation.Declare[PodFacts]()
var SelectionObservation = observation.Declare[PodSelection]()
var EndpointSliceObservation = observation.Declare[EndpointSliceServiceFact]()
var QuotaObservation = observation.Declare[ResourceQuotaAggregate]()

// PodFacts is the retained observation of one Pod. Aggregation reads the
// compact counters without copying the check results into its working set.
type PodFacts struct {
	PodAggregate
	Checks bestpractices.Result
}

// PodSelection describes a selector active in the object's namespace. A nil
// selector selects no Pods. An empty selector selects every Pod. Services that
// publish unready addresses still select Pods without gating on readiness.
type PodSelection struct {
	Selector                 *metav1.LabelSelector
	PublishNotReadyAddresses bool
}
