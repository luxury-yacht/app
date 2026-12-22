// Store revisions used by snapshots that join retained ingest projections.
package snapshot

import "k8s.io/apimachinery/pkg/runtime/schema"

// storeRevisioner exposes only the change count required by version consumers.
type storeRevisioner interface {
	StoreRevision(gvr schema.GroupVersionResource) uint64
}

// ingestStoreRevision sums the change counts of the named stores: any change in
// any of them moves the sum, where a maximum would hide the less active stores.
// It is zero for an absent source. Read it before the rows it describes, so a
// change landing in between makes the next read newer instead of being missed.
func ingestStoreRevision(source storeRevisioner, gvrs ...schema.GroupVersionResource) uint64 {
	if source == nil {
		return 0
	}
	var revision uint64
	for _, gvr := range gvrs {
		revision += source.StoreRevision(gvr)
	}
	return revision
}
