package ingest

import (
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/types"

	"github.com/luxury-yacht/app/backend/kind/streamrows"
)

// Several EndpointSlices can describe a single Service. Moving a slice,
// resuming an empty partition or relisting one namespace must never show
// another Service's endpoints or a transient zero to an Attention reader.
func TestCountViewKeepsCommittedServiceCountsAcrossRelistAndPartitionRestore(t *testing.T) {
	source := func(b Bundle) types.NamespacedName { return b.Catalog.(types.NamespacedName) }
	group := func(f streamrows.EndpointSliceServiceFact) (string, int) { return f.ServiceName, f.ReadyEndpointCount }
	view := NewCountView(source, streamrows.EndpointSliceObservation, group)
	slice := func(namespace, name, service string, n int) Bundle {
		return Bundle{
			Catalog: types.NamespacedName{Namespace: namespace, Name: name},
			Facts:   streamrows.EndpointSliceObservation.Store(streamrows.EndpointSliceServiceFact{Namespace: namespace, ServiceName: service, ReadyEndpointCount: n}),
		}
	}
	a := slice("apps", "a", "web", 3)
	b := slice("apps", "b", "web", 2)
	view.SeedBundlesWithScope([]Bundle{a, b}, false, []string{"apps", "empty"})
	n, ok := view.Lookup("apps", "web")
	require.True(t, ok)
	require.Equal(t, 5, n)
	_, ok = view.Lookup("empty", "web")
	require.True(t, ok)
	_, ok = view.Lookup("denied", "web")
	require.False(t, ok)
	view.BeginRelist("other")
	view.UpsertBundle(slice("other", "b", "web", 9))
	view.EndRelist("other")

	var changed []string
	view.Observe(func(ns, key string) {
		_, _ = view.Lookup(ns, key)
		changed = append(changed, ns+"/"+key)
	})
	view.UpsertBundle(a)
	require.Empty(t, changed)
	moved := slice("apps", "a", "api", 4)
	view.UpsertBundle(moved)
	require.ElementsMatch(t, []string{"apps/web", "apps/api"}, changed)
	past := view.Snapshot("apps")
	require.Equal(t, map[string]int{"web": 2, "api": 4}, past["apps"])
	require.NotContains(t, past, "other")
	changed = nil
	view.BeginRelist("apps")
	view.DeleteBundle(b)
	view.UpsertBundle(slice("apps", "a", "web", 7))
	require.Equal(t, past, view.Snapshot("apps"))
	require.Empty(t, changed)
	view.EndRelist("apps")
	require.Equal(t, []string{"apps/"}, changed)
	require.Equal(t, map[string]int{"web": 7}, view.Snapshot("")["apps"])
	require.Equal(t, map[string]int{"web": 9}, view.Snapshot("")["other"])
	require.Equal(t, 4, past["apps"]["api"])
	view.UpsertBundle(slice("apps", "a", "", 4))
	require.Empty(t, view.Snapshot("apps"))
}
