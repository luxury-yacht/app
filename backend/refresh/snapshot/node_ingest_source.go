// The overview reads compact Node facts while the Nodes view uses the
// maintained table. Both use the source revision to detect updates.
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
		fact, ok := nodeObservation.Read(bundle.Facts)
		if !ok {
			continue
		}
		out = append(out, fact)
	}
	return out
}
