/*
 * backend/refresh/snapshot/service_test.go
 *
 * Exercises snapshot service behavior around build dispatch, caching,
 * permission handling, and the required cluster identity contract.
 */

package snapshot

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/luxury-yacht/app/backend/internal/config"
	"github.com/luxury-yacht/app/backend/internal/errorstatus"
	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/domain"
	"github.com/luxury-yacht/app/backend/refresh/domainpermissions"
	"github.com/luxury-yacht/app/backend/refresh/permissions"
	"github.com/luxury-yacht/app/backend/refresh/telemetry"
)

func testClusterMeta() ClusterMeta {
	return ClusterMeta{ClusterID: "cluster-a", ClusterName: "Cluster A"}
}

// Refresh Now and the automatic finite reader request both table pages and
// cluster-wide summaries. Both must carry the same address as a live result.
func TestClusterTableSnapshotsKeepTheirScopeWithoutPaging(t *testing.T) {
	meta := testClusterMeta()
	reg := domain.New()
	bell := newRecordingBell()
	t.Cleanup(bell.Stop)
	_, err := RegisterClusterAttentionDomain(reg, ClusterAttentionPermissions{}, meta, nil, ClusterAttentionOptions{}, bell)
	require.NoError(t, err)
	_, err = RegisterClusterBestPracticesDomain(reg, nil, meta, nil, AttentionIgnoreRules{}, bell, nil)
	require.NoError(t, err)
	_, err = RegisterClusterEventsDomain(reg, nil, meta, bell)
	require.NoError(t, err)
	require.NoError(t, RegisterClusterConfigDomain(reg, nil, meta, nil, bell))
	require.NoError(t, RegisterClusterStorageDomain(reg, meta, nil, bell))
	require.NoError(t, RegisterClusterRBACDomain(reg, nil, meta, nil, bell))
	nodes := newNodeBuilderForTest(meta, newFakePodAggregateSource(nil).withNodes(meta, "1"))
	require.NoError(t, reg.Register(refresh.DomainConfig{Name: nodeDomainName, BuildSnapshot: nodes.Build}))
	service := NewServiceWithPermissions(reg, nil, meta, nil)
	for _, cfg := range reg.List() {
		t.Run(cfg.Name, func(t *testing.T) {
			for _, tail := range []string{"", "?limit=50"} {
				scope := refresh.JoinClusterScope(meta.ClusterID, tail)
				page, err := service.Build(t.Context(), cfg.Name, scope)
				require.NoError(t, err)
				require.Equal(t, scope, page.Scope)
			}
		})
	}
}

func TestColdOverviewBuildRetainsItsOwnLongerPreparationBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		registry := domain.New()
		require.NoError(t, registry.Register(refresh.DomainConfig{
			Name: "cluster-overview",
			BuildSnapshot: func(ctx context.Context, scope string) (*refresh.Snapshot, error) {
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-time.After(12 * time.Second):
					return &refresh.Snapshot{Domain: "cluster-overview", Scope: scope}, nil
				}
			},
		}))
		service := NewServiceWithPermissions(registry, nil, testClusterMeta(), nil)
		ctx, cancel := context.WithTimeout(t.Context(), config.RefreshSyncTimeout+5*time.Second)
		defer cancel()
		_, err := service.Build(refresh.WithCacheBypass(ctx), "cluster-overview", "cluster-a|")
		require.NoError(t, err)
	})
}

type fakeFeedHub struct {
	mu        sync.RWMutex
	synced    bool
	pending   map[string]bool
	readiness map[string]refresh.ResourceReadiness
}

func (h *fakeFeedHub) Start(context.Context) error { return nil }

func (h *fakeFeedHub) HasSynced(context.Context) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.synced
}

// ResourcesSettled mirrors the factory semantics: a key blocks only while
// explicitly marked pending; unknown keys are settled.
func (h *fakeFeedHub) ResourcesSettled(keys []string) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, key := range keys {
		if h.pending[key] {
			return false
		}
	}
	return true
}

func (h *fakeFeedHub) Shutdown() error { return nil }

func (h *fakeFeedHub) ResourceReadiness(keys []string) map[string]refresh.ResourceReadiness {
	h.mu.RLock()
	defer h.mu.RUnlock()
	result := make(map[string]refresh.ResourceReadiness, len(keys))
	for _, key := range keys {
		result[key] = h.readiness[key]
	}
	return result
}

func (h *fakeFeedHub) setSynced(synced bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.synced = synced
}

func (h *fakeFeedHub) setPending(key string, pending bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.pending == nil {
		h.pending = make(map[string]bool)
	}
	h.pending[key] = pending
}

func (h *fakeFeedHub) setReadiness(key string, readiness refresh.ResourceReadiness) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.readiness == nil {
		h.readiness = make(map[string]refresh.ResourceReadiness)
	}
	h.readiness[key] = readiness
}

func TestServiceBuildCarriesResourceReadinessAndInvalidatesItsCacheIdentity(t *testing.T) {
	const key = "core/pods"
	require.Equal(t, refresh.ResourceReadinessUnknown, resourceReadinessFromContext(context.Background(), key))
	reg := domain.New()
	builds := 0
	require.NoError(t, reg.Register(refresh.DomainConfig{
		Name: "demo-readiness",
		BuildSnapshot: func(ctx context.Context, scope string) (*refresh.Snapshot, error) {
			builds++
			return &refresh.Snapshot{
				Domain:  "demo-readiness",
				Scope:   scope,
				Payload: resourceReadinessFromContext(ctx, key).String(),
			}, nil
		},
	}))
	hub := &fakeFeedHub{synced: true}
	hub.setReadiness(key, refresh.ResourceReadinessDegraded)
	service := NewServiceWithPermissions(reg, nil, testClusterMeta(), nil).
		WithFeedHub(hub).
		WithDomainReadiness(map[string]DomainReadiness{"demo-readiness": {Blocking: []string{key}, Reported: []string{key}}})

	first, err := service.Build(context.Background(), "demo-readiness", "cluster-a|")
	require.NoError(t, err)
	require.Equal(t, "degraded", first.Payload)

	hub.setReadiness(key, refresh.ResourceReadinessReady)
	second, err := service.Build(context.Background(), "demo-readiness", "cluster-a|")
	require.NoError(t, err)
	require.Equal(t, "ready", second.Payload)
	require.Equal(t, 2, builds, "a ready source must not reuse a degraded cached snapshot")
}

// TestServiceSetFeedHubSwapsSyncGate proves the cool path can swap a Service's feed
// hub at runtime: a Build gated by a NOT-yet-synced hub starts blocked, then once
// SetFeedHub installs an always-synced hub (the cooled-cluster contract — its frozen data
// is resident, so the sync gate must report settled immediately), the same Build proceeds.
// The swap and the in-flight Build's hub read run concurrently, so -race proves no data race.
func TestServiceSetFeedHubSwapsSyncGate(t *testing.T) {
	reg := domain.New()
	require.NoError(t, reg.Register(refresh.DomainConfig{
		Name: "demo",
		BuildSnapshot: func(_ context.Context, scope string) (*refresh.Snapshot, error) {
			return &refresh.Snapshot{Domain: "demo", Scope: scope}, nil
		},
	}))

	pending := &fakeFeedHub{} // synced == false: the sync gate stays closed
	service := NewServiceWithPermissions(reg, telemetry.NewRecorder(), testClusterMeta(), nil).WithFeedHub(pending)
	service.syncTimeout = time.Second

	done := make(chan error, 1)
	go func() {
		_, err := service.Build(context.Background(), "demo", "cluster-a|scope-a")
		done <- err
	}()

	// The Build must still be blocked on the unsynced hub's gate.
	select {
	case err := <-done:
		t.Fatalf("Build returned %v before the hub reported synced", err)
	case <-time.After(20 * time.Millisecond):
	}

	// Swap in a cooled hub that always reports synced — concurrently with the in-flight Build.
	service.SetFeedHub(alwaysSyncedHub{})

	select {
	case err := <-done:
		require.NoError(t, err, "Build proceeds once a synced hub is installed")
	case <-time.After(2 * time.Second):
		t.Fatal("Build did not proceed after SetFeedHub installed a synced hub")
	}
}

// alwaysSyncedHub is the cooled-cluster readiness gate: frozen data is resident, so it
// reports settled immediately and its lifecycle methods are no-ops.
type alwaysSyncedHub struct{}

func (alwaysSyncedHub) Start(context.Context) error    { return nil }
func (alwaysSyncedHub) HasSynced(context.Context) bool { return true }
func (alwaysSyncedHub) ResourcesSettled([]string) bool { return true }
func (alwaysSyncedHub) Shutdown() error                { return nil }

// TestServiceBuildRecordsFeedSyncWait proves a Build that blocks in the feed
// sync gate (the initial-LIST gating cost) records the wait it paid as the domain's
// MaxSyncWaitMs telemetry, so the cold-start cost is visible in diagnostics.
func TestServiceBuildRecordsFeedSyncWait(t *testing.T) {
	reg := domain.New()
	require.NoError(t, reg.Register(refresh.DomainConfig{
		Name: "demo",
		BuildSnapshot: func(_ context.Context, scope string) (*refresh.Snapshot, error) {
			return &refresh.Snapshot{Domain: "demo", Scope: scope}, nil
		},
	}))

	recorder := telemetry.NewRecorder()
	hub := &fakeFeedHub{} // synced == false: the sync gate stays closed
	service := NewServiceWithPermissions(reg, recorder, testClusterMeta(), nil).WithFeedHub(hub)
	service.syncTimeout = 2 * time.Second

	done := make(chan error, 1)
	go func() {
		_, err := service.Build(context.Background(), "demo", "cluster-a|scope-a")
		done <- err
	}()

	// Let the Build block in the sync gate, then release it.
	time.Sleep(120 * time.Millisecond)
	hub.setSynced(true)

	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("Build did not complete after the hub reported synced")
	}

	summary := recorder.SnapshotSummary()
	require.Len(t, summary.Snapshots, 1)
	require.GreaterOrEqual(t, summary.Snapshots[0].MaxSyncWaitMs, int64(100),
		"the ~120ms sync-gate wait must be recorded as MaxSyncWaitMs")
}

// TestServiceDoesNotCacheNotReadyNamespaceSnapshots pins the cache rule for the fast
// namespace paint: a snapshot built BEFORE the workload ingest stores are genuinely ready
// (pending readiness) must not be cached — the TTL would pin the pre-sync flags and
// delay the cluster Ready flip by up to cache TTL + poll. Once ready, caching resumes.
func TestServiceDoesNotCacheNotReadyNamespaceSnapshots(t *testing.T) {
	reg := domain.New()
	builds := 0
	ready := false
	require.NoError(t, reg.Register(refresh.DomainConfig{
		Name: "namespaces",
		BuildSnapshot: func(_ context.Context, scope string) (*refresh.Snapshot, error) {
			builds++
			return &refresh.Snapshot{
				Domain:  "namespaces",
				Scope:   scope,
				Payload: NamespaceSnapshot{WorkloadReadiness: map[bool]NamespaceWorkloadReadiness{false: NamespaceWorkloadPending, true: NamespaceWorkloadReady}[ready]},
			}, nil
		},
	}))
	service := NewServiceWithPermissions(reg, nil, testClusterMeta(), nil)

	for i := 0; i < 2; i++ {
		_, err := service.Build(context.Background(), "namespaces", "cluster-a|")
		require.NoError(t, err)
	}
	require.Equal(t, 2, builds, "not-ready namespace snapshots must not be served from cache")

	ready = true
	for i := 0; i < 2; i++ {
		_, err := service.Build(context.Background(), "namespaces", "cluster-a|")
		require.NoError(t, err)
	}
	require.Equal(t, 3, builds, "ready namespace snapshots must be cached again")
}

func TestServiceDoesNotCacheDegradedNamespaceSnapshots(t *testing.T) {
	reg := domain.New()
	builds := 0
	require.NoError(t, reg.Register(refresh.DomainConfig{
		Name: "namespaces",
		BuildSnapshot: func(_ context.Context, scope string) (*refresh.Snapshot, error) {
			builds++
			return &refresh.Snapshot{
				Domain:  "namespaces",
				Scope:   scope,
				Payload: NamespaceSnapshot{WorkloadReadiness: NamespaceWorkloadDegraded},
			}, nil
		},
	}))
	service := NewServiceWithPermissions(reg, nil, testClusterMeta(), nil)

	for i := 0; i < 2; i++ {
		_, err := service.Build(context.Background(), "namespaces", "cluster-a|")
		require.NoError(t, err)
	}
	require.Equal(t, 2, builds, "degraded namespace snapshots must rebuild so late recovery is immediate")
}

func TestServiceBuildEmitsSequenceAndChecksum(t *testing.T) {
	reg := domain.New()
	if err := reg.Register(refresh.DomainConfig{
		Name: "demo",
		BuildSnapshot: func(ctx context.Context, scope string) (*refresh.Snapshot, error) {
			return &refresh.Snapshot{
				Domain: "demo",
				Scope:  scope,
				Payload: map[string]string{
					"hello": "world",
				},
				Stats: refresh.SnapshotStats{TotalItems: 1},
			}, nil
		},
	}); err != nil {
		t.Fatalf("register failed: %v", err)
	}

	rec := telemetry.NewRecorder()
	service := NewServiceWithPermissions(reg, rec, testClusterMeta(), nil)

	snap, err := service.Build(context.Background(), "demo", "cluster-a|scope-a")
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	if snap.Sequence == 0 || snap.GeneratedAt == 0 {
		t.Fatalf("expected sequence and generatedAt to be set, got %#v", snap)
	}
	if snap.Checksum == "" {
		t.Fatalf("expected checksum to be set")
	}
	// Keep the wire checksum stable when changing its implementation.
	require.Equal(t, "b5ccb6bb", snap.Checksum)
	if snap.SourceVersion == "" {
		t.Fatalf("expected sourceVersion to be set")
	}
	require.Equal(t, "0", snap.SourceVersions["object"])

	summary := rec.SnapshotSummary()
	if len(summary.Snapshots) != 1 {
		t.Fatalf("expected one snapshot telemetry entry, got %d", len(summary.Snapshots))
	}
	if summary.Snapshots[0].LastStatus != "success" || summary.Snapshots[0].LastError != "" {
		t.Fatalf("expected successful snapshot telemetry, got %+v", summary.Snapshots[0])
	}
}

func TestServiceSourceVersionIncludesEpoch(t *testing.T) {
	reg := domain.New()
	require.NoError(t, reg.Register(refresh.DomainConfig{
		Name: "demo",
		BuildSnapshot: func(_ context.Context, scope string) (*refresh.Snapshot, error) {
			return &refresh.Snapshot{
				Domain:  "demo",
				Scope:   scope,
				Version: 3,
				Payload: map[string]string{
					"hello": "world",
				},
			}, nil
		},
	}))

	serviceA := NewServiceWithPermissions(reg, nil, testClusterMeta(), nil)
	serviceB := NewServiceWithPermissions(reg, nil, testClusterMeta(), nil)
	serviceA.epoch = "epoch-a"
	serviceB.epoch = "epoch-b"

	first, err := serviceA.Build(context.Background(), "demo", "cluster-a|scope-a")
	require.NoError(t, err)
	second, err := serviceB.Build(context.Background(), "demo", "cluster-a|scope-a")
	require.NoError(t, err)

	require.NotEmpty(t, first.SourceVersion)
	require.NotEmpty(t, second.SourceVersion)
	require.NotEqual(t, first.SourceVersion, second.SourceVersion)
	require.Equal(t, first.SourceVersions, second.SourceVersions)
}

// Versionless snapshot domains such as object-map still need a payload-sensitive
// validator. Otherwise a changed graph keeps the same source version and the
// conditional snapshot request returns 304 with deleted objects still visible.
func TestServiceVersionlessPayloadChangeAdvancesSourceVersion(t *testing.T) {
	reg := domain.New()
	jobCount := 1
	require.NoError(t, reg.Register(refresh.DomainConfig{
		Name: "object-map",
		BuildSnapshot: func(_ context.Context, scope string) (*refresh.Snapshot, error) {
			return &refresh.Snapshot{
				Domain:  "object-map",
				Scope:   scope,
				Version: 0,
				Payload: map[string]int{"jobCount": jobCount},
			}, nil
		},
	}))

	service := NewServiceWithPermissions(reg, nil, testClusterMeta(), nil)
	service.cacheTTL = 0

	first, err := service.Build(context.Background(), "object-map", "cluster-a|namespace:default")
	require.NoError(t, err)
	jobCount = 0
	second, err := service.Build(context.Background(), "object-map", "cluster-a|namespace:default")
	require.NoError(t, err)
	third, err := service.Build(context.Background(), "object-map", "cluster-a|namespace:default")
	require.NoError(t, err)

	require.NotEqual(t, first.Checksum, second.Checksum)
	require.NotEqual(t, first.SourceVersion, second.SourceVersion)
	require.Equal(t, second.Checksum, third.Checksum)
	require.Equal(t, second.SourceVersion, third.SourceVersion)
}

func TestServiceDoesNotCacheMetricSourceDomains(t *testing.T) {
	for _, domainName := range []string{
		"pods",
		"namespace-workloads",
		"namespace-metrics",
		"nodes",
	} {
		t.Run(domainName, func(t *testing.T) {
			reg := domain.New()
			builds := 0
			require.NoError(t, reg.Register(refresh.DomainConfig{
				Name: domainName,
				BuildSnapshot: func(_ context.Context, scope string) (*refresh.Snapshot, error) {
					builds++
					return &refresh.Snapshot{
						Domain: domainName,
						Scope:  scope,
						SourceVersions: map[string]string{
							"metric": time.Unix(0, int64(builds)).Format(time.RFC3339Nano),
						},
						Payload: map[string]int{"builds": builds},
					}, nil
				},
			}))

			service := NewServiceWithPermissions(reg, nil, testClusterMeta(), nil)
			first, err := service.Build(context.Background(), domainName, "cluster-a|namespace:default")
			require.NoError(t, err)
			second, err := service.Build(context.Background(), domainName, "cluster-a|namespace:default")
			require.NoError(t, err)

			require.Equal(t, 2, builds)
			require.NotEqual(t, first.SourceVersions["metric"], second.SourceVersions["metric"])
		})
	}
}

func TestServiceBuildWaitsForFeedSyncBeforeBuilding(t *testing.T) {
	reg := domain.New()
	built := make(chan struct{})
	if err := reg.Register(refresh.DomainConfig{
		Name: "nodes",
		BuildSnapshot: func(ctx context.Context, scope string) (*refresh.Snapshot, error) {
			close(built)
			return &refresh.Snapshot{
				Domain:  "nodes",
				Scope:   scope,
				Payload: map[string][]string{"nodes": {"node-a"}},
			}, nil
		},
	}); err != nil {
		t.Fatalf("register failed: %v", err)
	}

	hub := &fakeFeedHub{}
	service := NewServiceWithPermissions(reg, nil, testClusterMeta(), nil).WithFeedHub(hub)
	done := make(chan error, 1)
	go func() {
		_, err := service.Build(context.Background(), "nodes", "cluster-a|")
		done <- err
	}()

	select {
	case <-built:
		t.Fatal("snapshot built before the feed synced")
	case err := <-done:
		t.Fatalf("Build returned before the feed synced: %v", err)
	case <-time.After(config.RefreshSyncPollInterval * 2):
	}

	hub.setSynced(true)

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Build returned error: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("Build did not complete after the feed synced")
	}
}

func TestServiceBuildFailsWhenFeedSyncTimesOut(t *testing.T) {
	reg := domain.New()
	built := false
	if err := reg.Register(refresh.DomainConfig{
		Name: "nodes",
		BuildSnapshot: func(ctx context.Context, scope string) (*refresh.Snapshot, error) {
			built = true
			return &refresh.Snapshot{Domain: "nodes", Scope: scope}, nil
		},
	}); err != nil {
		t.Fatalf("register failed: %v", err)
	}

	rec := telemetry.NewRecorder()
	hub := &fakeFeedHub{}
	service := NewServiceWithPermissions(reg, rec, testClusterMeta(), nil).WithFeedHub(hub)
	service.syncTimeout = 50 * time.Millisecond

	done := make(chan error, 1)
	go func() {
		_, err := service.Build(context.Background(), "nodes", "cluster-a|")
		done <- err
	}()

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected feed sync timeout error")
		}
		if !errors.Is(err, errFeedSyncTimeout) {
			t.Fatalf("expected feed sync timeout error, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Build hung past the feed sync timeout")
	}

	if built {
		t.Fatal("snapshot builder must not run when the feed never syncs")
	}

	summary := rec.SnapshotSummary()
	if len(summary.Snapshots) != 1 {
		t.Fatalf("expected one telemetry entry for the sync timeout, got %d", len(summary.Snapshots))
	}
	if summary.Snapshots[0].LastStatus != "error" || summary.Snapshots[0].LastError == "" {
		t.Fatalf("expected error telemetry for the sync timeout, got %+v", summary.Snapshots[0])
	}
}

func registerEchoDomain(t *testing.T, reg *domain.Registry, name string) {
	t.Helper()
	if err := reg.Register(refresh.DomainConfig{
		Name: name,
		BuildSnapshot: func(ctx context.Context, scope string) (*refresh.Snapshot, error) {
			return &refresh.Snapshot{Domain: name, Scope: scope, Payload: map[string]string{"domain": name}}, nil
		},
	}); err != nil {
		t.Fatalf("register %s failed: %v", name, err)
	}
}

func TestServiceBuildGatesOnDeclaredDomainResources(t *testing.T) {
	reg := domain.New()
	registerEchoDomain(t, reg, "nodes")
	registerEchoDomain(t, reg, "pods")
	registerEchoDomain(t, reg, "catalog")

	hub := &fakeFeedHub{}
	hub.setPending("core/pods", true)
	// Factory-wide flag stays false the whole test: mapped domains must not
	// consult it.
	service := NewServiceWithPermissions(reg, nil, testClusterMeta(), nil).
		WithFeedHub(hub).
		WithDomainReadiness(map[string]DomainReadiness{
			"nodes":   {Blocking: []string{"core/nodes"}},
			"pods":    {Blocking: []string{"core/pods"}},
			"catalog": {},
		})
	service.syncTimeout = 50 * time.Millisecond

	// A domain whose declared resources are settled builds immediately even
	// while an unrelated reflector is pending and the whole-feed flag is false.
	if _, err := service.Build(context.Background(), "nodes", "cluster-a|"); err != nil {
		t.Fatalf("nodes build should not wait on unrelated reflectors: %v", err)
	}

	// A mapped domain with no reflector dependencies never waits.
	if _, err := service.Build(context.Background(), "catalog", "cluster-a|"); err != nil {
		t.Fatalf("catalog build with no declared resources should not wait: %v", err)
	}

	// A domain whose own resource is pending still times out.
	if _, err := service.Build(context.Background(), "pods", "cluster-a|"); !errors.Is(err, errFeedSyncTimeout) {
		t.Fatalf("expected pods build to fail with feed sync timeout, got %v", err)
	}

	// Once its own resource settles, the domain builds.
	hub.setPending("core/pods", false)
	if _, err := service.Build(context.Background(), "pods", "cluster-a|"); err != nil {
		t.Fatalf("pods build should succeed once its resource settles: %v", err)
	}
}

func TestServiceBuildUnmappedDomainKeepsFactoryWideGate(t *testing.T) {
	reg := domain.New()
	registerEchoDomain(t, reg, "object-yaml")

	hub := &fakeFeedHub{}
	service := NewServiceWithPermissions(reg, nil, testClusterMeta(), nil).
		WithFeedHub(hub).
		WithDomainReadiness(map[string]DomainReadiness{"nodes": {Blocking: []string{"core/nodes"}}})
	service.syncTimeout = 50 * time.Millisecond

	// Domains without a readiness declaration keep today's conservative
	// factory-wide gate.
	if _, err := service.Build(context.Background(), "object-yaml", "cluster-a|"); !errors.Is(err, errFeedSyncTimeout) {
		t.Fatalf("expected unmapped domain to keep the factory-wide gate, got %v", err)
	}

	hub.setSynced(true)
	if _, err := service.Build(context.Background(), "object-yaml", "cluster-a|"); err != nil {
		t.Fatalf("unmapped domain should build once the factory reports synced: %v", err)
	}
}

func TestServiceBuildRequiresClusterIdentity(t *testing.T) {
	reg := domain.New()
	if err := reg.Register(refresh.DomainConfig{
		Name: "demo",
		BuildSnapshot: func(ctx context.Context, scope string) (*refresh.Snapshot, error) {
			return &refresh.Snapshot{Domain: "demo", Scope: scope}, nil
		},
	}); err != nil {
		t.Fatalf("register failed: %v", err)
	}

	service := NewServiceWithPermissions(reg, nil, ClusterMeta{}, nil)
	if _, err := service.Build(context.Background(), "demo", "cluster-a|scope-a"); err == nil {
		t.Fatalf("expected missing cluster identity error")
	}
}

func TestServiceBuildRecordsFailure(t *testing.T) {
	reg := domain.New()
	if err := reg.Register(refresh.DomainConfig{
		Name: "demo-fail",
		BuildSnapshot: func(ctx context.Context, scope string) (*refresh.Snapshot, error) {
			return nil, errors.New("boom")
		},
	}); err != nil {
		t.Fatalf("register failed: %v", err)
	}

	rec := telemetry.NewRecorder()
	service := NewServiceWithPermissions(reg, rec, testClusterMeta(), nil)

	if _, err := service.Build(context.Background(), "demo-fail", "cluster-a|scope-b"); err == nil {
		t.Fatalf("expected build error")
	}

	summary := rec.SnapshotSummary()
	if len(summary.Snapshots) != 1 {
		t.Fatalf("expected failure telemetry entry")
	}
	if summary.Snapshots[0].LastStatus != "error" || summary.Snapshots[0].LastError == "" {
		t.Fatalf("expected error telemetry, got %+v", summary.Snapshots[0])
	}
}

func TestServiceBuildCachesAndBypasses(t *testing.T) {
	reg := domain.New()
	buildCount := 0
	if err := reg.Register(refresh.DomainConfig{
		Name: "demo-cache",
		BuildSnapshot: func(ctx context.Context, scope string) (*refresh.Snapshot, error) {
			buildCount++
			return &refresh.Snapshot{
				Domain:  "demo-cache",
				Scope:   scope,
				Payload: map[string]int{"items": buildCount},
				Stats:   refresh.SnapshotStats{TotalItems: 1},
			}, nil
		},
	}); err != nil {
		t.Fatalf("register failed: %v", err)
	}

	service := NewServiceWithPermissions(reg, nil, testClusterMeta(), nil)

	snap1, err := service.Build(context.Background(), "demo-cache", "cluster-a|scope-a")
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	snap2, err := service.Build(context.Background(), "demo-cache", "cluster-a|scope-a")
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}

	if buildCount != 1 {
		t.Fatalf("expected cached snapshot to reuse build, got %d builds", buildCount)
	}
	if snap1.Sequence != snap2.Sequence {
		t.Fatalf("expected cached snapshot to preserve sequence")
	}

	snap3, err := service.Build(refresh.WithCacheBypass(context.Background()), "demo-cache", "cluster-a|scope-a")
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	if buildCount != 2 {
		t.Fatalf("expected cache bypass to rebuild snapshot, got %d builds", buildCount)
	}
	if snap3.Sequence == snap2.Sequence {
		t.Fatalf("expected cache bypass to issue a new sequence")
	}
}

// The doorbell notifiers invalidate their domain's cache BEFORE broadcasting:
// the doorbell-triggered refetch arrives ~500ms after the change — inside the
// 5s cache TTL — and without invalidation it would be served the PRE-change
// snapshot, permanently (doorbells fire once; polls skip while streaming).
func TestServiceInvalidateDomainCacheForcesRebuild(t *testing.T) {
	reg := domain.New()
	builds := map[string]int{}
	register := func(name string) {
		if err := reg.Register(refresh.DomainConfig{
			Name: name,
			BuildSnapshot: func(ctx context.Context, scope string) (*refresh.Snapshot, error) {
				builds[name]++
				return &refresh.Snapshot{
					Domain:  name,
					Scope:   scope,
					Payload: map[string]int{"build": builds[name]},
					Stats:   refresh.SnapshotStats{TotalItems: 1},
				}, nil
			},
		}); err != nil {
			t.Fatalf("register %s failed: %v", name, err)
		}
	}
	register("demo-doorbell")
	register("demo-other")

	service := NewServiceWithPermissions(reg, nil, testClusterMeta(), nil)

	for _, name := range []string{"demo-doorbell", "demo-other"} {
		if _, err := service.Build(context.Background(), name, "cluster-a|scope-a"); err != nil {
			t.Fatalf("Build %s returned error: %v", name, err)
		}
		if _, err := service.Build(context.Background(), name, "cluster-a|scope-a"); err != nil {
			t.Fatalf("Build %s returned error: %v", name, err)
		}
		if builds[name] != 1 {
			t.Fatalf("%s: expected cached snapshot to reuse build, got %d builds", name, builds[name])
		}
	}

	service.Queries.Invalidate("demo-doorbell")

	if _, err := service.Build(context.Background(), "demo-doorbell", "cluster-a|scope-a"); err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	if builds["demo-doorbell"] != 2 {
		t.Fatalf("expected invalidation to force a rebuild, got %d builds", builds["demo-doorbell"])
	}

	// Another domain's cache entries stay untouched.
	if _, err := service.Build(context.Background(), "demo-other", "cluster-a|scope-a"); err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	if builds["demo-other"] != 1 {
		t.Fatalf("expected other domain to stay cached, got %d builds", builds["demo-other"])
	}
}

func TestServiceBuildDoesNotCacheObjectMaintenance(t *testing.T) {
	reg := domain.New()
	buildCount := 0
	if err := reg.Register(refresh.DomainConfig{
		Name: "object-maintenance",
		BuildSnapshot: func(ctx context.Context, scope string) (*refresh.Snapshot, error) {
			buildCount++
			return &refresh.Snapshot{
				Domain:  "object-maintenance",
				Scope:   scope,
				Payload: map[string]int{"items": buildCount},
				Stats:   refresh.SnapshotStats{TotalItems: 1},
			}, nil
		},
	}); err != nil {
		t.Fatalf("register failed: %v", err)
	}

	service := NewServiceWithPermissions(reg, nil, testClusterMeta(), nil)
	snap1, err := service.Build(context.Background(), "object-maintenance", "cluster-a|node:worker-1")
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	snap2, err := service.Build(context.Background(), "object-maintenance", "cluster-a|node:worker-1")
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}

	if buildCount != 2 {
		t.Fatalf("expected object-maintenance to bypass cache, got %d builds", buildCount)
	}
	if snap1.Sequence == snap2.Sequence {
		t.Fatalf("expected object-maintenance rebuild to issue a new sequence")
	}
}

func TestServiceBuildDoesNotCacheObjectDetails(t *testing.T) {
	reg := domain.New()
	builds := 0
	require.NoError(t, reg.Register(refresh.DomainConfig{
		Name: "object-details",
		BuildSnapshot: func(context.Context, string) (*refresh.Snapshot, error) {
			builds++
			return &refresh.Snapshot{
				Domain:  "object-details",
				Payload: map[string]int{"build": builds},
			}, nil
		},
	}))
	service := NewServiceWithPermissions(reg, nil, testClusterMeta(), nil)

	_, err := service.Build(context.Background(), "object-details", "cluster-a|default:/v1:Pod:pod-a")
	require.NoError(t, err)
	_, err = service.Build(context.Background(), "object-details", "cluster-a|default:/v1:Pod:pod-a")
	require.NoError(t, err)

	require.Equal(t, 2, builds, "object details must defer caching to the event-invalidated provider cache")
}

func TestServiceBuildDoesNotSingleflightObjectMaintenance(t *testing.T) {
	reg := domain.New()
	started := make(chan struct{})
	release := make(chan struct{})
	var mu sync.Mutex
	callCount := 0

	if err := reg.Register(refresh.DomainConfig{
		Name: "object-maintenance",
		BuildSnapshot: func(ctx context.Context, scope string) (*refresh.Snapshot, error) {
			mu.Lock()
			callCount++
			count := callCount
			mu.Unlock()
			if count == 1 {
				close(started)
				<-release
			}
			return &refresh.Snapshot{
				Domain:  "object-maintenance",
				Scope:   scope,
				Version: uint64(count),
				Payload: map[string]int{"items": count},
			}, nil
		},
	}); err != nil {
		t.Fatalf("register failed: %v", err)
	}

	service := NewServiceWithPermissions(reg, nil, testClusterMeta(), nil)
	ctx := context.Background()

	done := make(chan struct{})
	go func() {
		_, _ = service.Build(ctx, "object-maintenance", "cluster-a|node:worker-1")
		close(done)
	}()

	<-started
	snap, err := service.Build(ctx, "object-maintenance", "cluster-a|node:worker-1")
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	close(release)
	<-done

	if snap.Version != 2 {
		t.Fatalf("expected second object-maintenance build to run independently, got version %d", snap.Version)
	}
	mu.Lock()
	defer mu.Unlock()
	if callCount != 2 {
		t.Fatalf("expected object-maintenance to avoid singleflight join, got %d calls", callCount)
	}
}

func TestServiceBuildBypassUsesSeparateSingleflightKey(t *testing.T) {
	reg := domain.New()
	started := make(chan struct{})
	release := make(chan struct{})
	var mu sync.Mutex
	callCount := 0

	if err := reg.Register(refresh.DomainConfig{
		Name: "demo-bypass",
		BuildSnapshot: func(ctx context.Context, scope string) (*refresh.Snapshot, error) {
			mu.Lock()
			callCount++
			count := callCount
			mu.Unlock()
			if count == 1 {
				close(started)
				<-release
			}
			return &refresh.Snapshot{
				Domain:  "demo-bypass",
				Scope:   scope,
				Version: uint64(count),
			}, nil
		},
	}); err != nil {
		t.Fatalf("register failed: %v", err)
	}

	service := NewServiceWithPermissions(reg, nil, testClusterMeta(), nil)
	ctx := context.Background()

	done := make(chan struct{})
	go func() {
		_, _ = service.Build(ctx, "demo-bypass", "cluster-a|scope-a")
		close(done)
	}()

	<-started
	if _, err := service.Build(refresh.WithCacheBypass(ctx), "demo-bypass", "cluster-a|scope-a"); err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	close(release)
	<-done

	mu.Lock()
	defer mu.Unlock()
	if callCount != 2 {
		t.Fatalf("expected bypass build to avoid singleflight join, got %d calls", callCount)
	}
}

func TestServiceBuildSkipsCacheForPartialSnapshots(t *testing.T) {
	cases := []struct {
		name  string
		stats refresh.SnapshotStats
	}{
		{
			name:  "truncated",
			stats: refresh.SnapshotStats{Truncated: true},
		},
		{
			name:  "non-final-batch",
			stats: refresh.SnapshotStats{TotalBatches: 2, IsFinalBatch: false},
		},
	}

	for _, testCase := range cases {
		reg := domain.New()
		buildCount := 0
		if err := reg.Register(refresh.DomainConfig{
			Name: "demo-partial-" + testCase.name,
			BuildSnapshot: func(ctx context.Context, scope string) (*refresh.Snapshot, error) {
				buildCount++
				return &refresh.Snapshot{
					Domain:  "demo-partial-" + testCase.name,
					Scope:   scope,
					Payload: map[string]int{"items": buildCount},
					Stats:   testCase.stats,
				}, nil
			},
		}); err != nil {
			t.Fatalf("register failed: %v", err)
		}

		service := NewServiceWithPermissions(reg, nil, testClusterMeta(), nil)
		if _, err := service.Build(context.Background(), "demo-partial-"+testCase.name, "cluster-a|scope-a"); err != nil {
			t.Fatalf("Build returned error: %v", err)
		}
		if _, err := service.Build(context.Background(), "demo-partial-"+testCase.name, "cluster-a|scope-a"); err != nil {
			t.Fatalf("Build returned error: %v", err)
		}
		if buildCount != 2 {
			t.Fatalf("expected partial snapshot to bypass cache, got %d builds", buildCount)
		}
	}
}

func TestServiceBuildBlocksPermissionDenied(t *testing.T) {
	reg := domain.New()
	called := false
	// Use a real domain name so the default permission map is applied.
	// namespace-config uses ModeAny, so we must deny ALL resources to trigger denial.
	if err := reg.Register(refresh.DomainConfig{
		Name: namespaceConfigDomainName,
		BuildSnapshot: func(ctx context.Context, scope string) (*refresh.Snapshot, error) {
			called = true
			return &refresh.Snapshot{
				Domain: namespaceConfigDomainName,
				Scope:  scope,
				Stats:  refresh.SnapshotStats{TotalItems: 1},
			}, nil
		},
	}); err != nil {
		t.Fatalf("register failed: %v", err)
	}

	// Deny all resources in the namespace-config domain (configmaps + secrets).
	checker := permissions.NewCheckerWithReview("cluster-a", 0, func(ctx context.Context, group, resource, verb, _ string) (bool, error) {
		return false, nil
	})
	service := NewServiceWithPermissions(reg, nil, testClusterMeta(), checker)

	if _, err := service.Build(context.Background(), namespaceConfigDomainName, "cluster-a|scope-a"); err == nil {
		t.Fatalf("expected permission error")
	} else if !errorstatus.IsPermissionDenied(err) {
		t.Fatalf("expected permission denied error, got %v", err)
	}
	if called {
		t.Fatalf("expected snapshot builder to be skipped on permission denial")
	}
}

func TestServiceBuildBlocksNamespacesWithoutListPermission(t *testing.T) {
	reg := domain.New()
	called := false
	if err := reg.Register(refresh.DomainConfig{
		Name: "namespaces",
		BuildSnapshot: func(ctx context.Context, scope string) (*refresh.Snapshot, error) {
			called = true
			return &refresh.Snapshot{
				Domain: "namespaces",
				Scope:  scope,
			}, nil
		},
	}); err != nil {
		t.Fatalf("register failed: %v", err)
	}

	checker := permissions.NewCheckerWithReview("cluster-a", 0, func(ctx context.Context, group, resource, verb, _ string) (bool, error) {
		if group == "" && resource == "namespaces" && verb == "list" {
			return false, nil
		}
		return true, nil
	})
	service := NewServiceWithPermissions(reg, nil, testClusterMeta(), checker)

	if _, err := service.Build(context.Background(), "namespaces", "cluster-a|"); err == nil {
		t.Fatalf("expected permission error")
	} else if !errorstatus.IsPermissionDenied(err) {
		t.Fatalf("expected permission denied error, got %v", err)
	}
	if called {
		t.Fatalf("expected namespaces builder to be skipped on permission denial")
	}
}

func TestServiceBuildAllowsPartialPermissions(t *testing.T) {
	reg := domain.New()
	called := false
	// namespace-config uses ModeAny — if at least one resource is allowed, the domain should load.
	if err := reg.Register(refresh.DomainConfig{
		Name: namespaceConfigDomainName,
		BuildSnapshot: func(ctx context.Context, scope string) (*refresh.Snapshot, error) {
			called = true
			return &refresh.Snapshot{
				Domain: namespaceConfigDomainName,
				Scope:  scope,
				Stats:  refresh.SnapshotStats{TotalItems: 1},
			}, nil
		},
	}); err != nil {
		t.Fatalf("register failed: %v", err)
	}

	// Deny configmaps but allow secrets.
	checker := permissions.NewCheckerWithReview("cluster-a", 0, func(ctx context.Context, group, resource, verb, _ string) (bool, error) {
		if resource == "configmaps" && verb == "list" {
			return false, nil
		}
		return true, nil
	})
	service := NewServiceWithPermissions(reg, nil, testClusterMeta(), checker)

	if _, err := service.Build(context.Background(), namespaceConfigDomainName, "cluster-a|scope-a"); err != nil {
		t.Fatalf("expected partial permissions to allow build, got: %v", err)
	}
	if !called {
		t.Fatalf("expected snapshot builder to run with partial permissions")
	}
}

func TestServiceBuildKeysCacheByRuntimeAllowedResources(t *testing.T) {
	reg := domain.New()
	buildCount := 0
	if err := reg.Register(refresh.DomainConfig{
		Name: namespaceConfigDomainName,
		BuildSnapshot: func(ctx context.Context, scope string) (*refresh.Snapshot, error) {
			buildCount++
			allowed, ok := domainpermissions.AllowedResourcesFromContext(ctx, namespaceConfigDomainName)
			if !ok {
				t.Fatalf("expected runtime allowed resources in snapshot context")
			}
			return &refresh.Snapshot{
				Domain: namespaceConfigDomainName,
				Scope:  scope,
				Payload: map[string]bool{
					"configmaps": allowed.Allows("", "configmaps"),
					"secrets":    allowed.Allows("", "secrets"),
				},
				Stats: refresh.SnapshotStats{TotalItems: 1},
			}, nil
		},
	}); err != nil {
		t.Fatalf("register failed: %v", err)
	}

	checker := permissions.NewCheckerWithReview("cluster-a", 0, func(ctx context.Context, group, resource, verb, _ string) (bool, error) {
		return resource == "configmaps" || resource == "secrets", nil
	})
	service := NewServiceWithPermissions(reg, nil, testClusterMeta(), checker)

	first, err := service.Build(context.Background(), namespaceConfigDomainName, "cluster-a|namespace:default")
	if err != nil {
		t.Fatalf("first build failed: %v", err)
	}
	firstPayload := first.Payload.(map[string]bool)
	if !firstPayload["configmaps"] || !firstPayload["secrets"] {
		t.Fatalf("expected first build to allow both resources, got %#v", firstPayload)
	}

	service.permissionChecker = permissions.NewCheckerWithReview("cluster-a", 0, func(ctx context.Context, group, resource, verb, _ string) (bool, error) {
		return resource == "secrets", nil
	})
	second, err := service.Build(context.Background(), namespaceConfigDomainName, "cluster-a|namespace:default")
	if err != nil {
		t.Fatalf("second build failed: %v", err)
	}
	secondPayload := second.Payload.(map[string]bool)
	if secondPayload["configmaps"] || !secondPayload["secrets"] {
		t.Fatalf("expected second build to reflect revoked configmap access, got %#v", secondPayload)
	}
	if buildCount != 2 {
		t.Fatalf("expected permission-specific cache keys to force a rebuild, got %d builds", buildCount)
	}
}

func TestServiceBuildSkipsEnsureForPermissionDeniedDomain(t *testing.T) {
	reg := domain.New()
	// Register a permission-denied placeholder domain.
	if err := RegisterPermissionDeniedDomain(reg, namespaceConfigDomainName, "core/configmaps,secrets"); err != nil {
		t.Fatalf("register failed: %v", err)
	}

	reviewCalled := false
	checker := permissions.NewCheckerWithReview("cluster-a", 0, func(ctx context.Context, group, resource, verb, _ string) (bool, error) {
		reviewCalled = true
		return false, nil
	})
	service := NewServiceWithPermissions(reg, nil, testClusterMeta(), checker)

	// Build should return PermissionDeniedError from the placeholder's BuildSnapshot,
	// NOT from ensurePermissions (which should be skipped).
	_, err := service.Build(context.Background(), namespaceConfigDomainName, "cluster-a|scope-a")
	if err == nil {
		t.Fatalf("expected permission error from placeholder domain")
	}
	if !errorstatus.IsPermissionDenied(err) {
		t.Fatalf("expected permission denied error, got %v", err)
	}
	// The SSAR review function should NOT have been called because ensurePermissions
	// short-circuits for permission-denied domains.
	if reviewCalled {
		t.Fatalf("expected SSAR review to be skipped for permission-denied placeholder domain")
	}
}

func TestServiceBuildAllowsWhenPermissionsSucceed(t *testing.T) {
	reg := domain.New()
	called := false
	// Use a real domain name so the default permission map is applied.
	if err := reg.Register(refresh.DomainConfig{
		Name: namespaceConfigDomainName,
		BuildSnapshot: func(ctx context.Context, scope string) (*refresh.Snapshot, error) {
			called = true
			return &refresh.Snapshot{
				Domain: namespaceConfigDomainName,
				Scope:  scope,
				Stats:  refresh.SnapshotStats{TotalItems: 1},
			}, nil
		},
	}); err != nil {
		t.Fatalf("register failed: %v", err)
	}

	checker := permissions.NewCheckerWithReview("cluster-a", 0, func(ctx context.Context, group, resource, verb, _ string) (bool, error) {
		return true, nil
	})
	service := NewServiceWithPermissions(reg, nil, testClusterMeta(), checker)

	if _, err := service.Build(context.Background(), namespaceConfigDomainName, "cluster-a|scope-a"); err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	if !called {
		t.Fatalf("expected snapshot builder to run when permissions allow")
	}
}

// The scoped namespaces domain (docs/architecture/namespace-scope.md) serves
// synthesized rows and needs NO cluster permission — the per-request policy
// gate must honor the registration's exemption. This is the live-observed
// failure: the scoped domain was registered and serving, but every fetch got
// a fresh 403 from ensurePermissions, so the sidebar never left the
// permission-denied state.
func TestServiceBuildServesRuntimePolicyExemptDomainForDeniedIdentity(t *testing.T) {
	reg := domain.New()
	called := false
	if err := reg.Register(refresh.DomainConfig{
		Name:          "namespaces",
		RuntimePolicy: refresh.RuntimePolicyExempt,
		BuildSnapshot: func(ctx context.Context, scope string) (*refresh.Snapshot, error) {
			called = true
			return &refresh.Snapshot{Domain: "namespaces", Scope: scope}, nil
		},
	}); err != nil {
		t.Fatalf("register failed: %v", err)
	}

	// The restricted persona: every cluster-wide ask denied.
	checker := permissions.NewCheckerWithReview("cluster-a", 0, func(context.Context, string, string, string, string) (bool, error) {
		return false, nil
	})
	service := NewServiceWithPermissions(reg, nil, testClusterMeta(), checker)

	snap, err := service.Build(context.Background(), "namespaces", "cluster-a|")
	if err != nil {
		t.Fatalf("exempt domain must serve despite a fully denied identity: %v", err)
	}
	if snap == nil || !called {
		t.Fatalf("expected the builder to run (called=%v, snap=%v)", called, snap)
	}
}

func TestServiceRetirementDrainsBuildersAndRejectsLateReads(t *testing.T) {
	reg := domain.New()
	entered, canceled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	require.NoError(t, reg.Register(refresh.DomainConfig{Name: "demo", BuildSnapshot: func(ctx context.Context, scope string) (*refresh.Snapshot, error) {
		close(entered)
		<-ctx.Done()
		close(canceled)
		<-release
		return nil, ctx.Err()
	}}))
	service := NewServiceWithPermissions(reg, nil, testClusterMeta(), nil)
	finished := make(chan struct{})
	go func() { defer close(finished); _, _ = service.Build(context.Background(), "demo", "cluster-a|") }()
	<-entered
	retired := make(chan struct{})
	go func() { service.Retire(); close(retired) }()
	<-canceled
	select {
	case <-retired:
		t.Error("retired before the builder stopped accessing its store")
	default:
	}
	close(release)
	<-retired
	<-finished
	_, err := service.Build(context.Background(), "demo", "cluster-a|")
	require.Error(t, err, "a captured old service must reject a new read after retirement")
}

func TestInvalidationDuringBuildCannotRepopulateOldSnapshot(t *testing.T) {
	reg := domain.New()
	captured := make(chan struct{})
	release := make(chan struct{})
	builds := 0
	require.NoError(t, reg.Register(refresh.DomainConfig{Name: "cluster-attention", BuildSnapshot: func(ctx context.Context, scope string) (*refresh.Snapshot, error) {
		builds++
		payload := builds
		if builds == 1 {
			close(captured)
			<-release
		}
		return &refresh.Snapshot{Domain: "cluster-attention", Scope: scope, Payload: payload}, nil
	}}))
	service := NewServiceWithPermissions(reg, nil, testClusterMeta(), nil)
	service.cacheTTL = time.Minute
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		_, _ = service.Build(context.Background(), "cluster-attention", "cluster-a|")
	}()
	<-captured
	service.Queries.Invalidate("cluster-attention")
	close(release)
	<-finished
	fresh, err := service.Build(context.Background(), "cluster-attention", "cluster-a|")
	require.NoError(t, err)
	require.Equal(t, 2, fresh.Payload, "post-doorbell reconciliation must rebuild, not read the invalidated in-flight result")
}

func TestInvalidationSeparatesNewRequestsFromOldFlights(t *testing.T) {
	reg := domain.New()
	captured, release := make(chan struct{}), make(chan struct{})
	var builds atomic.Int32
	require.NoError(t, reg.Register(refresh.DomainConfig{Name: "cluster-attention", BuildSnapshot: func(ctx context.Context, scope string) (*refresh.Snapshot, error) {
		value := builds.Add(1)
		if value == 1 {
			close(captured)
			<-release
		}
		return &refresh.Snapshot{Domain: "cluster-attention", Scope: scope, Payload: value}, nil
	}}))
	service := NewServiceWithPermissions(reg, nil, testClusterMeta(), nil)
	oldDone := make(chan struct{})
	go func() {
		defer close(oldDone)
		_, _ = service.Build(context.Background(), "cluster-attention", "cluster-a|")
	}()
	<-captured
	service.Queries.Invalidate("cluster-attention")
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	fresh, err := service.Build(ctx, "cluster-attention", "cluster-a|")
	close(release)
	<-oldDone
	require.NoError(t, err, "a post-invalidation request must not wait on the old flight")
	require.Equal(t, int32(2), fresh.Payload)
	cached, err := service.Build(context.Background(), "cluster-attention", "cluster-a|")
	require.NoError(t, err)
	require.Equal(t, int32(2), cached.Payload, "old completion must not replace the new cached snapshot")
}

func TestQueryScopeMustBelongToTheServingGeneration(t *testing.T) {
	reg := domain.New()
	builds := 0
	require.NoError(t, reg.Register(refresh.DomainConfig{Name: "cluster-storage", BuildSnapshot: func(_ context.Context, scope string) (*refresh.Snapshot, error) {
		builds++
		return &refresh.Snapshot{Domain: "cluster-storage", Scope: scope}, nil
	}}))
	service := NewServiceWithPermissions(reg, nil, testClusterMeta(), nil)
	for _, scope := range []string{"cluster-b|?limit=5", "?limit=5", ""} {
		_, err := service.Build(t.Context(), "cluster-storage", scope)
		require.Error(t, err)
	}
	require.Zero(t, builds)
	_, err := service.Build(t.Context(), "cluster-storage", "cluster-a|?limit=5")
	require.NoError(t, err)
	require.Equal(t, 1, builds)
}
