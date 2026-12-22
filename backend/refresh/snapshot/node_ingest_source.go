/*
 * backend/refresh/snapshot/node_ingest_source.go
 *
 * The node read path after the node cut. Node is an owned-reflector ingest kind: the shared
 * factory no longer caches the typed *corev1.Node. The nodes domain now serves each node's
 * projected OWN-fields NodeSummary (the Bundle Table half) from a per-cluster maintained store
 * fed by the node reflector's Sink (see RegisterNodeDomain), NOT through this source; what the
 * nodes domain still reads here is only the node store's revision for its version. The
 * cluster-overview domain reads each node's nodeOverviewFact (the Bundle Aggregate half) keyed
 * off NodeGVR via nodeOverviewFactsFromIngest. The nodes domain re-joins per-node pod aggregates
 * + metrics onto the own-rows at serve (reaggregateNodeSummary), reproducing the pre-cut node
 * row byte for byte; the overview sums the facts.
 *
 * The projected rows carry no per-object resourceVersion, so a domain folds the store's
 * revision (its change count) into its version instead.
 */

package snapshot

import (
	"github.com/luxury-yacht/app/backend/refresh/ingest"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// nodeIngestSource supplies the cut node kind's projected rows the cluster-overview domain reads
// (the Aggregate-half facts via Rows) and the node store revision the nodes domain folds into its
// version. Rows returns each node's per-object bundle in one consistent store read;
// StoreRevision counts the store's changes for the version;
// HasSyncedFor reports whether the node store has completed its initial relist (the overview's
// node-sync gate). *ingest.IngestManager satisfies it.
type nodeIngestSource interface {
	Rows(gvr schema.GroupVersionResource) []interface{}
	StoreRevision(gvr schema.GroupVersionResource) uint64
	HasSyncedFor(gvr schema.GroupVersionResource) bool
}

// nodeOverviewFactsFromIngest reads the cut node kind's projected Aggregate-half overview facts
// from the ingest source, the cluster-overview per-node loop's input in place of the typed node.
// A nil source yields no facts; a row of the wrong type is skipped.
func nodeOverviewFactsFromIngest(source nodeIngestSource) []nodeOverviewFact {
	if source == nil {
		return nil
	}
	rows := source.Rows(NodeGVR)
	out := make([]nodeOverviewFact, 0, len(rows))
	for _, raw := range rows {
		bundle, ok := raw.(ingest.Bundle)
		if !ok {
			continue
		}
		fact, ok := bundle.Aggregate.(nodeOverviewFact)
		if !ok {
			continue
		}
		out = append(out, fact)
	}
	return out
}
