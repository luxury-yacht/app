package system

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"k8s.io/utils/ptr"

	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/ingest"
	"github.com/luxury-yacht/app/backend/refresh/permissions"
	"github.com/luxury-yacht/app/backend/refresh/resourcestream"
	"github.com/luxury-yacht/app/backend/refresh/snapshot"
)

// The Pod can settle first. An ancestor's view remains partial until the
// ReplicaSet LIST resolves the relationship and wakes the same selector.
func TestDeploymentPodsRecoverWhenTheReplicaSetListArrivesLate(t *testing.T) {
	server := newReflectorAPIServer(t)
	server.Create(t, replicaSetOwnedByDeployment("web-1", "web"))
	server.Create(t, ownedPod("", replicaSetOwner("web-1")))
	release := make(chan struct{})
	config := server.Config()
	config.WrapTransport = func(next http.RoundTripper) http.RoundTripper {
		return heldTransport{next: next, resource: "replicasets", release: release}
	}
	client, err := kubernetes.NewForConfig(config)
	require.NoError(t, err)
	h := newUnstartedReflectorHarness(t, server, "", func(cfg *Config) { cfg.KubernetesClient = client })
	h.subsystem.IngestManager.Start(h.ctx)
	scope := workloadScope("Deployment", "web")
	sub := h.subscribe(t, "pods", scope)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	before, err := h.subsystem.SnapshotService.Build(ctx, "pods", "c1|"+scope)
	require.NoError(t, err)
	page := before.Payload.(snapshot.PodSnapshot)
	require.Empty(t, page.Rows)
	require.Equal(t, snapshot.ResourceQueryPartial, page.Completeness)
	require.False(t, page.TotalIsExact)
	require.Len(t, page.Issues, 1)
	require.Equal(t, "ReplicaSet", page.Issues[0].Kind)
	close(release)
	h.awaitRows(t, sub, "pods", scope, []string{"web-1-abc"})
	after, err := h.subsystem.SnapshotService.Build(t.Context(), "pods", "c1|"+scope)
	require.NoError(t, err)
	page = after.Payload.(snapshot.PodSnapshot)
	require.Equal(t, snapshot.ResourceQueryComplete, page.Completeness)
	require.True(t, page.TotalIsExact)
	require.Empty(t, page.Issues)
}

// A controller's initial LIST can settle empty. No Pod change rings in
// that case, so the observed partial page must recheck its missing source.
func TestPodWatchClearsPendingAncestryAfterEmptyInitialList(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newIngestHarness(t)
		hub := &recordingHubManager{
			readiness: refresh.ResourceReadinessReady,
			readinessByGVR: map[schema.GroupVersionResource]refresh.ResourceReadiness{
				replicaSetGVR: refresh.ResourceReadinessPending,
			},
		}
		service := h.subsystem.SnapshotService.(*snapshot.Service)
		service.SetFeedHub(newIngestHub(hub))
		sub, err := h.subsystem.ResourceStream.WatchQuery(t.Context(), h.subsystem.SnapshotService, "pods", "c1|"+workloadScope("Deployment", "web"))
		require.NoError(t, err)
		defer sub.Cancel()
		next := func() snapshot.PodSnapshot {
			t.Helper()
			select {
			case update := <-sub.Updates:
				require.NotNil(t, update.Result)
				return update.Result.Payload.(snapshot.PodSnapshot)
			case <-time.After(6 * time.Second):
				t.Fatal("pending Deployment Pods page did not recover")
				return snapshot.PodSnapshot{}
			}
		}
		require.Len(t, next().Issues, 1)
		service.SetFeedHub(newIngestHub(&recordingHubManager{readiness: refresh.ResourceReadinessReady}))
		require.Empty(t, next().Issues)
		time.Sleep(10 * time.Second)
		synctest.Wait()
		require.Empty(t, sub.Updates)
	})
}

// Ownership may arrive after the Pods. A missing controller cannot make
// an ancestor's page look complete, or hold unrelated Pod reads hostage.
func TestPodPagesReportOnlyTheRequestedAncestorsPendingFeed(t *testing.T) {
	h := newIngestHarness(t, "team-a", "team-b")
	require.NoError(t, h.store(t, podGVR).Add(ownedPod("1", replicaSetOwner("web-1"))))
	hub := &recordingHubManager{
		readiness: refresh.ResourceReadinessReady,
		stores: map[schema.GroupVersionResource]*ingest.ProjectingStore{
			replicaSetGVR: h.store(t, replicaSetGVR), snapshot.JobGVR: h.store(t, snapshot.JobGVR),
		},
		partitions: map[schema.GroupVersionResource][]ingest.PartitionReadiness{
			replicaSetGVR: {
				{Namespace: "team-a", State: refresh.ResourceReadinessPending},
				{Namespace: "team-b", State: refresh.ResourceReadinessDegraded},
			},
		},
		readinessByGVR: map[schema.GroupVersionResource]refresh.ResourceReadiness{
			replicaSetGVR: refresh.ResourceReadinessDegraded, snapshot.JobGVR: refresh.ResourceReadinessDegraded,
		},
	}
	h.subsystem.SnapshotService.(*snapshot.Service).SetFeedHub(newIngestHub(hub))
	read := func(scope string) snapshot.PodSnapshot {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		result, err := h.subsystem.SnapshotService.Build(ctx, "pods", "c1|"+scope)
		require.NoError(t, err)
		return result.Payload.(snapshot.PodSnapshot)
	}
	direct := read(workloadScope("ReplicaSet", "web-1"))
	require.Len(t, direct.Rows, 1)
	require.Empty(t, direct.Issues)
	require.Empty(t, read("namespace:team-a").Issues)
	cron := read(cronJobScope("cleanup") + "?limit=10")
	require.Len(t, cron.Issues, 1)
	require.Equal(t, "Job", cron.Issues[0].Kind)
	deployment := workloadScope("Deployment", "web")
	pending := read(deployment)
	require.Empty(t, pending.Rows)
	require.Len(t, pending.Issues, 1)
	require.Equal(t, "ReplicaSet", pending.Issues[0].Kind)

	// An empty first list changes neither the Pod rows nor the aggregate
	// degraded state. The namespace's readiness alone must retire the page.
	hub.partitions[replicaSetGVR][0].State = refresh.ResourceReadinessReady
	require.Empty(t, read(deployment).Issues)
	hub.readinessByGVR[snapshot.JobGVR] = refresh.ResourceReadinessReady
	require.Empty(t, read(cronJobScope("cleanup")+"?limit=10").Issues)
}

// Some joins also supply stream projections or are checked at registration.
// Neither makes their first LIST a prerequisite for serving primary rows.
func TestOptionalJoinsDoNotDelayPrimaryTables(t *testing.T) {
	h := newIngestHarness(t)
	for _, tc := range []struct {
		domain, scope string
		source        schema.GroupVersionResource
	}{
		{"nodes", "c1|", podGVR},
		{"namespace-workloads", "c1|namespace:all", replicaSetGVR},
	} {
		t.Run(tc.domain, func(t *testing.T) {
			hub := &recordingHubManager{
				readiness:      refresh.ResourceReadinessReady,
				stores:         map[schema.GroupVersionResource]*ingest.ProjectingStore{tc.source: h.store(t, tc.source)},
				readinessByGVR: map[schema.GroupVersionResource]refresh.ResourceReadiness{tc.source: refresh.ResourceReadinessPending},
			}
			h.subsystem.SnapshotService.(*snapshot.Service).SetFeedHub(newIngestHub(hub))
			ctx, cancel := context.WithTimeout(t.Context(), 250*time.Millisecond)
			defer cancel()
			result, err := h.subsystem.SnapshotService.Build(ctx, tc.domain, tc.scope)
			require.NoError(t, err)
			switch page := result.Payload.(type) {
			case snapshot.NodeSnapshot:
				require.Len(t, page.Issues, 1)
				require.Equal(t, "Pod", page.Issues[0].Kind)
			case snapshot.NamespaceWorkloadsSnapshot:
				require.Len(t, page.Issues, 1)
				require.Equal(t, "ReplicaSet", page.Issues[0].Kind)
			}
		})
	}
}

// The same retained rows and page indexes can outlive a grant. Recheck
// both the Pod and the source of its inferred owner before scoping a page.
func TestRetainedPodPagesRecheckOwnershipAndRowsPerNamespace(t *testing.T) {
	h := newIngestHarness(t, "team-a", "team-b")
	require.NoError(t, h.store(t, replicaSetGVR).Add(replicaSetOwnedByDeployment("web-1", "web")))
	require.NoError(t, h.store(t, deploymentGVR).Add(teamDeployment("web")))
	require.NoError(t, h.store(t, nodeGVR).Add(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker"}}))
	pod := ownedPod("1", replicaSetOwner("web-1"))
	pod.Spec.NodeName = "worker"
	pod.Status.ContainerStatuses = []corev1.ContainerStatus{{Name: "app", RestartCount: 7}}
	require.NoError(t, h.store(t, podGVR).Add(pod))
	peer := ownedPod("2", nil)
	peer.Namespace, peer.Name, peer.UID = "team-b", "peer", "peer-uid"
	peer.Spec.NodeName = "worker"
	require.NoError(t, h.store(t, podGVR).Add(peer))

	read := func(denied, domain, scope string) any {
		t.Helper()
		checker := permissions.NewCheckerWithReview("c1", time.Minute, func(_ context.Context, _, resource, _, ns string) (bool, error) {
			return ns != "team-a" || resource != denied, nil
		})
		checker.SetScope([]string{"team-a", "team-b"}, scopedResourcePredicate())
		service := snapshot.NewServiceWithPermissions(h.subsystem.Registry, nil, h.subsystem.ClusterMeta, checker)
		service.SetFeedHub(NewCooledFeedHub())
		defer service.Retire()
		if domain != "cluster-overview" {
			scope += "?limit=10"
		}
		result, err := service.Build(t.Context(), domain, "c1|"+scope)
		require.NoError(t, err)
		return result.Payload
	}
	t.Run("visible owner and its scopes", func(t *testing.T) {
		owner := func(denied, wantUID string) string {
			page := read(denied, "pods", "namespace:team-a").(snapshot.PodSnapshot)
			require.Len(t, page.Rows, 1)
			// The renderer opens the owner by this identity even when a
			// separate GET is forbidden. Check the delivered row.
			wire, err := json.Marshal(page.Rows[0])
			require.NoError(t, err)
			var link struct {
				UID string `json:"ownerUid"`
			}
			require.NoError(t, json.Unmarshal(wire, &link))
			require.Equal(t, wantUID, link.UID)
			return page.Rows[0].OwnerKind
		}
		require.Equal(t, "Deployment", owner("", "deployment-uid"))
		require.Equal(t, "ReplicaSet", owner("replicasets", "rs-web-1"))
		require.Empty(t, read("replicasets", "pods", workloadScope("Deployment", "web")).(snapshot.PodSnapshot).Rows)
		require.Len(t, read("replicasets", "pods", workloadScope("ReplicaSet", "web-1")).(snapshot.PodSnapshot).Rows, 1)
		require.Equal(t, "Deployment", owner("", "deployment-uid"))
	})
	t.Run("namespace rows and counts", func(t *testing.T) {
		require.Len(t, read("", "pods", "namespace:all").(snapshot.PodSnapshot).Rows, 2)
		page := read("pods", "pods", "namespace:all").(snapshot.PodSnapshot)
		require.Len(t, page.Rows, 1)
		require.Equal(t, "team-b", page.Rows[0].Ref.Namespace)
		require.Equal(t, 1, page.TotalCount)
		require.Zero(t, page.HealthCounts["restarts"])
		require.Len(t, page.Issues, 1, "a frozen table must report the missing Pod partition")
		require.Equal(t, "Pod", page.Issues[0].Kind)
		require.Len(t, read("", "pods", "namespace:all").(snapshot.PodSnapshot).Rows, 2)
	})
	t.Run("node counts", func(t *testing.T) {
		node := func(denied string) snapshot.NodeSummary {
			page := read(denied, "nodes", "").(snapshot.NodeSnapshot)
			require.Len(t, page.Rows, 1)
			return page.Rows[0]
		}
		require.Equal(t, "2", node("").Pods)
		restricted := node("pods")
		require.Equal(t, "1", restricted.Pods)
		require.Zero(t, restricted.Restarts)
		require.Equal(t, int32(7), node("").Restarts)
	})
	t.Run("overview counts", func(t *testing.T) {
		overview := read("pods", "cluster-overview", "").(snapshot.ClusterOverviewSnapshot).Overview
		require.Equal(t, 1, overview.TotalPods)
		require.NoError(t, h.store(t, snapshot.EventGVR).Add(&corev1.Event{
			ObjectMeta: metav1.ObjectMeta{Name: "warning", Namespace: "team-a", UID: "event-id"},
			Type:       corev1.EventTypeWarning, LastTimestamp: metav1.Now(),
			InvolvedObject: corev1.ObjectReference{Kind: "Node", APIVersion: "v1", Name: "worker"},
		}))
		summary := func(denied string) snapshot.ClusterOverviewPayload {
			return read(denied, "cluster-overview", "").(snapshot.ClusterOverviewSnapshot).Overview
		}
		require.Equal(t, 1, summary("").TotalDeployments)
		require.Zero(t, summary("deployments").TotalDeployments)
		require.Len(t, summary("").RecentEvents, 1)
		require.Empty(t, summary("events").RecentEvents)
		require.Len(t, summary("").RecentEvents, 1)
	})
	for _, scope := range []string{"namespace:team-a", "namespace:all"} {
		t.Run("workload joins "+scope, func(t *testing.T) {
			restarts := func(denied string) int32 {
				page := read(denied, "namespace-workloads", scope).(snapshot.NamespaceWorkloadsSnapshot)
				require.Len(t, page.Rows, 1)
				return page.Rows[0].Restarts
			}
			require.Equal(t, int32(7), restarts(""))
			require.Zero(t, restarts("replicasets"))
			require.Equal(t, int32(7), restarts(""))
		})
	}
}

func TestRetainedPodsRequireCurrentClusterWideWatchForTheirResolvedOwner(t *testing.T) {
	h := newIngestHarness(t)
	require.NoError(t, h.store(t, replicaSetGVR).Add(replicaSetOwnedByDeployment("web-1", "web")))
	require.NoError(t, h.store(t, podGVR).Add(ownedPod("1", replicaSetOwner("web-1"))))
	owner := func(watch bool, reviewErr error) string {
		t.Helper()
		checker := permissions.NewCheckerWithReview("c1", time.Minute, func(_ context.Context, _, resource, verb, _ string) (bool, error) {
			if resource == "replicasets" && verb == "watch" {
				return watch, reviewErr
			}
			return true, nil
		})
		service := snapshot.NewServiceWithPermissions(h.subsystem.Registry, nil, h.subsystem.ClusterMeta, checker)
		service.SetFeedHub(NewCooledFeedHub())
		defer service.Retire()
		result, err := service.Build(t.Context(), "pods", "c1|namespace:all?limit=10")
		require.NoError(t, err)
		rows := result.Payload.(snapshot.PodSnapshot).Rows
		require.Len(t, rows, 1)
		return rows[0].OwnerKind
	}
	require.Equal(t, "Deployment", owner(true, nil))
	require.Equal(t, "ReplicaSet", owner(false, nil))
	require.Equal(t, "ReplicaSet", owner(false, context.DeadlineExceeded))
	require.Equal(t, "Deployment", owner(true, nil))
}

func replicaSetOwnedByDeployment(name, deployment string) *appsv1.ReplicaSet {
	return &appsv1.ReplicaSet{ObjectMeta: metav1.ObjectMeta{
		Namespace: "team-a", Name: name, UID: types.UID("rs-" + name),
		OwnerReferences: []metav1.OwnerReference{{
			APIVersion: "apps/v1", Kind: "Deployment", Name: deployment, UID: "deployment-uid", Controller: ptr.To(true),
		}},
	}}
}

// cronJobScope is the Pods view of a CronJob in team-a.
func cronJobScope(name string) string {
	return refresh.WorkloadSelector(refresh.ObjectScopeIdentity{
		Namespace: "team-a", GVK: batchv1.SchemeGroupVersion.WithKind("CronJob"), Name: name,
	}).String()
}

// The ReplicaSet reflector feeds the owner index the pod projection reads, so
// a Deployment's Pods view lists a pod created through the API, and the read
// its doorbell triggers shows it.
func TestReplicaSetReflectorPutsPodsInTheirDeploymentView(t *testing.T) {
	server := newReflectorAPIServer(t)
	h := newReflectorHarness(t, server, "")
	deployment := h.subscribe(t, "pods", workloadScope("Deployment", "web"))

	server.Create(t, replicaSetOwnedByDeployment("web-1", "web"))
	server.Create(t, ownedPod("", replicaSetOwner("web-1")))

	h.awaitRows(t, deployment, "pods", workloadScope("Deployment", "web"), []string{"web-1-abc"})
}

// Controller changes need to move the Pod between derived views even when its
// own watch stays silent. A relist can also remove that relationship.
func TestDeploymentPodsFollowReplicaSetReassignmentAndRelist(t *testing.T) {
	h := newIngestHarness(t)
	sets := h.store(t, replicaSetGVR)
	owner := replicaSetOwner("web-1")
	rs := replicaSetOwnedByDeployment(owner.Name, "web")
	rs.UID = owner.UID
	rs.ResourceVersion = "1"
	require.NoError(t, sets.Add(rs))
	require.NoError(t, h.store(t, podGVR).Add(ownedPod("2", owner)))
	web := workloadScope("Deployment", "web")
	api := workloadScope("Deployment", "api")
	require.Equal(t, []string{"web-1-abc"}, h.rowNames(t, "pods", web))
	oldScope := h.subscribe(t, "pods", web)
	newScope := h.subscribe(t, "pods", api)
	rs.OwnerReferences[0].Name = "api"
	rs.OwnerReferences[0].UID = "api-uid"
	rs.ResourceVersion = "3"
	require.NoError(t, sets.Update(rs))
	require.Positive(t, collect(newScope, 500*time.Millisecond))
	require.Positive(t, collect(oldScope, 100*time.Millisecond))
	require.Empty(t, h.rowNames(t, "pods", web))
	require.Equal(t, []string{"web-1-abc"}, h.rowNames(t, "pods", api))
	require.NoError(t, sets.Replace(nil, "4"))
	require.Positive(t, collect(newScope, 500*time.Millisecond))
	require.Empty(t, h.rowNames(t, "pods", api))
	require.Equal(t, []string{"web-1-abc"}, h.rowNames(t, "pods", workloadScope("ReplicaSet", "web-1")))
}

func TestPodNeverJoinsRecreatedReplicaSetByName(t *testing.T) {
	h := newIngestHarness(t)
	owner := replicaSetOwner("web-1")
	rs := replicaSetOwnedByDeployment(owner.Name, "replacement")
	rs.UID = "replacement-uid"
	require.NoError(t, h.store(t, replicaSetGVR).Add(rs))
	require.NoError(t, h.store(t, podGVR).Add(ownedPod("2", owner)))
	require.Empty(t, h.rowNames(t, "pods", workloadScope("Deployment", "replacement")))
}

func TestRecreatedDeploymentDoesNotInheritPodsUntilItsReplicaSetIsAdopted(t *testing.T) {
	const domain = "namespace-workloads"
	h := newIngestHarness(t)
	deployments, sets := h.store(t, deploymentGVR), h.store(t, replicaSetGVR)
	deployment := teamDeployment("web")
	rs := replicaSetOwnedByDeployment("web-1", deployment.Name)
	deployment.UID, deployment.ResourceVersion = rs.OwnerReferences[0].UID, "1"
	rs.ResourceVersion = "2"
	pod := ownedPod("3", replicaSetOwner(rs.Name))
	pod.Status.ContainerStatuses = []corev1.ContainerStatus{{Name: "app", RestartCount: 7}}
	require.NoError(t, deployments.Add(deployment))
	require.NoError(t, sets.Add(rs))
	require.NoError(t, h.store(t, podGVR).Add(pod))

	attached := "namespace:team-a?limit=10&facet.owners=" + url.QueryEscape(`["owner","Deployment","web","c1","apps","v1","team-a"]`)
	panel := workloadScope("Deployment", deployment.Name) + "?limit=10"
	assertWorkload := func(uid types.UID, restarts int32, wantPods []string) {
		t.Helper()
		for _, scope := range []string{"namespace:team-a", "namespace:all"} {
			page, err := h.subsystem.SnapshotService.Build(t.Context(), domain, "c1|"+scope+"?limit=10")
			require.NoError(t, err)
			rows := page.Payload.(snapshot.NamespaceWorkloadsSnapshot).Rows
			require.Len(t, rows, 1)
			require.Equal(t, string(uid), rows[0].Ref.UID)
			require.Equal(t, restarts, rows[0].Restarts, scope)
		}
		for _, scope := range []string{attached, panel} {
			require.Equal(t, wantPods, h.rowNames(t, "pods", scope+"&predicate.parentUid="+string(uid)), scope)
		}
	}
	assertWorkload(deployment.UID, 7, []string{pod.Name})
	require.NoError(t, deployments.Delete(deployment))
	replacement := deployment.DeepCopy()
	replacement.UID, replacement.ResourceVersion = "replacement-uid", "4"
	require.NoError(t, deployments.Add(replacement))
	assertWorkload(replacement.UID, 0, []string{})
	// A free-form owner filter still finds the owner reference written on the ReplicaSet.
	require.Equal(t, []string{pod.Name}, h.rowNames(t, "pods", attached))

	// The Pod and both controller names stay unchanged. Adoption must still
	// refresh the open page when only the ReplicaSet's owner UID changes.
	sub := h.subscribe(t, domain, "namespace:team-a")
	pods := h.subscribe(t, "pods", workloadScope("Deployment", replacement.Name))
	nested := h.subscribe(t, "pods", "namespace:team-a")
	rs.OwnerReferences[0].UID, rs.ResourceVersion = replacement.UID, "5"
	require.NoError(t, sets.Update(rs))
	for _, subscription := range []*resourcestream.Subscription{sub, pods, nested} {
		select {
		case <-subscription.Updates:
		case <-time.After(2 * time.Second):
			t.Fatal("no workload or Pods update after ReplicaSet adoption")
		}
	}
	assertWorkload(replacement.UID, 7, []string{pod.Name})

	rs.OwnerReferences[0].UID, rs.ResourceVersion = "", "6"
	require.NoError(t, sets.Update(rs))
	assertWorkload(replacement.UID, 0, []string{})
}

func TestPodsQueryChecksTheSelectedControllerUIDAtEachHop(t *testing.T) {
	h := newIngestHarness(t)
	rs := replicaSetOwnedByDeployment("web-1", "web")
	pod := ownedPod("1", replicaSetOwner(rs.Name))
	require.NoError(t, h.store(t, replicaSetGVR).Add(rs))
	require.NoError(t, h.store(t, podGVR).Add(pod))
	direct := workloadScope("ReplicaSet", rs.Name) + "?limit=10&predicate.parentUid="
	parent := workloadScope("Deployment", "web") + "?limit=10&predicate.parentUid="
	require.Equal(t, []string{pod.Name}, h.rowNames(t, "pods", direct+string(rs.UID)))
	require.Empty(t, h.rowNames(t, "pods", direct+string(rs.OwnerReferences[0].UID)))
	require.Empty(t, h.rowNames(t, "pods", parent+string(rs.UID)))

	pod.OwnerReferences[0].UID, pod.ResourceVersion = "", "2"
	require.NoError(t, h.store(t, podGVR).Update(pod))
	require.Empty(t, h.rowNames(t, "pods", direct+string(rs.UID)))
	require.Empty(t, h.rowNames(t, "pods", parent+string(rs.OwnerReferences[0].UID)))
	require.Equal(t, []string{pod.Name}, h.rowNames(t, "pods", workloadScope("ReplicaSet", rs.Name)))

	standalone := "namespace:team-a?limit=10&facet.owners=" + url.QueryEscape(`["pod","Pod","web-1-abc","c1","","v1","team-a"]`) + "&predicate.parentUid="
	pod.OwnerReferences, pod.ResourceVersion = nil, "3"
	require.NoError(t, h.store(t, podGVR).Update(pod))
	require.Empty(t, h.rowNames(t, "pods", standalone+"recreated"))
	require.Equal(t, []string{pod.Name}, h.rowNames(t, "pods", standalone+string(pod.UID)))
}

// A re-warm resumes each watch from its spilled resourceVersion and receives
// no ReplicaSet or Job events: both existed at the last list. Pods created
// afterwards must still resolve to their Deployment and CronJob from the
// restored owner indexes.
func TestRewarmWithoutOwnerChangesResolvesNewPodsToTheirControllers(t *testing.T) {
	server := newReflectorAPIServer(t)
	server.Create(t, replicaSetOwnedByDeployment("web-1", "web"))
	server.Create(t, &batchv1.Job{ObjectMeta: metav1.ObjectMeta{
		Namespace: "team-a", Name: "nightly-1", UID: "job-uid",
		OwnerReferences: []metav1.OwnerReference{{APIVersion: "batch/v1", Kind: "CronJob", Name: "nightly", UID: "cronjob-uid", Controller: ptr.To(true)}},
	}})
	before := newReflectorHarness(t, server, "")
	require.Eventually(t, func() bool {
		return len(before.subsystem.IngestManager.CatalogRows(snapshot.ReplicaSetGVR)) == 1 &&
			len(before.subsystem.IngestManager.CatalogRows(snapshot.JobGVR)) == 1
	}, 5*time.Second, 10*time.Millisecond)
	spill := t.TempDir()
	require.NoError(t, before.subsystem.IngestManager.SpillStores(spill))
	before.stop()

	after := newReflectorHarness(t, server, spill)
	deployment := after.subscribe(t, "pods", workloadScope("Deployment", "web"))
	cronJob := after.subscribe(t, "pods", cronJobScope("nightly"))
	server.Create(t, ownedPod("", replicaSetOwner("web-1")))
	server.Create(t, &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
		Namespace: "team-a", Name: "nightly-1-xyz", UID: "job-pod-uid",
		OwnerReferences: []metav1.OwnerReference{{APIVersion: "batch/v1", Kind: "Job", Name: "nightly-1", UID: "job-uid", Controller: ptr.To(true)}},
	}})

	after.awaitRows(t, deployment, "pods", workloadScope("Deployment", "web"), []string{"web-1-abc"})
	after.awaitRows(t, cronJob, "pods", cronJobScope("nightly"), []string{"nightly-1-xyz"})
}

// A re-warm whose spilled resourceVersion has expired relists instead of
// resuming. The relist must reach the owner index: a ReplicaSet created while
// the cluster was Cold resolves a pod created after the relist to its
// Deployment, with no later ReplicaSet event to heal the pod.
func TestRewarmAfterExpiredVersionRelistsTheOwnerIndex(t *testing.T) {
	server := newReflectorAPIServer(t)
	before := newReflectorHarness(t, server, "")
	server.Create(t, replicaSetOwnedByDeployment("web-1", "web"))
	require.Eventually(t, func() bool {
		return len(before.subsystem.IngestManager.CatalogRows(snapshot.ReplicaSetGVR)) == 1
	}, 5*time.Second, 10*time.Millisecond)
	spill := t.TempDir()
	require.NoError(t, before.subsystem.IngestManager.SpillStores(spill))
	before.stop()
	server.WatchGap(t, func() { server.Create(t, replicaSetOwnedByDeployment("api-1", "api")) })

	after := newReflectorHarness(t, server, spill)
	require.Eventually(t, func() bool {
		return len(after.subsystem.IngestManager.CatalogRows(snapshot.ReplicaSetGVR)) == 2
	}, 5*time.Second, 10*time.Millisecond, "the ReplicaSet store must relist")
	api := after.subscribe(t, "pods", workloadScope("Deployment", "api"))
	server.Create(t, ownedPod("", replicaSetOwner("api-1")))

	after.awaitRows(t, api, "pods", workloadScope("Deployment", "api"), []string{"web-1-abc"})
}
