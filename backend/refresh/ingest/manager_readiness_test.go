package ingest

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

// unreachableKube returns a real typed client whose requests never succeed (the host
// refuses connections), so every reflector the ingest manager starts retries its
// initial LIST forever and no store ever syncs. This is the shape of a cut kind the
// user cannot list (RBAC denial) or a hung WatchList — the condition that must NOT
// wedge the whole subsystem's readiness.
func unreachableKube(t *testing.T) kubernetes.Interface {
	t.Helper()
	kube, err := kubernetes.NewForConfig(&rest.Config{Host: "http://127.0.0.1:1"})
	if err != nil {
		t.Fatalf("kubernetes.NewForConfig: %v", err)
	}
	return kube
}

// TestIngestManagerDegradesUnsyncedStoreAfterDeadline pins the readiness contract that
// keeps a single never-syncing cut kind from blocking the whole subsystem: HasSynced()
// must report settled once the sync deadline passes, even though no store ever synced,
// so the whole-feed readiness gate opens (issue #225).
func TestIngestManagerDegradesUnsyncedStoreAfterDeadline(t *testing.T) {
	mgr := NewIngestManager(testMeta, unreachableKube(t), nil, nil)
	if len(mgr.entries) == 0 {
		t.Fatal("expected the manager to build at least one reflector entry")
	}
	// Start's background goroutines read the mocked clock concurrently with the
	// test's advance, so the clock must be an atomic, not a captured local.
	var current atomic.Int64
	base := time.Unix(1_700_000_000, 0)
	mgr.now = func() time.Time { return base.Add(time.Duration(current.Load())) }
	mgr.syncDeadline = 50 * time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mgr.Start(ctx)

	if mgr.HasSynced() {
		t.Fatal("HasSynced must be false before the deadline (no store has synced)")
	}

	current.Store(int64(time.Second)) // advance past the deadline
	if !mgr.HasSynced() {
		t.Fatal("HasSynced must report settled after the deadline so Start stops blocking")
	}
}

// TestIngestManagerSkipsDeniedKindsAtStart pins permission-gating: a cut kind the
// permission filter denies must be skipped at Start — its reflector is never launched,
// and it is excluded from the readiness gate IMMEDIATELY (settled-as-skipped), not after
// the sync deadline. Without this, a denied kind's reflector 403-retries forever and the
// whole subsystem waits out the deadline before it can come up. The deadline here is set very
// long so the only way the denied kind can be settled is via the skip, not a degrade.
func TestIngestManagerSkipsDeniedKindsAtStart(t *testing.T) {
	mgr := NewIngestManager(testMeta, unreachableKube(t), nil, nil)
	var deniedGVR, allowedGVR schema.GroupVersionResource
	for g := range mgr.entries {
		if deniedGVR.Resource == "" {
			deniedGVR = g
			continue
		}
		allowedGVR = g
		break
	}
	if deniedGVR.Resource == "" || allowedGVR.Resource == "" {
		t.Fatal("need at least two entries to exercise deny-one/allow-one")
	}
	// Deny exactly one kind; allow everything else.
	mgr.SetPermissionFilter(func(_ context.Context, group, resource, _ string) PartitionAccess {
		return allowedWhen(!(group == deniedGVR.Group && resource == deniedGVR.Resource))
	})
	mgr.now = func() time.Time { return time.Unix(1_700_000_000, 0) }
	mgr.syncDeadline = time.Hour // so a settled denied kind can only be a SKIP, never a degrade

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mgr.Start(ctx)

	if !mgr.HasSyncedFor(deniedGVR) {
		t.Fatalf("denied kind %s must be settled (skipped) immediately at start", deniedGVR)
	}
	if mgr.HasSyncedFor(allowedGVR) {
		t.Fatalf("allowed-but-unsynced kind %s must NOT be settled before sync or deadline", allowedGVR)
	}
}

// TestIngestManagerPermissionSkippedFor pins the skip-visibility contract: a consumer
// (the cluster-overview builder) must be able to distinguish a permission-skipped store
// (the identity cannot list+watch the kind, so its data is absent for permission
// reasons) from a merely unsynced or degraded one, so it can mark the source as
// permission-unavailable instead of rendering silent zeros.
func TestIngestManagerPermissionSkippedFor(t *testing.T) {
	mgr := NewIngestManager(testMeta, unreachableKube(t), nil, nil)
	var deniedGVR, allowedGVR schema.GroupVersionResource
	for g := range mgr.entries {
		if deniedGVR.Resource == "" {
			deniedGVR = g
			continue
		}
		allowedGVR = g
		break
	}
	if deniedGVR.Resource == "" || allowedGVR.Resource == "" {
		t.Fatal("need at least two entries to exercise deny-one/allow-one")
	}
	mgr.SetPermissionFilter(func(_ context.Context, group, resource, _ string) PartitionAccess {
		return allowedWhen(!(group == deniedGVR.Group && resource == deniedGVR.Resource))
	})
	mgr.now = func() time.Time { return time.Unix(1_700_000_000, 0) }
	mgr.syncDeadline = time.Hour

	if mgr.PermissionSkippedFor(deniedGVR) {
		t.Fatalf("no kind may report skipped before Start")
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mgr.Start(ctx)

	if !mgr.PermissionSkippedFor(deniedGVR) {
		t.Fatalf("denied kind %s must report permission-skipped after Start", deniedGVR)
	}
	if mgr.PermissionSkippedFor(allowedGVR) {
		t.Fatalf("allowed kind %s must not report permission-skipped", allowedGVR)
	}
	unknown := schema.GroupVersionResource{Group: "nope.example.com", Version: "v1", Resource: "nopes"}
	if mgr.PermissionSkippedFor(unknown) {
		t.Fatal("untracked gvr must not report permission-skipped")
	}
}

// TestIngestManagerHasSyncedForDegradesAfterDeadline pins the same contract on the
// per-GVR readiness path (ingest_hub.go ResourcesSettled -> HasSyncedFor), which each
// cut domain's ResourcesSettled gate uses to decide it can serve.
func TestIngestManagerHasSyncedForDegradesAfterDeadline(t *testing.T) {
	mgr := NewIngestManager(testMeta, unreachableKube(t), nil, nil)
	var gvr schema.GroupVersionResource
	for g := range mgr.entries {
		gvr = g
		break
	}
	if gvr.Resource == "" {
		t.Fatal("expected at least one entry GVR")
	}
	// Same concurrent-clock rule as the whole-manager test above.
	var current atomic.Int64
	base := time.Unix(1_700_000_000, 0)
	mgr.now = func() time.Time { return base.Add(time.Duration(current.Load())) }
	mgr.syncDeadline = 50 * time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mgr.Start(ctx)

	if mgr.HasSyncedFor(gvr) {
		t.Fatalf("HasSyncedFor(%s) must be false before the deadline", gvr)
	}
	if got := mgr.ResourceReadinessFor(gvr); got != refresh.ResourceReadinessPending {
		t.Fatalf("ResourceReadinessFor(%s) before deadline = %s, want pending", gvr, got)
	}
	if mgr.RawHasSyncedFor(gvr) {
		t.Fatalf("RawHasSyncedFor(%s) must be false before the store syncs", gvr)
	}
	current.Store(int64(time.Second))
	if !mgr.HasSyncedFor(gvr) {
		t.Fatalf("HasSyncedFor(%s) must report settled after the deadline", gvr)
	}
	if mgr.RawHasSyncedFor(gvr) {
		t.Fatalf("RawHasSyncedFor(%s) must remain false after deadline degradation", gvr)
	}
	require.Equal(t, []PartitionReadiness{{State: refresh.ResourceReadinessDegraded}}, mgr.PartitionReadinessFor(gvr))
	if got := mgr.ResourceReadinessFor(gvr); got != refresh.ResourceReadinessDegraded {
		t.Fatalf("ResourceReadinessFor(%s) after deadline = %s, want degraded", gvr, got)
	}
}

func TestIngestManagerResourceReadinessClassifiesConcreteStoreStates(t *testing.T) {
	mgr := NewIngestManager(testMeta, unreachableKube(t), nil, nil)
	var gvr schema.GroupVersionResource
	var tracked *entry
	for candidate, candidateEntry := range mgr.entries {
		gvr, tracked = candidate, candidateEntry
		break
	}
	if tracked == nil {
		t.Fatal("expected at least one entry")
	}

	unknown := schema.GroupVersionResource{Group: "unknown.example.com", Version: "v1", Resource: "unknowns"}
	require.Empty(t, mgr.PartitionReadinessFor(unknown))
	if got := mgr.ResourceReadinessFor(unknown); got != refresh.ResourceReadinessUnavailable {
		t.Fatalf("untracked readiness = %s, want unavailable", got)
	}

	for _, part := range tracked.parts {
		part.skipped.Store(true)
	}
	require.Equal(t, []PartitionReadiness{{State: refresh.ResourceReadinessUnavailable}}, mgr.PartitionReadinessFor(gvr))
	if got := mgr.ResourceReadinessFor(gvr); got != refresh.ResourceReadinessUnavailable {
		t.Fatalf("skipped readiness = %s, want unavailable", got)
	}
	for _, part := range tracked.parts {
		part.skipped.Store(false)
	}

	tracked.onDemand.Store(true)
	require.Equal(t, []PartitionReadiness{{State: refresh.ResourceReadinessPending}}, mgr.PartitionReadinessFor(gvr))
	if got := mgr.ResourceReadinessFor(gvr); got != refresh.ResourceReadinessPending {
		t.Fatalf("on-demand readiness = %s, want pending", got)
	}
	if err := tracked.store.Replace(nil, "1"); err != nil {
		t.Fatalf("mark store synced: %v", err)
	}
	require.Equal(t, []PartitionReadiness{{State: refresh.ResourceReadinessReady}}, mgr.PartitionReadinessFor(gvr))
	if got := mgr.ResourceReadinessFor(gvr); got != refresh.ResourceReadinessReady {
		t.Fatalf("synced readiness = %s, want ready", got)
	}
}

// A source the identity can no longer list restores nothing: its spilled rows
// would never be relisted away, and a restored store would report raw sync
// for rows that are not an authoritative set.
func TestRestoredStoreDeniedAtStartReportsUnavailablePartitions(t *testing.T) {
	spill := t.TempDir()
	before := NewIngestManager(testMeta, unreachableKube(t), nil, nil)
	configMaps := schema.GroupVersionResource{Version: "v1", Resource: "configmaps"}
	store := before.StoreFor(configMaps)
	require.NotNil(t, store)
	require.NoError(t, store.Replace([]interface{}{&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "app", Namespace: "default", ResourceVersion: "7"}}}, "7"))
	require.NoError(t, before.SpillStores(spill))

	after := NewIngestManager(testMeta, unreachableKube(t), nil, nil)
	// As the subsystem build does, the filter is installed before the restore.
	after.SetPermissionFilter(func(context.Context, string, string, string) PartitionAccess { return PartitionDenied })
	require.NoError(t, after.RestoreStores(t.Context(), spill))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	after.Start(ctx)

	require.Empty(t, after.StoreFor(configMaps).ListKeys(), "nothing is restored for a denied source")
	require.False(t, after.RawHasSyncedFor(configMaps))
	parts := after.PartitionReadinessFor(configMaps)
	require.NotEmpty(t, parts)
	for _, part := range parts {
		require.Equal(t, refresh.ResourceReadinessUnavailable, part.State)
	}
}
