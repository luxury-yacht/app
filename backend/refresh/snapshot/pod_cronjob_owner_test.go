package snapshot

import (
	"testing"
	"time"

	"github.com/luxury-yacht/app/backend/kind/streamrows"
	"github.com/luxury-yacht/app/backend/refresh/ingest"
	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func cronJobOwnedJob() *batchv1.Job {
	return &batchv1.Job{ObjectMeta: metav1.ObjectMeta{
		Namespace: "batch",
		Name:      "nightly-29123456",
		OwnerReferences: []metav1.OwnerReference{{
			APIVersion: "batch/v1",
			Kind:       "CronJob",
			Name:       "nightly",
			Controller: ptrBool(true),
		}},
	}}
}

func jobOwnedPod() *corev1.Pod {
	return &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
		Namespace: "batch",
		Name:      "nightly-29123456-abcde",
		OwnerReferences: []metav1.OwnerReference{{
			APIVersion: "batch/v1",
			Kind:       "Job",
			Name:       "nightly-29123456",
			Controller: ptrBool(true),
		}},
	}}
}

func TestCronJobPodRestartsStayWithTheJobThatCreatedIt(t *testing.T) {
	m := controllerManager(t)
	pod, job := jobOwnedPod(), cronJobOwnedJob()
	job.UID, job.OwnerReferences[0].UID = "job-1", "cronjob-1"
	pod.OwnerReferences[0].UID = job.UID
	pod.Status.ContainerStatuses = []corev1.ContainerStatus{{Name: "app", RestartCount: 4}}
	require.NoError(t, m.StoreFor(JobGVR).Add(job))
	require.NoError(t, m.StoreFor(PodGVR).Add(pod))
	restarts := func() int32 {
		aggregates, _ := namespacePodRowsFromIngest(m, job.Namespace, func(_, _ string) bool { return true })
		rows := assembleWorkloadRows(workloadRowInputs{
			ownRows: []WorkloadSummary{buildJobOwnSummary("c-1", job)}, podAggregates: aggregates,
		})
		require.Len(t, rows, 1)
		return rows[0].Restarts
	}
	require.EqualValues(t, 4, restarts())
	job.UID = "job-2"
	require.Zero(t, restarts())
}

func TestJobAppearanceAndRemovalReconcilePodScopesWithoutMovingJobUsage(t *testing.T) {
	m := controllerManager(t)
	pod, job := jobOwnedPod(), cronJobOwnedJob()
	pods, jobs := m.StoreFor(PodGVR), m.StoreFor(JobGVR)
	require.NoError(t, pods.Add(pod))
	require.NoError(t, jobs.Add(job))
	row := func() PodSummary { return pods.TableRows()[0].(PodSummary) }
	require.Eventually(t, func() bool { return row().OwnerKind == "CronJob" }, time.Second, time.Millisecond)
	require.Equal(t, "batch/v1", row().OwnerAPIVersion)
	require.Equal(t, "nightly", row().OwnerName)
	require.Equal(t, "Job", row().DirectOwnerKind)
	require.Equal(t, "nightly-29123456", row().DirectOwnerName)
	facts, ok := streamrows.PodObservation.Read(m.Rows(PodGVR)[0].(ingest.Bundle).Facts)
	require.True(t, ok)
	require.Equal(t, WorkloadOwnerKey(JobGVK, "batch", job.Name), facts.OwnerKey)
	for _, scope := range []string{"workload:batch:batch:v1:CronJob:nightly", "workload:batch:batch:v1:Job:nightly-29123456"} {
		got, err := filterPodRowsByScope([]PodSummary{row()}, scope)
		require.NoError(t, err)
		require.Len(t, got, 1)
	}
	require.NoError(t, jobs.Delete(job))
	require.Eventually(t, func() bool { return row().OwnerKind == "Job" }, time.Second, time.Millisecond)
	require.NoError(t, jobs.Replace([]any{job}, "2"))
	require.Eventually(t, func() bool { return row().OwnerKind == "CronJob" }, time.Second, time.Millisecond)
	require.NoError(t, jobs.Replace(nil, "3"))
	require.Eventually(t, func() bool { return row().OwnerKind == "Job" }, time.Second, time.Millisecond)
}
