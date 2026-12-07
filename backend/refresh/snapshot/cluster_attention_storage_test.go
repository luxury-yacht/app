package snapshot

import (
	"testing"
	"time"

	"github.com/luxury-yacht/app/backend/objectcatalog"
	"github.com/luxury-yacht/app/backend/resources/persistentvolumeclaim"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestAttentionExplainsPodVolumeFailureUntilStartupSucceeds(t *testing.T) {
	now := time.Now()
	meta := ClusterMeta{ClusterID: "cluster-a"}
	index, podSink, eventSink := podIPAllocationAttentionFixture(t, meta, now)
	pod, event := podIPAllocationFailureFixture(now)
	event.Reason, event.Message = "FailedMount", "MountVolume failed for cache: disk unavailable"
	podSink.UpsertBundle(podIPAllocationPodBundle(t, meta, pod))
	eventSink.UpsertBundle(eventBundleOf(t, meta, event))
	rows := index.Snapshot()
	require.Len(t, rows, 1)
	require.Contains(t, attentionCauseTypes(rows[0].Causes), "pod-volume-setup-failed")
	require.Contains(t, attentionCauseMessages(rows[0].Causes), event.Message)

	pod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReadyToStartContainers, Status: corev1.ConditionTrue}}
	podSink.UpsertBundle(podIPAllocationPodBundle(t, meta, pod))
	require.NotContains(t, attentionCauseTypes(index.Snapshot()[0].Causes), "pod-volume-setup-failed")
}

func TestAttentionDistinguishesVolumeProvisioningFailureFromAnExpectedWait(t *testing.T) {
	now := time.Now()
	meta := ClusterMeta{ClusterID: "cluster-a"}
	index, _, eventSink := podIPAllocationAttentionFixture(t, meta, now)
	pvc := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Namespace: "apps", Name: "data", UID: "pvc-uid"},
		Status:     corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimPending},
	}
	project := func() {
		index.ReplaceReportedStatuses([]objectcatalog.ReportedStatus{attentionControllerStatus(t, meta, persistentvolumeclaim.Identity, pvc)})
	}
	project()
	event := &corev1.Event{
		ObjectMeta:     metav1.ObjectMeta{Namespace: pvc.Namespace, Name: "data.1", UID: "event-uid"},
		InvolvedObject: corev1.ObjectReference{APIVersion: "v1", Kind: "PersistentVolumeClaim", Namespace: pvc.Namespace, Name: pvc.Name, UID: pvc.UID},
		Type:           corev1.EventTypeNormal, Reason: "WaitForFirstConsumer", Message: "waiting for first consumer",
		LastTimestamp: metav1.NewTime(now.Add(-time.Second)),
	}
	eventSink.UpsertBundle(eventBundleOf(t, meta, event))
	require.Empty(t, index.Snapshot())

	event.Type, event.Reason, event.Message = corev1.EventTypeWarning, "ProvisioningFailed", "provisioning failed: backend unavailable"
	eventSink.UpsertBundle(eventBundleOf(t, meta, event))
	rows := index.Snapshot()
	require.Len(t, rows, 1)
	require.Equal(t, "PersistentVolumeClaim", rows[0].Ref.Kind)
	require.Contains(t, attentionCauseTypes(rows[0].Causes), "pvc-provisioning-failed")

	pvc.Status.Phase = corev1.ClaimBound
	project()
	require.Empty(t, index.Snapshot())
}
