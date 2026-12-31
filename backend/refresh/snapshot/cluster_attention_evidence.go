package snapshot

import (
	"context"
	"slices"
	"sort"
	"strings"

	"k8s.io/apimachinery/pkg/runtime/schema"
)

func sortedAttentionWindow(rows []AttentionFinding) []AttentionFinding {
	window := slices.Clone(rows)
	sort.SliceStable(window, func(left, right int) bool {
		if window[left].Ref.Name == window[right].Ref.Name {
			return attentionRefKey(window[left].Ref) < attentionRefKey(window[right].Ref)
		}
		return strings.ToLower(window[left].Ref.Name) < strings.ToLower(window[right].Ref.Name)
	})
	return window
}

type unavailableSource func(schema.GroupResource, string) bool

// Only the fixed sources belong to the table's permission policy. The catalog
// gates its own kinds, including CRDs with the same name as a built-in kind.
func attentionSourceUnavailable(ctx context.Context, sources []typedTableResourceSource) unavailableSource {
	ready := withTypedTableResourceReadiness(ctx, clusterAttentionDomainName, sources)
	visible := tableVisibility(ctx, clusterAttentionDomainName, ready)
	kinds := make(map[schema.GroupResource]string, len(sources))
	for _, source := range sources {
		kinds[schema.GroupResource{Group: source.Group, Resource: source.Resource}] = source.Kind
	}
	return func(resource schema.GroupResource, namespace string) bool {
		kind, fixed := kinds[resource]
		return fixed && !visible(kind, namespace)
	}
}

func attentionFilterUnavailableCauses(row AttentionFinding, unavailable unavailableSource) (AttentionFinding, bool) {
	eventsDenied := unavailable(EventGVR.GroupResource(), row.Ref.Namespace)
	slicesDenied := unavailable(EndpointSliceGVR.GroupResource(), row.Ref.Namespace)
	if !eventsDenied && !slicesDenied {
		return row, false
	}
	remove := func(cause AttentionCause) bool {
		switch attentionSignal(cause.Type) {
		case attentionSignalPodIPAllocationFailed, attentionSignalPodVolumeSetupFailed, attentionSignalPVCProvisioningFailed:
			return eventsDenied
		case attentionSignalServiceNoReadyEndpoints:
			return slicesDenied
		default:
			return false
		}
	}
	if !slices.ContainsFunc(row.Causes, remove) {
		return row, false
	}
	row.Causes = slices.DeleteFunc(slices.Clone(row.Causes), remove)
	row.Severity = attentionCauseSeverity(row.Causes)
	return row, true
}
