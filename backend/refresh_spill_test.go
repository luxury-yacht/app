package backend

import (
	"context"
	"encoding/gob"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	kubefake "k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"

	"github.com/luxury-yacht/app/backend/kind/streamrows"
	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/domain"
	"github.com/luxury-yacht/app/backend/refresh/ingest"
	"github.com/luxury-yacht/app/backend/refresh/system"
)

// spillFake is a domain.SpillableStore that persists its rows so the App's spill/restore
// helpers can be exercised end-to-end against the real per-cluster directory layout.
type spillFake struct {
	rows       []string
	restored   []string
	reconciled bool

	// swapped records the file SwapToMmap wrote; swapErr forces a cool failure; closed counts
	// closer invocations (to prove the app calls each closer exactly once).
	swapped string
	swapErr error
	closed  *int
	onSwap  func()
	onSpill func()
}

func (s *spillFake) SpillTo(path string) error {
	if s.onSpill != nil {
		s.onSpill()
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return gob.NewEncoder(f).Encode(s.rows)
}

func (s *spillFake) RestoreFrom(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return gob.NewDecoder(f).Decode(&s.restored)
}

func (s *spillFake) Reconcile() { s.reconciled = true }

func (s *spillFake) SwapToMmap(path string) (func() error, error) {
	if s.onSwap != nil {
		s.onSwap()
	}
	if s.swapErr != nil {
		return nil, s.swapErr
	}
	s.swapped = path
	count := 0
	s.closed = &count
	return func() error { count++; return nil }, os.WriteFile(path, nil, 0o600)
}

// TestAppCloseCooledClosersRunsEachExactlyOnce proves the app's cooled-closer bookkeeping:
// closers stored on cool are taken+run exactly once, and a second close (a re-warm followed by
// a teardown, or a double re-warm) is a no-op — never a double-unmap.
func TestAppCloseCooledClosersRunsEachExactlyOnce(t *testing.T) {
	app := newRefreshCoordinatorTestFixture(t)

	subsystem := &system.Subsystem{}
	app.Refresh.setRefreshSubsystem("cluster-1", subsystem)
	var aCount, bCount int
	app.Refresh.setCooledClosers(subsystem, []func() error{
		func() error { aCount++; return nil },
		func() error { bCount++; return nil },
	})

	app.Refresh.closeCooledClosers("cluster-1", subsystem)
	require.Equal(t, 1, aCount)
	require.Equal(t, 1, bCount)

	// Second call: the closers were already taken, so this is a no-op (no double-unmap).
	app.Refresh.closeCooledClosers("cluster-1", subsystem)
	require.Equal(t, 1, aCount, "closer must not run twice")
	require.Equal(t, 1, bCount, "closer must not run twice")
}

// TestAppClusterStoresSpillRestoreRoundTrip proves the governor's Cold/re-warm wiring: a
// cluster's maintained stores spilled on Cold are restored into the freshly-built stores on
// re-warm, through the real per-cluster spill directory.
func TestAppClusterStoresSpillRestoreRoundTrip(t *testing.T) {
	app := newRefreshCoordinatorTestFixture(t)
	app.Refresh.spillRoot = t.TempDir()

	reg := domain.New()
	reg.RegisterMaintainedStore("namespace-config", &spillFake{rows: []string{"cm-a", "cm-b"}})
	app.Refresh.spillClusterStores("cluster-1", &system.Subsystem{Registry: reg})

	reg2 := domain.New()
	target := &spillFake{}
	reg2.RegisterMaintainedStore("namespace-config", target)
	require.NoError(t, app.Refresh.restoreClusterSpill(t.Context(), "cluster-1", &system.Subsystem{Registry: reg2, IngestManager: newSpillTestIngestManager()}))

	require.Equal(t, []string{"cm-a", "cm-b"}, target.restored, "re-warm restores what Cold spilled")
}

// Only the ingest restore tells maintained stores which namespaces the identity may still
// read, and a published generation serves before its manager starts. So the maintained
// stores restore nothing when the ingest restore cannot run.
func TestAppClusterSpillRestoresNoMaintainedStoreWithoutTheIngestRestore(t *testing.T) {
	app := newRefreshCoordinatorTestFixture(t)
	app.Refresh.spillRoot = t.TempDir()

	reg := domain.New()
	reg.RegisterMaintainedStore("namespace-config", &spillFake{rows: []string{"cm-a"}})
	app.Refresh.spillClusterStores("cluster-1", &system.Subsystem{Registry: reg})

	reg2 := domain.New()
	target := &spillFake{}
	reg2.RegisterMaintainedStore("namespace-config", target)
	require.NoError(t, app.Refresh.restoreClusterSpill(t.Context(), "cluster-1", &system.Subsystem{Registry: reg2}))

	require.Empty(t, target.restored)
}

func newSpillTestIngestManager() *ingest.IngestManager {
	return ingest.NewIngestManager(streamrows.ClusterMeta{ClusterID: "cluster-1"}, kubefake.NewClientset(), nil, nil)
}

// TestAppClusterSpillDirIsPerClusterAndStable proves the spill directory is stable across
// calls (so a re-warm finds the files Cold wrote) and isolated per cluster (multi-cluster).
func TestAppClusterSpillDirIsPerClusterAndStable(t *testing.T) {
	app := newRefreshCoordinatorTestFixture(t)
	app.Refresh.spillRoot = t.TempDir()

	d1a, err := app.Refresh.clusterSpillDir("cluster-1", "")
	require.NoError(t, err)
	d1b, err := app.Refresh.clusterSpillDir("cluster-1", "")
	require.NoError(t, err)
	d2, err := app.Refresh.clusterSpillDir("cluster-2", "")
	require.NoError(t, err)

	require.Equal(t, d1a, d1b, "stable across calls — the spill files survive a re-warm")
	require.NotEqual(t, d1a, d2, "per-cluster isolation")
}

// TestClusterIngestSpillDir proves the ingest spill lives in a per-cluster subdir of the
// maintained-store spill dir, so the format-version guard (which clears the spill root)
// covers both, and one cluster's ingest spill never collides with another's.
func TestClusterIngestSpillDir(t *testing.T) {
	app := newRefreshCoordinatorTestFixture(t)
	app.Refresh.spillRoot = t.TempDir()

	base1, err := app.Refresh.clusterSpillDir("cluster-1", "")
	require.NoError(t, err)
	ing1, err := app.Refresh.clusterIngestSpillDir("cluster-1", "")
	require.NoError(t, err)
	ing1b, err := app.Refresh.clusterIngestSpillDir("cluster-1", "")
	require.NoError(t, err)
	ing2, err := app.Refresh.clusterIngestSpillDir("cluster-2", "")
	require.NoError(t, err)

	require.Equal(t, filepath.Join(base1, "ingest"), ing1, "ingest spill is a subdir of the cluster spill dir")
	require.Equal(t, ing1, ing1b, "stable across calls")
	require.NotEqual(t, ing1, ing2, "per-cluster isolation")
}

// TestAppResetSpillRootClearsLastSession proves the unconditional clear primitive removes
// the spill files (used by the format-gated reset on an incompatible/missing marker).
func TestAppResetSpillRootClearsLastSession(t *testing.T) {
	app := newRefreshCoordinatorTestFixture(t)
	app.Refresh.spillRoot = t.TempDir()

	reg := domain.New()
	reg.RegisterMaintainedStore("namespace-config", &spillFake{rows: []string{"x"}})
	app.Refresh.spillClusterStores("cluster-1", &system.Subsystem{Registry: reg})

	dir, err := app.Refresh.clusterSpillDir("cluster-1", "")
	require.NoError(t, err)
	require.FileExists(t, filepath.Join(dir, "namespace-config.spill"))

	app.Refresh.resetSpillRoot()
	require.NoFileExists(t, filepath.Join(dir, "namespace-config.spill"))
}

// TestResetSpillRootForFormat proves the cross-restart contract: a same-version restart
// KEEPS the previous session's spill (so cold-start re-paints from disk), while a format
// change (app upgrade) CLEARS the now-incompatible spill rather than restoring stale/wrong
// rows.
func TestResetSpillRootForFormat(t *testing.T) {
	app := newRefreshCoordinatorTestFixture(t)
	app.Refresh.spillRoot = t.TempDir()
	app.Refresh.spillFormat = "v1"

	// First startup (no marker yet): the gated reset clears + stamps the current format.
	app.Refresh.resetSpillRootForFormat()

	// This session spills a store.
	reg := domain.New()
	reg.RegisterMaintainedStore("namespace-config", &spillFake{rows: []string{"x"}})
	app.Refresh.spillClusterStores("cluster-1", &system.Subsystem{Registry: reg})
	dir, err := app.Refresh.clusterSpillDir("cluster-1", "")
	require.NoError(t, err)
	require.FileExists(t, filepath.Join(dir, "namespace-config.spill"))

	// Same-version restart: the spill is kept (cross-restart warm-paint).
	app.Refresh.resetSpillRootForFormat()
	require.FileExists(t, filepath.Join(dir, "namespace-config.spill"),
		"a same-version restart must keep the spill for cold-start warm-paint")

	// Upgrade to a new format: the incompatible spill is discarded.
	app.Refresh.spillFormat = "v2"
	app.Refresh.resetSpillRootForFormat()
	require.NoFileExists(t, filepath.Join(dir, "namespace-config.spill"),
		"a format change must clear the incompatible spill")
}

func TestRetiringGenerationClosesOnlyItsOwnMappings(t *testing.T) {
	app := newRefreshCoordinatorTestFixture(t)
	old, next := &system.Subsystem{}, &system.Subsystem{}
	oldClosed, nextClosed := 0, 0
	app.Refresh.setRefreshSubsystem("cluster-a", old)
	app.Refresh.setRefreshSubsystem("cluster-a", next)
	app.Refresh.setCooledClosers(old, []func() error{func() error { oldClosed++; return nil }})
	app.Refresh.setCooledClosers(next, []func() error{func() error { nextClosed++; return nil }})
	app.Refresh.stopRefreshGeneration("cluster-a", old)
	require.Equal(t, 1, oldClosed)
	require.Zero(t, nextClosed)
	app.Refresh.stopRefreshGeneration("cluster-a", next)
	require.Equal(t, 1, oldClosed)
	require.Equal(t, 1, nextClosed)
}

func TestSpillRejectsPreviousProjectionSchemaWithinSameVersion(t *testing.T) {
	// Schema 6 lacked the owner API identity. Schema 7 lacked the controller UIDs.
	for _, previous := range []string{"dev", "dev/projections-6", "dev/projections-7"} {
		t.Run(previous, func(t *testing.T) {
			app := newRefreshCoordinatorTestFixture(t)
			app.Refresh.spillRoot = t.TempDir()
			app.Refresh.spillFormat = "dev"
			require.NoError(t, os.WriteFile(filepath.Join(app.Refresh.spillRoot, spillFormatMarkerFile), []byte(previous), 0600))
			dir, err := app.Refresh.clusterIngestSpillDir("cluster-a", "")
			require.NoError(t, err)
			require.NoError(t, os.MkdirAll(dir, 0700))
			file := filepath.Join(dir, "core.v1.pods.bundles")
			require.NoError(t, os.WriteFile(file, []byte("previous schema"), 0600))
			app.Refresh.resetSpillRootForFormat()
			require.NoFileExists(t, file)
		})
	}
}

// blockingShutdownHub holds up the stop of a cluster's data services.
type blockingShutdownHub struct {
	refresh.FeedHub
	stopping, release chan struct{}
}

func (h *blockingShutdownHub) Start(context.Context) error    { return nil }
func (h *blockingShutdownHub) HasSynced(context.Context) bool { return true }

func (h *blockingShutdownHub) Shutdown() error {
	close(h.stopping)
	<-h.release
	return nil
}

// A factory reset deletes every saved table. A cluster that was being stopped for a
// rebuild must not save its tables again afterwards.
func TestFactoryResetLeavesNoTableDataBehind(t *testing.T) {
	setTestConfigEnv(t)
	app := newRefreshCoordinatorTestFixture(t)
	hub := &blockingShutdownHub{stopping: make(chan struct{}), release: make(chan struct{})}
	registry := domain.New()
	manager := refresh.NewManager(registry, hub, nil, nil, nil)
	require.NoError(t, manager.Start(t.Context()))
	app.Refresh.setRefreshSubsystem("cluster-a", &system.Subsystem{Registry: registry, Manager: manager})
	saved, err := app.Refresh.clusterSpillDir("cluster-a", "")
	require.NoError(t, err)

	stopped := make(chan struct{})
	go func() { defer close(stopped); app.Refresh.teardownClusterSubsystem("cluster-a") }()
	<-hub.stopping
	require.NoError(t, app.Refresh.ResetRuntimeState())
	close(hub.release)
	<-stopped
	require.NoDirExists(t, saved)
}

// The cluster ID is the kubeconfig's path and context, so it stays the same when that
// context is pointed at another API server, or the cluster behind it is recreated. The
// first server's saved objects do not exist there, and a watch resumed from its version
// would never remove them.
func TestSavedTablesAreOnlyShownForTheServerTheyCameFrom(t *testing.T) {
	original := newRefreshSubsystemWithServices
	t.Cleanup(func() { newRefreshSubsystemWithServices = original })
	recreated := &rest.Config{Host: "https://a.test", TLSClientConfig: rest.TLSClientConfig{CAData: []byte("second authority")}}
	first := &rest.Config{Host: "https://a.test", TLSClientConfig: rest.TLSClientConfig{CAData: []byte("first authority")}}
	for _, tc := range []struct {
		name  string
		after *rest.Config
		want  []string
	}{
		{"same server", rest.CopyConfig(first), []string{"from-first"}},
		{"another address", &rest.Config{Host: "https://b.test", TLSClientConfig: first.TLSClientConfig}, nil},
		{"recreated cluster", recreated, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := newRefreshCoordinatorTestFixture(t)
			app.Refresh.spillRoot = t.TempDir()
			meta := ClusterMeta{ID: "cluster-a", Name: "a"}
			build := func(config *rest.Config, rows ...string) *spillFake {
				store := &spillFake{rows: rows}
				newRefreshSubsystemWithServices = func(context.Context, system.Config) (*system.Subsystem, error) {
					registry := domain.New()
					registry.RegisterMaintainedStore("namespace-config", store)
					return &system.Subsystem{Registry: registry, IngestManager: newSpillTestIngestManager()}, nil
				}
				subsystem, err := app.Refresh.buildRefreshSubsystemForSelection(t.Context(), &clusterClients{restConfig: config}, meta)
				require.NoError(t, err)
				app.Refresh.setRefreshSubsystem(meta.ID, subsystem)
				return store
			}
			build(first, "from-first")
			app.Refresh.teardownClusterSubsystem(meta.ID)

			require.Equal(t, tc.want, build(tc.after).restored)
		})
	}
}

// The governor checks that a cluster's data has settled and then moves it out of memory.
// Data services that replace the checked ones in between have not loaded anything yet.
func TestReplacedDataServicesAreNotCooledInPlaceOfTheSettledOnes(t *testing.T) {
	app := newRefreshCoordinatorTestFixture(t)
	app.Refresh.spillRoot = t.TempDir()
	settled, replacement := &system.Subsystem{Registry: domain.New()}, &system.Subsystem{Registry: domain.New()}
	app.Refresh.setRefreshSubsystem("cluster-a", replacement)
	app.Refresh.coolClusterToMmapServing("cluster-a", settled)
	require.True(t, app.Refresh.clusterIsLive("cluster-a"))
	require.Same(t, replacement, app.Refresh.getRefreshSubsystem("cluster-a"))
}

// A cluster's data services are found before everything that has to stop with them is
// registered. Moving them out of memory then would leave their work running for good.
func TestCoolingWaitsUntilTheDataServicesAreRegistered(t *testing.T) {
	app := newRefreshCoordinatorTestFixture(t)
	app.Refresh.spillRoot = t.TempDir()
	subsystem := &system.Subsystem{Registry: domain.New()}
	running, stop := context.WithCancel(t.Context())
	defer stop()
	app.Refresh.refreshTopologyMu.Lock() // as a publication does
	app.Refresh.setRefreshSubsystem("cluster-a", subsystem)
	cooled := make(chan struct{})
	go func() { defer close(cooled); app.Refresh.coolClusterToMmapServing("cluster-a", subsystem) }()
	time.Sleep(50 * time.Millisecond) // time for cooling to go ahead
	app.Refresh.commitRefreshGenerationRuntime("cluster-a", subsystem, stop, func() {})
	app.Refresh.refreshTopologyMu.Unlock()
	<-cooled
	require.False(t, app.Refresh.clusterIsLive("cluster-a"))
	require.Error(t, running.Err(), "the work of the cooled cluster must have stopped")
}

// A factory reset deletes all saved data. A cluster that is being moved out of memory
// at that moment must not leave its tables on the disk.
func TestFactoryResetDuringCoolingLeavesNoTables(t *testing.T) {
	for name, withdrawnBefore := range map[string]bool{"by the reset": false, "by a kubeconfig edit": true} {
		t.Run("withdrawn "+name, func(t *testing.T) {
			setTestConfigEnv(t)
			app := newRefreshCoordinatorTestFixture(t)
			hub := &blockingShutdownHub{stopping: make(chan struct{}), release: make(chan struct{})}
			registry := domain.New()
			registry.RegisterMaintainedStore("pods", &spillFake{rows: []string{"pod-a"}})
			manager := refresh.NewManager(registry, hub, nil, nil, nil)
			require.NoError(t, manager.Start(t.Context()))
			app.Refresh.setRefreshSubsystem("cluster-a", &system.Subsystem{Registry: registry, Manager: manager})
			saved, err := app.Refresh.clusterSpillDir("cluster-a", "")
			require.NoError(t, err)
			withdrawn := func() bool { return app.Refresh.getRefreshSubsystem("cluster-a") == nil }

			var work sync.WaitGroup
			work.Go(func() {
				app.Refresh.coolClusterToMmapServing("cluster-a", app.Refresh.getRefreshSubsystem("cluster-a"))
			})
			<-hub.stopping
			if withdrawnBefore {
				work.Go(func() { app.Refresh.teardownClusterSubsystem("cluster-a") })
				require.Eventually(t, withdrawn, time.Second, time.Millisecond)
				require.NoError(t, app.Refresh.ResetRuntimeState())
			} else {
				work.Go(func() { assert.NoError(t, app.Refresh.ResetRuntimeState()) })
				require.Eventually(t, withdrawn, time.Second, time.Millisecond)
			}
			close(hub.release)
			work.Wait()
			require.NoDirExists(t, saved)
		})
	}
}

// The data services can stop while their tables are being moved to the file they are
// served from. Reading a table after its file is released crashes the app.
func TestStopDuringCoolingReadsTheTablesBeforeReleasingThem(t *testing.T) {
	app := newRefreshCoordinatorTestFixture(t)
	app.Refresh.spillRoot = t.TempDir()
	stopped := make(chan struct{})
	table := &spillFake{}
	table.onSwap = func() {
		go func() { defer close(stopped); app.Refresh.teardownClusterSubsystem("cluster-a") }()
		require.Eventually(t, func() bool { return app.Refresh.getRefreshSubsystem("cluster-a") == nil }, time.Second, time.Millisecond)
	}
	releasedBeforeSpill := false
	table.onSpill = func() {
		time.Sleep(50 * time.Millisecond) // time for a wrong release
		releasedBeforeSpill = *table.closed > 0
	}
	registry := domain.New()
	registry.RegisterMaintainedStore("pods", table)
	app.Refresh.setRefreshSubsystem("cluster-a", &system.Subsystem{Registry: registry})

	app.Refresh.coolClusterToMmapServing("cluster-a", app.Refresh.getRefreshSubsystem("cluster-a"))
	<-stopped
	require.False(t, releasedBeforeSpill)
	require.Equal(t, 1, *table.closed)
}
