package system

import (
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	authorizationv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// A re-warm restores the spill written before the identity lost access to a
// namespace. Nothing will relist that namespace, so its restored rows must not
// be served: not by a table fed from a maintained store (Pods, Events), a view fed
// from the ingest stores (Best Practices), or one with its own spill
// (Attention).
func TestRewarmServesNothingFromNamespacesNoLongerListable(t *testing.T) {
	server := newReflectorAPIServer(t)
	for _, name := range []string{"team-a", "team-b"} {
		server.Create(t, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}})
		server.Create(t, &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name + "-pod", Namespace: name},
			Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: "app:1.0"}}}})
		deployment := replicatedDeployment(name+"-web", 3)
		deployment.Namespace = name
		server.Create(t, deployment)
		// Normal Events, so they are table rows but not Attention findings.
		server.Create(t, &corev1.Event{ObjectMeta: metav1.ObjectMeta{Name: name + "-pod.1", Namespace: name},
			InvolvedObject: corev1.ObjectReference{APIVersion: "v1", Kind: "Pod", Namespace: name, Name: name + "-pod"},
			Reason:         "Pulled", Type: corev1.EventTypeNormal, LastTimestamp: metav1.Now()})
		server.Create(t, &corev1.Event{ObjectMeta: metav1.ObjectMeta{Name: name + "-node.1", Namespace: name},
			InvolvedObject: corev1.ObjectReference{APIVersion: "v1", Kind: "Node", Name: "node-a"},
			Reason:         "Starting", Type: corev1.EventTypeNormal, LastTimestamp: metav1.Now()})
	}
	scoped := func(cfg *Config) { cfg.AllowedNamespaces = []string{"team-a", "team-b"} }
	before := newReflectorHarness(t, server, "", scoped)
	require.Eventually(t, func() bool {
		return slices.Equal([]string{"team-a-pod", "team-b-pod"}, before.rowNames(t, "pods", "namespace:all")) &&
			slices.Equal([]string{"team-a-pod.1", "team-b-pod.1"}, before.rowNames(t, "namespace-events", "namespace:all")) &&
			slices.Equal([]string{"team-a-node.1", "team-b-node.1"}, before.rowNames(t, "cluster-events", "")) &&
			// The bare pods have no controller to recreate them, so they are findings too.
			slices.Equal([]string{"team-a-pod", "team-a-web", "team-b-pod", "team-b-web"}, before.rowNames(t, "cluster-best-practices", "")) &&
			// No pod reports Ready, so every object is an Attention finding.
			slices.Equal([]string{"Deployment/team-a-web", "Deployment/team-b-web", "Pod/team-a-pod", "Pod/team-b-pod"}, sortedAttention(t, before))
	}, 5*time.Second, 20*time.Millisecond)
	spill := before.spill(t)

	server.Allow(func(attrs authorizationv1.ResourceAttributes) bool {
		return attrs.Group != "metrics.k8s.io" && attrs.Namespace != "team-a"
	})
	after := newUnstartedReflectorHarness(t, server, spill, scoped)
	// A published generation serves before its manager's asynchronous Start
	// runs, so the restore itself must leave nothing from team-a.
	assertServesOnlyTeamB := func(when string) {
		t.Helper()
		require.Equal(t, []string{"team-b-pod"}, after.rowNames(t, "pods", "namespace:all"), when)
		require.Equal(t, []string{"team-b-pod.1"}, after.rowNames(t, "namespace-events", "namespace:all"), when)
		require.Equal(t, []string{"team-b-node.1"}, after.rowNames(t, "cluster-events", ""), when)
		require.Equal(t, []string{"team-b-pod", "team-b-web"}, after.rowNames(t, "cluster-best-practices", ""), when)
		require.Equal(t, []string{"Deployment/team-b-web", "Pod/team-b-pod"}, sortedAttention(t, after), when)
	}
	assertServesOnlyTeamB("before Start")
	after.start(t)
	assertServesOnlyTeamB("after Start")
}

func sortedAttention(t *testing.T, h *reflectorHarness) []string {
	t.Helper()
	names := attentionRefNames(t, h)
	slices.Sort(names)
	return names
}
