package objectcatalog

import (
	"fmt"
	"reflect"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/luxury-yacht/app/backend/refresh/ingest"
	"github.com/luxury-yacht/app/backend/resourcekind"
	"github.com/luxury-yacht/app/backend/resourcemodel"
)

func TestCatalogFacetPathsPreserveTheirNamespaceUniverses(t *testing.T) {
	rows := []Summary{
		{Ref: resourcemodel.ResourceRef{ClusterID: "cluster-a", Version: "v1", Kind: "Pod", Resource: "pods", Namespace: "team-a", Name: "match"}, Scope: ScopeNamespace},
		{Ref: resourcemodel.ResourceRef{ClusterID: "cluster-a", Version: "v1", Kind: "Pod", Resource: "pods", Namespace: "team-b", Name: "other"}, Scope: ScopeNamespace},
		{Ref: resourcemodel.ResourceRef{ClusterID: "cluster-a", Group: "example.com", Version: "v1", Kind: "Widget", Resource: "widgets", Namespace: "team-c", Name: "custom"}, Scope: ScopeNamespace},
	}
	allKinds := []KindInfo{{Kind: "Pod", Namespaced: true}, {Kind: "Widget", Namespaced: true}}
	cachedKinds := []KindInfo{{Kind: "Cached", Namespaced: true}}
	for _, tc := range []struct {
		name             string
		opts             QueryOptions
		exact            bool
		cachedKinds      []KindInfo
		cachedNamespaces []string
		wantMaintained   []KindInfo
		wantSnapshot     []KindInfo
		wantMaintainedNS []string
		wantSnapshotNS   []string
	}{
		{
			name: "search and kind affect uncached maintained namespaces only", exact: true,
			opts:           QueryOptions{Kinds: []string{"Pod"}, Search: "match"},
			wantMaintained: allKinds, wantSnapshot: allKinds,
			wantMaintainedNS: []string{"team-a"}, wantSnapshotNS: []string{"team-a", "team-b", "team-c"},
		},
		{
			name: "published vocabularies survive filtered queries", exact: true,
			opts: QueryOptions{Search: "match"}, cachedKinds: cachedKinds, cachedNamespaces: []string{"cached-ns"},
			wantMaintained: cachedKinds, wantSnapshot: allKinds,
			wantMaintainedNS: []string{"cached-ns"}, wantSnapshotNS: []string{"team-a", "team-b", "team-c"},
		},
		{
			name: "dependent filters constrain kinds without constraining snapshot namespaces", exact: true,
			opts:           QueryOptions{Namespaces: []string{"team-c"}, Groups: []string{"example.com"}, ResourceScopes: []Scope{ScopeNamespace}},
			wantMaintained: []KindInfo{{Kind: "Widget", Namespaced: true}}, wantSnapshot: []KindInfo{{Kind: "Widget", Namespaced: true}},
			wantMaintainedNS: []string{"team-c"}, wantSnapshotNS: []string{"team-a", "team-b", "team-c"},
		},
		{
			name: "custom-only restricts both universes", exact: true,
			opts: QueryOptions{CustomOnly: true, customResources: map[string]struct{}{
				catalogSummaryResourceIdentity(rows[2]): {},
			}},
			wantMaintained: []KindInfo{{Kind: "Widget", Namespaced: true}}, wantSnapshot: []KindInfo{{Kind: "Widget", Namespaced: true}},
			wantMaintainedNS: []string{"team-c"}, wantSnapshotNS: []string{"team-c"},
		},
		{
			name:        "approximate queries retain published vocabularies only",
			cachedKinds: cachedKinds, cachedNamespaces: []string{"cached-ns"},
			wantMaintained: cachedKinds, wantMaintainedNS: []string{"cached-ns"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			maintained, maintainedNS := catalogEngineFacets(catalogQueryStoreFromRows(rows), tc.opts, tc.cachedKinds, tc.cachedNamespaces, tc.exact)
			snapshot, snapshotNS := catalogEngineSnapshotFacets(catalogQueryStoreFromRows(rows), tc.opts, tc.exact)
			if !reflect.DeepEqual(maintained, tc.wantMaintained) || !reflect.DeepEqual(maintainedNS, tc.wantMaintainedNS) {
				t.Fatalf("maintained facets = %v / %v, want %v / %v", maintained, maintainedNS, tc.wantMaintained, tc.wantMaintainedNS)
			}
			if !reflect.DeepEqual(snapshot, tc.wantSnapshot) || !reflect.DeepEqual(snapshotNS, tc.wantSnapshotNS) {
				t.Fatalf("snapshot facets = %v / %v, want %v / %v", snapshot, snapshotNS, tc.wantSnapshot, tc.wantSnapshotNS)
			}
		})
	}
}

// Two API groups may use one kind name with different scopes. A view of one
// scope offers that kind only if the facet lists it at that scope too.
func TestKindFacetListsAKindAtEachScopeItExists(t *testing.T) {
	namespaced := Summary{Ref: resourcemodel.ResourceRef{ClusterID: "c1", Group: "a.example.com", Version: "v1", Kind: "Policy", Resource: "policies", Namespace: "team-a", Name: "one"}, Scope: ScopeNamespace}
	clusterWide := Summary{Ref: resourcemodel.ResourceRef{ClusterID: "c1", Group: "b.example.com", Version: "v1", Kind: "Policy", Resource: "policies", Name: "two"}, Scope: ScopeCluster}
	want := []KindInfo{{Kind: "Policy"}, {Kind: "Policy", Namespaced: true}}
	for _, rows := range [][]Summary{{namespaced, clusterWide}, {clusterWide, namespaced}} {
		maintained, _ := catalogEngineFacets(catalogQueryStoreFromRows(rows), QueryOptions{Groups: []string{"a.example.com", "b.example.com"}}, nil, nil, true)
		snapshot, _ := catalogEngineSnapshotFacets(catalogQueryStoreFromRows(rows), QueryOptions{}, true)
		if !reflect.DeepEqual(maintained, want) || !reflect.DeepEqual(snapshot, want) {
			t.Fatalf("facets = %v / %v, want %v", maintained, snapshot, want)
		}

		// Cold start publishes rows in batches, then the whole catalog, then single changes.
		svc := NewService(Dependencies{ClusterID: "c1"}, nil)
		aggregator := newStreamingAggregator(svc)
		for _, row := range rows {
			aggregator.emit([]Summary{row})
		}
		if got := svc.Query(QueryOptions{}).Kinds; !reflect.DeepEqual(got, want) {
			t.Fatalf("kinds while loading = %v, want %v", got, want)
		}
		publishTestSummaries(svc, rows, nil)
		if got := svc.Query(QueryOptions{}).Kinds; !reflect.DeepEqual(got, want) {
			t.Fatalf("published kinds = %v, want %v", got, want)
		}
		svc.publishCatalogChangesLocked([]catalogChange{{previous: &clusterWide}})
		if got := svc.Query(QueryOptions{}).Kinds; !reflect.DeepEqual(got, want[1:]) {
			t.Fatalf("kinds after the cluster-wide object went = %v, want %v", got, want[1:])
		}
	}
}

// facetFixture is a catalog of objects spread over built-in, custom, and
// family kinds in three namespaces. Policy exists at both scopes.
func facetFixture(t *testing.T, objects int) (*Service, []Summary) {
	t.Helper()
	kinds := []oracleKind{
		{"Pod", "", "v1", "pods", ScopeNamespace},
		{"Node", "", "v1", "nodes", ScopeCluster},
		{"Deployment", "apps", "v1", "deployments", ScopeNamespace},
		{"Widget", "example.com", "v1", "widgets", ScopeNamespace},
		{"Policy", "a.example.com", "v1", "policies", ScopeNamespace},
		{"Policy", "b.example.com", "v1", "policies", ScopeCluster},
		{"Certificate", "cert-manager.io", "v1", "certificates", ScopeNamespace},
		{"ClusterIssuer", "cert-manager.io", "v1", "clusterissuers", ScopeCluster},
	}
	namespaces := []string{"default", "kube-system", "team-alpha"}
	rows := make([]Summary, 0, objects)
	for i := range objects {
		kind := kinds[i%len(kinds)]
		namespace := ""
		if kind.scope == ScopeNamespace {
			// Every kind skips one namespace, so a namespace filter changes the kinds.
			namespace = namespaces[(i%len(kinds)+(i/len(kinds))%2)%len(namespaces)]
		}
		rows = append(rows, Summary{
			Ref: resourcemodel.ResourceRef{
				ClusterID: "cluster-a", Group: kind.group, Version: kind.version, Kind: kind.kind, Resource: kind.resource,
				Namespace: namespace, Name: fmt.Sprintf("object-%d", i), UID: fmt.Sprintf("uid-%d", i),
			},
			Scope: kind.scope,
		})
	}
	svc := newEquivalenceService(t, rows)
	newCRDDiscoveryHook(newWatchNotifier(svc)).ReplaceBundles([]ingest.Bundle{crdBundle(establishedWidgetDefinition())})
	return svc, rows
}

// The filter menus list exactly the kinds and namespaces that a walk over every
// object finds, for each combination of view and filter.
func TestQueryFacetsMatchEveryObject(t *testing.T) {
	svc, rows := facetFixture(t, 80)
	customResources, _ := svc.apiResources.customQueryResources()
	views := []QueryOptions{
		{},
		{Scope: ScopeNamespace, ScopeNamespaces: []string{"default"}},
		{CustomOnly: true},
		{CustomOnly: true, Scope: ScopeNamespace, ScopeNamespaces: []string{"team-alpha"}},
		{ResourceFamily: resourcekind.CertManagerFamily},
	}
	for _, view := range views {
		for _, namespaces := range [][]string{nil, {"default"}, {"cluster"}, {"cluster", "kube-system"}} {
			for _, kinds := range [][]string{nil, {"Pod"}, {"Policy"}, {"DoesNotExist"}} {
				for _, groups := range [][]string{nil, {""}, {"example.com", "b.example.com"}} {
					for _, scopes := range [][]Scope{nil, {ScopeCluster}, {ScopeNamespace}} {
						for _, search := range []string{"", "object-1", "team object"} {
							opts := view
							opts.Namespaces, opts.Kinds, opts.Groups, opts.ResourceScopes, opts.Search = namespaces, kinds, groups, scopes, search
							label := fmt.Sprintf("%+v", opts)
							result := svc.Query(opts)
							opts.customResources = customResources
							wantKinds, wantNamespaces := walkedFacets(rows, opts)
							require.Equal(t, wantKinds, result.Kinds, label)
							require.Equal(t, wantNamespaces, result.Namespaces, label)
						}
					}
				}
			}
		}
	}
}

// walkedFacets reads the facet lists from every object. The kind list follows the
// view and the namespace, group, and scope filters, never the kind filter or the
// search. The namespace list is the whole catalog's, except in a custom or family
// view, which lists the namespaces its search, kind, and namespace filters leave.
func walkedFacets(rows []Summary, opts QueryOptions) ([]KindInfo, []string) {
	inView, inNamespaces := newCustomOnlyMatcher(opts), newNamespaceMatcher(opts.Namespaces)
	kindMatches, searchMatches := newKindMatcher(opts.Kinds), newSearchMatcher(opts.Search)
	structured := opts.CustomOnly || opts.ResourceFamily != ""
	kinds, namespaces := map[KindInfo]bool{}, map[string]bool{}
	for _, row := range rows {
		member := inView(row) && catalogFamilyMatches(row, opts.ResourceFamily)
		if member && inNamespaces(row.Ref.Namespace, row.Scope) &&
			(len(opts.Groups) == 0 || slices.Contains(opts.Groups, row.Ref.Group)) &&
			(len(opts.ResourceScopes) == 0 || slices.Contains(opts.ResourceScopes, row.Scope)) {
			kinds[kindInfoOf(row)] = true
		}
		if row.Ref.Namespace != "" && (!structured || member && matchesCatalogQuery(row, kindMatches, inNamespaces, searchMatches)) {
			namespaces[row.Ref.Namespace] = true
		}
	}
	return snapshotSortedKindInfos(kinds), snapshotSortedKeys(namespaces)
}

// The open view repeats its query on every catalog change, so a query must not
// unpack objects outside its page: at 26,000 objects that kept more than one CPU
// core busy.
func TestQueriesUnpackOnlyTheirPage(t *testing.T) {
	small, _ := facetFixture(t, 80)
	large, _ := facetFixture(t, 2000)
	for name, opts := range map[string]QueryOptions{
		"available views": {},
		"one namespace":   {Namespaces: []string{"default"}, ScopeNamespaces: []string{"default"}},
		"kind filter":     {Kinds: []string{"Pod"}},
		"group and scope": {Groups: []string{"apps"}, ResourceScopes: []Scope{ScopeNamespace}},
		"custom objects":  {CustomOnly: true},
		"resource family": {ResourceFamily: resourcekind.CertManagerFamily},
	} {
		t.Run(name, func(t *testing.T) {
			opts.Limit = 1
			allocations := func(svc *Service) float64 {
				return testing.AllocsPerRun(20, func() { svc.Query(opts) })
			}
			before, after := allocations(small), allocations(large)
			require.Less(t, after, 2*before, "25 times the objects took %.0f allocations instead of %.0f", after, before)
		})
	}
}
