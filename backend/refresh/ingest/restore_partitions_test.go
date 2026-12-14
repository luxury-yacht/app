package ingest

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/luxury-yacht/app/backend/refresh"
)

var (
	restoreConfigMaps = schema.GroupVersionResource{Version: "v1", Resource: "configmaps"}
	restoreSecrets    = schema.GroupVersionResource{Version: "v1", Resource: "secrets"}
)

// allowedWhen is a permission filter answer with no failed check.
func allowedWhen(ok bool) PartitionAccess {
	if ok {
		return PartitionAllowed
	}
	return PartitionDenied
}

// spillScopedConfigMaps spills a scoped manager whose configmaps store relisted
// one ConfigMap in each namespace, each partition at its own resourceVersion.
func spillScopedConfigMaps(t *testing.T, namespaces ...string) string {
	t.Helper()
	before := NewIngestManager(testMeta, unreachableKube(t), nil, nil, namespaces...)
	store := before.StoreFor(restoreConfigMaps)
	require.NotNil(t, store)
	for index, namespace := range namespaces {
		rv := string(rune('1' + index))
		cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "app", Namespace: namespace, ResourceVersion: rv}}
		require.NoError(t, store.PartitionView(namespace).Replace([]interface{}{cm}, rv))
	}
	dir := t.TempDir()
	require.NoError(t, before.SpillStores(dir))
	return dir
}

func storedNamespaces(store *ProjectingStore) []string {
	var namespaces []string
	for _, key := range store.ListKeys() {
		namespace, _, _ := strings.Cut(key, "/")
		namespaces = append(namespaces, namespace)
	}
	sort.Strings(namespaces)
	return namespaces
}

func readinessByNamespace(parts []PartitionReadiness) map[string]refresh.ResourceReadiness {
	states := make(map[string]refresh.ResourceReadiness, len(parts))
	for _, part := range parts {
		states[part.Namespace] = part.State
	}
	return states
}

// A re-warm restores only what will be relisted. Rows of a namespace the
// identity can no longer list, or that left the scope, would never be removed,
// so they are not restored; a namespace the spill never held reads as still
// syncing until it lists, so its absent rows are not an authoritative empty.
func TestRestoreKeepsOnlyPartitionsThatWillRelist(t *testing.T) {
	spill := spillScopedConfigMaps(t, "team-a", "team-b", "team-x")

	after := NewIngestManager(testMeta, unreachableKube(t), nil, nil, "team-a", "team-b", "team-c")
	after.SetPermissionFilter(func(_ context.Context, _, resource, namespace string) PartitionAccess {
		return allowedWhen(resource != "configmaps" || namespace != "team-b")
	})
	seeder := &recordingScopedSeeder{}
	require.True(t, after.AddBundleSink(restoreConfigMaps, seeder))
	require.NoError(t, after.RestoreStores(t.Context(), spill))
	require.Equal(t, scopedSeed{namespaces: []string{"team-a"}, rows: 1}, seeder.seed,
		"only a namespace the spill listed and that will relist is a known baseline")

	store := after.StoreFor(restoreConfigMaps)
	require.Equal(t, []string{"team-a"}, storedNamespaces(store))
	require.Equal(t, map[string]refresh.ResourceReadiness{
		"team-a": refresh.ResourceReadinessReady,
		"team-b": refresh.ResourceReadinessUnavailable,
		"team-c": refresh.ResourceReadinessPending,
	}, readinessByNamespace(after.PartitionReadinessFor(restoreConfigMaps)))
	require.False(t, store.HasSynced(), "team-c has not listed")
	resume := map[string]string{}
	for _, part := range after.entries[restoreConfigMaps].parts {
		resume[part.namespace] = part.resumeRV
	}
	require.Equal(t, map[string]string{"team-a": "1", "team-b": "", "team-c": ""}, resume)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	after.Start(ctx)
	require.Equal(t, refresh.ResourceReadinessUnavailable,
		readinessByNamespace(after.PartitionReadinessFor(restoreConfigMaps))["team-b"], "Start keeps the decision restore made")
}

// A spill written under a namespace scope covers only those namespaces, so a
// cluster-wide reflector must list rather than resume from one namespace's
// version, and reads as still syncing until it has.
func TestRestoreOfScopedSpillIntoClusterWideStoreRelists(t *testing.T) {
	spill := spillScopedConfigMaps(t, "team-a")

	after := NewIngestManager(testMeta, unreachableKube(t), nil, nil)
	seeder := &recordingScopedSeeder{}
	require.True(t, after.AddBundleSink(restoreConfigMaps, seeder))
	require.NoError(t, after.RestoreStores(t.Context(), spill))

	store := after.StoreFor(restoreConfigMaps)
	require.Equal(t, []string{"team-a"}, storedNamespaces(store), "the rows are a valid warm paint")
	require.Equal(t, scopedSeed{namespaces: []string{}, rows: 1}, seeder.seed,
		"no namespace outside the old scope, nor the whole cluster, is a known baseline")
	require.Equal(t, "", after.entries[restoreConfigMaps].parts[0].resumeRV)
	require.Equal(t, []PartitionReadiness{{State: refresh.ResourceReadinessPending}}, after.PartitionReadinessFor(restoreConfigMaps))
	require.False(t, store.HasSynced())
}

// A store spilled again before its restored-but-uncovered partitions listed
// (a scope change and back, before the first LIST lands) must not claim a
// baseline it never had, or the next re-warm resumes a cluster-wide watch
// over one namespace's rows and reads Ready.
func TestRespillOfUncoveredRestoreClaimsNoBaseline(t *testing.T) {
	respill := func(t *testing.T, spill string, namespaces ...string) string {
		t.Helper()
		mgr := NewIngestManager(testMeta, unreachableKube(t), nil, nil, namespaces...)
		require.NoError(t, mgr.RestoreStores(t.Context(), spill))
		dir := t.TempDir()
		require.NoError(t, mgr.SpillStores(dir))
		return dir
	}
	for name, spill := range map[string]string{
		"scoped spill through a cluster-wide store": respill(t, spillScopedConfigMaps(t, "team-a")),
		"cluster-wide spill through a scoped store": respill(t, spillClusterWideConfigMaps(t, "team-a"), "team-a"),
	} {
		t.Run(name, func(t *testing.T) {
			after := NewIngestManager(testMeta, unreachableKube(t), nil, nil)
			require.NoError(t, after.RestoreStores(t.Context(), spill))
			require.Equal(t, "", after.entries[restoreConfigMaps].parts[0].resumeRV)
			require.False(t, after.StoreFor(restoreConfigMaps).HasSynced())
		})
	}
}

// spillClusterWideConfigMaps spills a cluster-wide configmaps store that
// relisted one ConfigMap in each namespace.
func spillClusterWideConfigMaps(t *testing.T, namespaces ...string) string {
	t.Helper()
	before := NewIngestManager(testMeta, unreachableKube(t), nil, nil)
	list := make([]interface{}, 0, len(namespaces))
	for _, namespace := range namespaces {
		list = append(list, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "app", Namespace: namespace, ResourceVersion: "7"}})
	}
	require.NoError(t, before.StoreFor(restoreConfigMaps).PartitionView("").Replace(list, "7"))
	dir := t.TempDir()
	require.NoError(t, before.SpillStores(dir))
	return dir
}

// scopedSeed is what a restore seeded: how many rows, and the scopes it
// called a LIST baseline.
type scopedSeed struct {
	clusterWide bool
	namespaces  []string
	rows        int
}

type recordingScopedSeeder struct {
	seed scopedSeed
}

func (r *recordingScopedSeeder) UpsertBundle(Bundle) {}
func (r *recordingScopedSeeder) DeleteBundle(Bundle) {}
func (r *recordingScopedSeeder) SeedBundlesWithScope(rows []Bundle, clusterWide bool, namespaces []string) {
	r.seed = scopedSeed{clusterWide: clusterWide, namespaces: slices.Clone(namespaces), rows: len(rows)}
}

// recordingRetainer records the partitions a store tells it are fed.
type recordingRetainer struct {
	mu       sync.Mutex
	retained [][]string
}

func (r *recordingRetainer) UpsertBundle(Bundle)       {}
func (r *recordingRetainer) DeleteBundle(Bundle)       {}
func (r *recordingRetainer) HasRestoredBaseline() bool { return true }
func (r *recordingRetainer) RetainPartitions(namespaces []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.retained = append(r.retained, slices.Clone(namespaces))
}

func (r *recordingRetainer) calls() [][]string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.retained)
}

// A failed permission check still lets a part relist, so a transient blip
// never excludes it, but only that LIST proves the identity may still read
// the namespace: nothing cached for it is restored, resumed or kept by sinks.
func TestRestoreKeepsNothingCachedWhereAccessIsUnconfirmed(t *testing.T) {
	spill := spillScopedConfigMaps(t, "team-a", "team-b")

	mgr := NewIngestManager(testMeta, unreachableKube(t), nil, nil, "team-a", "team-b")
	mgr.SetPermissionFilter(func(_ context.Context, _, resource, namespace string) PartitionAccess {
		if resource == "configmaps" && namespace == "team-b" {
			return PartitionUnconfirmed
		}
		return PartitionAllowed
	})
	retainer := &recordingRetainer{}
	require.True(t, mgr.AddBundleSink(restoreConfigMaps, retainer))
	require.NoError(t, mgr.RestoreStores(t.Context(), spill))

	require.Equal(t, []string{"team-a"}, storedNamespaces(mgr.StoreFor(restoreConfigMaps)))
	require.Equal(t, map[string]refresh.ResourceReadiness{
		"team-a": refresh.ResourceReadinessReady,
		"team-b": refresh.ResourceReadinessPending,
	}, readinessByNamespace(mgr.PartitionReadinessFor(restoreConfigMaps)), "team-b still relists")
	require.False(t, mgr.StoreFor(restoreConfigMaps).HasSynced(), "team-b has not listed")
	resume := map[string]string{}
	for _, part := range mgr.entries[restoreConfigMaps].parts {
		resume[part.namespace] = part.resumeRV
	}
	require.Equal(t, map[string]string{"team-a": "1", "team-b": ""}, resume)
	require.Equal(t, [][]string{{"team-a"}}, retainer.calls())
}

// A restored table is readable once its generation publishes, which can come
// before Start, so sinks drop what they restored for other namespaces during
// the restore. A kind with no spill confirmed no namespace, so its sinks keep
// nothing they restored.
func TestRestoreTellsSinksWhatTheyMayKeepBeforeStart(t *testing.T) {
	spill := spillScopedConfigMaps(t, "team-a", "team-b")
	mgr := NewIngestManager(testMeta, unreachableKube(t), nil, nil, "team-a", "team-b")
	mgr.SetPermissionFilter(func(_ context.Context, _, resource, namespace string) PartitionAccess {
		return allowedWhen(resource != "configmaps" || namespace != "team-b")
	})
	spilled := &recordingRetainer{}
	require.True(t, mgr.AddBundleSink(restoreConfigMaps, spilled))
	unspilled := &recordingRetainer{}
	require.True(t, mgr.AddBundleSink(restoreSecrets, unspilled))
	require.NoError(t, os.Remove(filepath.Join(spill, ingestSpillFileName(restoreSecrets))))

	require.NoError(t, mgr.RestoreStores(t.Context(), spill))

	require.Equal(t, [][]string{{"team-a"}}, spilled.calls())
	require.Equal(t, [][]string{nil}, unspilled.calls())
}

func TestRestoreCancellationStopsActiveReviewAndSkipsRemainingPartitions(t *testing.T) {
	spill := spillScopedConfigMaps(t, "a", "b", "c")
	after := NewIngestManager(testMeta, unreachableKube(t), nil, nil, "a", "b", "c")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls := 0
	after.SetPermissionFilter(func(review context.Context, _, resource, _ string) PartitionAccess {
		if resource == "configmaps" {
			calls++
			cancel()
			if review.Err() == nil {
				t.Error("review remained active after build cancellation")
			}
		}
		return PartitionAllowed
	})
	require.ErrorIs(t, after.RestoreStores(ctx, spill), context.Canceled)
	require.Equal(t, 1, calls)
	require.Empty(t, after.StoreFor(restoreConfigMaps).ListKeys())
}
