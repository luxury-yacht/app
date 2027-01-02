package system

import (
	"context"
	"net/url"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	releasecommon "helm.sh/helm/v4/pkg/release/common"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	storagev1 "k8s.io/api/storage/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/luxury-yacht/app/backend/objectcatalog"
	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/domain"
	"github.com/luxury-yacht/app/backend/refresh/ingest/ingesttest"
	"github.com/luxury-yacht/app/backend/refresh/snapshot"
)

// A new table can omit the capability helper entirely. Drive registration,
// watch and finite reads from the authored policy, independent of builder names.
func TestRegisteredTypedTablesUseSharedQuery(t *testing.T) {
	catalog := newDiscoveredCatalog(t, []*metav1.APIResourceList{
		{GroupVersion: "v1", APIResources: []metav1.APIResource{
			{Name: "pods", Kind: "Pod", Namespaced: true}, {Name: "nodes", Kind: "Node"},
		}},
	})
	server := newReflectorAPIServer(t)
	seedTypedTables(t, server)
	h := newReflectorHarness(t, server, "", func(cfg *Config) {
		cfg.ObjectCatalogService = func() *objectcatalog.Service { return catalog }
	})
	var tested int
	for _, policy := range domain.Policies() {
		if policy.Scope.Query != refresh.ScopeQueryTypedTable {
			continue
		}
		tested++
		t.Run(policy.Domain, func(t *testing.T) {
			scope := refresh.Scope{ClusterID: "c1", Selector: refresh.ClusterSelector(), Query: "limit=1"}
			if slices.Contains(policy.Scope.Selectors, refresh.ScopeSelectorNamespace) {
				scope.Selector = refresh.NamespaceSelector("team-a")
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			first, err := h.subsystem.SnapshotService.Build(ctx, policy.Domain, scope.String())
			require.NoError(t, err)
			page := checkTypedPage(t, first, policy.Domain, scope, false)
			require.NotEmpty(t, page.Continue)
			nextScope := scope
			nextScope.Query += "&continue=" + url.QueryEscape(page.Continue)
			next, err := h.subsystem.SnapshotService.Build(ctx, policy.Domain, nextScope.String())
			require.NoError(t, err)
			second := checkTypedPage(t, next, policy.Domain, nextScope, false)
			require.Equal(t, page.Total, second.Total)
			require.NotEqual(t, typedRows(first).Interface(), typedRows(next).Interface(), "the cursor must advance")

			// A builder returning a static or unpaged envelope would silently
			// lose the signal to restart pagination after a cursor expires.
			scope.Query += "&continue=invalid"
			watch, err := h.subsystem.ResourceStream.WatchQuery(ctx, h.subsystem.SnapshotService, policy.Domain, scope.String())
			require.NoError(t, err)
			defer watch.Cancel()
			select {
			case update := <-watch.Updates:
				require.Nil(t, update.ErrorDetails)
				checkTypedPage(t, update.Result, policy.Domain, scope, true)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		})
	}
	require.Positive(t, tested, "expected registered typed-table policies")
}

// Keep every source larger than the requested page. An empty source lets a
// builder return its entire input alongside a perfectly valid page envelope.
func seedTypedTables(t *testing.T, server *ingesttest.APIServer) {
	t.Helper()
	const ns = "team-a"
	server.Create(t, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}})
	for _, name := range []string{"alpha", "beta"} {
		cluster := metav1.ObjectMeta{Name: name}
		local := metav1.ObjectMeta{Name: name, Namespace: ns}
		server.Create(t, &corev1.Node{ObjectMeta: cluster})
		server.Create(t, &storagev1.StorageClass{ObjectMeta: cluster})
		server.Create(t, &corev1.PersistentVolume{ObjectMeta: cluster})
		server.Create(t, &rbacv1.ClusterRole{ObjectMeta: cluster})
		server.Create(t, &rbacv1.RoleBinding{ObjectMeta: local, Subjects: []rbacv1.Subject{{Kind: "User", Name: name}},
			RoleRef: rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: name}})
		server.Create(t, &corev1.Pod{ObjectMeta: local, Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: "app:1.0"}}}})
		server.Create(t, teamDeployment(name))
		server.Create(t, &autoscalingv2.HorizontalPodAutoscaler{ObjectMeta: local})
		server.Create(t, &corev1.PersistentVolumeClaim{ObjectMeta: local})
		server.Create(t, &corev1.ResourceQuota{ObjectMeta: local})
		server.Create(t, &corev1.ConfigMap{ObjectMeta: local})
		server.Create(t, service(name, ns, ""))
		server.Create(t, helmRevision(ns, name, 1, releasecommon.StatusDeployed))
		server.Create(t, tableEvent(name, ns, "Pod", ns))
		warning := tableEvent(name+"-node", ns, "Node", "")
		warning.Type = corev1.EventTypeWarning
		server.Create(t, warning)
	}
}

func typedRows(page *refresh.Snapshot) reflect.Value {
	return reflect.ValueOf(page.Payload).FieldByName("Rows")
}

func checkTypedPage(t *testing.T, page *refresh.Snapshot, table string, scope refresh.Scope, invalid bool) snapshot.ResourceQueryEnvelope {
	t.Helper()
	require.NotNil(t, page)
	require.Equal(t, table, page.Domain)
	require.Equal(t, scope.String(), page.Scope)
	payload := reflect.ValueOf(page.Payload)
	require.Equal(t, reflect.Struct, payload.Kind())
	require.Equal(t, scope.ClusterID, payload.FieldByName("ClusterID").String(), "use the serving cluster's metadata")
	rows := typedRows(page)
	require.Equal(t, reflect.Slice, rows.Kind(), "typed pages require a Rows slice")
	require.Equal(t, 1, rows.Len(), "return exactly the requested page from the populated source")
	require.Equal(t, rows.Len(), page.Stats.ItemCount)
	field, ok := payload.Type().FieldByName("ResourceQueryEnvelope")
	require.True(t, ok && field.Anonymous && field.Type == reflect.TypeFor[snapshot.ResourceQueryEnvelope](), "embed the shared ResourceQueryEnvelope in %T", page.Payload)
	envelope := payload.FieldByIndex(field.Index).Interface().(snapshot.ResourceQueryEnvelope)
	require.Equal(t, snapshot.ResourceQueryProviderTypedResource, envelope.Provider, "use the typed table query resolver")
	require.Equal(t, table, envelope.Table)
	require.NotEmpty(t, envelope.Completeness)
	require.NotEmpty(t, envelope.Capabilities.SortableFields)
	require.Equal(t, invalid, envelope.CursorInvalid, "pass the full query through the shared page resolver")
	require.Greater(t, envelope.Total, 1, "provide enough matching rows to exercise pagination")
	return envelope
}
