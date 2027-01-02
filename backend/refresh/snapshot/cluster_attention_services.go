package snapshot

import (
	"time"

	"github.com/luxury-yacht/app/backend/kind/observation"
	"github.com/luxury-yacht/app/backend/kind/streamrows"
	"github.com/luxury-yacht/app/backend/objectcatalog"
	"github.com/luxury-yacht/app/backend/resourcemodel"
)

func fillServiceAttentionRecord(record *attentionSourceRecord, catalog objectcatalog.Summary, aggregate observation.Value) bool {
	selection, ok := streamrows.SelectionObservation.Read(aggregate)
	if !ok {
		return false
	}
	record.trackServiceEndpoints = selection.Selector != nil
	if created, err := time.Parse(time.RFC3339, catalog.CreationTimestamp); err == nil {
		record.AgeTimestamp = created.UnixMilli()
	}
	return true
}

// An empty target marks a committed relist. It can establish that a Service
// has no endpoints even when no EndpointSlice was returned.
func (i *clusterAttentionIndex) serviceCountsChanged(namespace, name string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if name == "" {
		i.refreshServicesInNamespaceLocked(namespace)
		return
	}
	i.refreshServiceEndpointFindingLocked(namespace, name)
	i.armTimerLocked()
}

func (i *clusterAttentionIndex) refreshServicesInNamespaceLocked(namespace string) {
	for key := range i.owners[ServiceGVR.String()] {
		state := i.sources[key]
		if namespace == "" || namespace == state.record.Ref.Namespace {
			i.refreshServiceEndpointSourceLocked(key, state)
		}
	}
	i.armTimerLocked()
}

func (i *clusterAttentionIndex) refreshServiceEndpointFindingLocked(namespace, name string) {
	if name == "" {
		return
	}
	key := attentionRefKey(resourcemodel.ResourceRef{
		ClusterID: i.meta.ClusterID, Group: ServiceGVK.Group, Version: ServiceGVK.Version, Kind: ServiceGVK.Kind,
		Resource: ServiceGVR.Resource, Namespace: namespace, Name: name,
	})
	i.refreshServiceEndpointSourceLocked(key, i.sources[key])
}

func (i *clusterAttentionIndex) refreshServiceEndpointSourceLocked(key string, state attentionSourceState) {
	if state.record.Source == attentionSourceService {
		state.generation++
		i.publishSourceEvaluationLocked(key, state, i.now())
	}
}

func (i *clusterAttentionIndex) evaluateSourceLocked(record attentionSourceRecord, now time.Time) attentionEvaluation {
	if record.Source != attentionSourceService {
		return evaluateAttentionSource(record, now)
	}
	return i.evaluateServiceAttentionLocked(record, now)
}

func (i *clusterAttentionIndex) evaluateServiceAttentionLocked(record attentionSourceRecord, now time.Time) attentionEvaluation {
	if !record.trackServiceEndpoints || i.serviceEndpoints == nil {
		return attentionEvaluation{}
	}
	ready, known := i.serviceEndpoints.Lookup(record.Ref.Namespace, record.Ref.Name)
	if !known || ready > 0 {
		return attentionEvaluation{}
	}
	policy := attentionPolicyForSignal(attentionSignalServiceNoReadyEndpoints)
	if deadline := attentionGraceDeadline(record.AgeTimestamp, now, policy.Grace); !deadline.IsZero() {
		return attentionEvaluation{NextEvaluation: deadline}
	}
	cause := signalCause(attentionSignalServiceNoReadyEndpoints, policy, "No ready addresses in EndpointSlices")
	return findingEvaluation(record, []AttentionCause{cause})
}
