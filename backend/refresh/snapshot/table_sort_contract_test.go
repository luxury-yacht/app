package snapshot

import (
	"testing"

	"github.com/luxury-yacht/app/backend/refresh/querypage"
	"github.com/luxury-yacht/app/backend/resourcemodel"
	"github.com/stretchr/testify/require"
)

// sortedNames serves rows as the table does, through the domain's own schema.
func sortedNames[T any](t *testing.T, field string, rows []T, adapter typedTableQueryAdapter[T], schema querypage.Schema[T], capabilities ResourceQueryCapabilities, name func(T) string) []string {
	t.Helper()
	query := typedTableQuery{Enabled: true, BaseScope: "cluster", Request: ResourceQueryRequest{
		ClusterID: "cluster-a", Table: "test", SortField: field, SortDirection: "asc", Limit: 10,
	}}
	page := resolveTypedSnapshotPageViaStore("test", rows, query, adapter, schema, newTypedSnapshotPageConfig(capabilities, 100, "rows", adapter.Kind, nil))
	require.Empty(t, page.Envelope.Issues, "the table must accept the column it offers for sorting")
	names := make([]string, 0, len(page.Rows))
	for _, row := range page.Rows {
		names = append(names, name(row))
	}
	return names
}

func TestTablesSortByTheColumnThatWasClicked(t *testing.T) {
	ref := func(name string) resourcemodel.ResourceRef {
		return resourcemodel.ResourceRef{Kind: "Test", Namespace: "team-a", Name: name}
	}
	t.Run("storage", func(t *testing.T) {
		volumes := []ClusterStorageEntry{
			{Ref: ref("a"), Capacity: "10Gi", StorageClass: "slow", AccessModes: "RWX"},
			{Ref: ref("b"), Capacity: "9Gi", StorageClass: "fast", AccessModes: "ROX"},
			{Ref: ref("c"), Capacity: "500Mi", StorageClass: "medium", AccessModes: "RWO"},
			{Ref: ref("d"), StorageClass: "zero", AccessModes: "ZZZ"},
		}
		claims := make([]StorageSummary, 0, len(volumes))
		for _, volume := range volumes {
			claims = append(claims, StorageSummary{Ref: volume.Ref, Capacity: volume.Capacity, StorageClass: volume.StorageClass})
		}
		volumeName := func(row ClusterStorageEntry) string { return row.Ref.Name }
		claimName := func(row StorageSummary) string { return row.Ref.Name }
		for field, want := range map[string][]string{
			"capacity": {"d", "c", "b", "a"}, "storageClass": {"b", "c", "a", "d"}, "accessModes": {"b", "c", "a", "d"},
		} {
			require.Equal(t, want, sortedNames(t, field, volumes, clusterStorageTableQueryAdapter(), clusterStorageQuerypageSchema(), clusterStorageQueryCapabilities(), volumeName), field)
			if field != "accessModes" {
				require.Equal(t, want, sortedNames(t, field, claims, storageTableQueryAdapter(), storageQuerypageSchema(), namespaceStorageQueryCapabilities(), claimName), field)
			}
		}
	})
	t.Run("autoscaling", func(t *testing.T) {
		rows := []AutoscalingSummary{
			{Ref: ref("a"), Target: "Deployment/zeta", Min: 10, Max: 20, Current: 3},
			{Ref: ref("b"), Target: "Deployment/alpha", Min: 2, Max: 30, Current: 12},
			{Ref: ref("c"), Target: "Deployment/mid", Min: 2, Max: 9, Current: 1},
		}
		for field, want := range map[string][]string{
			"scaleTarget": {"b", "c", "a"}, "replicas": {"c", "b", "a"}, "current": {"c", "a", "b"},
		} {
			require.Equal(t, want, sortedNames(t, field, rows, autoscalingTableQueryAdapter(), autoscalingQuerypageSchema(), namespaceAutoscalingQueryCapabilities(),
				func(row AutoscalingSummary) string { return row.Ref.Name }), field)
		}
	})
	t.Run("node version", func(t *testing.T) {
		rows := []NodeSummary{{Ref: ref("a"), Version: "v1.30.10-eks-1"}, {Ref: ref("b"), Version: "v1.30.9-eks-1"}, {Ref: ref("c"), Version: "v1.9.0"}}
		require.Equal(t, []string{"c", "b", "a"}, sortedNames(t, "version", rows, nodeTableQueryAdapter(), nodesQuerypageSchema(), nodeQueryCapabilities(),
			func(row NodeSummary) string { return row.Ref.Name }))
	})
}

// RBAC names are the only ones that may differ by case alone.
func TestRBACNamesThatDifferOnlyByCaseKeepTheirOwnRows(t *testing.T) {
	ref := func(name string) resourcemodel.ResourceRef {
		return resourcemodel.ResourceRef{Kind: "Role", Namespace: "team-a", Name: name}
	}
	roles := []RBACSummary{{Ref: ref("Admin")}, {Ref: ref("admin")}}
	require.ElementsMatch(t, []string{"Admin", "admin"}, sortedNames(t, "name", roles, rbacTableQueryAdapter(), rbacQuerypageSchema(), namespaceRBACQueryCapabilities(),
		func(row RBACSummary) string { return row.Ref.Name }))
	clusterRoles := []ClusterRBACEntry{{Ref: ref("Admin")}, {Ref: ref("admin")}}
	require.ElementsMatch(t, []string{"Admin", "admin"}, sortedNames(t, "name", clusterRoles, clusterRBACTableQueryAdapter(), clusterRBACQuerypageSchema(), clusterRBACQueryCapabilities(),
		func(row ClusterRBACEntry) string { return row.Ref.Name }))
}
