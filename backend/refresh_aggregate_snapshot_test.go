package backend

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/luxury-yacht/app/backend/internal/config"
	"github.com/luxury-yacht/app/backend/internal/errorstatus"
	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/domain"
	"github.com/luxury-yacht/app/backend/refresh/snapshot"
	"github.com/luxury-yacht/app/backend/refresh/system"
	"github.com/luxury-yacht/app/backend/resourcemodel"
	"github.com/stretchr/testify/require"
	authorizationv1 "k8s.io/api/authorization/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"
)

// stubSnapshotService provides deterministic snapshot responses for aggregator tests.
type stubSnapshotService struct {
	build func(ctx context.Context, domain, scope string) (*refresh.Snapshot, error)
}

func (s stubSnapshotService) Build(ctx context.Context, domain, scope string) (*refresh.Snapshot, error) {
	return s.build(ctx, domain, scope)
}

func TestAggregateSnapshotServiceBuildRequiresClusterScope(t *testing.T) {
	successSnapshot := &refresh.Snapshot{
		Domain: "namespaces",
		Payload: snapshot.NamespaceSnapshot{
			Namespaces: []snapshot.NamespaceSummary{
				{Ref: resourcemodel.ResourceRef{Name: "default"}},
			},
		},
	}

	services := map[string]*system.Subsystem{
		"cluster-a": {SnapshotService: stubSnapshotService{
			build: func(ctx context.Context, domain, scope string) (*refresh.Snapshot, error) {
				return successSnapshot, nil
			},
		}},
		"cluster-b": {SnapshotService: stubSnapshotService{
			build: func(ctx context.Context, domain, scope string) (*refresh.Snapshot, error) {
				return nil, errorstatus.NewPermissionDenied(domain, "")
			},
		}},
	}
	aggregate := &aggregateSnapshotService{
		services: services,
	}

	snap, err := aggregate.Build(context.Background(), "namespaces", "")
	require.Error(t, err)
	require.Nil(t, snap)
}

// A kubeconfig file or context name may contain a comma; the cluster prefix
// is one cluster ID and routes to that cluster's service.
func TestAggregateSnapshotServiceRoutesClusterIDContainingComma(t *testing.T) {
	const clusterID = "prod,eu.yaml:ctx"
	var builtScope string
	aggregate := &aggregateSnapshotService{
		services: map[string]*system.Subsystem{
			clusterID: {SnapshotService: stubSnapshotService{
				build: func(ctx context.Context, domain, scope string) (*refresh.Snapshot, error) {
					builtScope = scope
					return &refresh.Snapshot{Domain: domain, Scope: scope}, nil
				},
			}},
		},
	}

	snap, err := aggregate.Build(context.Background(), "pods", clusterID+"|namespace:default")
	require.NoError(t, err)
	require.NotNil(t, snap)
	require.Equal(t, clusterID+"|namespace:default", builtScope)
}

func TestAggregateSnapshotServiceNamespaceSnapshotTriggersLifecycleCallback(t *testing.T) {
	successSnapshot := &refresh.Snapshot{
		Domain: "namespaces",
		Payload: snapshot.NamespaceSnapshot{
			Namespaces:        []snapshot.NamespaceSummary{{Ref: resourcemodel.ResourceRef{Name: "default"}}},
			WorkloadReadiness: snapshot.NamespaceWorkloadReady,
		},
	}
	services := map[string]*system.Subsystem{
		"cluster-a": {SnapshotService: stubSnapshotService{
			build: func(ctx context.Context, domain, scope string) (*refresh.Snapshot, error) {
				return successSnapshot, nil
			},
		}},
	}

	var called []string
	aggregate := &aggregateSnapshotService{
		services: services,
		onNamespaceSnapshot: func(clusterID string, _ *system.Subsystem, _ snapshot.NamespaceWorkloadReadiness) {
			called = append(called, clusterID)
		},
	}

	snap, err := aggregate.Build(context.Background(), "namespaces", "cluster-a|")
	require.NoError(t, err)
	require.NotNil(t, snap)
	require.Equal(t, []string{"cluster-a"}, called)

	// A later namespace snapshot should trigger the callback again. The lifecycle
	// callback decides whether the cluster currently needs a ready transition.
	snap, err = aggregate.Build(context.Background(), "namespaces", "cluster-a|")
	require.NoError(t, err)
	require.NotNil(t, snap)
	require.Equal(t, []string{"cluster-a", "cluster-a"}, called)
}

func TestAggregateSnapshotServiceNamespaceSnapshotSkipsCallbackWhileWorkloadsPending(t *testing.T) {
	// A namespace snapshot served BEFORE its pod/workload ingest stores are genuinely ready carries
	// Pending workload readiness (the lever-A fast paint) must NOT fire the lifecycle gate —
	// otherwise the cluster reports "Ready" before any data has loaded.
	notReady := &refresh.Snapshot{
		Domain: "namespaces",
		Payload: snapshot.NamespaceSnapshot{
			Namespaces:        []snapshot.NamespaceSummary{{Ref: resourcemodel.ResourceRef{Name: "default"}}},
			WorkloadReadiness: snapshot.NamespaceWorkloadPending,
		},
	}
	services := map[string]*system.Subsystem{
		"cluster-a": {SnapshotService: stubSnapshotService{
			build: func(ctx context.Context, domain, scope string) (*refresh.Snapshot, error) {
				return notReady, nil
			},
		}},
	}

	var called []string
	aggregate := &aggregateSnapshotService{
		services: services,
		onNamespaceSnapshot: func(clusterID string, _ *system.Subsystem, _ snapshot.NamespaceWorkloadReadiness) {
			called = append(called, clusterID)
		},
	}

	snap, err := aggregate.Build(context.Background(), "namespaces", "cluster-a|")
	require.NoError(t, err)
	require.NotNil(t, snap)
	require.Empty(t, called, "readiness callback must not fire until workloads are ready")
}

func TestAggregateSnapshotServiceNamespaceSnapshotReportsDegradedReadiness(t *testing.T) {
	degraded := &refresh.Snapshot{
		Domain: "namespaces",
		Payload: snapshot.NamespaceSnapshot{
			WorkloadReadiness: snapshot.NamespaceWorkloadDegraded,
		},
	}
	var got snapshot.NamespaceWorkloadReadiness
	aggregate := &aggregateSnapshotService{
		services: map[string]*system.Subsystem{
			"cluster-a": {SnapshotService: stubSnapshotService{build: func(context.Context, string, string) (*refresh.Snapshot, error) {
				return degraded, nil
			}}},
		},
		onNamespaceSnapshot: func(_ string, _ *system.Subsystem, readiness snapshot.NamespaceWorkloadReadiness) {
			got = readiness
		},
	}

	_, err := aggregate.Build(context.Background(), "namespaces", "cluster-a|")
	require.NoError(t, err)
	require.Equal(t, snapshot.NamespaceWorkloadDegraded, got)
}

// An unanswered Namespace WATCH has no notifier to wake readiness. Once
// the authorizer answers no, publishing the replacement must settle the
// cluster even when no window has requested a namespaces snapshot.
func TestUnansweredNamespaceWatchRecoversToRestrictedReady(t *testing.T) {
	t.Run("watch denied", func(t *testing.T) {
		testNamespaceWatchRecovery(t, nil)
	})
	t.Run("review rejected", func(t *testing.T) {
		testNamespaceWatchRecovery(t, apierrors.NewForbidden(authorizationv1.Resource("selfsubjectaccessreviews"), "", nil))
	})
}

func testNamespaceWatchRecovery(t *testing.T, reviewErr error) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		const id = "restricted"
		app := newRefreshCoordinatorTestFixture(t)
		app.ClusterRuntime.clusterLifecycle = newSessionLifecycle(app.ClusterRuntime.sessions, nil)
		aggregate := newAggregateSnapshotService(nil)
		aggregate.onNamespaceSnapshot = app.ClusterRuntime.applyNamespaceReadiness
		app.Refresh.refreshAggregates.Store(&refreshAggregateHandlers{snapshot: aggregate})
		kube := kubefake.NewClientset()
		var answered atomic.Bool
		kube.PrependReactor("create", "selfsubjectaccessreviews", func(action clienttesting.Action) (bool, runtime.Object, error) {
			review := action.(clienttesting.CreateAction).GetObject().(*authorizationv1.SelfSubjectAccessReview)
			a := review.Spec.ResourceAttributes
			review.Status.Allowed = a.Resource == "namespaces" && a.Verb == "list"
			if a.Resource == "namespaces" && a.Verb == "watch" {
				if !answered.Load() {
					review.Status.EvaluationError = "authorizer unavailable"
				} else if reviewErr != nil {
					return true, nil, reviewErr
				}
			}
			return true, review, nil
		})
		publish := func() *system.Subsystem {
			t.Helper()
			s, err := system.NewSubsystemWithServices(t.Context(), system.Config{
				KubernetesClient: kube, DynamicClient: dynamicfake.NewSimpleDynamicClient(runtime.NewScheme()), ClusterID: id,
				ObjectDetailsProvider: app.Resources.objectDetailProvider(), NodeMaintenanceStore: app.NodeMaintenanceStore,
			})
			require.NoError(t, err)
			t.Cleanup(s.IngestManager.Stop)
			t.Cleanup(s.ResourceStream.Stop)
			// The initial namespace LIST can complete while WATCH is unknown.
			s.IngestManager.StoreFor(snapshot.NamespaceGVR).MarkSynced()
			app.Refresh.setRefreshSubsystem(id, s)
			aggregate.Update(map[string]*system.Subsystem{id: s})
			app.Refresh.startPublishedClusterReadiness(id)
			synctest.Wait()
			return s
		}
		initial := publish()
		require.Equal(t, ClusterStateLoading, app.ClusterRuntime.clusterLifecycleState(id))
		var rebuilds atomic.Int32
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		initial.StartRevalidation(ctx, func(context.Context) bool { rebuilds.Add(1); return true })
		time.Sleep(config.ClusterLifecycleSlowLoadingThreshold)
		synctest.Wait()
		require.Zero(t, rebuilds.Load())
		require.Equal(t, ClusterStateLoadingSlow, app.ClusterRuntime.clusterLifecycleState(id))
		answered.Store(true)
		time.Sleep(config.ClusterLifecycleSlowLoadingThreshold)
		synctest.Wait()
		require.EqualValues(t, 1, rebuilds.Load(), "a settled denial cannot wait for the next permissions cache window")
		cancel()
		publish()
		require.Equal(t, ClusterStateReady, app.ClusterRuntime.clusterLifecycleState(id))
		_, err := aggregate.Build(t.Context(), "namespaces", refresh.JoinClusterScope(id, ""))
		require.True(t, errorstatus.IsPermissionDenied(err))
	})
}

func TestNamespaceLifecycleStateForWorkloadReadiness(t *testing.T) {
	tests := []struct {
		name      string
		current   ClusterLifecycleState
		readiness snapshot.NamespaceWorkloadReadiness
		want      ClusterLifecycleState
	}{
		{"pending stays loading", ClusterStateLoading, snapshot.NamespaceWorkloadPending, ClusterStateLoading},
		{"settled deadline becomes operational degraded", ClusterStateLoadingSlow, snapshot.NamespaceWorkloadDegraded, ClusterStateDegraded},
		{"late real sync recovers degraded", ClusterStateDegraded, snapshot.NamespaceWorkloadReady, ClusterStateReady},
		{"ready never regresses", ClusterStateReady, snapshot.NamespaceWorkloadDegraded, ClusterStateReady},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, namespaceLifecycleStateForWorkloadReadiness(tt.current, tt.readiness))
		})
	}
}

func TestNamespacesReadinessSelfBuildRecoversDegradedCluster(t *testing.T) {
	lifecycle := newClusterLifecycle(nil)
	lifecycle.SetState("cluster-a", ClusterStateDegraded)
	aggregate := &aggregateSnapshotService{
		services: map[string]*system.Subsystem{
			"cluster-a": {SnapshotService: stubSnapshotService{build: func(context.Context, string, string) (*refresh.Snapshot, error) {
				return &refresh.Snapshot{
					Domain: "namespaces",
					Payload: snapshot.NamespaceSnapshot{
						WorkloadReadiness: snapshot.NamespaceWorkloadReady,
					},
				}, nil
			}}},
		},
	}
	aggregate.onNamespaceSnapshot = func(clusterID string, _ *system.Subsystem, readiness snapshot.NamespaceWorkloadReadiness) {
		current := lifecycle.GetState(clusterID)
		next := namespaceLifecycleStateForWorkloadReadiness(current, readiness)
		if next != current {
			lifecycle.SetState(clusterID, next)
		}
	}

	runNamespacesReadinessSelfBuild(lifecycle.GetState("cluster-a"), aggregate.generation("cluster-a"))
	require.Equal(t, ClusterStateReady, lifecycle.GetState("cluster-a"))
}

func TestAggregateSnapshotServiceNonNamespaceDomainDoesNotTriggerCallback(t *testing.T) {
	successSnapshot := &refresh.Snapshot{
		Domain:  "cluster-overview",
		Payload: map[string]string{"test": "data"},
	}
	services := map[string]*system.Subsystem{
		"cluster-a": {SnapshotService: stubSnapshotService{
			build: func(ctx context.Context, domain, scope string) (*refresh.Snapshot, error) {
				return successSnapshot, nil
			},
		}},
	}

	callbackFired := false
	aggregate := &aggregateSnapshotService{
		services: services,
		onNamespaceSnapshot: func(clusterID string, _ *system.Subsystem, _ snapshot.NamespaceWorkloadReadiness) {
			callbackFired = true
		},
	}

	snap, err := aggregate.Build(context.Background(), "cluster-overview", "cluster-a|")
	require.NoError(t, err)
	require.NotNil(t, snap)
	require.False(t, callbackFired, "callback must only fire for namespaces domain")
}

// A permission-denied namespaces domain is a SETTLED answer to "is the
// cluster's data loaded" — there is no namespace list this user may load —
// so the readiness callback MUST fire (while the error still reaches the
// client, which renders the permission message). Without this the cluster
// wedges in "loading" forever: the Ready transition only ever fires from the
// namespaces domain.
func TestAggregateSnapshotServicePermissionDeniedNamespacesStillSignalsReadiness(t *testing.T) {
	services := map[string]*system.Subsystem{
		"cluster-a": {SnapshotService: stubSnapshotService{
			build: func(ctx context.Context, domain, scope string) (*refresh.Snapshot, error) {
				return nil, errorstatus.NewPermissionDenied(domain, "core/namespaces")
			},
		}},
	}

	var called []string
	aggregate := &aggregateSnapshotService{
		services: services,
		onNamespaceSnapshot: func(clusterID string, _ *system.Subsystem, _ snapshot.NamespaceWorkloadReadiness) {
			called = append(called, clusterID)
		},
	}

	_, err := aggregate.Build(context.Background(), "namespaces", "cluster-a|")
	require.Error(t, err, "the permission error must still reach the client")
	require.True(t, errorstatus.IsPermissionDenied(err))
	require.Equal(t, []string{"cluster-a"}, called,
		"permission-denied namespaces must still signal readiness")
}

// The cluster-Ready transition must not depend on a frontend fetch arriving:
// the namespaces doorbell observer self-builds the namespaces snapshot while
// the cluster is loading, and that build's Ready workload payload flips the
// lifecycle to ready — entirely server-side. (Field failure: app opened on
// the Overview view, the frontend never requested a namespaces snapshot, and
// the cluster sat in loading_slow forever.)
func TestNamespacesReadinessSelfBuildFlipsReady(t *testing.T) {
	emitter, _ := collectingEmitter()
	lifecycle := newClusterLifecycleWithSlowThreshold(emitter, time.Minute)
	lifecycle.SetState("cluster-a", ClusterStateLoading)

	builds := 0
	services := map[string]*system.Subsystem{
		"cluster-a": {SnapshotService: stubSnapshotService{
			build: func(ctx context.Context, domain, scope string) (*refresh.Snapshot, error) {
				builds++
				return &refresh.Snapshot{
					Domain: "namespaces",
					Payload: snapshot.NamespaceSnapshot{
						Namespaces:        []snapshot.NamespaceSummary{{Ref: resourcemodel.ResourceRef{Name: "default"}}},
						WorkloadReadiness: snapshot.NamespaceWorkloadReady,
					},
				}, nil
			},
		}},
	}
	aggregate := &aggregateSnapshotService{
		services: services,
	}
	// The production wiring: a successful workload-ready namespaces build
	// moves loading/loading_slow to ready.
	aggregate.onNamespaceSnapshot = func(clusterID string, _ *system.Subsystem, _ snapshot.NamespaceWorkloadReadiness) {
		state := lifecycle.GetState(clusterID)
		if state == ClusterStateLoading || state == ClusterStateLoadingSlow {
			lifecycle.SetState(clusterID, ClusterStateReady)
		}
	}

	runNamespacesReadinessSelfBuild(lifecycle.GetState("cluster-a"), aggregate.generation("cluster-a"))

	require.Equal(t, 1, builds, "the self-build must run the namespaces builder")
	require.Equal(t, ClusterStateReady, lifecycle.GetState("cluster-a"))

	// Once ready (or in any non-loading state), the self-build must be a
	// no-op — no steady-state rebuild per doorbell.
	runNamespacesReadinessSelfBuild(lifecycle.GetState("cluster-a"), aggregate.generation("cluster-a"))
	require.Equal(t, 1, builds, "no self-build once the cluster is ready")
}

// Per-cluster readiness wiring must hold for subsystems built AFTER the
// initial mux (cluster opened via the selector, auth-recovery rebuilds): the
// notifier's post-settle doorbell is ONE-SHOT, so an empty observer slot
// drops it and wedges that cluster in loading until visited (field failure:
// switching to another open cluster tab showed "Starting data services" /
// "Still loading cluster data").
func TestWireNamespacesReadinessObserverFlipsReadyForLateSubsystems(t *testing.T) {
	emitter, _ := collectingEmitter()
	lifecycle := newClusterLifecycleWithSlowThreshold(emitter, time.Minute)
	lifecycle.SetState("cluster-b", ClusterStateLoading)

	builds := 0
	aggregate := &aggregateSnapshotService{
		services: map[string]*system.Subsystem{
			"cluster-b": {SnapshotService: stubSnapshotService{
				build: func(ctx context.Context, domain, scope string) (*refresh.Snapshot, error) {
					builds++
					return &refresh.Snapshot{
						Domain: "namespaces",
						Payload: snapshot.NamespaceSnapshot{
							Namespaces:        []snapshot.NamespaceSummary{{Ref: resourcemodel.ResourceRef{Name: "default"}}},
							WorkloadReadiness: snapshot.NamespaceWorkloadReady,
						},
					}, nil
				},
			}},
		},
	}
	runtimeManager := &ClusterRuntimeManager{clusterLifecycle: lifecycle}
	refreshCoordinator := newRefreshCoordinatorTestFixture(t).Refresh
	refreshCoordinator.clusterRuntime = runtimeManager
	refreshCoordinator.refreshAggregates.Store(&refreshAggregateHandlers{snapshot: aggregate})
	aggregate.onNamespaceSnapshot = func(clusterID string, _ *system.Subsystem, _ snapshot.NamespaceWorkloadReadiness) {
		state := lifecycle.GetState(clusterID)
		if state == ClusterStateLoading || state == ClusterStateLoadingSlow {
			lifecycle.SetState(clusterID, ClusterStateReady)
		}
	}

	// A subsystem built after initial setup — exactly what the selector-open
	// and auth-recovery paths produce.
	subsystem := aggregate.snapshotConfig()["cluster-b"]
	subsystem.NamespacesDoorbell = &system.NamespacesDoorbellObserver{}
	refreshCoordinator.setRefreshSubsystem("cluster-b", subsystem)
	refreshCoordinator.wireNamespacesReadinessObserver("cluster-b", subsystem)

	// The tracker settles and the notifier rings its final doorbell.
	subsystem.NamespacesDoorbell.Invoke("ns-1", "stores finished settling")

	require.Eventually(t, func() bool {
		return lifecycle.GetState("cluster-b") == ClusterStateReady
	}, 3*time.Second, 20*time.Millisecond, "late-wired subsystem must still reach ready")
	require.Equal(t, 1, builds)
}

// Generation publication heals rings dropped before aggregate routing existed.
func TestPublishedNamespacesReadinessHealsDroppedSettleRing(t *testing.T) {
	emitter, _ := collectingEmitter()
	lifecycle := newClusterLifecycleWithSlowThreshold(emitter, time.Minute)
	lifecycle.SetState("cluster-a", ClusterStateLoading)

	aggregate := &aggregateSnapshotService{
		services: map[string]*system.Subsystem{
			"cluster-a": {SnapshotService: stubSnapshotService{
				build: func(ctx context.Context, domain, scope string) (*refresh.Snapshot, error) {
					return &refresh.Snapshot{
						Domain: "namespaces",
						Payload: snapshot.NamespaceSnapshot{
							Namespaces:        []snapshot.NamespaceSummary{{Ref: resourcemodel.ResourceRef{Name: "default"}}},
							WorkloadReadiness: snapshot.NamespaceWorkloadReady,
						},
					}, nil
				},
			}},
		},
	}
	runtimeManager := &ClusterRuntimeManager{clusterLifecycle: lifecycle}
	refreshCoordinator := newRefreshCoordinatorTestFixture(t).Refresh
	refreshCoordinator.clusterRuntime = runtimeManager
	refreshCoordinator.refreshAggregates.Store(&refreshAggregateHandlers{snapshot: aggregate})
	aggregate.onNamespaceSnapshot = func(clusterID string, _ *system.Subsystem, _ snapshot.NamespaceWorkloadReadiness) {
		if lifecycle.GetState(clusterID) == ClusterStateLoading {
			lifecycle.SetState(clusterID, ClusterStateReady)
		}
	}

	refreshCoordinator.setRefreshSubsystem("cluster-a", aggregate.snapshotConfig()["cluster-a"])
	refreshCoordinator.startPublishedClusterReadiness("cluster-a")

	require.Eventually(t, func() bool {
		return lifecycle.GetState("cluster-a") == ClusterStateReady
	}, 3*time.Second, 20*time.Millisecond, "publication must self-build for loading clusters")
}

// A READY cluster must stay ready through a subsystem rebuild. The governor
// re-warms Cold clusters on tab switch via the same build chokepoint that
// sets 'loading', but re-warm serving is CONTINUOUS (cooled mmap stores
// serve until the aggregate re-routes; fresh stores are warm-painted from
// spill before the manager starts) — demoting to loading painted "Starting
// data services" over a cluster whose data never left the screen (the
// reported tab-switch regression). Non-ready states still transition to
// loading: the gate must not block genuinely-loading clusters from their
// normal loading→ready path.
func TestTransitionClusterToLoadingKeepsReadyClustersReady(t *testing.T) {
	emitter, _ := collectingEmitter()
	lifecycle := newClusterLifecycleWithSlowThreshold(emitter, time.Minute)
	runtimeManager := &ClusterRuntimeManager{clusterLifecycle: lifecycle}
	refreshCoordinator := newRefreshCoordinatorTestFixture(t).Refresh
	refreshCoordinator.clusterRuntime = runtimeManager

	// Re-warm of a ready cluster: no demotion.
	lifecycle.SetState("cluster-ready", ClusterStateReady)
	refreshCoordinator.transitionClusterToLoading("cluster-ready")
	require.Equal(t, ClusterStateReady, lifecycle.GetState("cluster-ready"),
		"a ready cluster must stay ready through a rebuild (re-warm serving is continuous)")

	// Fresh/connecting/recovering clusters still enter loading.
	lifecycle.SetState("cluster-new", ClusterStateConnected)
	refreshCoordinator.transitionClusterToLoading("cluster-new")
	require.Equal(t, ClusterStateLoading, lifecycle.GetState("cluster-new"))

	lifecycle.SetState("cluster-auth", ClusterStateAuthFailed)
	refreshCoordinator.transitionClusterToLoading("cluster-auth")
	require.Equal(t, ClusterStateLoading, lifecycle.GetState("cluster-auth"))

	// Unknown state (first build): loading.
	refreshCoordinator.transitionClusterToLoading("cluster-unknown")
	require.Equal(t, ClusterStateLoading, lifecycle.GetState("cluster-unknown"))
}

// Transient (non-permission) failures are NOT settled: the callback must not
// fire, so the cluster keeps waiting for a real namespaces build.
func TestAggregateSnapshotServiceFailedBuildDoesNotTriggerCallback(t *testing.T) {
	services := map[string]*system.Subsystem{
		"cluster-a": {SnapshotService: stubSnapshotService{
			build: func(ctx context.Context, domain, scope string) (*refresh.Snapshot, error) {
				return nil, fmt.Errorf("apiserver timeout")
			},
		}},
	}

	callbackFired := false
	aggregate := &aggregateSnapshotService{
		services: services,
		onNamespaceSnapshot: func(clusterID string, _ *system.Subsystem, _ snapshot.NamespaceWorkloadReadiness) {
			callbackFired = true
		},
	}

	_, _ = aggregate.Build(context.Background(), "namespaces", "cluster-a|")
	require.False(t, callbackFired, "callback must not fire on transient build failure")
}

func TestAggregateSnapshotServiceLifecycleTransitionsReadyAfterInPlaceRebuild(t *testing.T) {
	emitter, getEvents := collectingEmitter()
	lifecycle := newClusterLifecycleWithSlowThreshold(emitter, time.Minute)
	lifecycle.SetState("cluster-a", ClusterStateLoading)

	successSnapshot := &refresh.Snapshot{
		Domain: "namespaces",
		Payload: snapshot.NamespaceSnapshot{
			Namespaces:        []snapshot.NamespaceSummary{{Ref: resourcemodel.ResourceRef{Name: "default"}}},
			WorkloadReadiness: snapshot.NamespaceWorkloadReady,
		},
	}

	aggregate := &aggregateSnapshotService{
		services: map[string]*system.Subsystem{
			"cluster-a": {SnapshotService: stubSnapshotService{
				build: func(ctx context.Context, domain, scope string) (*refresh.Snapshot, error) {
					return successSnapshot, nil
				},
			}},
		},
		onNamespaceSnapshot: func(clusterID string, _ *system.Subsystem, _ snapshot.NamespaceWorkloadReadiness) {
			state := lifecycle.GetState(clusterID)
			if state == ClusterStateLoading || state == ClusterStateLoadingSlow {
				lifecycle.SetState(clusterID, ClusterStateReady)
			}
		},
	}

	// Initial namespace snapshot moves loading -> ready.
	_, err := aggregate.Build(context.Background(), "namespaces", "cluster-a|")
	require.NoError(t, err)
	require.Equal(t, ClusterStateReady, lifecycle.GetState("cluster-a"))

	// Simulate an in-place rebuild for the same cluster ID. Rebuild sets the
	// lifecycle back to loading and aggregate Update replaces the service while
	// keeping the cluster present.
	lifecycle.SetState("cluster-a", ClusterStateLoading)
	aggregate.Update(map[string]*system.Subsystem{
		"cluster-a": &system.Subsystem{
			SnapshotService: stubSnapshotService{
				build: func(ctx context.Context, domain, scope string) (*refresh.Snapshot, error) {
					return successSnapshot, nil
				},
			},
		},
	})

	_, err = aggregate.Build(context.Background(), "namespaces", "cluster-a|")
	require.NoError(t, err)
	require.Equal(t, ClusterStateReady, lifecycle.GetState("cluster-a"))

	events := getEvents()
	require.Equal(t, emittedEvent{"cluster-a", "loading", ""}, events[0])
	require.Equal(t, emittedEvent{"cluster-a", "ready", "loading"}, events[1])
	require.Equal(t, emittedEvent{"cluster-a", "loading", "ready"}, events[2])
	require.Equal(t, emittedEvent{"cluster-a", "ready", "loading"}, events[3])
}

func TestAggregateSnapshotServiceLifecycleIntegration(t *testing.T) {
	// Integration test: verify the full lifecycle wiring from loading → ready
	// through the aggregate snapshot service with a real clusterLifecycle.
	emitter, getEvents := collectingEmitter()
	lifecycle := newClusterLifecycleWithSlowThreshold(emitter, time.Minute)
	lifecycle.SetState("cluster-a", ClusterStateLoading)

	successSnapshot := &refresh.Snapshot{
		Domain: "namespaces",
		Payload: snapshot.NamespaceSnapshot{
			Namespaces:        []snapshot.NamespaceSummary{{Ref: resourcemodel.ResourceRef{Name: "default"}}},
			WorkloadReadiness: snapshot.NamespaceWorkloadReady,
		},
	}
	aggregate := &aggregateSnapshotService{
		services: map[string]*system.Subsystem{
			"cluster-a": {SnapshotService: stubSnapshotService{
				build: func(ctx context.Context, domain, scope string) (*refresh.Snapshot, error) {
					return successSnapshot, nil
				},
			}},
		},
		onNamespaceSnapshot: func(clusterID string, _ *system.Subsystem, _ snapshot.NamespaceWorkloadReadiness) {
			state := lifecycle.GetState(clusterID)
			if state == ClusterStateLoading || state == ClusterStateLoadingSlow {
				lifecycle.SetState(clusterID, ClusterStateReady)
			}
		},
	}

	snap, err := aggregate.Build(context.Background(), "namespaces", "cluster-a|")
	require.NoError(t, err)
	require.NotNil(t, snap)
	require.Equal(t, ClusterStateReady, lifecycle.GetState("cluster-a"))

	events := getEvents()
	require.Len(t, events, 2)
	require.Equal(t, emittedEvent{"cluster-a", "loading", ""}, events[0])
	require.Equal(t, emittedEvent{"cluster-a", "ready", "loading"}, events[1])
}

func TestAggregateSnapshotServiceLifecycleNoTransitionIfAlreadyReady(t *testing.T) {
	// Verify that the callback doesn't re-transition a cluster that's already ready.
	emitter, getEvents := collectingEmitter()
	lifecycle := newClusterLifecycleWithSlowThreshold(emitter, time.Minute)
	lifecycle.SetState("cluster-a", ClusterStateReady)

	successSnapshot := &refresh.Snapshot{
		Domain: "namespaces",
		Payload: snapshot.NamespaceSnapshot{
			Namespaces:        []snapshot.NamespaceSummary{{Ref: resourcemodel.ResourceRef{Name: "default"}}},
			WorkloadReadiness: snapshot.NamespaceWorkloadReady,
		},
	}
	aggregate := &aggregateSnapshotService{
		services: map[string]*system.Subsystem{
			"cluster-a": {SnapshotService: stubSnapshotService{
				build: func(ctx context.Context, domain, scope string) (*refresh.Snapshot, error) {
					return successSnapshot, nil
				},
			}},
		},
		onNamespaceSnapshot: func(clusterID string, _ *system.Subsystem, _ snapshot.NamespaceWorkloadReadiness) {
			state := lifecycle.GetState(clusterID)
			if state == ClusterStateLoading || state == ClusterStateLoadingSlow {
				lifecycle.SetState(clusterID, ClusterStateReady)
			}
		},
	}

	_, err := aggregate.Build(context.Background(), "namespaces", "cluster-a|")
	require.NoError(t, err)

	// Only the initial SetState should have fired, not a duplicate ready transition.
	events := getEvents()
	require.Len(t, events, 1)
	require.Equal(t, emittedEvent{"cluster-a", "ready", ""}, events[0])
}

func TestAggregateSnapshotServiceBuildReturnsErrorWhenClusterFails(t *testing.T) {
	services := map[string]*system.Subsystem{
		"cluster-a": {SnapshotService: stubSnapshotService{
			build: func(ctx context.Context, domain, scope string) (*refresh.Snapshot, error) {
				return nil, errorstatus.NewPermissionDenied(domain, "")
			},
		}},
	}
	aggregate := &aggregateSnapshotService{
		services: services,
	}

	snap, err := aggregate.Build(context.Background(), "namespaces", "cluster-a|")
	require.Error(t, err)
	require.True(t, errorstatus.IsPermissionDenied(err))
	require.Nil(t, snap)
}

func TestAggregateSnapshotServiceBuildReturnsErrorWhenClusterUnavailable(t *testing.T) {
	services := map[string]*system.Subsystem{
		"cluster-a": {SnapshotService: stubSnapshotService{
			build: func(ctx context.Context, domain, scope string) (*refresh.Snapshot, error) {
				return &refresh.Snapshot{Domain: domain, Scope: scope}, nil
			},
		}},
	}
	aggregate := &aggregateSnapshotService{
		services: services,
	}

	snap, err := aggregate.Build(context.Background(), "namespaces", "cluster-b|")
	require.Error(t, err)
	require.NotContains(t, err.Error(), "cluster-b")
	require.Equal(t, errorstatus.ReasonClusterNotReady, errorstatus.Classify(err).Reason)
	require.Nil(t, snap)
}

// A request without a cluster is the caller's mistake, not a cluster that is
// still starting.
func TestAggregateSnapshotServiceRejectsScopeWithoutACluster(t *testing.T) {
	aggregate := &aggregateSnapshotService{services: map[string]*system.Subsystem{}}
	_, err := aggregate.Build(context.Background(), "pods", "namespace:default")
	require.Equal(t, errorstatus.ReasonBadRequest, errorstatus.Classify(err).Reason)
}

// Pausing, resuming, or closing a cluster stops the reads its service is running. The
// caller still waits for an answer, so the service now in its place gives it, and the
// user sees no error.
func TestReadStoppedByAClusterChangeIsAnsweredByItsCurrentService(t *testing.T) {
	const scope = "cluster-a|"
	// newService answers with name, but its first read runs until it is stopped.
	newService := func(name string, blockFirst bool) (service *snapshot.Service, reading chan struct{}) {
		reading = make(chan struct{})
		blocked := blockFirst
		registry := domain.New()
		require.NoError(t, registry.Register(refresh.DomainConfig{
			Name: "object-details",
			BuildSnapshot: func(ctx context.Context, scope string) (*refresh.Snapshot, error) {
				if blocked {
					blocked = false
					close(reading)
					<-ctx.Done()
					return nil, ctx.Err()
				}
				return &refresh.Snapshot{Domain: "object-details", Scope: scope, Payload: name}, nil
			},
		}))
		meta := snapshot.ClusterMeta{ClusterID: "cluster-a", ClusterName: "a"}
		return snapshot.NewServiceWithPermissions(registry, nil, meta, nil), reading
	}
	serve := func(service *snapshot.Service) map[string]*system.Subsystem {
		return map[string]*system.Subsystem{"cluster-a": {SnapshotService: service}}
	}

	for _, test := range []struct {
		name   string
		change func(*aggregateSnapshotService, *snapshot.Service)
		want   string
		reason errorstatus.Reason
	}{
		{
			name:   "paused",
			change: func(_ *aggregateSnapshotService, old *snapshot.Service) { old.CancelInFlight() },
			want:   "old",
		},
		{
			name: "resumed",
			change: func(aggregate *aggregateSnapshotService, old *snapshot.Service) {
				replacement, _ := newService("new", false)
				aggregate.Update(serve(replacement))
				old.Retire()
			},
			want: "new",
		},
		{
			name:   "resuming, with no replacement yet",
			change: func(_ *aggregateSnapshotService, old *snapshot.Service) { old.Retire() },
			reason: errorstatus.ReasonClusterNotReady,
		},
		{
			name: "closed",
			change: func(aggregate *aggregateSnapshotService, old *snapshot.Service) {
				aggregate.Update(nil)
				old.Retire()
			},
			reason: errorstatus.ReasonClusterNotReady,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			old, reading := newService("old", true)
			aggregate := newAggregateSnapshotService(serve(old))
			go func() {
				<-reading
				test.change(aggregate, old)
			}()

			answer, err := aggregate.Build(context.Background(), "object-details", scope)

			if test.reason != "" {
				require.Error(t, err)
				require.Equal(t, test.reason, errorstatus.Classify(err).Reason)
				return
			}
			require.NoError(t, err)
			require.Equal(t, test.want, answer.Payload)
		})
	}
}

// A caller that gave up gets no second read.
func TestReadItsCallerCancelledIsNotRepeated(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	reads := 0
	aggregate := &aggregateSnapshotService{services: map[string]*system.Subsystem{
		"cluster-a": {SnapshotService: stubSnapshotService{build: func(ctx context.Context, _, _ string) (*refresh.Snapshot, error) {
			reads++
			cancel()
			return nil, ctx.Err()
		}}},
	}}

	_, err := aggregate.Build(ctx, "object-details", "cluster-a|")

	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, 1, reads)
}
