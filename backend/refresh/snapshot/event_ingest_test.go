package snapshot

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/luxury-yacht/app/backend/refresh/ingest"
)

// Read after every delete and upsert, before the reflector commits its LIST.
type eventRelistReader func()

func (read eventRelistReader) DeleteBundle(ingest.Bundle) { read() }
func (read eventRelistReader) UpsertBundle(ingest.Bundle) { read() }

func TestEventPagesKeepTheirObjectClockWhenAWatchDeletesDuringFiltering(t *testing.T) {
	meta := ClusterMeta{ClusterID: "c"}
	ctx := WithClusterMeta(t.Context(), meta)
	node := clusterEventObj("node", "1", "NodeReady", "ready", 1)
	pod := nsEventObj("pod", "team", "Pod", "Started", "2", 2)
	cluster := clusterEventsBuilderFor(t, meta, node)
	namespace := namespaceEventsBuilderFor(t, meta, pod)
	read := func(count int) [2]uint64 {
		t.Helper()
		nodes, err := cluster.Build(ctx, "c|?limit=10")
		require.NoError(t, err)
		pods, err := namespace.Build(ctx, "c|namespace:team?limit=10")
		require.NoError(t, err)
		require.Len(t, nodes.Payload.(ClusterEventsSnapshot).Rows, count)
		require.Len(t, pods.Payload.(NamespaceEventsSnapshot).Rows, count)
		return [2]uint64{nodes.Version, pods.Version}
	}
	before := read(1)
	// Interleave deletion after each table has copied its rows.
	kind := cluster.maintained.adapter.Kind
	cluster.maintained.adapter.Kind = func(row ClusterEventEntry) string {
		cluster.maintained.remove(cluster.maintained.adapter.Key(row))
		return kind(row)
	}
	ns := namespace.maintained.adapter.Namespace
	namespace.maintained.adapter.Namespace = func(row EventSummary) string {
		namespace.maintained.remove(namespace.maintained.adapter.Key(row))
		return ns(row)
	}
	require.Equal(t, before, read(1))
	after := read(0)
	require.Greater(t, after[0], before[0])
	require.Greater(t, after[1], before[1])
}

func TestEventPagesKeepBothTablesIntactDuringNamespaceRelist(t *testing.T) {
	meta := ClusterMeta{ClusterID: "c"}
	ctx := WithClusterMeta(t.Context(), meta)
	cluster := clusterEventsProjectedBuilder(meta)
	namespace := namespaceEventsProjectedBuilder(meta)
	store := ingest.NewProjectingStore(NewEventIngestProjector(meta))
	store.AddBundleSink(&eventTableSink[ClusterEventEntry]{
		store: cluster.maintained, row: clusterEventEntry,
		summary: func(row ClusterEventEntry) EventSummary { return EventSummary(row) },
	})
	store.AddBundleSink(&eventTableSink[EventSummary]{
		store: namespace.maintained, row: namespaceEventSummary,
		summary: func(row EventSummary) EventSummary { return row },
	})
	replace := func(name, rv string) {
		t.Helper()
		require.NoError(t, store.ReplacePartition("kube-system", []any{
			clusterEventObj("node-"+name, rv, "NodeReady", "ready", 1),
			nsEventObj("pod-"+name, "kube-system", "Pod", "Started", rv, 2),
		}, rv))
	}
	read := func(want string) [2]uint64 {
		t.Helper()
		nodes, err := cluster.Build(ctx, "c|?limit=10")
		require.NoError(t, err)
		pods, err := namespace.Build(ctx, "c|namespace:kube-system?limit=10")
		require.NoError(t, err)
		clusterRows := nodes.Payload.(ClusterEventsSnapshot).Rows
		nsRows := pods.Payload.(NamespaceEventsSnapshot).Rows
		require.Len(t, clusterRows, 1)
		require.Len(t, nsRows, 1)
		require.Equal(t, "node-"+want, clusterRows[0].Ref.Name)
		require.Equal(t, "pod-"+want, nsRows[0].Ref.Name)
		return [2]uint64{nodes.Version, pods.Version}
	}
	replace("old", "1")
	before := read("old")
	store.AddBundleSink(eventRelistReader(func() {
		require.Equal(t, before, read("old"))
	}))
	replace("new", "2")
	after := read("new")
	require.Greater(t, after[0], before[0])
	require.Greater(t, after[1], before[1])
}
