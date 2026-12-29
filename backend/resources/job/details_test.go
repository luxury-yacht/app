/*
 * backend/resources/job/details_test.go
 *
 * Tests for the Job detail service (co-located with the kind).
 */

package job_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	cgofake "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/luxury-yacht/app/backend/internal/applog"
	"github.com/luxury-yacht/app/backend/resources/common"
	"github.com/luxury-yacht/app/backend/resources/job"
	"github.com/luxury-yacht/app/backend/testsupport"
)

// A failed Job has no completion time. Its run ended when it failed.
func TestFailedJobStopsCountingItsDuration(t *testing.T) {
	failed := testsupport.JobFixture("default", "report")
	started := time.Now().Add(-3 * time.Hour)
	failed.Status = batchv1.JobStatus{
		Failed:    1,
		StartTime: &metav1.Time{Time: started},
		Conditions: []batchv1.JobCondition{{
			Type: batchv1.JobFailed, Status: corev1.ConditionTrue, LastTransitionTime: metav1.NewTime(started.Add(5 * time.Minute)),
		}},
	}
	deps := newDeps(t, cgofake.NewClientset(failed.DeepCopy()))

	detail, err := job.NewService(deps).Job(context.Background(), "default", "report")
	require.NoError(t, err)
	require.Equal(t, "5m", detail.Duration)
}

func TestJobServiceReturnsDetail(t *testing.T) {
	jobObj := testsupport.JobFixture("default", "report")
	jobObj.UID = types.UID("job-report")
	jobObj.Status.Active = 0
	jobObj.Status.Succeeded = 1
	jobObj.Status.Failed = 0
	completion := metav1.NewTime(time.Now())
	jobObj.Status.CompletionTime = &completion
	jobObj.Status.Conditions = []batchv1.JobCondition{{
		Type:   batchv1.JobComplete,
		Status: corev1.ConditionTrue,
		Reason: "Finished",
	}}
	jobObj.Spec.Completions = ptrInt32(1)
	jobObj.Spec.Parallelism = ptrInt32(1)
	jobObj.Spec.BackoffLimit = ptrInt32(2)

	pod := testsupport.PodFixture(
		"default",
		"report-worker",
		testsupport.PodWithOwner("Job", jobObj.Name, true),
		testsupport.PodWithLabels(jobObj.Spec.Selector.MatchLabels),
	)
	pod.OwnerReferences[0].UID = jobObj.UID
	pod.Status.Phase = corev1.PodSucceeded
	pod.Status.ContainerStatuses = []corev1.ContainerStatus{{
		Name:         "worker",
		Ready:        true,
		RestartCount: 3,
	}}

	client := cgofake.NewClientset(jobObj.DeepCopy(), pod.DeepCopy())
	deps := newDeps(t, client)

	service := job.NewService(deps)
	detail, err := service.Job(context.Background(), "default", "report")
	require.NoError(t, err)
	require.Equal(t, "Job", detail.Kind)
	require.Equal(t, int32(1), detail.Succeeded)
	require.Len(t, detail.Pods, 1)
	require.Equal(t, "Completed", detail.Status)
	require.Equal(t, int32(1), detail.Completions)
	require.Equal(t, int32(1), detail.Parallelism)
	require.Contains(t, detail.Conditions, "Complete: True (Finished)")
	require.Contains(t, detail.Details, "Succeeded: 1/1")
}

func newDeps(t testing.TB, client *cgofake.Clientset) common.Dependencies {
	t.Helper()
	return testsupport.NewResourceDependencies(
		testsupport.WithDepsKubeClient(client),
		testsupport.WithDepsLogger(applog.Noop),
		testsupport.WithDepsEnsureClient(func(string) error { return nil }),
	)
}

// A Job's pod list says whether it was read: an empty list hides the lines of
// the Job's former pods in the Logs tab, while a list that could not be read
// hides nothing.
func TestJobDetailsSayWhetherItsPodsCouldBeListed(t *testing.T) {
	t.Run("no pods", func(t *testing.T) {
		client := cgofake.NewClientset(testsupport.JobFixture("default", "report"))

		detail, err := job.NewService(newDeps(t, client)).Job(context.Background(), "default", "report")
		require.NoError(t, err)
		raw, err := json.Marshal(detail)
		require.NoError(t, err)
		require.Contains(t, string(raw), `"pods":[]`)
	})
	t.Run("pod list fails", func(t *testing.T) {
		client := cgofake.NewClientset(testsupport.JobFixture("default", "report"))
		client.PrependReactor("list", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
			return true, nil, errors.New("apiserver unavailable")
		})

		detail, err := job.NewService(newDeps(t, client)).Job(context.Background(), "default", "report")
		require.NoError(t, err)
		raw, err := json.Marshal(detail)
		require.NoError(t, err)
		require.Contains(t, string(raw), `"pods":null`)
	})
}

// A Job deleted and created again under the same name can briefly list the old
// Job's pods. They belong to the old Job, whose UID they carry.
func TestJobDetailsLeaveOutPodsOfAnEarlierJobWithTheSameName(t *testing.T) {
	current := testsupport.JobFixture("default", "report")
	current.UID = types.UID("job-current")
	ownedBy := func(name string, uid types.UID) *corev1.Pod {
		pod := testsupport.PodFixture(
			"default",
			name,
			testsupport.PodWithOwner("Job", current.Name, true),
			testsupport.PodWithLabels(current.Spec.Selector.MatchLabels),
		)
		pod.OwnerReferences[0].UID = uid
		return pod
	}
	client := cgofake.NewClientset(
		current.DeepCopy(),
		ownedBy("report-current", current.UID),
		ownedBy("report-earlier", types.UID("job-earlier")),
	)

	detail, err := job.NewService(newDeps(t, client)).Job(context.Background(), "default", "report")
	require.NoError(t, err)
	require.Len(t, detail.Pods, 1)
	require.Equal(t, "report-current", detail.Pods[0].Name)
}
