package system

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/luxury-yacht/app/backend/refresh/snapshot"
)

// A scoped LIST must remove deleted objects and recover unchanged rows even
// when just one of the two independently written baselines is readable.
func TestRewarmRecoversIncompleteSpill(t *testing.T) {
	for _, tc := range []struct {
		name, file         string
		remove, tableError bool
	}{
		{"corrupt ingest", "core.v1.pods.bundles", false, false},
		{"missing table", "pods.spill", true, false},
		{"corrupt table", "pods.spill", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := newReflectorAPIServer(t)
			pod := func(name string) *corev1.Pod {
				return &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "team-a"}}
			}
			server.Create(t, pod("kept"))
			server.Create(t, pod("deleted"))
			server.Create(t, replicatedDeployment("web", 3))
			scoped := func(cfg *Config) { cfg.AllowedNamespaces = []string{"team-a"} }
			before := newReflectorHarness(t, server, "", scoped)
			require.ElementsMatch(t, []string{"kept", "deleted"}, before.rowNames(t, "pods", "namespace:all"))
			dir := before.spill(t)
			server.Delete(t, pod("deleted"))
			path := filepath.Join(dir, tc.file)
			require.FileExists(t, path)
			if tc.remove {
				require.NoError(t, os.Remove(path))
			} else {
				require.NoError(t, os.WriteFile(path, []byte("truncated"), 0600))
			}
			after := newUnstartedReflectorHarness(t, server, "", scoped)
			err := after.subsystem.Registry.RestoreMaintainedStores(t.Context(), dir)
			if tc.tableError {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			manager := after.subsystem.IngestManager
			require.NoError(t, manager.RestoreStores(t.Context(), dir))
			require.True(t, manager.RawHasSyncedFor(snapshot.DeploymentGVR), "independent sources can still resume")
			require.False(t, manager.RawHasSyncedFor(snapshot.PodGVR), "an incomplete baseline requires a LIST")
			after.start(t)
			require.Equal(t, []string{"kept"}, after.rowNames(t, "pods", "namespace:all"))
		})
	}
}
