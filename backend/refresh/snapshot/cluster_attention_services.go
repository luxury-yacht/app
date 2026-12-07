package snapshot

import (
	"time"

	"github.com/luxury-yacht/app/backend/kind/streamrows"
	"github.com/luxury-yacht/app/backend/objectcatalog"
	"github.com/luxury-yacht/app/backend/refresh/ingest"
	"github.com/luxury-yacht/app/backend/resourcemodel"
)

type attentionEndpointState struct {
	slices          map[string]streamrows.EndpointSliceServiceFact
	ready           map[string]int
	knownNamespaces map[string]bool
	relisting       bool
	relistNamespace string
}

func fillServiceAttentionRecord(record *attentionSourceRecord, catalog objectcatalog.Summary, aggregate any) bool {
	eligible, ok := aggregate.(bool)
	if !ok {
		return false
	}
	record.trackServiceEndpoints = eligible
	if created, err := time.Parse(time.RFC3339, catalog.CreationTimestamp); err == nil {
		record.AgeTimestamp = created.UnixMilli()
	}
	return true
}

// The sink consumes the same counts as the namespace network table. It never
// reads back into either reflector while that reflector holds its store lock.
type attentionEndpointSink struct {
	index *clusterAttentionIndex
}

func (s attentionEndpointSink) UpsertBundle(bundle ingest.Bundle) { s.apply(bundle, false) }
func (s attentionEndpointSink) DeleteBundle(bundle ingest.Bundle) { s.apply(bundle, true) }

func (s attentionEndpointSink) apply(bundle ingest.Bundle, deleting bool) {
	i := s.index
	ref, ok := bundle.Catalog.(objectcatalog.Summary)
	if !ok || !attentionRefBelongsToCluster(ref.Ref, i.meta.ClusterID) {
		return
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	next, _ := bundle.Aggregate.(streamrows.EndpointSliceServiceFact)
	if deleting {
		next = streamrows.EndpointSliceServiceFact{}
	}
	previous := i.serviceEndpoints.set(attentionRefKey(ref.Ref), next)
	if i.serviceEndpoints.relisting || previous == next {
		return
	}
	i.refreshServiceEndpointFindingLocked(previous.Namespace, previous.ServiceName)
	if previous.Namespace != next.Namespace || previous.ServiceName != next.ServiceName {
		i.refreshServiceEndpointFindingLocked(next.Namespace, next.ServiceName)
	}
	i.armTimerLocked()
}

func (s attentionEndpointSink) BeginRelist(namespace string) {
	i := s.index
	i.mu.Lock()
	defer i.mu.Unlock()
	i.serviceEndpoints.relisting = true
	i.serviceEndpoints.relistNamespace = namespace
}

func (s attentionEndpointSink) EndRelist(namespace string) {
	i := s.index
	i.mu.Lock()
	defer i.mu.Unlock()
	i.serviceEndpoints.relisting = false
	i.serviceEndpoints.markKnown(namespace)
	i.refreshServicesInNamespaceLocked(namespace)
}

func (s attentionEndpointSink) SeedBundlesWithScope(bundles []ingest.Bundle, clusterWide bool, namespaces []string) {
	s.BeginRelist("")
	for _, bundle := range bundles {
		s.UpsertBundle(bundle)
	}
	i := s.index
	i.mu.Lock()
	defer i.mu.Unlock()
	i.serviceEndpoints.relisting = false
	if clusterWide {
		i.serviceEndpoints.markKnown("")
	}
	for _, namespace := range namespaces {
		i.serviceEndpoints.markKnown(namespace)
	}
	i.refreshServicesInNamespaceLocked("")
}

func (e *attentionEndpointState) markKnown(namespace string) {
	if e.knownNamespaces == nil {
		e.knownNamespaces = make(map[string]bool)
	}
	e.knownNamespaces[namespace] = true
}

func (e *attentionEndpointState) set(key string, fact streamrows.EndpointSliceServiceFact) streamrows.EndpointSliceServiceFact {
	if e.slices == nil {
		e.slices = make(map[string]streamrows.EndpointSliceServiceFact)
		e.ready = make(map[string]int)
	}
	previous := e.slices[key]
	e.changeCount(previous, -previous.ReadyEndpointCount)
	if fact.ServiceName == "" {
		delete(e.slices, key)
	} else {
		e.slices[key] = fact
		e.changeCount(fact, fact.ReadyEndpointCount)
	}
	return previous
}

func (e *attentionEndpointState) changeCount(fact streamrows.EndpointSliceServiceFact, delta int) {
	key := serviceSliceKey(fact.Namespace, fact.ServiceName)
	e.ready[key] += delta
	if e.ready[key] == 0 {
		delete(e.ready, key)
	}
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
	state, ref := &i.serviceEndpoints, record.Ref
	if !record.trackServiceEndpoints || state.relistingNamespace(ref.Namespace) || (!state.knownNamespaces[""] && !state.knownNamespaces[ref.Namespace]) ||
		state.ready[serviceSliceKey(ref.Namespace, ref.Name)] > 0 {
		return attentionEvaluation{}
	}
	policy := attentionPolicyForSignal(attentionSignalServiceNoReadyEndpoints)
	if deadline := attentionGraceDeadline(record.AgeTimestamp, now, policy.Grace); !deadline.IsZero() {
		return attentionEvaluation{NextEvaluation: deadline}
	}
	cause := signalCause(attentionSignalServiceNoReadyEndpoints, policy, "No ready addresses in EndpointSlices")
	return findingEvaluation(record, []AttentionCause{cause})
}

func (e *attentionEndpointState) relistingNamespace(namespace string) bool {
	return e.relisting && (e.relistNamespace == "" || e.relistNamespace == namespace)
}
