package system

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
	releasecommon "helm.sh/helm/v4/pkg/release/common"
	authorizationv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/luxury-yacht/app/backend/internal/config"
	"github.com/luxury-yacht/app/backend/refresh/ingest"
	"github.com/luxury-yacht/app/backend/refresh/snapshot"
)

// A changed grant requests a replacement. The old generation can still
// serve reads until the new one is ready, including from a cooled store.
func TestRetainedTablesRecheckEachKindInEachNamespace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		h := newIngestHarnessReviewing(t, func(a authorizationv1.ResourceAttributes) bool {
			if a.Resource != "configmaps" && a.Resource != "secrets" {
				return true
			}
			if a.Namespace != "team-a" && a.Namespace != "team-b" {
				return false
			}
			if time.Since(start) < config.PermissionCacheTTL {
				return true
			}
			if a.Resource == "configmaps" {
				return a.Namespace == "team-b"
			}
			return a.Namespace == "team-a" || a.Verb != "watch"
		}, "team-a", "team-b")
		filter := ingestPermissionFilter(h.subsystem.RuntimePerms, h.subsystem.PermissionGrants)
		for _, part := range []struct{ namespace, configMap, secret string }{
			{"team-a", "a-denied", "c-visible"},
			{"team-b", "b-visible", "d-denied"},
		} {
			require.Equal(t, ingest.PartitionAllowed, filter(t.Context(), "", "configmaps", part.namespace))
			require.Equal(t, ingest.PartitionAllowed, filter(t.Context(), "", "secrets", part.namespace))
			cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: part.namespace, Name: part.configMap}}
			secret := helmRevisionStoredAs(part.namespace, part.secret, "web", 1, releasecommon.StatusDeployed)
			require.NoError(t, h.store(t, configMapGVR).PartitionView(part.namespace).Replace([]any{cm}, "1"))
			require.NoError(t, h.store(t, secretGVR).PartitionView(part.namespace).Replace([]any{secret}, "1"))
		}
		require.Len(t, h.rowNames(t, "namespace-config", "namespace:all?limit=10"), 4)
		require.Len(t, helmRows(t, h, "namespace:all"), 2)
		time.Sleep(config.PermissionCacheTTL + config.PermissionCacheStaleGracePeriod + time.Second)
		require.True(t, h.subsystem.permissionsChanged(t.Context()))
		checkRetainedTables(t, h)
		h.subsystem.SnapshotService.(*snapshot.Service).SetFeedHub(NewCooledFeedHub())
		checkRetainedTables(t, h)
	})
}

func checkRetainedTables(t *testing.T, h *ingestHarness) {
	t.Helper()
	read := func(scope string) snapshot.NamespaceConfigSnapshot {
		t.Helper()
		snap, err := h.subsystem.SnapshotService.Build(t.Context(), "namespace-config", "c1|namespace:"+scope)
		require.NoError(t, err)
		return snap.Payload.(snapshot.NamespaceConfigSnapshot)
	}
	page := read("all?limit=1")
	require.Len(t, page.Rows, 1)
	require.Equal(t, "b-visible", page.Rows[0].Ref.Name)
	require.Equal(t, 2, page.Total)
	require.Equal(t, 2, page.UnfilteredTotal)
	require.Len(t, page.Issues, 2)
	require.False(t, page.TotalIsExact)
	require.NotEmpty(t, page.Continue)
	next := read("all?limit=1&continue=" + page.Continue)
	require.Len(t, next.Rows, 1)
	require.Equal(t, "c-visible", next.Rows[0].Ref.Name)
	require.Empty(t, next.Continue)

	selected := read("all?kinds=ConfigMap")
	require.Equal(t, []string{"team-b"}, selected.Namespaces)
	require.Equal(t, 1, selected.Total)
	require.Equal(t, 2, selected.UnfilteredTotal)
	require.Len(t, selected.Issues, 1)
	require.Equal(t, "ConfigMap", selected.Issues[0].Kind)
	require.Empty(t, read("all?search=denied").Rows)
	require.Empty(t, read("team-b?kinds=Secret").Rows)
	anchor := read("all?anchor.clusterId=c1&anchor.version=v1&anchor.kind=ConfigMap&anchor.namespace=team-a&anchor.name=a-denied")
	require.NotNil(t, anchor.Anchor)
	require.Equal(t, snapshot.ResourceQueryAnchorNotFound, anchor.Anchor.Reason)

	window := read("team-a")
	require.Len(t, window.Rows, 1)
	require.Equal(t, "c-visible", window.Rows[0].Ref.Name)
	require.Len(t, window.Issues, 1)
	require.Equal(t, map[string]string{"team-a/web": "1 deployed"}, helmRows(t, h, "namespace:all"))
	helm, err := h.subsystem.SnapshotService.Build(t.Context(), "namespace-helm", "c1|namespace:all?limit=1")
	require.NoError(t, err)
	releases := helm.Payload.(snapshot.NamespaceHelmSnapshot)
	require.Equal(t, 1, releases.Total)
	require.Len(t, releases.Issues, 1)
}
