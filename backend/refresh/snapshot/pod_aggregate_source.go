// Overview, nodes and workloads share the PodAggregate counters retained in
// each streamrows.PodFacts. Typed list reads project the same counters.
package snapshot

import (
	"context"
	"sort"

	"github.com/luxury-yacht/app/backend/kind/observation"
	"github.com/luxury-yacht/app/backend/kind/streamrows"
	"github.com/luxury-yacht/app/backend/refresh/ingest"
	podres "github.com/luxury-yacht/app/backend/resources/pods"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

const podOwnerKeyIndexName = "pods:owner-key"

// Changes to Pod facts advance the revision used by each aggregate domain.
type podAggregateIngestSource interface {
	FactRows(gvr schema.GroupVersionResource) []observation.Value
	StoreRevision(gvr schema.GroupVersionResource) uint64
}

// namespacePodRowsFromIngest reads the cut pod kind's projected bundles from the
// workloads ingest source in ONE consistent store read, returning the namespace's
// PodAggregate rows (for owner grouping and per-owner aggregation) and a PodSummary
// map keyed by "namespace/name" (for the standalone-pod row). Reading both halves from
// the same bundle guarantees a pod present in the aggregate slice is present in the
// summary map — a separate FactRows/TableRows pair could desync across a
// concurrent reflector mutation. A nil source yields empty results.
func namespacePodRowsFromIngest(source podWorkloadsIngestSource, namespace string, visible rowVisibility) ([]streamrows.PodAggregate, map[string]streamrows.PodSummary) {
	if source == nil {
		return nil, nil
	}
	return podRowsFromBundles(source.Rows(PodGVR), visible, func(aggregate streamrows.PodAggregate) bool {
		return aggregate.Namespace == namespace
	})
}

// workloadOwnerPodRowsFromIngest reads projected pod bundles whose owner keys match the emitted
// workload OWN-rows. It is used by all-namespaces workload views, where namespace-wide standalone
// pod rows are intentionally not synthesized but workload-owned pods are still needed for status
// and resource reservation aggregation.
func workloadOwnerPodRowsFromIngest(source podWorkloadsIngestSource, ownRows []WorkloadSummary, visible rowVisibility) ([]streamrows.PodAggregate, map[string]streamrows.PodSummary) {
	if source == nil || len(ownRows) == 0 {
		return nil, nil
	}
	owners := make(map[string]struct{}, len(ownRows))
	for _, row := range ownRows {
		if row.Ref.Kind == podres.Identity.Kind || !visible(podres.Identity.Kind, row.Ref.Namespace) {
			continue
		}
		owners[workloadRowOwnerKey(row)] = struct{}{}
	}
	if len(owners) == 0 {
		return nil, nil
	}
	ownerKeys := make([]string, 0, len(owners))
	for owner := range owners {
		ownerKeys = append(ownerKeys, owner)
	}
	sort.Strings(ownerKeys)
	bundles := source.RowsByIndex(PodGVR, podOwnerKeyIndexName, ownerKeys)
	return podRowsFromBundles(bundles, visible, func(aggregate streamrows.PodAggregate) bool {
		_, included := owners[aggregate.OwnerKey]
		return included
	})
}

// podRowsFromBundles keeps the table and aggregate halves paired from one store read.
func podRowsFromBundles(bundles []interface{}, visible rowVisibility, include func(streamrows.PodAggregate) bool) ([]streamrows.PodAggregate, map[string]streamrows.PodSummary) {
	summaries := make(map[string]streamrows.PodSummary, len(bundles))
	return aggregatePodBundles(bundles, visible, include, summaries), summaries
}

// Overview needs the same controller decision as Workloads, without a
// second collection of every Pod summary.
func aggregatePodBundles(bundles []interface{}, visible rowVisibility, include func(streamrows.PodAggregate) bool, summaries map[string]streamrows.PodSummary) []streamrows.PodAggregate {
	aggregates := make([]streamrows.PodAggregate, 0, len(bundles))
	for _, raw := range bundles {
		bundle, ok := raw.(ingest.Bundle)
		if !ok {
			continue
		}
		facts, ok := streamrows.PodObservation.Read(bundle.Facts)
		agg := facts.PodAggregate
		if !ok || !include(agg) {
			continue
		}
		summary, hasSummary := bundle.Table.(streamrows.PodSummary)
		if hasSummary && restrictPodOwner(&summary, visible) {
			agg.OwnerKey, agg.OwnerUID, agg.WorkloadKind = podWorkloadOwner(summary, bundle.Relationships.Controller().UID, "")
		}
		if hasSummary && summaries != nil {
			summaries[summary.Ref.Namespace+"/"+summary.Ref.Name] = summary
		}
		aggregates = append(aggregates, agg)
	}
	return aggregates
}

// Nodes count Pods independently of owners and only need their facts.
func nodePodAggregates(ctx context.Context, source podAggregateIngestSource) []streamrows.PodAggregate {
	if source == nil {
		return nil
	}
	visible := tableVisibility(ctx, nodeDomainName, withTypedTableResourceReadiness(ctx, nodeDomainName, []typedTableResourceSource{podSource}))
	raw := source.FactRows(PodGVR)
	out := make([]streamrows.PodAggregate, 0, len(raw))
	for _, row := range raw {
		if facts, ok := streamrows.PodObservation.Read(row); ok && visible(PodGVK.Kind, facts.Namespace) {
			out = append(out, facts.PodAggregate)
		}
	}
	return out
}
