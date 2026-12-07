package snapshot

import (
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

func attentionFilterUnavailableCauses(row AttentionFinding, unavailable map[schema.GroupResource]bool) (AttentionFinding, bool) {
	eventsDenied, slicesDenied := unavailable[EventGVR.GroupResource()], unavailable[EndpointSliceGVR.GroupResource()]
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
