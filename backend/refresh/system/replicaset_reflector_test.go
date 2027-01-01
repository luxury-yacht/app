package system

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"

	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/permissions"
	"github.com/luxury-yacht/app/backend/refresh/snapshot"
)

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
		owner := func(denied string) string {
			page := read(denied, "pods", "namespace:team-a").(snapshot.PodSnapshot)
			require.Len(t, page.Rows, 1)
			return page.Rows[0].OwnerKind
		}
		require.Equal(t, "Deployment", owner(""))
		require.Equal(t, "ReplicaSet", owner("replicasets"))
		require.Empty(t, read("replicasets", "pods", workloadScope("Deployment", "web")).(snapshot.PodSnapshot).Rows)
		require.Len(t, read("replicasets", "pods", workloadScope("ReplicaSet", "web-1")).(snapshot.PodSnapshot).Rows, 1)
		require.Equal(t, "Deployment", owner(""))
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

	assertRestarts := func(uid types.UID, restarts int32) {
		t.Helper()
		for _, scope := range []string{"namespace:team-a", "namespace:all"} {
			page, err := h.subsystem.SnapshotService.Build(t.Context(), domain, "c1|"+scope+"?limit=10")
			require.NoError(t, err)
			rows := page.Payload.(snapshot.NamespaceWorkloadsSnapshot).Rows
			require.Len(t, rows, 1)
			require.Equal(t, string(uid), rows[0].Ref.UID)
			require.Equal(t, restarts, rows[0].Restarts, scope)
		}
	}
	assertRestarts(deployment.UID, 7)
	require.NoError(t, deployments.Delete(deployment))
	replacement := deployment.DeepCopy()
	replacement.UID, replacement.ResourceVersion = "replacement-uid", "4"
	require.NoError(t, deployments.Add(replacement))
	assertRestarts(replacement.UID, 0)

	// The Pod and both controller names stay unchanged. Adoption must still
	// refresh the open page when only the ReplicaSet's owner UID changes.
	sub := h.subscribe(t, domain, "namespace:team-a")
	rs.OwnerReferences[0].UID, rs.ResourceVersion = replacement.UID, "5"
	require.NoError(t, sets.Update(rs))
	select {
	case <-sub.Updates:
		assertRestarts(replacement.UID, 7)
	case <-time.After(2 * time.Second):
		t.Fatal("no workload update after ReplicaSet adoption")
	}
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
