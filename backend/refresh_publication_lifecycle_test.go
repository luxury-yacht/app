package backend

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/luxury-yacht/app/backend/internal/config"
	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/resourcestream"
	"github.com/luxury-yacht/app/backend/refresh/snapshot"
	"github.com/luxury-yacht/app/backend/refresh/system"
	"github.com/stretchr/testify/require"
	cgofake "k8s.io/client-go/kubernetes/fake"
)

// A transient error on the final namespaces ring must not leave the header
// loading forever. No more objects need to change on this cluster.
func TestNamespacesRecoverAfterFinalReadTimesOut(t *testing.T) {
	for _, mode := range []string{"watch", "background", "replaced", "rewarmed"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				app := newRefreshCoordinatorTestFixture(t)
				runtime := app.ClusterRuntime
				var ready atomic.Int32
				runtime.clusterLifecycle = newSessionLifecycle(runtime.sessions, func(_ string, state, _ ClusterLifecycleState) {
					if state == ClusterStateReady {
						ready.Add(1)
					}
				})
				defer runtime.sessions.close()
				const id = "cluster-a"
				meta := snapshot.ClusterMeta{ClusterID: id, ClusterName: "a"}
				stream := resourcestream.NewManager(nil, nil, meta, nil)
				defer stream.Stop()
				var reads atomic.Int32
				var failing atomic.Bool
				failing.Store(true)
				source := &system.Subsystem{
					ClusterMeta: meta, ResourceStream: stream, NamespacesDoorbell: &system.NamespacesDoorbellObserver{},
					SnapshotService: stubSnapshotService{build: func(context.Context, string, string) (*refresh.Snapshot, error) {
						reads.Add(1)
						if failing.Load() {
							return nil, context.DeadlineExceeded
						}
						return &refresh.Snapshot{Payload: snapshot.NamespaceSnapshot{WorkloadReadiness: snapshot.NamespaceWorkloadReady}}, nil
					}},
				}
				app.Refresh.wireNamespacesReadinessObserver(id, source)
				app.Refresh.setRefreshSubsystem(id, source)
				_, routes, err := app.Refresh.buildRefreshMux(app.Refresh.snapshotRefreshSubsystems(), []string{id})
				require.NoError(t, err)
				defer routes.resources.Stop()
				app.Refresh.refreshAggregates.Store(routes)
				app.Refresh.startPublishedClusterReadiness(id)
				synctest.Wait()
				source.NamespacesDoorbell.Invoke("ns-1", "settled")
				synctest.Wait()
				require.Equal(t, ClusterStateLoading, runtime.clusterLifecycleState(id))
				previous := reads.Load()
				require.Positive(t, previous)
				switch mode {
				case "watch":
					failing.Store(false)
					watch, err := routes.resources.watchQuery(t.Context(), "namespaces", refresh.JoinClusterScope(id, ""))
					require.NoError(t, err)
					defer watch.Cancel()
					require.NotNil(t, (<-watch.Updates).Result)
					require.Equal(t, ClusterStateReady, runtime.clusterLifecycleState(id))
				case "background":
					time.Sleep(config.ClusterReconnectInterval)
					synctest.Wait()
					require.Equal(t, previous+1, reads.Load(), "only one retry after multiple failures")
					previous = reads.Load()
					failing.Store(false)
				case "replaced":
					replacement := &system.Subsystem{SnapshotService: source.SnapshotService}
					app.Refresh.setRefreshSubsystem(id, replacement)
					require.NoError(t, routes.Update([]string{id}, app.Refresh.snapshotRefreshSubsystems()))
					failing.Store(false)
					time.Sleep(2 * config.ClusterReconnectInterval)
					synctest.Wait()
					require.Equal(t, previous, reads.Load(), "retired retries must not read the replacement")
					require.Zero(t, ready.Load())
					return
				case "rewarmed":
					// Cooling cancels the old timer. A fresh generation for
					// the same cluster must still be able to retry.
					stream.StopProducers()
					next := resourcestream.NewManager(nil, nil, meta, nil)
					defer next.Stop()
					replacement := &system.Subsystem{
						ClusterMeta: meta, ResourceStream: next, NamespacesDoorbell: &system.NamespacesDoorbellObserver{},
						SnapshotService: source.SnapshotService,
					}
					app.Refresh.wireNamespacesReadinessObserver(id, replacement)
					app.Refresh.setRefreshSubsystem(id, replacement)
					require.NoError(t, routes.Update([]string{id}, app.Refresh.snapshotRefreshSubsystems()))
					app.Refresh.startPublishedClusterReadiness(id)
					synctest.Wait()
					previous = reads.Load()
					failing.Store(false)
				}
				time.Sleep(3 * config.ClusterReconnectInterval)
				synctest.Wait()
				require.Equal(t, ClusterStateReady, runtime.clusterLifecycleState(id))
				require.EqualValues(t, 1, ready.Load())
				require.Equal(t, previous+1, reads.Load(), "no retries after readiness")
			})
		})
	}
}

func TestRetiredNamespaceReadCannotReadyReopenedCluster(t *testing.T) {
	app := newRefreshCoordinatorTestFixture(t)
	const id = "cluster-a"
	app.ClusterRuntime.clusterLifecycle = newSessionLifecycle(app.ClusterRuntime.sessions, nil)
	t.Cleanup(app.ClusterRuntime.sessions.close)
	ready := &refresh.Snapshot{Payload: snapshot.NamespaceSnapshot{WorkloadReadiness: snapshot.NamespaceWorkloadReady}}
	current := &system.Subsystem{SnapshotService: stubSnapshotService{build: func(context.Context, string, string) (*refresh.Snapshot, error) {
		return ready, nil
	}}}
	old := &system.Subsystem{SnapshotService: stubSnapshotService{build: func(context.Context, string, string) (*refresh.Snapshot, error) {
		// The same cluster ID can be opened again while an earlier read drains.
		app.Refresh.takeRefreshSubsystem(id)
		app.ClusterRuntime.retireClusterSession(id)
		app.Refresh.setRefreshSubsystem(id, current)
		app.ClusterRuntime.setClusterLifecycleState(id, ClusterStateLoading)
		return ready, nil
	}}}
	app.Refresh.setRefreshSubsystem(id, old)
	app.ClusterRuntime.setClusterLifecycleState(id, ClusterStateLoading)
	_, routes, err := app.Refresh.buildRefreshMux(app.Refresh.snapshotRefreshSubsystems(), []string{id})
	require.NoError(t, err)
	scope := refresh.JoinClusterScope(id, "")
	_, err = routes.snapshot.Build(t.Context(), "namespaces", scope)
	require.NoError(t, err)
	require.Equal(t, ClusterStateLoading, app.ClusterRuntime.clusterLifecycleState(id))

	routes.snapshot.Update(app.Refresh.snapshotRefreshSubsystems())
	_, err = routes.snapshot.Build(t.Context(), "namespaces", scope)
	require.NoError(t, err)
	require.Equal(t, ClusterStateReady, app.ClusterRuntime.clusterLifecycleState(id))
}

// Loading is the frontend's admission signal for namespace reads. Exercise the
// real construction, publication, lifecycle emitter, and HTTP consumer together.
func TestRefreshLoadingFollowsRoutePublication(t *testing.T) {
	for _, path := range []string{"startup", "selector", "first-auth-recovery", "sibling-auth-recovery"} {
		t.Run(path, func(t *testing.T) {
			for _, fetchOnLoading := range []bool{true, false} {
				name := "server-owned-readiness"
				if fetchOnLoading {
					name = "frontend-read-on-loading"
				}
				t.Run(name, func(t *testing.T) {
					testRefreshPublicationLifecycle(t, path, fetchOnLoading)
				})
			}
		})
	}
}

func testRefreshPublicationLifecycle(t *testing.T, path string, fetchOnLoading bool) {
	t.Helper()
	setTestConfigEnv(t)
	app := newRefreshCoordinatorTestFixture(t)
	setTestAppRuntimeReady(t, app.signals, context.Background())
	t.Cleanup(app.Refresh.teardownRefreshSubsystem)
	selections := []kubeconfigSelection{{Path: "/config/a", Context: "a"}, {Path: "/config/b", Context: "b"}}
	ids := make([]string, len(selections))
	app.ClusterRuntime.sessions.seedClients(make(map[string]*clusterClients))
	for i, selection := range selections {
		meta := clusterMetaForSelection(selection)
		ids[i] = meta.ID
		app.ClusterRuntime.sessions.seedClient(meta.ID, &clusterClients{
			meta: meta, kubeconfigPath: selection.Path, kubeconfigContext: selection.Context,
			client: cgofake.NewClientset(),
		})
	}
	service := stubSnapshotService{build: func(_ context.Context, domain, scope string) (*refresh.Snapshot, error) {
		return &refresh.Snapshot{Domain: domain, Scope: scope, Payload: snapshot.NamespaceSnapshot{
			WorkloadReadiness: snapshot.NamespaceWorkloadReady,
		}}, nil
	}}
	originalBuilder := newRefreshSubsystemWithServices
	newRefreshSubsystemWithServices = func(_ context.Context, cfg system.Config) (*system.Subsystem, error) {
		return &system.Subsystem{
			Manager: refresh.NewManager(nil, nil, nil, nil, nil), SnapshotService: service,
			ClusterMeta:        snapshot.ClusterMeta{ClusterID: cfg.ClusterID, ClusterName: cfg.ClusterName},
			NamespacesDoorbell: &system.NamespacesDoorbellObserver{},
		}, nil
	}
	t.Cleanup(func() { newRefreshSubsystemWithServices = originalBuilder })

	responses := make(chan *httptest.ResponseRecorder, 8)
	app.ClusterRuntime.clusterLifecycle = newSessionLifecycle(app.ClusterRuntime.sessions, func(id string, state, _ ClusterLifecycleState) {
		if state == ClusterStateLoading && fetchOnLoading {
			responses <- namespacePublicationResponse(app.Refresh, id)
		}
	})
	t.Cleanup(app.ClusterRuntime.clusterLifecycle.sessions.close)
	for _, id := range ids {
		app.ClusterRuntime.setClusterLifecycleState(id, ClusterStateConnected)
	}
	require.Equal(t, http.StatusServiceUnavailable, namespacePublicationResponse(app.Refresh, ids[0]).Code,
		"requests before publication must still be rejected")

	switch path {
	case "startup":
		startPublicationTestClusters(t, app.Refresh, selections)
	case "selector", "sibling-auth-recovery":
		startPublicationTestClusters(t, app.Refresh, selections[:1])
		if path == "selector" {
			startPublicationTestClusters(t, app.Refresh, selections)
		} else {
			activatePublicationTestCluster(t, app.Refresh, selections[1], app.ClusterRuntime.clusterClientsForID(ids[1]))
		}
	case "first-auth-recovery":
		activatePublicationTestCluster(t, app.Refresh, selections[0], app.ClusterRuntime.clusterClientsForID(ids[0]))
		ids = ids[:1]
	}

	for _, id := range ids {
		if fetchOnLoading {
			select {
			case response := <-responses:
				require.Equal(t, http.StatusOK, response.Code, "loading advertised a route that cannot serve: %s", response.Body.String())
			case <-time.After(time.Second):
				t.Fatal("published cluster never announced loading")
			}
		}
		require.Eventually(t, func() bool {
			return app.ClusterRuntime.clusterLifecycleState(id) == ClusterStateReady
		}, time.Second, time.Millisecond, "publication must allow readiness without a frontend fetch")
	}
}

func startPublicationTestClusters(t *testing.T, coordinator *RefreshCoordinator, selections []kubeconfigSelection) {
	t.Helper()
	for _, selection := range selections {
		require.NoError(t, coordinator.startClusterSubsystem(context.Background(), selection))
	}
}

func activatePublicationTestCluster(t *testing.T, coordinator *RefreshCoordinator, selection kubeconfigSelection, clients *clusterClients) {
	t.Helper()
	coordinator.clusterRuntime.setClusterLifecycleState(clients.meta.ID, ClusterStateAuthFailed)
	subsystem, err := coordinator.buildRefreshSubsystemForSelection(context.Background(), clients, clients.meta)
	require.NoError(t, err)
	rebuild := clusterSubsystemRebuild{refresh: coordinator, clusterID: clients.meta.ID, selection: selection, oldClients: clients}
	require.NoError(t, rebuild.activateSubsystem(clients, subsystem))
}

func namespacePublicationResponse(coordinator *RefreshCoordinator, id string) *httptest.ResponseRecorder {
	response := httptest.NewRecorder()
	coordinator.ServeHTTP(response, httptest.NewRequest(http.MethodGet,
		"/snapshots/namespaces?scope="+url.QueryEscape(refresh.JoinClusterScope(id, "")), nil))
	return response
}

func TestFailedRefreshPublicationDoesNotAdvertiseLoading(t *testing.T) {
	for _, failure := range []string{"runtime-unavailable", "authentication", "construction", "manager-start", "recovery-routing"} {
		t.Run(failure, func(t *testing.T) {
			setTestConfigEnv(t)
			app := newRefreshCoordinatorTestFixture(t)
			t.Cleanup(app.Refresh.teardownRefreshSubsystem)
			if failure != "runtime-unavailable" {
				setTestAppRuntimeReady(t, app.signals, context.Background())
			}
			selection := kubeconfigSelection{Path: "/config/a", Context: "a"}
			meta := clusterMetaForSelection(selection)
			clients := &clusterClients{
				meta: meta, kubeconfigPath: selection.Path, kubeconfigContext: selection.Context,
				client: cgofake.NewClientset(), authFailedOnInit: failure == "authentication",
			}
			app.ClusterRuntime.sessions.seedClients(map[string]*clusterClients{meta.ID: clients})
			app.ClusterRuntime.clusterLifecycle = newSessionLifecycle(app.ClusterRuntime.sessions, nil)
			app.ClusterRuntime.setClusterLifecycleState(meta.ID, ClusterStateAuthFailed)
			t.Cleanup(app.ClusterRuntime.clusterLifecycle.sessions.close)
			originalBuilder := newRefreshSubsystemWithServices
			newRefreshSubsystemWithServices = func(context.Context, system.Config) (*system.Subsystem, error) {
				if failure == "construction" {
					return nil, errors.New("construction failed")
				}
				return &system.Subsystem{}, nil
			}
			t.Cleanup(func() { newRefreshSubsystemWithServices = originalBuilder })

			if failure == "recovery-routing" {
				rebuild := clusterSubsystemRebuild{refresh: app.Refresh, clusterID: meta.ID}
				require.Error(t, rebuild.bootstrapRefreshRouting(nil, nil))
			} else {
				err := app.Refresh.startClusterSubsystem(context.Background(), selection)
				if failure == "authentication" {
					require.NoError(t, err, "auth failures remain recoverable")
				} else {
					require.Error(t, err)
				}
			}
			want := ClusterStateAuthFailed
			if failure == "construction" || failure == "manager-start" {
				want = ClusterStateReconnecting
			}
			require.Equal(t, want, app.ClusterRuntime.clusterLifecycleState(meta.ID))
			require.Equal(t, http.StatusServiceUnavailable, namespacePublicationResponse(app.Refresh, meta.ID).Code)
		})
	}
}
