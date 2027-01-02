package snapshot

import (
	"testing"
	"time"

	"github.com/luxury-yacht/app/backend/refresh/domainpermissions"
	"github.com/luxury-yacht/app/backend/refresh/ingest"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestAttentionShowsPodIPAllocationFailureWhenWarningEventsAreIgnored(t *testing.T) {
	now := time.Date(2026, time.December, 6, 23, 0, 0, 0, time.UTC)
	meta := ClusterMeta{ClusterID: "cluster-a"}
	index, podSink, eventSink := podIPAllocationAttentionFixture(t, meta, now)
	pod, event := podIPAllocationFailureFixture(now)

	eventSink.UpsertBundle(eventBundleOf(t, meta, event))
	require.Empty(t, index.Snapshot(), "an Event alone does not prove a current Pod is blocked")
	podSink.UpsertBundle(podIPAllocationPodBundle(t, meta, pod))

	rows := index.Snapshot()
	require.Len(t, rows, 1)
	require.Equal(t, "Pod", rows[0].Ref.Kind)
	require.Equal(t, string(pod.UID), rows[0].Ref.UID)
	require.Equal(t, AttentionSeverityError, rows[0].Severity)
	assertPodIPAllocationFailure(t, index, true)
	for _, cause := range rows[0].Causes {
		if cause.Type == "pod-ip-allocation-failed" {
			require.Contains(t, cause.Message, pod.Spec.NodeName)
			require.Contains(t, cause.Message, "StatefulSet argocd-redis-ha-server")
		}
	}
}

func TestAttentionPodFailureOnlyNamesTheControllerReportedByThePod(t *testing.T) {
	now := time.Now()
	meta := ClusterMeta{ClusterID: "cluster-a"}
	index, podSink, eventSink := podIPAllocationAttentionFixture(t, meta, now)
	pod, event := podIPAllocationFailureFixture(now)
	pod.OwnerReferences[0].Kind, pod.OwnerReferences[0].Name = "ReplicaSet", "replicaset-1"
	bundle, changed := derivePodController(podIPAllocationPodBundle(t, meta, pod), podController{
		sourceUID: "workload-uid", apiVersion: "apps/v1", kind: "Deployment", name: "private-deployment",
	})
	require.True(t, changed)
	podSink.UpsertBundle(bundle)
	eventSink.UpsertBundle(eventBundleOf(t, meta, event))

	// The retained finding must remain useful with just Pod and Event access.
	builder := ClusterAttentionBuilder{index: index, sources: clusterAttentionSources(ClusterAttentionPermissions{
		IncludePods: true, IncludeEvents: true,
	})}
	ctx := domainpermissions.WithAllowedResources(WithClusterMeta(t.Context(), meta), clusterAttentionDomainName,
		domainpermissions.AllowedResources{"core/pods": true, "core/events": true})
	page, err := builder.Build(ctx, "cluster-a|?limit=10")
	require.NoError(t, err)
	rows := page.Payload.(ClusterAttentionSnapshot).Rows
	require.Len(t, rows, 1)
	require.Contains(t, attentionCauseTypes(rows[0].Causes), string(attentionSignalPodIPAllocationFailed))
	for _, cause := range rows[0].Causes {
		if cause.Type == string(attentionSignalPodIPAllocationFailed) {
			require.NotContains(t, cause.Message, "private-deployment")
			require.Contains(t, cause.Message, pod.OwnerReferences[0].Name)
		}
	}
}

func TestAttentionOrdersMixedSeverityCausesWithinOneRow(t *testing.T) {
	now := time.Date(2026, time.December, 6, 23, 0, 0, 0, time.UTC)
	meta := ClusterMeta{ClusterID: "cluster-a"}
	index, podSink, eventSink := podIPAllocationAttentionFixture(t, meta, now)
	pod, event := podIPAllocationFailureFixture(now)
	pod.CreationTimestamp = metav1.NewTime(now.Add(-2 * time.Minute))
	pod.Status.ContainerStatuses = []corev1.ContainerStatus{{Name: "redis", RestartCount: 2}}
	podSink.UpsertBundle(podIPAllocationPodBundle(t, meta, pod))
	eventSink.UpsertBundle(eventBundleOf(t, meta, event))

	rows := index.Snapshot()
	require.Len(t, rows, 1)
	var severities []AttentionSeverity
	for _, cause := range rows[0].Causes {
		severities = append(severities, cause.Severity)
	}
	require.Equal(t, []AttentionSeverity{
		AttentionSeverityError, AttentionSeverityWarning, AttentionSeverityWarning, AttentionSeverityInfo,
	}, severities)
	require.Equal(t, []string{
		"pod-ip-allocation-failed", "pod-unhealthy", "restarts", "pod-not-ready",
	}, attentionCauseTypes(rows[0].Causes))
}

func TestAttentionClearsPodIPAllocationFailureOnIPAssignmentOrReplacement(t *testing.T) {
	now := time.Date(2026, time.December, 6, 23, 0, 0, 0, time.UTC)
	meta := ClusterMeta{ClusterID: "cluster-a"}
	index, podSink, eventSink := podIPAllocationAttentionFixture(t, meta, now)
	pod, event := podIPAllocationFailureFixture(now)
	podSink.UpsertBundle(podIPAllocationPodBundle(t, meta, pod))
	eventSink.UpsertBundle(eventBundleOf(t, meta, event))
	assertPodIPAllocationFailure(t, index, true)

	// The Pod can still be Pending while an init container runs after networking succeeds.
	starting := pod.DeepCopy()
	starting.Status.PodIP = "192.0.2.10"
	podSink.UpsertBundle(podIPAllocationPodBundle(t, meta, starting))
	assertPodIPAllocationFailure(t, index, false)

	replacement := pod.DeepCopy()
	replacement.UID = "replacement-pod-uid"
	podSink.UpsertBundle(podIPAllocationPodBundle(t, meta, replacement))
	assertPodIPAllocationFailure(t, index, false)
	require.Equal(t, string(replacement.UID), index.Snapshot()[0].Ref.UID)
}

func TestAttentionPodIPAllocationFindingFollowsEventLifetime(t *testing.T) {
	now := time.Date(2026, time.December, 6, 23, 0, 0, 0, time.UTC)
	meta := ClusterMeta{ClusterID: "cluster-a"}
	index, podSink, eventSink := podIPAllocationAttentionFixture(t, meta, now)
	pod, event := podIPAllocationFailureFixture(now)
	podSink.UpsertBundle(podIPAllocationPodBundle(t, meta, pod))
	eventSink.UpsertBundle(eventBundleOf(t, ClusterMeta{ClusterID: "cluster-b"}, event))
	assertPodIPAllocationFailure(t, index, false)

	otherFailure := event.DeepCopy()
	otherFailure.Name = "other-sandbox-failure"
	otherFailure.UID = "other-event-uid"
	otherFailure.Message = "Failed to create pod sandbox: network plugin is not initialized"
	eventSink.UpsertBundle(eventBundleOf(t, meta, otherFailure))
	assertPodIPAllocationFailure(t, index, false)

	matching := eventBundleOf(t, meta, event)
	eventSink.UpsertBundle(matching)
	assertPodIPAllocationFailure(t, index, true)
	eventSink.ReplaceBundles([]ingest.Bundle{eventBundleOf(t, meta, otherFailure)})
	assertPodIPAllocationFailure(t, index, false)

	eventSink.UpsertBundle(matching)
	assertPodIPAllocationFailure(t, index, true)
	index.EvaluateDue(now.Add(attentionEventLookback))
	assertPodIPAllocationFailure(t, index, false)
}

func TestAttentionPodIPAllocationFindingRebuildsAfterSpill(t *testing.T) {
	now := time.Date(2026, time.December, 6, 23, 0, 0, 0, time.UTC)
	meta := ClusterMeta{ClusterID: "cluster-a"}
	index, podSink, eventSink := podIPAllocationAttentionFixture(t, meta, now)
	pod, event := podIPAllocationFailureFixture(now)
	podBundle := podIPAllocationPodBundle(t, meta, pod)
	eventBundle := eventBundleOf(t, meta, event)
	podSink.UpsertBundle(podBundle)
	eventSink.UpsertBundle(eventBundle)
	assertPodIPAllocationFailure(t, index, true)
	spillPath := t.TempDir() + "/attention.spill"
	require.NoError(t, index.SpillTo(spillPath))

	for _, rewarm := range []struct {
		name   string
		after  time.Duration
		active bool
	}{
		{name: "live event", after: time.Hour, active: true},
		{name: "expired event", after: attentionEventLookback},
	} {
		t.Run(rewarm.name, func(t *testing.T) {
			restored, restoredPods, restoredEvents := podIPAllocationAttentionFixture(t, meta, now.Add(rewarm.after))
			require.NoError(t, restored.RestoreFrom(spillPath))
			restoredPods.SeedBundles([]ingest.Bundle{podBundle})
			restoredEvents.SeedBundles([]ingest.Bundle{eventBundle})
			assertPodIPAllocationFailure(t, restored, rewarm.active)
		})
	}
}

func podIPAllocationAttentionFixture(t *testing.T, meta ClusterMeta, now time.Time) (*clusterAttentionIndex, attentionBundleSink, attentionBundleSink) {
	t.Helper()
	index := newTestAttentionIndex(meta, func() time.Time { return now })
	t.Cleanup(index.stopForTest)
	index.SetIgnoreRules(AttentionIgnoreRules{GlobalFindingTypes: []string{"warning-event"}})
	podSink := attentionBundleSink{index: index, owner: PodGVR.String(), source: attentionSourcePod}
	eventSink := attentionBundleSink{index: index, owner: EventGVR.String(), source: attentionSourceEvent}
	index.registerOwnerKind(podSink.owner, "Pod")
	index.registerOwnerKind(eventSink.owner, "Event")
	return index, podSink, eventSink
}

func assertPodIPAllocationFailure(t *testing.T, index *clusterAttentionIndex, active bool) {
	t.Helper()
	rows := index.Snapshot()
	require.Len(t, rows, 1)
	require.Equal(t, "Pod", rows[0].Ref.Kind)
	if active {
		require.Contains(t, attentionCauseTypes(rows[0].Causes), "pod-ip-allocation-failed")
		return
	}
	require.NotContains(t, attentionCauseTypes(rows[0].Causes), "pod-ip-allocation-failed")
}

func podIPAllocationPodBundle(t *testing.T, meta ClusterMeta, pod *corev1.Pod) ingest.Bundle {
	t.Helper()
	raw, err := NewPodIngestProjector(meta)(pod)
	require.NoError(t, err)
	return raw.(ingest.Bundle)
}

func podIPAllocationFailureFixture(now time.Time) (*corev1.Pod, *corev1.Event) {
	event := &corev1.Event{
		ObjectMeta: metav1.ObjectMeta{Namespace: "argocd", Name: "argocd-redis-ha-server-2.abcd", UID: "event-uid"},
		InvolvedObject: corev1.ObjectReference{
			APIVersion: "v1", Kind: "Pod", Namespace: "argocd", Name: "argocd-redis-ha-server-2", UID: "pod-uid",
		},
		Type: corev1.EventTypeWarning, Reason: "FailedCreatePodSandBox",
		Message:       `(combined from similar events): Failed to create pod sandbox: failed to setup network for sandbox: plugin type="aws-cni" name="aws-cni" failed (add): add cmd: failed to assign an IP address to container`,
		LastTimestamp: metav1.NewTime(now.Add(-time.Minute)),
	}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: "argocd", Name: "argocd-redis-ha-server-2", UID: "pod-uid",
			CreationTimestamp: metav1.NewTime(now.Add(-time.Hour)),
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: "apps/v1", Kind: "StatefulSet", Name: "argocd-redis-ha-server", UID: "workload-uid", Controller: new(true),
			}},
		},
		Spec:   corev1.PodSpec{NodeName: "worker-a", Containers: []corev1.Container{{Name: "redis"}}},
		Status: corev1.PodStatus{Phase: corev1.PodPending},
	}
	return pod, event
}
