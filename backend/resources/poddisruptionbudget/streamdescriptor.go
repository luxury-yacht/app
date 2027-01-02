/*
 * backend/resources/poddisruptionbudget/streamdescriptor.go
 *
 * PodDisruptionBudget's resource-stream registry entry.
 */

package poddisruptionbudget

import (
	"github.com/luxury-yacht/app/backend/kind/observation"
	"github.com/luxury-yacht/app/backend/kind/streamrows"
	"github.com/luxury-yacht/app/backend/kind/streamspec"
	policyv1 "k8s.io/api/policy/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// StreamDescriptor registers PodDisruptionBudget for resource streaming (namespace-quotas).
var StreamDescriptor = streamspec.Descriptor{
	Group:    Identity.Group,
	Version:  Identity.Version,
	Kind:     Identity.Kind,
	Resource: Identity.Resource,
	Domain:   "namespace-quotas",
	StreamRow: func(meta streamrows.ClusterMeta, obj metav1.Object) any {
		return BuildStreamSummary(meta, obj.(*policyv1.PodDisruptionBudget))
	},
	ProjectFacts: projectSelection,
}

// projectSelection records the pods the budget protects, for the Best Practices
// disruption budget check. In policy/v1 a missing selector selects no pods and
// an empty one selects every pod in the namespace.
func projectSelection(obj metav1.Object) observation.Value {
	budget := obj.(*policyv1.PodDisruptionBudget)
	return streamrows.SelectionObservation.Store(streamrows.PodSelection{Selector: budget.Spec.Selector.DeepCopy()})
}
