package snapshot

import (
	"context"
	"encoding/json"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"
	"unsafe"

	"github.com/luxury-yacht/app/backend/internal/errorstatus"
	"github.com/luxury-yacht/app/backend/objectcatalog"
	"github.com/luxury-yacht/app/backend/resourcemodel"
	"github.com/stretchr/testify/require"
)

func TestCatalogSnapshotOwnsItsRowAndFacetSlices(t *testing.T) {
	result := objectcatalog.QueryResult{
		Items: []objectcatalog.Summary{{Ref: resourcemodel.ResourceRef{
			ClusterID: "cluster-a", Version: "v1", Kind: "Pod", Resource: "pods", Namespace: "team-a", Name: "web",
		}}},
		Kinds:          []objectcatalog.KindInfo{{Kind: "Pod", Namespaced: true}},
		Namespaces:     []string{"team-a"},
		Groups:         []string{"(core)"},
		ResourceScopes: []objectcatalog.Scope{objectcatalog.ScopeNamespace},
	}
	payload, _ := buildCatalogSnapshot(result, objectcatalog.QueryOptions{}, objectcatalog.HealthStatus{}, true, false)
	result.Items[0].Ref.Name = "replaced"
	result.Kinds[0].Kind = "Replaced"
	result.Namespaces[0] = "replaced"
	result.Groups[0] = "replaced"
	result.ResourceScopes[0] = objectcatalog.ScopeCluster
	if payload.Items[0].Ref.Name != "web" || payload.Kinds[0].Kind != "Pod" ||
		payload.Namespaces[0] != "team-a" || payload.Groups[0] != "(core)" ||
		payload.ResourceScopes[0] != objectcatalog.ScopeNamespace {
		t.Fatalf("query result mutation changed published snapshot: %+v", payload)
	}
}

func TestEmptyCatalogSnapshotEncodesRowsAsAnArray(t *testing.T) {
	payload, _ := buildCatalogSnapshot(objectcatalog.QueryResult{}, objectcatalog.QueryOptions{}, objectcatalog.HealthStatus{}, true, false)
	data, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	rows, ok := decoded["items"].([]any)
	if !ok || len(rows) != 0 {
		t.Fatalf("empty catalog items = %#v, want an empty array", decoded["items"])
	}
}

func TestParseBrowseScope(t *testing.T) {
	opts, err := parseBrowseScope("kind=Pod&namespace=default&namespace=cluster&apiGroup=%28core%29&apiGroup=apps&resourceScopeFilter=Namespace&search=nginx&limit=50&continue=10")
	if err != nil {
		t.Fatalf("parseBrowseScope returned error: %v", err)
	}
	if len(opts.Kinds) != 1 || opts.Kinds[0] != "Pod" {
		t.Fatalf("unexpected kinds: %+v", opts.Kinds)
	}
	if len(opts.Namespaces) != 2 {
		t.Fatalf("unexpected namespaces: %+v", opts.Namespaces)
	}
	if !reflect.DeepEqual(opts.Groups, []string{"(core)", "apps"}) {
		t.Fatalf("unexpected API groups: %#v", opts.Groups)
	}
	if !reflect.DeepEqual(opts.ResourceScopes, []objectcatalog.Scope{objectcatalog.ScopeNamespace}) {
		t.Fatalf("unexpected resource scopes: %#v", opts.ResourceScopes)
	}
	if opts.Search != "nginx" {
		t.Fatalf("expected search nginx, got %q", opts.Search)
	}
	if opts.Limit != 50 {
		t.Fatalf("expected limit 50, got %d", opts.Limit)
	}
	if opts.Continue != "10" {
		t.Fatalf("expected continue 10, got %q", opts.Continue)
	}
}

func TestParseBrowseScopePreservesMatchNone(t *testing.T) {
	opts, err := parseBrowseScope("cluster-a|matchNone=true&limit=50")
	if err != nil {
		t.Fatalf("parseBrowseScope returned error: %v", err)
	}
	if !opts.MatchNone {
		t.Fatal("expected matchNone to reach object catalog query options")
	}
}

func TestBuildCatalogSnapshotCarriesInventoryFacets(t *testing.T) {
	payload, _ := buildCatalogSnapshot(
		objectcatalog.QueryResult{
			Groups:         []string{"(core)", "apps"},
			ResourceScopes: []objectcatalog.Scope{objectcatalog.ScopeCluster, objectcatalog.ScopeNamespace},
			FacetsExact:    true,
		},
		objectcatalog.QueryOptions{Limit: 50},
		objectcatalog.HealthStatus{},
		true,
		false,
	)

	if !reflect.DeepEqual(payload.Groups, []string{"(core)", "apps"}) {
		t.Fatalf("unexpected API-group facets: %#v", payload.Groups)
	}
	if !reflect.DeepEqual(payload.ResourceScopes, []objectcatalog.Scope{objectcatalog.ScopeCluster, objectcatalog.ScopeNamespace}) {
		t.Fatalf("unexpected resource-scope facets: %#v", payload.ResourceScopes)
	}
	if !reflect.DeepEqual(payload.Capabilities.FilterableFields, []string{"kinds", "namespaces", "apiGroups", "resourceScopes"}) {
		t.Fatalf("unexpected catalog filter capabilities: %#v", payload.Capabilities.FilterableFields)
	}
}

func TestParseBrowseScopePreservesStructuralBoundary(t *testing.T) {
	opts, err := parseBrowseScope("resourceScope=namespace&scopeNamespace=default&namespace=default&kind=Pod&limit=50")
	if err != nil {
		t.Fatalf("parseBrowseScope returned error: %v", err)
	}
	query := opts
	if query.Scope != objectcatalog.ScopeNamespace {
		t.Fatalf("expected namespace structural scope, got %q", query.Scope)
	}
	if !reflect.DeepEqual(query.ScopeNamespaces, []string{"default"}) {
		t.Fatalf("expected structural namespace boundary [default], got %+v", query.ScopeNamespaces)
	}
}

func TestCatalogBuildUsesCatalogOnly(t *testing.T) {
	summaries := []objectcatalog.Summary{
		{Ref: resourcemodel.ResourceRef{Group: "", Version: "v1", Kind: "Pod", Resource: "pods", Namespace: "default", Name: "pod-a", UID: "uid-a"}, Scope: objectcatalog.ScopeNamespace},
		{Ref: resourcemodel.ResourceRef{Group: "apps", Version: "v1", Kind: "Deployment", Resource: "deployments", Namespace: "default", Name: "deploy-b", UID: "uid-b"}, Scope: objectcatalog.ScopeNamespace},
	}
	svc := seedCatalogService(t, summaries)

	builder := &catalogBuilder{
		domain:         catalogDomain,
		catalogService: func() *objectcatalog.Service { return svc },
	}

	snap, err := builder.Build(context.Background(), "limit=1")
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}

	payload, ok := snap.Payload.(CatalogSnapshot)
	if !ok {
		t.Fatalf("unexpected payload type: %T", snap.Payload)
	}

	if payload.Total != 2 {
		t.Fatalf("expected total 2, got %d", payload.Total)
	}
	if len(payload.Items) != 1 {
		t.Fatalf("expected page size 1, got %d", len(payload.Items))
	}
	if payload.Continue == "" {
		t.Fatalf("expected continue token for subsequent page")
	}
	if payload.Items[0].Ref.UID == "" {
		t.Fatalf("expected UID to be preserved")
	}
	if payload.BatchIndex != 0 {
		t.Fatalf("expected batch index 0, got %d", payload.BatchIndex)
	}
	if payload.BatchSize != 1 {
		t.Fatalf("expected batch size 1, got %d", payload.BatchSize)
	}
	if payload.TotalBatches != 2 {
		t.Fatalf("expected total batches 2, got %d", payload.TotalBatches)
	}
	if payload.IsFinal {
		t.Fatalf("expected non-final batch when continue token present")
	}
	expectedKinds := []objectcatalog.KindInfo{
		{Kind: "Deployment", Namespaced: true},
		{Kind: "Pod", Namespaced: true},
	}
	if !reflect.DeepEqual(payload.Kinds, expectedKinds) {
		t.Fatalf("unexpected kinds in payload: %+v", payload.Kinds)
	}
	if !reflect.DeepEqual(payload.Namespaces, []string{"default"}) {
		t.Fatalf("unexpected namespaces in payload: %+v", payload.Namespaces)
	}
}

func TestCatalogMatchNoneReturnsNoRowsAndRetainsFacets(t *testing.T) {
	svc := seedCatalogService(t, []objectcatalog.Summary{
		{Ref: resourcemodel.ResourceRef{Version: "v1", Kind: "Pod", Namespace: "default", Name: "pod-a", UID: "uid-a"}, Scope: objectcatalog.ScopeNamespace},
		{Ref: resourcemodel.ResourceRef{Group: "apps", Version: "v1", Kind: "Deployment", Namespace: "platform", Name: "deploy-b", UID: "uid-b"}, Scope: objectcatalog.ScopeNamespace},
	})

	result := svc.Query(objectcatalog.QueryOptions{Limit: 50, MatchNone: true})
	if len(result.Items) != 0 || result.TotalItems != 0 {
		t.Fatalf("match-none catalog result must be empty, got total=%d items=%+v", result.TotalItems, result.Items)
	}
	if result.UnfilteredTotal != 2 || len(result.Kinds) != 2 || len(result.Namespaces) != 2 {
		t.Fatalf("match-none catalog facets were not retained: %+v", result)
	}
}

func TestCatalogBuildClusterScopedNamespaceSentinel(t *testing.T) {
	summaries := []objectcatalog.Summary{
		{Ref: resourcemodel.ResourceRef{ClusterID: "cluster-a", Group: "apiextensions.k8s.io", Version: "v1", Kind: "CustomResourceDefinition", Resource: "customresourcedefinitions", Name: "widgets.example.com", UID: "uid-crd"},

			ResourceVersion: "1",
			Scope:           objectcatalog.ScopeCluster,
		},
		{Ref: resourcemodel.ResourceRef{ClusterID: "cluster-a", Group: "", Version: "v1", Kind: "Service", Resource: "services", Namespace: "default", Name: "web", UID: "uid-service"},

			ResourceVersion: "2",
			Scope:           objectcatalog.ScopeNamespace,
		},
	}
	svc := seedCatalogService(t, summaries)
	markCatalogCachesReady(t, svc, summaries)

	builder := &catalogBuilder{
		domain:         catalogDomain,
		catalogService: func() *objectcatalog.Service { return svc },
	}

	snap, err := builder.Build(context.Background(), "cluster-a|limit=50&namespace=cluster")
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}

	payload, ok := snap.Payload.(CatalogSnapshot)
	if !ok {
		t.Fatalf("unexpected payload type: %T", snap.Payload)
	}

	if payload.Total != 1 {
		t.Fatalf("expected one cluster-scoped match, got total=%d payload=%+v", payload.Total, payload)
	}
	if len(payload.Items) != 1 {
		t.Fatalf("expected one cluster-scoped row, got %+v", payload.Items)
	}
	item := payload.Items[0]
	if item.Scope != objectcatalog.ScopeCluster {
		t.Fatalf("expected cluster-scoped row, got %+v", item)
	}
	if item.Ref.Namespace != "" {
		t.Fatalf("expected cluster-scoped row to have empty namespace, got %q", item.Ref.Namespace)
	}
	if item.Ref.Group != "apiextensions.k8s.io" || item.Ref.Version != "v1" ||
		item.Ref.Kind != "CustomResourceDefinition" || item.Ref.Resource != "customresourcedefinitions" ||
		item.Ref.Name != "widgets.example.com" || item.Ref.UID != "uid-crd" {
		t.Fatalf("cluster-scoped identity was not preserved: %+v", item)
	}
	if !reflect.DeepEqual(payload.Kinds, []objectcatalog.KindInfo{
		{Kind: "CustomResourceDefinition", Namespaced: false},
	}) {
		t.Fatalf("unexpected cluster-scoped kind facets: %+v", payload.Kinds)
	}
	if !reflect.DeepEqual(payload.Namespaces, []string{"default"}) {
		t.Fatalf("expected namespace facets to exclude literal cluster sentinel, got %+v", payload.Namespaces)
	}
}

func TestCatalogSnapshotMetadataUsesKeysetSemantics(t *testing.T) {
	payload, _ := buildCatalogSnapshot(
		objectcatalog.QueryResult{
			Items:         []objectcatalog.Summary{{Ref: resourcemodel.ResourceRef{Version: "v1", Kind: "Pod", Resource: "pods", Namespace: "default", Name: "pod-b"}}},
			ContinueToken: "next-keyset",
			PreviousToken: "previous-keyset",
			TotalItems:    3,
			TotalIsExact:  true,
			FacetsExact:   true,
		},
		objectcatalog.QueryOptions{Limit: 1, Continue: "previous-keyset"},
		objectcatalog.HealthStatus{},
		true,
		false,
	)

	if !payload.HasNext || !payload.HasPrevious {
		t.Fatalf("expected keyset next/previous flags, got next=%t previous=%t", payload.HasNext, payload.HasPrevious)
	}
	if payload.BatchIndex != -1 {
		t.Fatalf("expected keyset batch index sentinel -1, got %d", payload.BatchIndex)
	}
	if payload.TotalBatches != 0 {
		t.Fatalf("expected no offset total batches for previous keyset page, got %d", payload.TotalBatches)
	}
}

func TestCatalogSnapshotIssuesDescribeApproximateAndDegradedResults(t *testing.T) {
	payload, _ := buildCatalogSnapshot(
		objectcatalog.QueryResult{
			Items:         []objectcatalog.Summary{{Ref: resourcemodel.ResourceRef{Version: "v1", Kind: "Pod", Resource: "pods", Namespace: "default", Name: "pod-a"}}},
			ContinueToken: "next-keyset",
			PreviousToken: "previous-keyset",
			TotalItems:    200000,
			TotalIsExact:  false,
			FacetsExact:   false,
			CursorInvalid: true,
		},
		objectcatalog.QueryOptions{Limit: 1},
		objectcatalog.HealthStatus{
			Status:          objectcatalog.HealthStateDegraded,
			Stale:           true,
			FailedResources: 2,
			LastError:       "forbidden",
		},
		true,
		false,
	)

	// A degraded catalog keeps its keyset cursor (churn-safe, self-invalidating);
	// it only downgrades completeness and surfaces the health/approximation issues.
	if payload.Continue != "next-keyset" || !payload.HasNext {
		t.Fatalf("expected degraded catalog to keep pagination, continue=%q hasNext=%t", payload.Continue, payload.HasNext)
	}
	if payload.Previous != "previous-keyset" || !payload.HasPrevious {
		t.Fatalf("expected degraded catalog to keep previous pagination, previous=%q hasPrevious=%t", payload.Previous, payload.HasPrevious)
	}
	var messages []string
	for _, issue := range payload.Issues {
		messages = append(messages, issue.Kind+": "+issue.Message)
	}
	joined := strings.Join(messages, "\n")
	for _, expected := range []string{
		"Catalog cursor",
		"Catalog totals",
		"Catalog facets",
		"Catalog health",
		"Failed resources: 2",
	} {
		if !strings.Contains(joined, expected) {
			t.Fatalf("expected issue text %q in:\n%s", expected, joined)
		}
	}
	if strings.Contains(joined, "Catalog pagination") {
		t.Fatalf("degraded catalog must not report pagination as disabled:\n%s", joined)
	}
}

// A degraded/stale sync RETAINS its already-collected data, and the querypage keyset cursor stays valid across
// churn (a mismatched cursor self-resets via CursorInvalid). So pagination MUST
// keep working while degraded — previously the cursor was cleared, which silently
// disabled Next for every catalog view whenever a single resource type failed to
// list (a PartialSyncError flips health.Stale). Regression for that.
func TestCatalogDegradedSyncKeepsKeysetPagination(t *testing.T) {
	payload, _ := buildCatalogSnapshot(
		objectcatalog.QueryResult{
			Items:         []objectcatalog.Summary{{Ref: resourcemodel.ResourceRef{Version: "v1", Kind: "Pod", Resource: "pods", Namespace: "default", Name: "pod-a"}}},
			ContinueToken: "next-keyset",
			PreviousToken: "previous-keyset",
			TotalItems:    5000,
			TotalIsExact:  true,
			FacetsExact:   true,
		},
		objectcatalog.QueryOptions{Limit: 50},
		objectcatalog.HealthStatus{
			Status:          objectcatalog.HealthStateDegraded,
			Stale:           true,
			FailedResources: 1,
			LastError:       "list widgets.example.com: the server is currently unable to handle the request",
		},
		true,  // cachesReady
		false, // forceFinal
	)

	if payload.Continue != "next-keyset" || !payload.HasNext {
		t.Fatalf("degraded catalog must keep forward pagination: continue=%q hasNext=%t", payload.Continue, payload.HasNext)
	}
	if payload.Previous != "previous-keyset" || !payload.HasPrevious {
		t.Fatalf("degraded catalog must keep backward pagination: previous=%q hasPrevious=%t", payload.Previous, payload.HasPrevious)
	}
	for _, issue := range payload.Issues {
		if issue.Kind == "Catalog pagination" {
			t.Fatalf("degraded catalog must not report pagination as disabled: %q", issue.Message)
		}
	}
}

// An RBAC-blocked catalog must be distinguishable from an empty cluster: the
// denied resource types surface as a "Catalog permissions" issue.
func TestCatalogSnapshotIssuesReportDeniedResources(t *testing.T) {
	payload, _ := buildCatalogSnapshot(
		objectcatalog.QueryResult{TotalIsExact: true, FacetsExact: true},
		objectcatalog.QueryOptions{Limit: 1},
		objectcatalog.HealthStatus{
			Status: objectcatalog.HealthStateOK,
			DeniedResources: []string{
				"secrets",
				"widgets.example.com",
				"a", "b", "c", "d",
			},
		},
		false,
		false,
	)

	var permissions string
	for _, issue := range payload.Issues {
		if issue.Kind == "Catalog permissions" {
			permissions = issue.Message
		}
	}
	if permissions == "" {
		t.Fatalf("expected a Catalog permissions issue, got %+v", payload.Issues)
	}
	for _, expected := range []string{"secrets", "widgets.example.com", "and 1 more"} {
		if !strings.Contains(permissions, expected) {
			t.Fatalf("expected %q in permissions issue %q", expected, permissions)
		}
	}
}

func TestWatchDenialWarnsWithoutDiscardingCompleteListRows(t *testing.T) {
	payload, _ := buildCatalogSnapshot(
		objectcatalog.QueryResult{TotalIsExact: true, FacetsExact: true, TotalItems: 2},
		objectcatalog.QueryOptions{Limit: 1},
		objectcatalog.HealthStatus{Status: objectcatalog.HealthStateOK, WatchUnavailable: []string{"widgets.example.com (namespace team-a)"}},
		true, true,
	)
	require.Equal(t, ResourceQueryComplete, payload.Completeness)
	require.Equal(t, 2, payload.Total)
	require.Len(t, payload.Issues, 1)
	require.Contains(t, payload.Issues[0].Message, "widgets.example.com (namespace team-a)")
	stats := buildCatalogSnapshotStats(payload, false)
	require.Equal(t, []string{payload.Issues[0].Message}, stats.Warnings, "the existing diagnostics warning channel must receive the watch limitation")
}

func TestCatalogBuildPreservesContinueWhenCachesReady(t *testing.T) {
	summaries := []objectcatalog.Summary{
		{Ref: resourcemodel.ResourceRef{Group: "apps", Version: "v1", Kind: "Deployment", Resource: "deployments", Namespace: "default", Name: "alpha", UID: "uid-alpha"}, ResourceVersion: "1",
			Scope: objectcatalog.ScopeNamespace,
		},
		{Ref: resourcemodel.ResourceRef{Group: "apps", Version: "v1", Kind: "Deployment", Resource: "deployments", Namespace: "default", Name: "bravo", UID: "uid-bravo"}, ResourceVersion: "2",
			Scope: objectcatalog.ScopeNamespace,
		},
		{Ref: resourcemodel.ResourceRef{Group: "", Version: "v1", Kind: "Pod", Resource: "pods", Namespace: "kube-system", Name: "charlie", UID: "uid-charlie"}, ResourceVersion: "3",
			Scope: objectcatalog.ScopeNamespace,
		},
	}

	svc := seedCatalogService(t, summaries)
	markCatalogCachesReady(t, svc, summaries)

	builder := &catalogBuilder{
		domain:         catalogDomain,
		catalogService: func() *objectcatalog.Service { return svc },
	}

	snap, err := builder.Build(context.Background(), "limit=2")
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}

	payload, ok := snap.Payload.(CatalogSnapshot)
	if !ok {
		t.Fatalf("unexpected payload type: %T", snap.Payload)
	}

	if payload.Total != len(summaries) {
		t.Fatalf("expected total %d, got %d", len(summaries), payload.Total)
	}
	if payload.Continue == "" {
		t.Fatalf("expected continue token to be preserved when caches are ready")
	}
	if payload.IsFinal {
		t.Fatal("expected non-final payload while continue token is present")
	}
	// Exports compare the raw source clock across different cursor scopes.
	next, err := builder.Build(t.Context(), "limit=2&continue="+payload.Continue)
	if err != nil {
		t.Fatal(err)
	}
	service := &Service{}
	service.finalizeSourceVersion(snap)
	service.finalizeSourceVersion(next)
	if next.SourceVersions["object"] != snap.SourceVersions["object"] {
		t.Fatalf("unchanged catalog advanced between pages: %v -> %v", snap.SourceVersions, next.SourceVersions)
	}
}

func TestCatalogSnapshotAndStreamUseSameCatalogQueryContract(t *testing.T) {
	summaries := []objectcatalog.Summary{
		{Ref: resourcemodel.ResourceRef{Group: "apps", Version: "v1", Kind: "Deployment", Resource: "deployments", Namespace: "default", Name: "alpha", UID: "uid-alpha"}, ResourceVersion: "1",
			Scope: objectcatalog.ScopeNamespace,
		},
		{Ref: resourcemodel.ResourceRef{Group: "apps", Version: "v1", Kind: "Deployment", Resource: "deployments", Namespace: "default", Name: "bravo", UID: "uid-bravo"}, ResourceVersion: "2",
			Scope: objectcatalog.ScopeNamespace,
		},
		{Ref: resourcemodel.ResourceRef{Group: "", Version: "v1", Kind: "Pod", Resource: "pods", Namespace: "kube-system", Name: "ignored", UID: "uid-ignored"}, ResourceVersion: "3",
			Scope: objectcatalog.ScopeNamespace,
		},
	}
	svc := seedCatalogService(t, summaries)
	markCatalogCachesReady(t, svc, summaries)

	meta := ClusterMeta{ClusterID: "cluster-a", ClusterName: "Cluster A"}
	scope := "cluster-a|kind=Deployment&namespace=default&limit=1"
	builder := &catalogBuilder{
		domain:         catalogDomain,
		catalogService: func() *objectcatalog.Service { return svc },
	}

	snap, err := builder.Build(WithClusterMeta(context.Background(), meta), scope)
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	if snap.Domain != catalogDomain {
		t.Fatalf("expected catalog domain, got %q", snap.Domain)
	}
	if snap.Scope != scope {
		t.Fatalf("expected scope %q, got %q", scope, snap.Scope)
	}
	payload, ok := snap.Payload.(CatalogSnapshot)
	if !ok {
		t.Fatalf("unexpected payload type: %T", snap.Payload)
	}
	if payload.ClusterID != meta.ClusterID || payload.ClusterName != meta.ClusterName {
		t.Fatalf("snapshot lost cluster metadata: %+v", payload.ClusterMeta)
	}
	if payload.Total != 2 || len(payload.Items) != 1 || payload.Continue == "" {
		t.Fatalf("unexpected paginated payload: total=%d len=%d continue=%q", payload.Total, len(payload.Items), payload.Continue)
	}
	if item := payload.Items[0]; item.Ref.UID != "uid-alpha" || item.Ref.Group != "apps" || item.Ref.Version != "v1" || item.Ref.Resource != "deployments" {
		t.Fatalf("snapshot lost catalog identity fields: %+v", item)
	}

}

func TestCatalogBuildKeepsStatsAlignedWithPayloadAndNamespaceGroups(t *testing.T) {
	summaries := []objectcatalog.Summary{
		{Ref: resourcemodel.ResourceRef{Group: "apps", Version: "v1", Kind: "Deployment", Resource: "deployments", Namespace: "default", Name: "alpha", UID: "uid-alpha"}, ResourceVersion: "1",
			Scope: objectcatalog.ScopeNamespace,
		},
		{Ref: resourcemodel.ResourceRef{Group: "apps", Version: "v1", Kind: "Deployment", Resource: "deployments", Namespace: "default", Name: "bravo", UID: "uid-bravo"}, ResourceVersion: "2",
			Scope: objectcatalog.ScopeNamespace,
		},
	}
	svc := seedCatalogService(t, summaries)
	markCatalogCachesReady(t, svc, summaries)

	meta := ClusterMeta{ClusterID: "cluster-a", ClusterName: "Cluster A"}
	groups := []CatalogNamespaceGroup{{
		ClusterMeta: meta,
		Namespaces:  []string{"default", "kube-system"},
	}}
	builder := &catalogBuilder{
		domain:          catalogDomain,
		catalogService:  func() *objectcatalog.Service { return svc },
		namespaceGroups: func() []CatalogNamespaceGroup { return groups },
	}
	snap, err := builder.Build(WithClusterMeta(context.Background(), meta), "cluster-a|kind=Deployment&namespace=default&limit=1")
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	payload, ok := snap.Payload.(CatalogSnapshot)
	if !ok {
		t.Fatalf("unexpected payload type: %T", snap.Payload)
	}
	if snap.Stats.ItemCount != len(payload.Items) ||
		snap.Stats.TotalItems != payload.Total ||
		snap.Stats.Truncated != (payload.Continue != "") {
		t.Fatalf("snapshot stats diverged from payload: stats=%+v payload=%+v", snap.Stats, payload)
	}
	if len(payload.NamespaceGroups) != 1 {
		t.Fatalf("expected namespace groups on payload: snapshot=%+v", payload.NamespaceGroups)
	}
}

func TestCatalogDiffBuildUsesCatalogSnapshotQueryContract(t *testing.T) {
	summaries := []objectcatalog.Summary{
		{Ref: resourcemodel.ResourceRef{Group: "apps", Version: "v1", Kind: "Deployment", Resource: "deployments", Namespace: "default", Name: "alpha", UID: "uid-alpha"}, ResourceVersion: "1",
			Scope: objectcatalog.ScopeNamespace,
		},
		{Ref: resourcemodel.ResourceRef{Group: "apps", Version: "v1", Kind: "Deployment", Resource: "deployments", Namespace: "default", Name: "beta", UID: "uid-beta"}, ResourceVersion: "2",
			Scope: objectcatalog.ScopeNamespace,
		},
	}
	svc := seedCatalogService(t, summaries)
	markCatalogCachesReady(t, svc, summaries)

	builder := &catalogBuilder{
		domain:         catalogDiffDomain,
		catalogService: func() *objectcatalog.Service { return svc },
	}
	scope := "cluster-a|kind=Deployment&namespace=default&search=beta&limit=50"
	meta := ClusterMeta{ClusterID: "cluster-a", ClusterName: "Cluster A"}
	snap, err := builder.Build(WithClusterMeta(context.Background(), meta), scope)
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	if snap.Domain != catalogDiffDomain {
		t.Fatalf("expected catalog-diff domain, got %q", snap.Domain)
	}
	if snap.Scope != scope {
		t.Fatalf("expected scope %q, got %q", scope, snap.Scope)
	}
	payload, ok := snap.Payload.(CatalogSnapshot)
	if !ok {
		t.Fatalf("unexpected payload type: %T", snap.Payload)
	}
	if payload.ClusterID != meta.ClusterID || payload.ClusterName != meta.ClusterName {
		t.Fatalf("catalog-diff lost cluster metadata: %+v", payload.ClusterMeta)
	}
	if payload.Total != 1 || len(payload.Items) != 1 {
		t.Fatalf("expected one filtered diff item, got total=%d len=%d", payload.Total, len(payload.Items))
	}
	item := payload.Items[0]
	if item.Ref.UID != "uid-beta" || item.Ref.Group != "apps" || item.Ref.Version != "v1" || item.Ref.Resource != "deployments" {
		t.Fatalf("catalog-diff lost catalog identity fields: %+v", item)
	}
}

// Another page is not a reason to read again. A catalog that has not read the whole
// cluster yet is: its rows, kinds, and namespaces may be only some of them.
func TestCatalogSaysWhenItIsStillLoading(t *testing.T) {
	summaries := []objectcatalog.Summary{
		{Ref: resourcemodel.ResourceRef{Version: "v1", Kind: "Pod", Resource: "pods", Namespace: "default", Name: "pod-a", UID: "uid-a"}, Scope: objectcatalog.ScopeNamespace},
		{Ref: resourcemodel.ResourceRef{Version: "v1", Kind: "Pod", Resource: "pods", Namespace: "default", Name: "pod-b", UID: "uid-b"}, Scope: objectcatalog.ScopeNamespace},
	}
	svc := seedCatalogService(t, summaries)
	builder := &catalogBuilder{
		domain:         catalogDomain,
		catalogService: func() *objectcatalog.Service { return svc },
	}
	read := func() CatalogSnapshot {
		snap, err := builder.Build(context.Background(), "limit=1")
		require.NoError(t, err)
		payload := snap.Payload.(CatalogSnapshot)
		require.True(t, payload.HasNext)
		return payload
	}

	require.True(t, read().Loading)
	markCatalogCachesReady(t, svc, summaries)
	require.False(t, read().Loading)
}

// A paused cluster has no catalog until it is live again. The windows report any other
// reason as an error.
func TestCatalogIsNotReadyWithoutItsService(t *testing.T) {
	builder := &catalogBuilder{
		domain:         catalogDomain,
		catalogService: func() *objectcatalog.Service { return nil },
	}
	_, err := builder.Build(context.Background(), "")
	require.Error(t, err)
	require.Equal(t, errorstatus.ReasonClusterNotReady, errorstatus.Classify(err).Reason)
}

func TestCatalogBuildAddsNamespaceGroups(t *testing.T) {
	summaries := []objectcatalog.Summary{
		{Ref: resourcemodel.ResourceRef{Group: "", Version: "v1", Kind: "Pod", Resource: "pods", Namespace: "default", Name: "pod-a", UID: "uid-a"}, Scope: objectcatalog.ScopeNamespace},
	}
	svc := seedCatalogService(t, summaries)

	builder := &catalogBuilder{
		domain:         catalogDomain,
		catalogService: func() *objectcatalog.Service { return svc },
		namespaceGroups: func() []CatalogNamespaceGroup {
			return []CatalogNamespaceGroup{
				{
					ClusterMeta: ClusterMeta{ClusterID: "cluster-a", ClusterName: "alpha"},
					Namespaces:  []string{"default", "kube-system"},
				},
			}
		},
	}

	snap, err := builder.Build(context.Background(), "namespace=default&namespace=kube-system")
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}

	payload, ok := snap.Payload.(CatalogSnapshot)
	if !ok {
		t.Fatalf("unexpected payload type: %T", snap.Payload)
	}

	if len(payload.NamespaceGroups) != 1 {
		t.Fatalf("expected one namespace group, got %d", len(payload.NamespaceGroups))
	}
	group := payload.NamespaceGroups[0]
	if group.ClusterID != "cluster-a" || group.ClusterName != "alpha" {
		t.Fatalf("unexpected cluster metadata: %+v", group)
	}
	if !reflect.DeepEqual(group.Namespaces, []string{"default", "kube-system"}) {
		t.Fatalf("unexpected namespaces: %+v", group.Namespaces)
	}
	if !reflect.DeepEqual(group.SelectedNamespaces, []string{"default", "kube-system"}) {
		t.Fatalf("unexpected selected namespaces: %+v", group.SelectedNamespaces)
	}
}

func seedCatalogService(t testing.TB, summaries []objectcatalog.Summary) *objectcatalog.Service {
	t.Helper()
	svc := objectcatalog.NewService(objectcatalog.Dependencies{}, nil)
	value := reflect.ValueOf(svc).Elem()

	itemsField := value.FieldByName("items")
	if !itemsField.IsValid() {
		t.Fatal("catalog service items field not found")
	}

	itemsMap := make(map[string]objectcatalog.Summary, len(summaries))
	for idx, summary := range summaries {
		itemsMap[strconv.Itoa(idx)] = summary
	}

	reflect.NewAt(itemsField.Type(), unsafe.Pointer(itemsField.UnsafeAddr())).Elem().Set(reflect.ValueOf(itemsMap))
	return svc
}

func markCatalogCachesReady(t *testing.T, svc *objectcatalog.Service, summaries []objectcatalog.Summary) {
	t.Helper()
	value := reflect.ValueOf(svc).Elem()

	setUnexportedField := func(field reflect.Value, fieldValue interface{}) {
		reflect.NewAt(field.Type(), unsafe.Pointer(field.UnsafeAddr())).Elem().Set(
			reflect.ValueOf(fieldValue).Convert(field.Type()),
		)
	}

	kindsField := value.FieldByName("cachedKinds")
	if !kindsField.IsValid() {
		t.Fatal("catalog service cachedKinds field not found")
	}
	kindMap := make(map[string]bool, len(summaries))
	for _, summary := range summaries {
		if summary.Ref.Kind != "" {
			kindMap[summary.Ref.Kind] = summary.Scope == objectcatalog.ScopeNamespace
		}
	}
	kindList := make([]objectcatalog.KindInfo, 0, len(kindMap))
	for kind, namespaced := range kindMap {
		kindList = append(kindList, objectcatalog.KindInfo{Kind: kind, Namespaced: namespaced})
	}
	sort.Slice(kindList, func(i, j int) bool { return kindList[i].Kind < kindList[j].Kind })
	kindsSlice := reflect.MakeSlice(kindsField.Type(), len(kindList), len(kindList))
	for idx, kindInfo := range kindList {
		kindsSlice.Index(idx).Set(reflect.ValueOf(kindInfo))
	}
	setUnexportedField(kindsField, kindsSlice.Interface())

	namespacesField := value.FieldByName("cachedNamespaces")
	if !namespacesField.IsValid() {
		t.Fatal("catalog service cachedNamespaces field not found")
	}
	namespaceSet := make(map[string]struct{}, len(summaries))
	for _, summary := range summaries {
		if summary.Ref.Namespace != "" {
			namespaceSet[summary.Ref.Namespace] = struct{}{}
		}
	}
	namespaceList := make([]string, 0, len(namespaceSet))
	for ns := range namespaceSet {
		namespaceList = append(namespaceList, ns)
	}
	sort.Strings(namespaceList)
	namespaceSlice := reflect.MakeSlice(namespacesField.Type(), len(namespaceList), len(namespaceList))
	for idx, ns := range namespaceList {
		namespaceSlice.Index(idx).Set(reflect.ValueOf(ns))
	}
	setUnexportedField(namespacesField, namespaceSlice.Interface())

	descriptorsField := value.FieldByName("cachedDescriptors")
	if !descriptorsField.IsValid() {
		t.Fatal("catalog service cachedDescriptors field not found")
	}
	descriptorSlice := reflect.MakeSlice(descriptorsField.Type(), len(summaries), len(summaries))
	for idx, summary := range summaries {
		desc := objectcatalog.Descriptor{
			Group:      summary.Ref.Group,
			Version:    summary.Ref.Version,
			Resource:   summary.Ref.Resource,
			Kind:       summary.Ref.Kind,
			Scope:      summary.Scope,
			Namespaced: summary.Scope == objectcatalog.ScopeNamespace,
		}
		descriptorSlice.Index(idx).Set(reflect.ValueOf(desc))
	}
	setUnexportedField(descriptorsField, descriptorSlice.Interface())

	cachesReadyField := value.FieldByName("cachesReady")
	if !cachesReadyField.IsValid() {
		t.Fatal("catalog service cachesReady field not found")
	}
	setUnexportedField(cachesReadyField, true)
}
