package system

import (
	"context"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/luxury-yacht/app/backend/objectcatalog"
	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/domain"
	"github.com/luxury-yacht/app/backend/refresh/snapshot"
)

// A new table can omit the capability helper entirely. Drive registration,
// watch and finite reads from the authored policy, independent of builder names.
func TestRegisteredTypedTablesUseSharedQuery(t *testing.T) {
	catalog := newDiscoveredCatalog(t, []*metav1.APIResourceList{
		{GroupVersion: "v1", APIResources: []metav1.APIResource{{Name: "pods", Kind: "Pod", Namespaced: true}}},
	})
	h := newReflectorHarness(t, newReflectorAPIServer(t), "", func(cfg *Config) {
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
			checkTypedPage(t, first, policy.Domain, scope, false)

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

func checkTypedPage(t *testing.T, page *refresh.Snapshot, table string, scope refresh.Scope, invalid bool) {
	t.Helper()
	require.NotNil(t, page)
	require.Equal(t, table, page.Domain)
	require.Equal(t, scope.String(), page.Scope)
	payload := reflect.ValueOf(page.Payload)
	require.Equal(t, reflect.Struct, payload.Kind())
	require.Equal(t, scope.ClusterID, payload.FieldByName("ClusterID").String(), "use the serving cluster's metadata")
	require.Equal(t, reflect.Slice, payload.FieldByName("Rows").Kind(), "typed pages require a Rows slice")
	field, ok := payload.Type().FieldByName("ResourceQueryEnvelope")
	require.True(t, ok && field.Anonymous && field.Type == reflect.TypeFor[snapshot.ResourceQueryEnvelope](), "embed the shared ResourceQueryEnvelope in %T", page.Payload)
	envelope := payload.FieldByIndex(field.Index).Interface().(snapshot.ResourceQueryEnvelope)
	require.Equal(t, snapshot.ResourceQueryProviderTypedResource, envelope.Provider, "use the typed table query resolver")
	require.Equal(t, table, envelope.Table)
	require.NotEmpty(t, envelope.Completeness)
	require.NotEmpty(t, envelope.Capabilities.SortableFields)
	require.Equal(t, invalid, envelope.CursorInvalid, "pass the full query through the shared page resolver")
}
