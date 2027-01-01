package backend

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/luxury-yacht/app/backend/internal/preferenceschema"
	"github.com/luxury-yacht/app/backend/internal/systemmemory"
	"github.com/luxury-yacht/app/backend/kind/objectmapnode"
	"github.com/luxury-yacht/app/backend/kind/observation"
	"github.com/luxury-yacht/app/backend/objectcatalog"
	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/domain"
	"github.com/luxury-yacht/app/backend/refresh/ingest"
	"github.com/luxury-yacht/app/backend/refresh/resourcestream"
	"github.com/luxury-yacht/app/backend/refresh/snapshot"
	"github.com/luxury-yacht/app/backend/refresh/system"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime/schema"
	cgofake "k8s.io/client-go/kubernetes/fake"
)

type coldPreparationSnapshotService struct {
	mu             sync.Mutex
	namespaceReady bool
	calls          []string
}

type blockingColdPreparationSnapshotService struct {
	started  chan struct{}
	canceled chan struct{}
	once     sync.Once
}

func (s *blockingColdPreparationSnapshotService) Build(ctx context.Context, _, _ string) (*refresh.Snapshot, error) {
	s.once.Do(func() { close(s.started) })
	<-ctx.Done()
	close(s.canceled)
	return nil, ctx.Err()
}

type failingColdPreparationSnapshotService struct {
	calls chan struct{}
}

func (s *failingColdPreparationSnapshotService) Build(context.Context, string, string) (*refresh.Snapshot, error) {
	s.calls <- struct{}{}
	return nil, errors.New("sources have not settled")
}

// coldPreparationNamespaceSource models the current subsystem's namespace
// workload stores independently from the aggregate cluster lifecycle. A rebuilt
// subsystem starts unsynced even when the lifecycle still carries Ready from
// the subsystem it replaced.
type coldPreparationNamespaceSource struct {
	mu     sync.Mutex
	synced bool
}

func (s *coldPreparationNamespaceSource) Tracks(gvr schema.GroupVersionResource) bool {
	return gvr == snapshot.PodGVR
}

func (s *coldPreparationNamespaceSource) HasSyncedFor(schema.GroupVersionResource) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.synced
}

func (s *coldPreparationNamespaceSource) RawHasSyncedFor(gvr schema.GroupVersionResource) bool {
	return s.HasSyncedFor(gvr)
}

func (s *coldPreparationNamespaceSource) PermissionSkippedFor(schema.GroupVersionResource) bool {
	return false
}

func (s *coldPreparationNamespaceSource) PartitionReadinessFor(schema.GroupVersionResource) []ingest.PartitionReadiness {
	return nil
}

func (s *coldPreparationNamespaceSource) CatalogRows(schema.GroupVersionResource) []interface{} {
	return nil
}

func (s *coldPreparationNamespaceSource) FactRows(schema.GroupVersionResource) []observation.Value {
	return nil
}

func (s *coldPreparationNamespaceSource) RelationshipRows(schema.GroupVersionResource) []*objectmapnode.Node {
	return nil
}

func (s *coldPreparationNamespaceSource) setSynced(synced bool) {
	s.mu.Lock()
	s.synced = synced
	s.mu.Unlock()
}

func (s *coldPreparationSnapshotService) Build(_ context.Context, domainName, scope string) (*refresh.Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, domainName+"@"+scope)
	switch domainName {
	case "namespaces":
		return &refresh.Snapshot{
			Domain: domainName,
			Scope:  scope,
			Payload: snapshot.NamespaceSnapshot{
				WorkloadReadiness: map[bool]snapshot.NamespaceWorkloadReadiness{false: snapshot.NamespaceWorkloadPending, true: snapshot.NamespaceWorkloadReady}[s.namespaceReady],
			},
		}, nil
	case "cluster-overview":
		return &refresh.Snapshot{
			Domain:  domainName,
			Scope:   scope,
			Payload: snapshot.ClusterOverviewSnapshot{},
		}, nil
	default:
		return nil, nil
	}
}

func (s *coldPreparationSnapshotService) callsSnapshot() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.calls...)
}

func keepGovernorForeground(app *workspaceCoordinatorTestFixture, clusterID string) {
	app.Refresh.governorVisible = clusterID
	app.Refresh.governorMRU = []string{clusterID}
	app.Refresh.governorApplied = map[string]system.ResourceTier{clusterID: system.TierForeground}
}

func governorAppliedTier(app *workspaceCoordinatorTestFixture, clusterID string) system.ResourceTier {
	app.Refresh.governorMu.Lock()
	defer app.Refresh.governorMu.Unlock()
	return app.Refresh.governorApplied[clusterID]
}

type blockingGovernorExecutor struct {
	teardownStarted  chan struct{}
	allowTeardown    chan struct{}
	teardownFinished chan struct{}
	ensureStarted    chan struct{}
}

func newBlockingGovernorExecutor() *blockingGovernorExecutor {
	return &blockingGovernorExecutor{
		teardownStarted:  make(chan struct{}),
		allowTeardown:    make(chan struct{}),
		teardownFinished: make(chan struct{}),
		ensureStarted:    make(chan struct{}),
	}
}

func (e *blockingGovernorExecutor) ensureRunning(string) bool {
	close(e.ensureStarted)
	return true
}

func (e *blockingGovernorExecutor) teardown(string) bool {
	close(e.teardownStarted)
	<-e.allowTeardown
	close(e.teardownFinished)
	return true
}

// recordingGovernorExecutor captures the transitions reconcile dispatches so the
// pure decision-to-action wiring can be asserted without real subsystems.
type recordingGovernorExecutor struct {
	ensured   map[string]bool
	tornDown  []string
	ensureSeq []string
}

func newRecordingGovernorExecutor() *recordingGovernorExecutor {
	return &recordingGovernorExecutor{ensured: map[string]bool{}}
}

func (r *recordingGovernorExecutor) ensureRunning(clusterID string) bool {
	r.ensured[clusterID] = true
	r.ensureSeq = append(r.ensureSeq, clusterID)
	return true
}

func (r *recordingGovernorExecutor) teardown(clusterID string) bool {
	r.tornDown = append(r.tornDown, clusterID)
	return true
}

// governorTestApp returns an app whose open-cluster set is exactly the supplied
// live cluster runtimes, with the governor initialised and a known visible cluster.
func governorTestApp(t *testing.T, selections []kubeconfigSelection, keepLive int) (*workspaceCoordinatorTestFixture, []string) {
	t.Helper()
	app := newWorkspaceCoordinatorTestFixture(t)
	app.Refresh.initGovernor()
	app.Refresh.governorPolicy = system.GovernorPolicy{KeepLive: keepLive}

	// Register discovery metadata first so clusterMetaForSelection derives the same
	// stable IDs as the runtime entries consumed by RefreshCoordinator.
	available := make([]KubeconfigInfo, 0, len(selections))
	selStrings := make([]string, 0, len(selections))
	for _, sel := range selections {
		// Name must be non-empty so clusterMetaForSelection yields a stable,
		// distinguishable ID ("name:context") for registered selections.
		available = append(available, KubeconfigInfo{Name: sel.Context, Path: sel.Path, Context: sel.Context})
		selStrings = append(selStrings, sel.String())
	}
	app.ClusterRuntime.availableKubeconfigs = available

	clusterIDs := make([]string, 0, len(selections))
	for _, sel := range selections {
		meta := clusterMetaForSelection(sel)
		clusterIDs = append(clusterIDs, meta.ID)
		app.ClusterRuntime.sessions.seedClient(meta.ID, &clusterClients{
			meta:              meta,
			kubeconfigPath:    sel.Path,
			kubeconfigContext: sel.Context,
		})
	}
	app.Workspace.selectedKubeconfigs = selStrings
	return app, clusterIDs
}

func TestReconcileGovernorColdStartTiers(t *testing.T) {
	selections := []kubeconfigSelection{
		{Path: "/p/a", Context: "a"},
		{Path: "/p/b", Context: "b"},
		{Path: "/p/c", Context: "c"},
	}
	app, ids := governorTestApp(t, selections, 2)
	a, b, c := ids[0], ids[1], ids[2]

	// Visible = a, MRU = [a,b,c]. Nothing applied yet (cold start).
	app.Refresh.governorVisible = a
	app.Refresh.governorMRU = []string{a, b, c}

	exec := newRecordingGovernorExecutor()
	app.Refresh.reconcileGovernorWith(exec)

	// Foreground and Background stay running; Cold is torn down.
	require.True(t, exec.ensured[a])
	require.True(t, exec.ensured[b])
	require.NotContains(t, exec.ensureSeq, c, "cold cluster not started")
	require.Equal(t, []string{c}, exec.tornDown, "cold cluster torn down")

	// Applied tiers recorded for idempotency.
	require.Equal(t, system.TierForeground, app.Refresh.governorApplied[a])
	require.Equal(t, system.TierBackground, app.Refresh.governorApplied[b])
	require.Equal(t, system.TierCold, app.Refresh.governorApplied[c])
}

func TestGovernorDoesNotCoolBeforeColdServingSnapshotsAreReady(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	setRefreshRuntimeContextForTest(app.Refresh, ctx)
	app.Refresh.spillRoot = t.TempDir()
	app.ClusterRuntime.clusterLifecycle = newSessionLifecycle(app.ClusterRuntime.sessions, nil)
	app.ClusterRuntime.clusterLifecycle.SetState("cluster-a", ClusterStateLoading)

	service := &coldPreparationSnapshotService{namespaceReady: false}
	subsystem := &system.Subsystem{
		Registry:        domain.New(),
		SnapshotService: service,
	}
	app.Refresh.setRefreshSubsystem("cluster-a", subsystem)

	app.Refresh.realGovernorExecutor().teardown("cluster-a")

	require.False(t, subsystem.Cooled.Load(),
		"a cluster without a settled retained baseline must remain live")
	require.Empty(t, service.callsSnapshot())
}

func TestColdPreparationDoesNotPollSnapshotsWhileNamespaceLifecycleIsLoading(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	setRefreshRuntimeContextForTest(app.Refresh, ctx)
	app.Refresh.spillRoot = t.TempDir()
	keepGovernorForeground(app, "cluster-a")
	app.ClusterRuntime.clusterLifecycle = newSessionLifecycle(app.ClusterRuntime.sessions, nil)
	app.ClusterRuntime.clusterLifecycle.SetState("cluster-a", ClusterStateLoading)

	service := &coldPreparationSnapshotService{namespaceReady: false}
	subsystem := &system.Subsystem{
		Registry:        domain.New(),
		SnapshotService: service,
	}
	app.Refresh.setRefreshSubsystem("cluster-a", subsystem)

	app.Refresh.realGovernorExecutor().teardown("cluster-a")
	time.Sleep(2 * coldPreparationRetryInterval)

	require.Empty(t, service.callsSnapshot(),
		"the existing server lifecycle owns namespace readiness; Cold preparation must not poll namespace snapshots")
	require.False(t, subsystem.ColdServingReady())
}

func TestReconcileGovernorDoesNotRecordDeferredColdTransitionAsApplied(t *testing.T) {
	selections := []kubeconfigSelection{{Path: "/p/a", Context: "a"}}
	app, ids := governorTestApp(t, selections, 0)
	clusterID := ids[0]
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	setRefreshRuntimeContextForTest(app.Refresh, ctx)
	app.Refresh.spillRoot = t.TempDir()
	app.Refresh.governorMRU = []string{clusterID}
	app.Refresh.governorApplied[clusterID] = system.TierBackground
	app.ClusterRuntime.clusterLifecycle = newSessionLifecycle(app.ClusterRuntime.sessions, nil)
	app.ClusterRuntime.clusterLifecycle.SetState(clusterID, ClusterStateLoading)

	service := &coldPreparationSnapshotService{namespaceReady: false}
	subsystem := &system.Subsystem{
		Registry:        domain.New(),
		SnapshotService: service,
	}
	app.Refresh.setRefreshSubsystem(clusterID, subsystem)

	app.Refresh.reconcileGovernorWith(app.Refresh.realGovernorExecutor())

	require.Equal(t, system.TierBackground, app.Refresh.governorApplied[clusterID],
		"the applied tier must describe the still-live subsystem while cold preparation is pending")
	require.False(t, subsystem.Cooled.Load())
}

func TestColdPreparationUsesAggregateLifecycleBeforeCooling(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	setRefreshRuntimeContextForTest(app.Refresh, ctx)
	app.Refresh.spillRoot = t.TempDir()
	keepGovernorForeground(app, "cluster-a")
	app.ClusterRuntime.clusterLifecycle = newSessionLifecycle(app.ClusterRuntime.sessions, nil)
	app.ClusterRuntime.clusterLifecycle.SetState("cluster-a", ClusterStateLoading)

	service := &coldPreparationSnapshotService{namespaceReady: true}
	subsystem := &system.Subsystem{
		Registry:        domain.New(),
		SnapshotService: service,
	}
	app.Refresh.setRefreshSubsystem("cluster-a", subsystem)
	aggregate := newAggregateSnapshotService(map[string]*system.Subsystem{"cluster-a": subsystem})
	aggregate.onNamespaceSnapshot = func(clusterID string, _ *system.Subsystem, readiness snapshot.NamespaceWorkloadReadiness) {
		if readiness != snapshot.NamespaceWorkloadReady {
			return
		}
		state := app.ClusterRuntime.clusterLifecycle.GetState(clusterID)
		if state == ClusterStateLoading || state == ClusterStateLoadingSlow {
			app.ClusterRuntime.clusterLifecycle.SetState(clusterID, ClusterStateReady)
		}
	}
	app.Refresh.refreshAggregates.Store(&refreshAggregateHandlers{snapshot: aggregate})

	app.Refresh.realGovernorExecutor().teardown("cluster-a")
	runNamespacesReadinessSelfBuild(app.ClusterRuntime.clusterLifecycle, aggregate, "cluster-a")

	require.Eventually(t, func() bool {
		return app.ClusterRuntime.clusterLifecycle.GetState("cluster-a") == ClusterStateReady
	}, time.Second, 10*time.Millisecond,
		"cold preparation must cross the same server lifecycle gate as a normal namespace snapshot")
	require.Eventually(t, subsystem.ColdServingReady, time.Second, 10*time.Millisecond)
}

func TestColdPreparationBuildsExactRetainedScopesBeforeCooling(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	setRefreshRuntimeContextForTest(app.Refresh, ctx)
	app.Refresh.spillRoot = t.TempDir()
	keepGovernorForeground(app, "cluster-a")
	app.ClusterRuntime.clusterLifecycle = newSessionLifecycle(app.ClusterRuntime.sessions, nil)
	app.ClusterRuntime.clusterLifecycle.SetState("cluster-a", ClusterStateReady)

	service := &coldPreparationSnapshotService{namespaceReady: true}
	subsystem := &system.Subsystem{
		Registry:        domain.New(),
		SnapshotService: service,
	}
	app.Refresh.setRefreshSubsystem("cluster-a", subsystem)

	require.False(t, app.Refresh.realGovernorExecutor().teardown("cluster-a"),
		"the first transition starts preparation instead of stopping producers")
	require.Eventually(t, subsystem.ColdServingReady, time.Second, 10*time.Millisecond)
	require.Equal(t, []string{
		"cluster-overview@cluster-a|",
	}, service.callsSnapshot())
}

func TestColdPreparationRequiresCurrentSubsystemWorkloadReadiness(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	setRefreshRuntimeContextForTest(app.Refresh, ctx)
	app.Refresh.spillRoot = t.TempDir()
	keepGovernorForeground(app, "cluster-a")
	app.ClusterRuntime.clusterLifecycle = newSessionLifecycle(app.ClusterRuntime.sessions, nil)
	// Ready may have been set by the subsystem this one replaced.
	app.ClusterRuntime.clusterLifecycle.SetState("cluster-a", ClusterStateReady)

	service := &coldPreparationSnapshotService{namespaceReady: true}
	source := &coldPreparationNamespaceSource{}
	subsystem := &system.Subsystem{
		Registry:          domain.New(),
		SnapshotService:   service,
		NamespaceNotifier: snapshot.NewNamespaceChangeNotifier(source, snapshot.NewNamespaceWorkloadTracker(source), nil, nil),
	}
	app.Refresh.setRefreshSubsystem("cluster-a", subsystem)

	app.Refresh.realGovernorExecutor().teardown("cluster-a")
	time.Sleep(2 * coldPreparationRetryInterval)

	require.Empty(t, service.callsSnapshot(),
		"an old aggregate Ready state must not authorize cooling the current unsynced subsystem")
	require.False(t, subsystem.ColdServingReady())

	source.setSynced(true)
	require.Eventually(t, subsystem.ColdServingReady, time.Second, 10*time.Millisecond,
		"preparation must continue after the current subsystem really syncs")
	require.Equal(t, []string{"cluster-overview@cluster-a|"}, service.callsSnapshot())
}

func TestColdPreparationContinuesWhenNamespaceSourcesBecomeReady(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	setRefreshRuntimeContextForTest(app.Refresh, ctx)
	app.Refresh.spillRoot = t.TempDir()
	keepGovernorForeground(app, "cluster-a")
	app.ClusterRuntime.clusterLifecycle = newSessionLifecycle(app.ClusterRuntime.sessions, nil)
	app.ClusterRuntime.clusterLifecycle.SetState("cluster-a", ClusterStateLoading)

	service := &coldPreparationSnapshotService{namespaceReady: false}
	subsystem := &system.Subsystem{
		Registry:        domain.New(),
		SnapshotService: service,
	}
	app.Refresh.setRefreshSubsystem("cluster-a", subsystem)

	app.Refresh.realGovernorExecutor().teardown("cluster-a")
	time.Sleep(2 * coldPreparationRetryInterval)
	require.NotContains(t, service.callsSnapshot(), "cluster-overview@cluster-a|",
		"overview must not be retained while namespace workload sources are unsettled")
	require.False(t, subsystem.ColdServingReady())

	app.ClusterRuntime.clusterLifecycle.SetState("cluster-a", ClusterStateReady)
	require.Eventually(t, subsystem.ColdServingReady, time.Second, 10*time.Millisecond,
		"the same server-owned preparation must continue once sources settle")
	require.Contains(t, service.callsSnapshot(), "cluster-overview@cluster-a|")
}

func TestReplacingSubsystemCancelsInFlightColdPreparationBuild(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	setRefreshRuntimeContextForTest(app.Refresh, ctx)
	app.ClusterRuntime.clusterLifecycle = newSessionLifecycle(app.ClusterRuntime.sessions, nil)
	app.ClusterRuntime.clusterLifecycle.SetState("cluster-a", ClusterStateReady)

	service := &blockingColdPreparationSnapshotService{
		started:  make(chan struct{}),
		canceled: make(chan struct{}),
	}
	previous := &system.Subsystem{SnapshotService: service}
	app.Refresh.setRefreshSubsystem("cluster-a", previous)
	app.Refresh.realGovernorExecutor().teardown("cluster-a")

	select {
	case <-service.started:
	case <-time.After(time.Second):
		t.Fatal("cold preparation build did not start")
	}
	app.Refresh.swapRefreshSubsystem("cluster-a", &system.Subsystem{})

	select {
	case <-service.canceled:
	case <-time.After(time.Second):
		t.Fatal("replacing the subsystem did not cancel its in-flight cold preparation build")
	}
}

func TestColdPreparationRetryStopsWhenSubsystemIsNoLongerCurrent(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	setRefreshRuntimeContextForTest(app.Refresh, ctx)
	app.ClusterRuntime.clusterLifecycle = newSessionLifecycle(app.ClusterRuntime.sessions, nil)
	app.ClusterRuntime.clusterLifecycle.SetState("cluster-a", ClusterStateReady)

	service := &failingColdPreparationSnapshotService{calls: make(chan struct{}, 4)}
	previous := &system.Subsystem{SnapshotService: service}
	app.Refresh.setRefreshSubsystem("cluster-a", previous)
	app.Refresh.realGovernorExecutor().teardown("cluster-a")

	select {
	case <-service.calls:
	case <-time.After(time.Second):
		t.Fatal("cold preparation build did not start")
	}
	// Direct replacement deliberately bypasses swap cancellation so this test
	// independently pins the retry loop's current-generation check.
	app.Refresh.setRefreshSubsystem("cluster-a", &system.Subsystem{})

	select {
	case <-service.calls:
		t.Fatal("obsolete subsystem issued another cold preparation build")
	case <-time.After(2 * coldPreparationRetryInterval):
	}
}

func TestReconcileGovernorAppliesColdAfterRetainedBaselineIsReady(t *testing.T) {
	selections := []kubeconfigSelection{{Path: "/p/a", Context: "a"}}
	app, ids := governorTestApp(t, selections, 0)
	clusterID := ids[0]
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	setRefreshRuntimeContextForTest(app.Refresh, ctx)
	app.Refresh.spillRoot = t.TempDir()
	app.Refresh.governorMRU = []string{clusterID}
	app.Refresh.governorApplied[clusterID] = system.TierBackground
	app.ClusterRuntime.clusterLifecycle = newSessionLifecycle(app.ClusterRuntime.sessions, nil)
	app.ClusterRuntime.clusterLifecycle.SetState(clusterID, ClusterStateReady)

	service := &coldPreparationSnapshotService{namespaceReady: true}
	subsystem := &system.Subsystem{
		Registry:        domain.New(),
		SnapshotService: service,
	}
	app.Refresh.setRefreshSubsystem(clusterID, subsystem)

	app.Refresh.reconcileGovernorWith(app.Refresh.realGovernorExecutor())
	require.Equal(t, system.TierBackground, governorAppliedTier(app, clusterID))

	require.Eventually(t, func() bool {
		return governorAppliedTier(app, clusterID) == system.TierCold
	}, time.Second, 10*time.Millisecond,
		"the retained-baseline completion must retry and finish the deferred transition")
	require.True(t, subsystem.Cooled.Load())
}

func TestReconcileGovernorIdempotentNoOp(t *testing.T) {
	selections := []kubeconfigSelection{
		{Path: "/p/a", Context: "a"},
		{Path: "/p/b", Context: "b"},
	}
	app, ids := governorTestApp(t, selections, 2)
	a, b := ids[0], ids[1]

	app.Refresh.governorVisible = a
	app.Refresh.governorMRU = []string{a, b}
	// Already at the tiers the policy would assign.
	app.Refresh.governorApplied = map[string]system.ResourceTier{
		a: system.TierForeground,
		b: system.TierBackground,
	}

	exec := newRecordingGovernorExecutor()
	app.Refresh.reconcileGovernorWith(exec)

	require.Empty(t, exec.ensureSeq, "no rebuilds when already at desired tier")
	require.Empty(t, exec.tornDown, "no teardowns when already at desired tier")
}

func TestReconcileGovernorDoesNotPromoteClusterUntilItsInFlightCoolingFinishes(t *testing.T) {
	selections := []kubeconfigSelection{{Path: "/p/a", Context: "a"}}
	app, ids := governorTestApp(t, selections, 0)
	clusterID := ids[0]

	// The cluster is open but not visible, so the first reconciliation cools it.
	app.Refresh.governorMRU = []string{clusterID}
	app.Refresh.governorApplied = map[string]system.ResourceTier{clusterID: system.TierBackground}

	exec := newBlockingGovernorExecutor()
	firstDone := make(chan struct{})
	go func() {
		app.Refresh.reconcileGovernorWith(exec)
		close(firstDone)
	}()
	<-exec.teardownStarted

	// The user returns to the cluster while cooling is still between stopping the
	// feeds and publishing the cooled state.
	app.Refresh.governorMu.Lock()
	app.Refresh.governorVisible = clusterID
	app.Refresh.governorMRU = moveToFront(app.Refresh.governorMRU, clusterID)
	app.Refresh.governorMu.Unlock()

	secondDone := make(chan struct{})
	go func() {
		app.Refresh.reconcileGovernorWith(exec)
		close(secondDone)
	}()

	select {
	case <-exec.ensureStarted:
		t.Fatal("foreground promotion ran before the in-flight cooling action finished")
	case <-time.After(100 * time.Millisecond):
	}

	close(exec.allowTeardown)
	<-firstDone
	<-secondDone

	select {
	case <-exec.ensureStarted:
	case <-time.After(time.Second):
		t.Fatal("foreground promotion did not run after cooling finished")
	}
}

func TestReconcileGovernorPromotionKeepsBothWarmClustersRunning(t *testing.T) {
	selections := []kubeconfigSelection{
		{Path: "/p/a", Context: "a"},
		{Path: "/p/b", Context: "b"},
	}
	app, ids := governorTestApp(t, selections, 2)
	a, b := ids[0], ids[1]

	// Switch visible from a to b. b was Background, a was Foreground.
	app.Refresh.governorVisible = b
	app.Refresh.governorMRU = []string{b, a}
	app.Refresh.governorApplied = map[string]system.ResourceTier{
		a: system.TierForeground,
		b: system.TierBackground,
	}

	exec := newRecordingGovernorExecutor()
	app.Refresh.reconcileGovernorWith(exec)

	// Promotion/demotion changes tiers without tying metrics demand to visibility.
	require.True(t, exec.ensured[b], "new visible cluster stays running")
	require.True(t, exec.ensured[a], "old visible cluster stays warm")
	require.Empty(t, exec.tornDown, "both fit the count")
}

func TestGovernorTierTransitionDoesNotOverrideLeaseDrivenMetricsDemand(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	poller := &recordingMetricsPoller{}
	app.Refresh.setRefreshSubsystem("cluster-a", metricsSubsystem(poller))

	app.Refresh.realGovernorExecutor().ensureRunning("cluster-a")

	require.Empty(t, poller.active, "governor visibility must not create metrics demand")
}

// memoryThresholdFixture keeps every open cluster's data in memory while it is live
// and feeds the governor one memory sample per interval. Clusters are listed most
// recently viewed first; the first is in view and may use 1,000 MiB with the others.
type memoryThresholdFixture struct {
	*workspaceCoordinatorTestFixture
	ids []string
	mib map[string]uint64
}

func newMemoryThresholdFixture(t *testing.T, keepLive int, mib ...uint64) *memoryThresholdFixture {
	t.Helper()
	selections := make([]kubeconfigSelection, 0, len(mib))
	for i := range mib {
		name := fmt.Sprintf("cluster-%d", i)
		selections = append(selections, kubeconfigSelection{Path: "/p/" + name, Context: name})
	}
	app, ids := governorTestApp(t, selections, keepLive)
	app.Refresh.spillRoot = t.TempDir()
	app.Refresh.governorBudget = 1000 << 20
	f := &memoryThresholdFixture{workspaceCoordinatorTestFixture: app, ids: ids, mib: map[string]uint64{}}
	for i, id := range ids {
		f.mib[id] = mib[i]
		f.load(id)
	}
	for _, id := range slices.Backward(ids) {
		f.Refresh.SetWindowVisibleCluster("app-a", id)
	}
	f.loadReturning()
	return f
}

func (f *memoryThresholdFixture) load(id string) {
	f.finishLoading(f.startLoading(id))
}

func (f *memoryThresholdFixture) startLoading(id string) *system.Subsystem {
	subsystem := &system.Subsystem{Registry: domain.New(), SnapshotService: &coldPreparationSnapshotService{}}
	f.Refresh.setRefreshSubsystem(id, subsystem)
	return subsystem
}

// finishLoading makes the cluster one that can be paused.
func (f *memoryThresholdFixture) finishLoading(subsystem *system.Subsystem) {
	subsystem.BeginColdPreparation(context.Background(), time.Now())
	subsystem.MarkColdServingReady()
}

// loadReturning stands in for the reconnect loop and returns how many clusters it loaded.
func (f *memoryThresholdFixture) loadReturning() int {
	loaded := 0
	for _, id := range f.ids {
		if f.Refresh.governorAwaitsRewarm(id) {
			f.load(id)
			loaded++
		}
	}
	return loaded
}

// applyChangedLimits stands in for one turn of the memory loop.
func (f *memoryThresholdFixture) applyChangedLimits() {
	select {
	case <-f.Refresh.governorRecheck:
		f.Refresh.reconcileGovernor()
		f.loadReturning()
	default:
	}
}

func (f *memoryThresholdFixture) inUse() uint64 {
	total := uint64(0)
	for id, mib := range f.mib {
		if f.Refresh.clusterIsLive(id) {
			total += mib
		}
	}
	return total << 20
}

// settle samples memory for half an hour and returns how many reloads that took.
func (f *memoryThresholdFixture) settle() int {
	reloads := 0
	for range 30 * 6 {
		f.Refresh.handleGovernorPressureSample(f.inUse())
		reloads += f.loadReturning()
	}
	return reloads
}

// live lists the positions of the live clusters.
func (f *memoryThresholdFixture) live() []int {
	live := []int{}
	for i, id := range f.ids {
		if f.Refresh.clusterIsLive(id) {
			live = append(live, i)
		}
	}
	return live
}

func (f *memoryThresholdFixture) close(position int) {
	id := f.ids[position]
	f.ClusterRuntime.sessions.seedClient(id, nil)
	f.Refresh.takeRefreshSubsystem(id)
	delete(f.mib, id)
	f.Refresh.reconcileGovernor()
	f.loadReturning()
}

func TestMemoryThresholdPausesOnlyTheClustersViewedLongestAgo(t *testing.T) {
	for name, tc := range map[string]struct {
		keepLive int
		mib      []uint64
		live     []int
	}{
		"everything fits":                         {4, []uint64{300, 300, 300, 50}, []int{0, 1, 2, 3}},
		"one too many":                            {4, []uint64{300, 300, 300, 300}, []int{0, 1, 2}},
		"two too many":                            {5, []uint64{300, 300, 300, 300, 300}, []int{0, 1, 2}},
		"the cluster in view is never paused":     {3, []uint64{1500, 300, 300}, []int{0}},
		"one past the count does not take a slot": {3, []uint64{400, 400, 400, 100}, []int{0, 1}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newMemoryThresholdFixture(t, tc.keepLive, tc.mib...)
			require.Zero(t, f.settle(), "a paused cluster must not reload by itself")
			require.Equal(t, tc.live, f.live())
		})
	}
}

func TestClusterPausedForMemoryReturnsWhenOpened(t *testing.T) {
	f := newMemoryThresholdFixture(t, 3, 400, 400, 400)
	f.settle()
	require.Equal(t, []int{0, 1}, f.live())

	f.Refresh.SetWindowVisibleCluster("app-a", f.ids[2])
	f.loadReturning()
	require.Zero(t, f.settle())
	require.Equal(t, []int{0, 2}, f.live(), "the cluster viewed longest ago makes room for it")
}

func TestMemoryThresholdKeepsComparedClusters(t *testing.T) {
	f := newMemoryThresholdFixture(t, 3, 400, 400, 400)
	f.Refresh.SetWindowVisibleCluster("app-a", f.ids[0], f.ids[2])
	f.loadReturning()

	require.Zero(t, f.settle())
	require.Equal(t, []int{0, 2}, f.live(), "the one nobody is looking at makes room")
}

func TestClusterPausedForMemoryReturnsWhenAnotherCloses(t *testing.T) {
	f := newMemoryThresholdFixture(t, 3, 400, 400, 400)
	f.settle()

	f.close(1)
	require.Zero(t, f.settle())
	require.Equal(t, []int{0, 2}, f.live())
}

// Changing a limit applies while the app runs, and gives paused clusters another chance.
// Saving another setting, or the same value again, must not reload them.
func TestChangedBackgroundClusterSettingsApplyWhileRunning(t *testing.T) {
	memory, err := systemmemory.Total()
	require.NoError(t, err)
	third := memory / 3 >> 20
	percent := func(value int) AppPreferenceChange {
		return AppPreferenceChange{Key: preferenceschema.KeyBackgroundClusterMemoryPercent, Value: value}
	}
	count := func(value int) AppPreferenceChange {
		return AppPreferenceChange{Key: preferenceschema.KeyLiveClusterLimit, Value: value}
	}
	for name, tc := range map[string]struct {
		change AppPreferenceChange
		live   []int
	}{
		"a higher threshold fits another":   {percent(75), []int{0, 1}},
		"the same threshold":                {percent(25), []int{0}},
		"another setting":                   {AppPreferenceChange{Key: preferenceschema.KeyDefaultTablePageSize, Value: 100}, []int{0}},
		"a higher count, but still no room": {count(4), []int{0}},
	} {
		t.Run(name, func(t *testing.T) {
			setTestConfigEnv(t)
			f := newMemoryThresholdFixture(t, 3, third, third, third)
			require.NoError(t, updatePreferences(f.Preferences, count(3), percent(25)))
			f.applyChangedLimits()
			f.settle()
			require.Equal(t, []int{0}, f.live())

			require.NoError(t, updatePreferences(f.Preferences, tc.change))
			f.applyChangedLimits()
			f.settle()
			require.Equal(t, tc.live, f.live())
		})
	}
}

func TestLoweringTheCountPausesClustersThatNoLongerFit(t *testing.T) {
	setTestConfigEnv(t)
	f := newMemoryThresholdFixture(t, 4, 100, 100, 100, 100)
	require.NoError(t, updatePreferences(f.Preferences, AppPreferenceChange{Key: preferenceschema.KeyLiveClusterLimit, Value: 0}))
	require.Equal(t, []int{0, 1, 2, 3}, f.live(), "saving must not wait for clusters to pause")

	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() {
		f.Refresh.startGovernorPressureLoop(ctx)
		close(stopped)
	}()
	require.Eventually(t, func() bool { return len(f.live()) == 1 }, 5*time.Second, time.Millisecond)
	cancel()
	<-stopped
	require.Equal(t, []int{0}, f.live())
}

// A cluster is still loading when it is chosen, so it frees nothing yet. Pausing the
// next one instead would pause clusters that fit.
func TestMemoryThresholdWaitsForTheClusterItIsPausing(t *testing.T) {
	f := newMemoryThresholdFixture(t, 3, 400, 400, 400)
	loading := f.startLoading(f.ids[2])

	f.settle()
	require.Equal(t, []int{0, 1, 2}, f.live())

	f.finishLoading(loading)
	f.settle()
	require.Equal(t, []int{0, 1}, f.live())
}

// Garbage that is not collected yet counts as in use. A paused cluster stays paused, so
// garbage alone must not pause one.
func TestGarbageDoesNotPauseClustersThatFit(t *testing.T) {
	for name, tc := range map[string]struct {
		garbageMiB uint64
		mib        []uint64
		live       []int
		collected  bool
	}{
		"garbage puts it over":            {600, []uint64{300, 300}, []int{0, 1}, true},
		"still over without the garbage":  {600, []uint64{600, 600}, []int{0}, true},
		"not over":                        {100, []uint64{300, 300}, []int{0, 1}, false},
		"over, but nothing can be paused": {600, []uint64{1500}, []int{0}, false},
	} {
		t.Run(name, func(t *testing.T) {
			f := newMemoryThresholdFixture(t, 3, tc.mib...)
			garbage, collected := tc.garbageMiB<<20, false
			f.Refresh.sampleGovernorMemory(
				func() uint64 { return f.inUse() + garbage },
				func() { garbage, collected = 0, true },
			)
			require.Equal(t, tc.live, f.live())
			require.Equal(t, tc.collected, collected, "collecting costs CPU, so only do it when it can help")
		})
	}
}

func TestColdPreparationIsNotForcedWithoutMemoryPressure(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	setRefreshRuntimeContextForTest(app.Refresh, ctx)
	app.ClusterRuntime.clusterLifecycle = newSessionLifecycle(app.ClusterRuntime.sessions, nil)
	app.ClusterRuntime.clusterLifecycle.SetState("cluster-a", ClusterStateLoading)
	now := time.Now()
	app.Refresh.governorNow = func() time.Time { return now }

	subsystem := &system.Subsystem{
		Registry:        domain.New(),
		SnapshotService: &coldPreparationSnapshotService{},
	}
	app.Refresh.setRefreshSubsystem("cluster-a", subsystem)
	require.False(t, app.Refresh.realGovernorExecutor().teardown("cluster-a"))

	now = now.Add(coldPreparationPressureGrace + time.Second)
	require.False(t, app.Refresh.realGovernorExecutor().teardown("cluster-a"))
	require.Same(t, subsystem, app.Refresh.getRefreshSubsystem("cluster-a"),
		"elapsed preparation alone must not weaken the retained-baseline rule")
}

func TestSustainedMemoryPressureForcesFullTeardownAfterColdPreparationGrace(t *testing.T) {
	selections := []kubeconfigSelection{{Path: "/p/a", Context: "a"}}
	app, ids := governorTestApp(t, selections, 5)
	clusterID := ids[0]
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	setRefreshRuntimeContextForTest(app.Refresh, ctx)
	app.Refresh.spillRoot = t.TempDir()
	app.Refresh.governorBudget = 1
	app.Refresh.governorMRU = []string{clusterID}
	app.Refresh.governorApplied[clusterID] = system.TierBackground
	app.ClusterRuntime.clusterLifecycle = newSessionLifecycle(app.ClusterRuntime.sessions, nil)
	app.ClusterRuntime.clusterLifecycle.SetState(clusterID, ClusterStateLoading)
	now := time.Now()
	app.Refresh.governorNow = func() time.Time { return now }

	reg := domain.New()
	reg.RegisterMaintainedStore("cluster-overview", &spillFake{rows: []string{"retained"}})
	subsystem := &system.Subsystem{
		Registry:        reg,
		SnapshotService: &coldPreparationSnapshotService{},
	}
	app.Refresh.setRefreshSubsystem(clusterID, subsystem)
	done := make(chan struct{}, 1)
	done <- struct{}{}
	app.Refresh.storeObjectCatalogEntry(clusterID, &objectCatalogEntry{
		service: &objectcatalog.Service{},
		cancel:  func() {},
		done:    done,
	})

	app.Refresh.handleGovernorPressureSample(2)
	require.Same(t, subsystem, app.Refresh.getRefreshSubsystem(clusterID),
		"the first pressure sample starts preparation without discarding live data")

	now = now.Add(coldPreparationPressureGrace - time.Second)
	app.Refresh.handleGovernorPressureSample(2)
	require.Same(t, subsystem, app.Refresh.getRefreshSubsystem(clusterID),
		"sustained pressure must respect the bounded preparation grace")

	now = now.Add(2 * time.Second)
	app.Refresh.handleGovernorPressureSample(2)
	require.Nil(t, app.Refresh.getRefreshSubsystem(clusterID),
		"an unchanged pressure signal must re-drive and eventually force full teardown")
	require.Nil(t, app.Refresh.objectCatalogServiceForCluster(clusterID))
	require.Equal(t, now.UnixMilli(), app.Workspace.GetClusterWorkspaceState().Clusters[clusterID].PausedAt,
		"windows keep the data they have, so they must learn how old it is")

	spillDir, err := app.Refresh.clusterSpillDir(clusterID, "")
	require.NoError(t, err)
	_, err = os.Stat(filepath.Join(spillDir, "cluster-overview.spill"))
	require.NoError(t, err, "forced teardown must preserve the normal spill path")

	entries := app.AppLogs.logger.GetEntries()
	forcedLogs := 0
	for _, entry := range entries {
		if entry.ClusterID == clusterID &&
			strings.Contains(entry.Message, "forcing full teardown") &&
			strings.Contains(entry.Message, "heap in use: 2 bytes") {
			forcedLogs++
		}
	}
	require.Equal(t, 1, forcedLogs,
		"forced teardown must emit exactly one cluster-scoped diagnostic with heap use")
	require.Condition(t, func() bool {
		for _, entry := range entries {
			if entry.ClusterID == clusterID && strings.Contains(entry.Message, "Tearing down subsystem") {
				return true
			}
		}
		return false
	}, "forced pressure fallback must route through the normal full-teardown lifecycle")
}

func TestReconcileGovernorDropsClosedClusterTier(t *testing.T) {
	// Only a and b are open; c was previously tiered but is now closed.
	selections := []kubeconfigSelection{
		{Path: "/p/a", Context: "a"},
		{Path: "/p/b", Context: "b"},
	}
	app, ids := governorTestApp(t, selections, 2)
	a, b := ids[0], ids[1]
	closedC := clusterMetaForSelection(kubeconfigSelection{Path: "/p/c", Context: "c"}).ID

	app.Refresh.governorVisible = a
	app.Refresh.governorMRU = []string{a, b, closedC}
	app.Refresh.governorApplied = map[string]system.ResourceTier{
		a:       system.TierForeground,
		b:       system.TierBackground,
		closedC: system.TierBackground,
	}

	exec := newRecordingGovernorExecutor()
	app.Refresh.reconcileGovernorWith(exec)

	// The closed cluster is removed from MRU and applied state; the governor does
	// NOT tear it down (the connection lifecycle owns that).
	require.NotContains(t, app.Refresh.governorMRU, closedC)
	_, stillApplied := app.Refresh.governorApplied[closedC]
	require.False(t, stillApplied)
	require.NotContains(t, exec.tornDown, closedC)
}

func TestMoveToFront(t *testing.T) {
	require.Equal(t, []string{"y", "x"}, moveToFront([]string{"x", "y"}, "y"))
	require.Equal(t, []string{"z", "x", "y"}, moveToFront([]string{"x", "y"}, "z"))
	require.Equal(t, []string{"x"}, moveToFront(nil, "x"))
	require.Equal(t, []string{"x", "y"}, moveToFront([]string{"x", "y", "x"}, "x"))
}

func TestSetVisibleClusterMovesToFrontOfMRU(t *testing.T) {
	// Both clusters open so reconcile does not prune them; the assertion is that
	// the visible cluster moves to the front of the MRU.
	selections := []kubeconfigSelection{
		{Path: "/p/x", Context: "x"},
		{Path: "/p/y", Context: "y"},
	}
	app, ids := governorTestApp(t, selections, 2)
	x, y := ids[0], ids[1]
	app.Refresh.governorMRU = []string{x, y}

	app.Refresh.SetVisibleCluster(y)

	require.Equal(t, y, app.Refresh.governorVisible)
	require.Equal(t, []string{y, x}, app.Refresh.governorMRU)
}

// In a fresh session the window reports its first cluster before that cluster's
// setup seeds the governor. The seed must not pin the cluster as a second
// Foreground: it would never go Cold, so one more tab than the warm budget
// allows stayed live (issue #408).
func TestSeedAfterWindowReportLeavesForegroundToTheWindow(t *testing.T) {
	selections := []kubeconfigSelection{
		{Path: "/p/a", Context: "a"},
		{Path: "/p/b", Context: "b"},
		{Path: "/p/c", Context: "c"},
		{Path: "/p/d", Context: "d"},
	}
	app, ids := governorTestApp(t, selections, 3)
	a, b, c, d := ids[0], ids[1], ids[2], ids[3]

	app.Refresh.SetWindowVisibleCluster("workspace-1", a)
	app.Refresh.seedGovernorFromOpenClusters()
	for _, id := range []string{b, c, d} {
		app.Refresh.SetWindowVisibleCluster("workspace-1", id)
	}

	require.Equal(t, map[string]system.ResourceTier{
		a: system.TierCold,
		b: system.TierBackground,
		c: system.TierBackground,
		d: system.TierForeground,
	}, plannedTiers(app))
}

// On relaunch the restored clusters seed the governor before any window
// reports. One of them stays Foreground until the window's report replaces it.
func TestSeedBeforeWindowReportHandsForegroundToTheWindow(t *testing.T) {
	selections := []kubeconfigSelection{
		{Path: "/p/a", Context: "a"},
		{Path: "/p/b", Context: "b"},
	}
	app, ids := governorTestApp(t, selections, 0)
	a, b := ids[0], ids[1]
	plannedForeground := func() []string {
		app.Refresh.governorMu.Lock()
		defer app.Refresh.governorMu.Unlock()
		var foreground []string
		for id, tier := range app.Refresh.governorPlanned {
			if tier == system.TierForeground {
				foreground = append(foreground, id)
			}
		}
		return foreground
	}

	app.Refresh.seedGovernorFromOpenClusters()
	require.Len(t, plannedForeground(), 1, "a fresh start lands one Foreground before any window reports")

	app.Refresh.SetWindowVisibleCluster("workspace-1", b)
	require.Equal(t, []string{b}, plannedForeground())
	app.Refresh.SetWindowVisibleCluster("workspace-1", a)
	require.Equal(t, []string{a}, plannedForeground())
}

// A window can stay on one cluster while another window visits several. The cluster it then
// leaves was viewed last, so it is not the one to pause.
func TestClusterAWindowJustLeftStaysLive(t *testing.T) {
	for name, tc := range map[string]struct {
		keepLive int
		leave    func(r *RefreshCoordinator, next string)
	}{
		"for another cluster": {3, func(r *RefreshCoordinator, next string) { r.SetWindowVisibleCluster("workspace-2", next) }},
		"for Global":          {2, func(r *RefreshCoordinator, _ string) { r.SetWindowVisibleCluster("workspace-2", "") }},
		"by closing the window": {2, func(r *RefreshCoordinator, _ string) {
			r.releaseWorkspaceWindowForeground("workspace-2")
			r.reconcileGovernor()
		}},
	} {
		t.Run(name, func(t *testing.T) {
			app, ids := governorTestApp(t, []kubeconfigSelection{
				{Path: "/p/left", Context: "left"},
				{Path: "/p/older", Context: "older"},
				{Path: "/p/visible", Context: "visible"},
				{Path: "/p/next", Context: "next"},
			}, tc.keepLive)
			left, older, visible, next := ids[0], ids[1], ids[2], ids[3]
			app.Refresh.SetWindowVisibleCluster("workspace-2", left)
			app.Refresh.SetWindowVisibleCluster("workspace-1", older)
			app.Refresh.SetWindowVisibleCluster("workspace-1", visible)

			tc.leave(app.Refresh, next)

			planned := plannedTiers(app)
			require.Equal(t, system.TierBackground, planned[left])
			require.Equal(t, system.TierCold, planned[older])
		})
	}
}

// Comparing two objects reads both clusters' catalogs, which a paused cluster does not have.
func TestClustersAWindowComparesStayLive(t *testing.T) {
	app, ids := governorTestApp(t, []kubeconfigSelection{
		{Path: "/p/visible", Context: "visible"},
		{Path: "/p/compared", Context: "compared"},
		{Path: "/p/other", Context: "other"},
	}, 1)
	visible, compared, other := ids[0], ids[1], ids[2]
	paused := func() []string {
		var cold []string
		for _, id := range ids {
			if plannedTiers(app)[id] == system.TierCold {
				cold = append(cold, id)
			}
		}
		return cold
	}
	app.Refresh.SetWindowVisibleCluster("workspace-1", visible)
	require.Equal(t, []string{compared, other}, paused())

	app.Refresh.SetWindowVisibleCluster("workspace-1", visible, visible, compared)
	require.Equal(t, []string{other}, paused())

	app.Refresh.SetWindowVisibleCluster("workspace-1", visible)
	require.Equal(t, []string{compared, other}, paused(), "the comparison ended")

	app.Refresh.SetWindowVisibleCluster("workspace-1", visible, compared)
	app.Refresh.releaseWorkspaceWindowForeground("workspace-1")
	app.Refresh.SetWindowVisibleCluster("workspace-2", visible)
	require.Equal(t, []string{compared, other}, paused(), "the window closed with its dialog open")
}

// A cluster can close while a dialog still compares it. Loading it again would leave a
// cluster running that no tab shows.
func TestComparingAClosedClusterDoesNotOpenIt(t *testing.T) {
	app, ids := governorTestApp(t, []kubeconfigSelection{{Path: "/p/visible", Context: "visible"}}, 3)

	app.Refresh.SetWindowVisibleCluster("workspace-1", ids[0], "closed")

	require.Equal(t, map[string]system.ResourceTier{ids[0]: system.TierForeground}, plannedTiers(app))
}

// A window on Global shows no cluster. That is a report too: loading a cluster must not
// put one in view by default, as it does before any window has reported.
func TestNoClusterIsInViewWhileTheOnlyWindowShowsGlobal(t *testing.T) {
	app, ids := governorTestApp(t, []kubeconfigSelection{
		{Path: "/p/a", Context: "a"},
		{Path: "/p/b", Context: "b"},
	}, 0)
	app.Refresh.SetWindowVisibleCluster("workspace-1", ids[0])
	app.Refresh.SetWindowVisibleCluster("workspace-1", "")

	app.Refresh.seedGovernorFromOpenClusters()

	require.Equal(t, map[string]system.ResourceTier{ids[0]: system.TierCold, ids[1]: system.TierCold}, plannedTiers(app))
}

func plannedTiers(app *workspaceCoordinatorTestFixture) map[string]system.ResourceTier {
	app.Refresh.governorMu.Lock()
	defer app.Refresh.governorMu.Unlock()
	return maps.Clone(app.Refresh.governorPlanned)
}

func TestSetVisibleClusterReplaysCurrentLifecycleState(t *testing.T) {
	selections := []kubeconfigSelection{{Path: "/p/x", Context: "x"}}
	app, ids := governorTestApp(t, selections, 0)
	clusterID := ids[0]

	type lifecycleEvent struct {
		clusterID string
		state     ClusterLifecycleState
		previous  ClusterLifecycleState
	}
	var events []lifecycleEvent
	app.ClusterRuntime.clusterLifecycle = newSessionLifecycle(app.ClusterRuntime.sessions, func(clusterID string, state, previous ClusterLifecycleState) {
		events = append(events, lifecycleEvent{clusterID: clusterID, state: state, previous: previous})
	})
	app.ClusterRuntime.clusterLifecycle.SetState(clusterID, ClusterStateReady)
	events = nil

	// The backend may already be ready while the frontend still holds an older
	// connected event. Activating the tab is the deterministic convergence point:
	// it must replay the current state even though no lifecycle transition occurs.
	app.Refresh.governorVisible = clusterID
	app.Refresh.governorMRU = []string{clusterID}
	app.Refresh.governorApplied[clusterID] = system.TierForeground
	app.Refresh.SetVisibleCluster(clusterID)

	require.Equal(t, []lifecycleEvent{{
		clusterID: clusterID,
		state:     ClusterStateReady,
		previous:  ClusterStateReady,
	}}, events)
}

func TestCooledMappingsOutliveSnapshotRouting(t *testing.T) {
	for _, action := range []string{"teardown", "failed-rewarm"} {
		t.Run(action, func(t *testing.T) {
			app := newRefreshCoordinatorTestFixture(t)
			old := &coldPreparationSnapshotService{}
			subsystem := &system.Subsystem{SnapshotService: old, Registry: domain.New()}
			subsystem.Cooled.Store(true)
			app.Refresh.spillRoot = t.TempDir()
			app.Refresh.setRefreshSubsystem("cluster-a", subsystem)
			aggregate := newAggregateSnapshotService(map[string]*system.Subsystem{"cluster-a": subsystem})
			app.Refresh.refreshAggregates.Store(&refreshAggregateHandlers{snapshot: aggregate})
			closed, closedWhileRouted := false, false
			app.Refresh.setCooledClosers(subsystem, []func() error{func() error {
				closed = true
				closedWhileRouted = aggregate.snapshotConfig()["cluster-a"] == subsystem
				return nil
			}})
			if action == "teardown" {
				app.Refresh.teardownClusterSubsystem("cluster-a")
				require.True(t, closed)
			} else {
				// The kubeconfig does not exist, so its clients cannot be rebuilt.
				answering := cgofake.NewClientset()
				allowSelfSubjectAccessReviews(answering)
				app.ClusterRuntime.sessions.seedClients(map[string]*clusterClients{
					"cluster-a": {meta: ClusterMeta{ID: "cluster-a", Name: "a"}, kubeconfigPath: "missing", client: answering},
				})
				app.Refresh.governorPlanned = map[string]system.ResourceTier{"cluster-a": system.TierForeground}
				app.Refresh.reconnectCluster(t.Context(), "cluster-a", nil)
				requireClusterLogNames(t, app.AppLogs.Logger(), "cluster-a", "Failed to rebuild clients", 1, "a")
				require.False(t, closed, "failed rewarm must retain the serving mapping")
				require.Same(t, subsystem, app.Refresh.getRefreshSubsystem("cluster-a"))
			}
			require.False(t, closedWhileRouted, "mmap closer ran while the old store was routed")
		})
	}
}

// Cooling keeps a cluster routed to serve its frozen snapshots, and every open
// cluster tab keeps a namespaces subscription. A stopped stream hub rejected
// each re-subscribe and the client retried without end (issue #408). The
// cooled hub stays quiet and confirmed until its generation retires.
func TestCooledClusterStreamAcceptsSubscriptionsUntilTeardown(t *testing.T) {
	const clusterID = "cluster-a"
	app := newRefreshCoordinatorTestFixture(t)
	app.Refresh.spillRoot = t.TempDir()
	meta := snapshot.ClusterMeta{ClusterID: clusterID, ClusterName: "a"}
	stream := resourcestream.NewManager(nil, nil, meta, nil)
	subsystem := &system.Subsystem{
		Registry:        domain.New(),
		SnapshotService: &coldPreparationSnapshotService{},
		ResourceStream:  stream,
		ClusterMeta:     meta,
	}
	app.Refresh.setRefreshSubsystem(clusterID, subsystem)
	resources, err := newAggregateResourceStreamHandler(map[string]*system.Subsystem{clusterID: subsystem}, nil, nil)
	require.NoError(t, err)
	app.Refresh.refreshAggregates.Store(&refreshAggregateHandlers{resources: resources})

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	conn := newResourceStreamTestConn(ctx)
	go resources.Handle(ctx, conn)
	subscribe := func(domainName string) {
		t.Helper()
		conn.incoming <- resourcestream.ClientMessage{
			Type: resourcestream.MessageTypeWatch, ClusterID: clusterID, Domain: domainName, Scope: clusterID + "|", QueryID: domainName,
		}
		ack := conn.read(t)
		require.Equal(t, resourcestream.MessageTypeAck, ack.Type, "subscribe %s answered %q", domainName, ack.Error)
		page := conn.read(t)
		require.Equal(t, resourcestream.MessageTypeResult, page.Type)
		require.Equal(t, domainName, page.QueryID)
		require.NotNil(t, page.Result)
		require.Equal(t, clusterID+"|", page.Result.Scope)
	}
	subscribe("namespaces")

	app.Refresh.coolClusterToMmapServing(clusterID, app.Refresh.getRefreshSubsystem(clusterID))
	require.True(t, subsystem.Cooled.Load())

	// The open subscription is not completed, and a later one is confirmed.
	subscribe("cluster-overview")

	app.Refresh.teardownClusterSubsystem(clusterID)
	completed := map[string]bool{}
	for range 2 {
		frame := conn.read(t)
		require.Equal(t, resourcestream.MessageTypeComplete, frame.Type)
		completed[frame.Domain] = true
	}
	require.Equal(t, map[string]bool{"namespaces": true, "cluster-overview": true}, completed)
	selector, err := resourcestream.ParseStreamSelector(clusterID, "namespaces", "")
	require.NoError(t, err)
	_, err = stream.SubscribeSelector(selector)
	require.Error(t, err, "a retired generation's hub must not confirm new subscriptions")
}

// The work that connects a cluster starts its first data services, even once
// the clients exist. The governor must neither repeat that nor record the
// cluster as Cold, which would leave it without cooling once it runs.
func TestGovernorLeavesAConnectingClusterToItsConnection(t *testing.T) {
	const clusterID = "slow-config:slow"
	for name, tc := range map[string]struct {
		state      ClusterLifecycleState
		reloaded   bool
		connecting bool
	}{
		"building its clients":        {state: ClusterStateConnecting, connecting: true},
		"starting its data services":  {state: ClusterStateConnected, connecting: true},
		"waiting for the cluster":     {state: ClusterStateReconnecting, reloaded: true, connecting: true},
		"without its data":            {state: ClusterStateReady, reloaded: true},
		"without its data, unhealthy": {state: ClusterStateDegraded, reloaded: true},
	} {
		t.Run(name, func(t *testing.T) {
			app := newWorkspaceCoordinatorTestFixture(t)
			app.ClusterRuntime.clusterLifecycle = newSessionLifecycle(app.ClusterRuntime.sessions, nil)
			app.ClusterRuntime.setClusterLifecycleState(clusterID, tc.state)
			app.ClusterRuntime.sessions.seedClients(map[string]*clusterClients{
				clusterID: {meta: ClusterMeta{ID: clusterID, Name: "slow"}, kubeconfigPath: "slow-config", client: cgofake.NewClientset()},
			})

			app.Refresh.SetVisibleCluster(clusterID)
			require.Equal(t, tc.reloaded, app.Refresh.awaitsReconnect(clusterID))
			require.Equal(t, !tc.connecting, app.Refresh.realGovernorExecutor().teardown(clusterID))
		})
	}
}

// Governor fixtures set demand directly. Real reports must pass through
// the workspace coordinator's membership and page checks.
func (a *RefreshCoordinator) SetVisibleCluster(clusterID string) {
	if a == nil || clusterID == "" {
		return
	}
	a.recordClusterVisibility("", clusterID, nil)
	a.reconcileClusterVisibility(clusterID)
}

func (a *RefreshCoordinator) SetWindowVisibleCluster(windowID, clusterID string, compared ...string) {
	windowID = strings.TrimSpace(windowID)
	clusterID = strings.TrimSpace(clusterID)
	if a == nil || windowID == "" {
		return
	}
	a.recordClusterVisibility(windowID, clusterID, compared)
	a.reconcileClusterVisibility(clusterID)
}
