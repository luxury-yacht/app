package system

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	"github.com/luxury-yacht/app/backend/refresh/resourcestream"
	"github.com/luxury-yacht/app/backend/refresh/snapshot"
)

// awaitPage reads a domain's page after each ring on sub until done accepts it.
func awaitPage[T any](t *testing.T, h *reflectorHarness, sub *resourcestream.Subscription, domainName, scope string, done func(T) bool) {
	t.Helper()
	deadline := time.After(10 * time.Second)
	var last T
	for {
		select {
		case <-sub.Updates:
			snap, err := h.subsystem.SnapshotService.Build(t.Context(), domainName, "c1|"+scope)
			require.NoError(t, err)
			last = snap.Payload.(T)
			if done(last) {
				return
			}
		case <-deadline:
			t.Fatalf("%s %s: no ring was followed by the expected page (last read %+v)", domainName, scope, last)
		}
	}
}

func teamDeployment(name string) *appsv1.Deployment {
	return &appsv1.Deployment{
		TypeMeta:   metav1.TypeMeta{APIVersion: "apps/v1", Kind: "Deployment"},
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "team-a"},
		Spec:       appsv1.DeploymentSpec{Replicas: ptr.To(int32(1)), Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": name}}},
	}
}

// An open Workloads page follows creates, deletes, and the pods of the
// workloads it lists while the watch stays healthy, with no relist.
func TestWorkloadsPageFollowsWatchChanges(t *testing.T) {
	const page = "namespace:team-a?limit=50&sort=name&sortDirection=asc"
	server := newReflectorAPIServer(t)
	server.Create(t, teamDeployment("web"))
	h := newReflectorHarness(t, server, "")
	sub := h.subscribe(t, "namespace-workloads", "namespace:team-a")
	require.Eventually(t, func() bool { return len(h.rowNames(t, "namespace-workloads", page)) == 1 }, 5*time.Second, 10*time.Millisecond)

	server.Create(t, teamDeployment("api"))
	h.awaitRows(t, sub, "namespace-workloads", page, []string{"api", "web"})

	server.Delete(t, teamDeployment("web"))
	h.awaitRows(t, sub, "namespace-workloads", page, []string{"api"})

	restarted := ownedPod("", &metav1.OwnerReference{APIVersion: "apps/v1", Kind: "Deployment", Name: "api", Controller: ptr.To(true)})
	restarted.Status = corev1.PodStatus{Phase: corev1.PodRunning, ContainerStatuses: []corev1.ContainerStatus{{Name: "app", RestartCount: 7}}}
	server.Create(t, restarted)
	awaitPage(t, h, sub, "namespace-workloads", page, func(p snapshot.NamespaceWorkloadsSnapshot) bool {
		return len(p.Rows) == 1 && p.Rows[0].Restarts == 7
	})
}

// An open Nodes page follows a cordon and the pods scheduled to a node.
func TestNodesPageFollowsWatchChanges(t *testing.T) {
	const page = "?limit=50&sort=name&sortDirection=asc"
	node := func(cordoned bool) *corev1.Node {
		return &corev1.Node{
			TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Node"},
			ObjectMeta: metav1.ObjectMeta{Name: "node-1"},
			Spec:       corev1.NodeSpec{Unschedulable: cordoned},
		}
	}
	server := newReflectorAPIServer(t)
	server.Create(t, node(false))
	h := newReflectorHarness(t, server, "")
	sub := h.subscribe(t, "nodes", "")
	require.Eventually(t, func() bool { return len(h.rowNames(t, "nodes", page)) == 1 }, 5*time.Second, 10*time.Millisecond)

	server.Update(t, node(true))
	awaitPage(t, h, sub, "nodes", page, func(p snapshot.NodeSnapshot) bool {
		return len(p.Rows) == 1 && p.Rows[0].Unschedulable
	})

	server.Create(t, &corev1.Pod{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
		ObjectMeta: metav1.ObjectMeta{Name: "db-0", Namespace: "team-a"},
		Spec:       corev1.PodSpec{NodeName: "node-1", Containers: []corev1.Container{{Name: "db"}}},
		Status:     corev1.PodStatus{Phase: corev1.PodRunning, ContainerStatuses: []corev1.ContainerStatus{{Name: "db", RestartCount: 7}}},
	})
	awaitPage(t, h, sub, "nodes", page, func(p snapshot.NodeSnapshot) bool {
		return len(p.Rows) == 1 && p.Rows[0].Restarts == 7
	})
}

// The last reader releases the result, even when a renderer with the same
// cluster, selector and page immediately replaces it inside the cache TTL.
func TestStorageQueryLifetimeAcrossWindows(t *testing.T) {
	const domain = "cluster-storage"
	const page = "?limit=2&sort=name&sortDirection=asc"
	server := newReflectorAPIServer(t)
	volume := func(name string) *corev1.PersistentVolume {
		return &corev1.PersistentVolume{
			TypeMeta:   metav1.TypeMeta{Kind: "PersistentVolume", APIVersion: "v1"},
			ObjectMeta: metav1.ObjectMeta{Name: name},
		}
	}
	server.Create(t, volume("data"))
	h := newReflectorHarness(t, server, "")
	a := h.subscribe(t, domain, "")
	b := h.subscribe(t, domain, "")
	require.Eventually(t, func() bool { return len(h.rowNames(t, domain, page)) == 1 }, 5*time.Second, 10*time.Millisecond)
	read := func() uint64 {
		result, err := h.subsystem.SnapshotService.Build(t.Context(), domain, "c1|"+page)
		require.NoError(t, err)
		return result.Sequence
	}
	shared := read()
	a.Cancel()
	require.Equal(t, shared, read())
	server.Create(t, volume("archive"))
	h.awaitRows(t, b, domain, page, []string{"archive", "data"})
	updated := read()
	require.Greater(t, updated, shared)
	require.Equal(t, []string{"archive"}, h.rowNames(t, domain, "?limit=1&sort=name&sortDirection=asc"))
	b.Cancel()
	c := h.subscribe(t, domain, "")
	require.Greater(t, read(), updated)
	server.Delete(t, volume("data"))
	h.awaitRows(t, c, domain, page, []string{"archive"})
}
