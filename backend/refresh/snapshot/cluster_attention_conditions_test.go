package snapshot

import (
	"testing"
	"time"

	"github.com/luxury-yacht/app/backend/refresh/ingest"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestAttentionExplainsUnschedulablePodsWithoutWarningEvents(t *testing.T) {
	now := time.Now()
	meta := ClusterMeta{ClusterID: "cluster-a"}
	index, podSink, _ := podIPAllocationAttentionFixture(t, meta, now)
	pod, _ := podIPAllocationFailureFixture(now)
	pod.Spec.NodeName = ""
	pod.Status.Conditions = []corev1.PodCondition{{
		Type: corev1.PodScheduled, Status: corev1.ConditionFalse, Reason: corev1.PodReasonUnschedulable,
		Message: "0/2 nodes are available: 2 Insufficient cpu",
	}}
	podSink.UpsertBundle(podIPAllocationPodBundle(t, meta, pod))
	rows := index.Snapshot()
	require.Len(t, rows, 1)
	require.Contains(t, attentionCauseTypes(rows[0].Causes), "pod-unschedulable")
	require.Contains(t, attentionCauseMessages(rows[0].Causes), pod.Status.Conditions[0].Message)

	pod.Status.Conditions[0].Reason = corev1.PodReasonSchedulingGated
	podSink.UpsertBundle(podIPAllocationPodBundle(t, meta, pod))
	require.NotContains(t, attentionCauseTypes(index.Snapshot()[0].Causes), "pod-unschedulable")
	pod.Spec.NodeName = "worker-a"
	pod.Status.Conditions[0].Status = corev1.ConditionTrue
	podSink.UpsertBundle(podIPAllocationPodBundle(t, meta, pod))
	require.NotContains(t, attentionCauseTypes(index.Snapshot()[0].Causes), "pod-unschedulable")
}

func TestAttentionShowsNodePressureWhileNodeIsReady(t *testing.T) {
	meta := ClusterMeta{ClusterID: "cluster-a"}
	index := newTestAttentionIndex(meta, time.Now)
	t.Cleanup(index.stopForTest)
	sink := attentionBundleSink{index: index, owner: NodeGVR.String(), source: attentionSourceNode}
	project := NewNodeIngestProjector(meta)
	node := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "worker-a", UID: "node-uid"},
		Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{
			{Type: corev1.NodeReady, Status: corev1.ConditionTrue},
			{Type: corev1.NodeDiskPressure, Status: corev1.ConditionTrue},
			{Type: corev1.NodeMemoryPressure, Status: corev1.ConditionTrue},
			{Type: corev1.NodePIDPressure, Status: corev1.ConditionFalse},
			{Type: corev1.NodeNetworkUnavailable, Status: corev1.ConditionTrue},
		}},
	}
	bundle, err := project(node)
	require.NoError(t, err)
	sink.UpsertBundle(bundle.(ingest.Bundle))
	rows := index.Snapshot()
	require.Len(t, rows, 1)
	require.Equal(t, "Ready", rows[0].Status)
	require.ElementsMatch(t, []string{"node-disk-pressure", "node-memory-pressure", "node-network-unavailable"}, attentionCauseTypes(rows[0].Causes))

	node.Status.Conditions = node.Status.Conditions[:1]
	bundle, err = project(node)
	require.NoError(t, err)
	sink.UpsertBundle(bundle.(ingest.Bundle))
	require.Empty(t, index.Snapshot())
}
