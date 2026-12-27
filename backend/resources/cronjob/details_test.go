/*
 * backend/resources/cronjob/details_test.go
 *
 * Tests for the CronJob detail service (co-located with the kind).
 */

package cronjob_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/robfig/cron/v3"
	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	cgofake "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
	"k8s.io/utils/ptr"

	"github.com/luxury-yacht/app/backend/internal/applog"
	"github.com/luxury-yacht/app/backend/resources/common"
	"github.com/luxury-yacht/app/backend/resources/cronjob"
	"github.com/luxury-yacht/app/backend/testsupport"
)

func TestCronJobServiceCollectsPods(t *testing.T) {
	cron := testsupport.CronJobFixture("default", "nightly")
	cron.UID = types.UID("cron-nightly")
	cron.Status.LastScheduleTime = &metav1.Time{Time: timeNow().Add(-5 * time.Minute)}
	cron.Status.LastSuccessfulTime = &metav1.Time{Time: timeNow().Add(-15 * time.Minute)}

	job := testsupport.JobFixture("default", "nightly-001")
	job.UID = types.UID("job-nightly-001")
	job.OwnerReferences = []metav1.OwnerReference{{
		APIVersion: "batch/v1",
		Kind:       "CronJob",
		Name:       cron.Name,
		UID:        cron.UID,
		Controller: ptrTo(true),
	}}
	start := metav1.NewTime(timeNow().Add(-2 * time.Minute))
	job.Status.StartTime = &start
	cron.Status.Active = []corev1.ObjectReference{{
		Kind:      "Job",
		Name:      job.Name,
		Namespace: cron.Namespace,
		UID:       job.UID,
	}}

	pod := testsupport.PodFixture(
		"default",
		"nightly-001-abc",
		testsupport.PodWithOwner("Job", job.Name, true),
		testsupport.PodWithLabels(job.Spec.Selector.MatchLabels),
	)
	pod.OwnerReferences[0].UID = job.UID
	pod.Status.ContainerStatuses = []corev1.ContainerStatus{{
		Name:         "cron",
		Ready:        true,
		RestartCount: 0,
	}}

	client := cgofake.NewClientset(cron.DeepCopy(), job.DeepCopy(), pod.DeepCopy())
	deps := newDeps(t, client)

	service := cronjob.NewService(deps)
	detail, err := service.CronJob(context.Background(), "default", "nightly")
	require.NoError(t, err)
	require.Equal(t, "CronJob", detail.Kind)
	require.NotEmpty(t, detail.ActiveJobs)
	require.Len(t, detail.Pods, 1)
	require.Equal(t, job.Name, detail.ActiveJobs[0].Name)
	require.NotNil(t, detail.ActiveJobs[0].StartTime)
	// `*/5 * * * *` always has a future fire-time within 5 minutes of any
	// "now", so we expect a parseable RFC3339 value and a non-empty
	// "until" duration. Exact values are clock-dependent.
	require.NotEmpty(t, detail.NextScheduleTime)
	_, err = time.Parse(time.RFC3339, detail.NextScheduleTime)
	require.NoError(t, err)
	require.NotEmpty(t, detail.TimeUntilNextSchedule)
	require.Contains(t, detail.Details, "Schedule: "+cron.Spec.Schedule)
}

// When one Job's pods cannot be listed, the pod list is sent as unknown rather
// than partial: the Logs tab hides the lines of pods missing from a known list.
func TestCronJobServiceSendsNoPodListWhenAJobsPodsCannotBeListed(t *testing.T) {
	cron := testsupport.CronJobFixture("default", "nightly")
	cron.UID = types.UID("cron-nightly")
	owner := []metav1.OwnerReference{{APIVersion: "batch/v1", Kind: "CronJob", Name: cron.Name, UID: cron.UID, Controller: ptrTo(true)}}
	objects := []runtime.Object{cron.DeepCopy()}
	for _, name := range []string{"nightly-001", "nightly-002"} {
		job := testsupport.JobFixture("default", name)
		job.OwnerReferences = owner
		pod := testsupport.PodFixture("default", name+"-abc",
			testsupport.PodWithOwner("Job", job.Name, true),
			testsupport.PodWithLabels(job.Spec.Selector.MatchLabels))
		pod.OwnerReferences[0].UID = job.UID
		objects = append(objects, job, pod)
	}
	client := cgofake.NewClientset(objects...)
	client.PrependReactor("list", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
		if action.(k8stesting.ListAction).GetListRestrictions().Labels.String() == "job=nightly-002" {
			return true, nil, errors.New("apiserver unavailable")
		}
		return false, nil, nil
	})

	detail, err := cronjob.NewService(newDeps(t, client)).CronJob(context.Background(), "default", "nightly")
	require.NoError(t, err)
	raw, err := json.Marshal(detail)
	require.NoError(t, err)
	require.Contains(t, string(raw), `"pods":null`)
}

// A CronJob whose Jobs have no pods says so, so the Logs tab hides the lines
// of the pods it had.
func TestCronJobServiceListsNoPodsWhenItsJobsHaveNone(t *testing.T) {
	cron := testsupport.CronJobFixture("default", "nightly")
	cron.UID = types.UID("cron-nightly")
	job := testsupport.JobFixture("default", "nightly-001")
	job.OwnerReferences = []metav1.OwnerReference{{APIVersion: "batch/v1", Kind: "CronJob", Name: cron.Name, UID: cron.UID, Controller: ptrTo(true)}}
	client := cgofake.NewClientset(cron, job)

	detail, err := cronjob.NewService(newDeps(t, client)).CronJob(context.Background(), "default", "nightly")
	require.NoError(t, err)
	raw, err := json.Marshal(detail)
	require.NoError(t, err)
	require.Contains(t, string(raw), `"pods":[]`)
}

func TestCronJobServiceComputesNextScheduleBeforeFirstRun(t *testing.T) {
	cron := testsupport.CronJobFixture("default", "nightly")
	require.Nil(t, cron.Status.LastScheduleTime)

	client := cgofake.NewClientset(cron.DeepCopy())
	deps := newDeps(t, client)

	service := cronjob.NewService(deps)
	detail, err := service.CronJob(context.Background(), "default", "nightly")
	require.NoError(t, err)
	require.NotEmpty(t, detail.NextScheduleTime)
	_, err = time.Parse(time.RFC3339, detail.NextScheduleTime)
	require.NoError(t, err)
	require.NotEmpty(t, detail.TimeUntilNextSchedule)
}

func TestCronJobServiceUsesSpecTimeZoneForNextSchedule(t *testing.T) {
	tz := "UTC"
	cronJob := testsupport.CronJobFixture("default", "nightly")
	cronJob.Spec.Schedule = "0 0 * * *"
	cronJob.Spec.TimeZone = &tz

	before := time.Now()
	client := cgofake.NewClientset(cronJob.DeepCopy())
	deps := newDeps(t, client)

	service := cronjob.NewService(deps)
	detail, err := service.CronJob(context.Background(), "default", "nightly")
	after := time.Now()
	require.NoError(t, err)
	require.NotEmpty(t, detail.NextScheduleTime)

	got, err := time.Parse(time.RFC3339, detail.NextScheduleTime)
	require.NoError(t, err)
	schedule, err := cron.ParseStandard("TZ=UTC " + cronJob.Spec.Schedule)
	require.NoError(t, err)
	nextBefore := schedule.Next(before)
	nextAfter := schedule.Next(after)
	require.Truef(t, got.Equal(nextBefore) || got.Equal(nextAfter), "got %s, expected %s or %s", got, nextBefore, nextAfter)
}

func TestCronJobServiceCollectsJobs(t *testing.T) {
	cron := testsupport.CronJobFixture("default", "nightly")
	cron.UID = types.UID("cron-nightly")

	// Create two jobs owned by the cronjob: one completed, one running.
	completedCreated := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	completedJob := testsupport.JobFixture("default", "nightly-001")
	completedJob.UID = types.UID("job-001")
	completedJob.CreationTimestamp = metav1.NewTime(completedCreated)
	completedJob.OwnerReferences = []metav1.OwnerReference{{
		APIVersion: "batch/v1",
		Kind:       "CronJob",
		Name:       cron.Name,
		UID:        cron.UID,
		Controller: ptrTo(true),
	}}
	completedJob.Status.Active = 0
	completedJob.Status.Succeeded = 1
	completedJob.Status.StartTime = &metav1.Time{Time: timeNow().Add(-10 * time.Minute)}
	completedJob.Status.CompletionTime = &metav1.Time{Time: timeNow().Add(-8 * time.Minute)}

	runningCreated := time.Date(2026, 1, 2, 3, 5, 5, 0, time.UTC)
	runningJob := testsupport.JobFixture("default", "nightly-002")
	runningJob.UID = types.UID("job-002")
	runningJob.CreationTimestamp = metav1.NewTime(runningCreated)
	runningJob.OwnerReferences = []metav1.OwnerReference{{
		APIVersion: "batch/v1",
		Kind:       "CronJob",
		Name:       cron.Name,
		UID:        cron.UID,
		Controller: ptrTo(true),
	}}
	runningJob.Status.Active = 1
	runningJob.Status.StartTime = &metav1.Time{Time: timeNow().Add(-1 * time.Minute)}

	// Create a job NOT owned by the cronjob — should be excluded.
	unrelatedJob := testsupport.JobFixture("default", "other-job")
	unrelatedJob.UID = types.UID("job-other")

	client := cgofake.NewClientset(cron.DeepCopy(), completedJob.DeepCopy(), runningJob.DeepCopy(), unrelatedJob.DeepCopy())
	deps := newDeps(t, client)

	service := cronjob.NewService(deps)
	detail, err := service.CronJob(context.Background(), "default", "nightly")
	require.NoError(t, err)

	// Verify jobs are collected and unrelated job is filtered out.
	require.Len(t, detail.Jobs, 2, "should include exactly the two owned jobs")

	// Find the completed and running jobs by name.
	jobsByName := make(map[string]struct {
		Status       string
		Completions  string
		AgeTimestamp int64
	})
	for _, j := range detail.Jobs {
		require.Equal(t, "Job", j.Kind)
		require.Equal(t, "default", j.Namespace)
		jobsByName[j.Name] = struct {
			Status       string
			Completions  string
			AgeTimestamp int64
		}{j.Status, j.Completions, j.AgeTimestamp}
	}

	require.Contains(t, jobsByName, "nightly-001")
	require.Equal(t, "Completed", jobsByName["nightly-001"].Status)
	require.Equal(t, "1/1", jobsByName["nightly-001"].Completions)
	require.Equal(t, completedCreated.UnixMilli(), jobsByName["nightly-001"].AgeTimestamp)

	require.Contains(t, jobsByName, "nightly-002")
	require.Equal(t, "Running", jobsByName["nightly-002"].Status)
	require.Equal(t, "0/1", jobsByName["nightly-002"].Completions)
	require.Equal(t, runningCreated.UnixMilli(), jobsByName["nightly-002"].AgeTimestamp)
}

func newDeps(t testing.TB, client *cgofake.Clientset) common.Dependencies {
	t.Helper()
	return testsupport.NewResourceDependencies(
		testsupport.WithDepsKubeClient(client),
		testsupport.WithDepsLogger(applog.Noop),
		testsupport.WithDepsEnsureClient(func(string) error { return nil }),
	)
}

func timeNow() time.Time {
	return time.Now()
}

func ptrTo(val bool) *bool {
	return &val
}

// The controller reads a schedule without a time zone in its own zone, which is
// UTC on managed clusters. The zone of this computer has no part in it.
func TestCronJobNextScheduleIgnoresTheLocalTimeZone(t *testing.T) {
	previous := time.Local
	time.Local = time.FixedZone("away", -7*60*60)
	t.Cleanup(func() { time.Local = previous })

	next := func(timeZone *string) string {
		cronJob := testsupport.CronJobFixture("default", "nightly")
		cronJob.Spec.Schedule = "0 12 * * *"
		cronJob.Spec.TimeZone = timeZone
		detail, err := cronjob.NewService(newDeps(t, cgofake.NewClientset(cronJob.DeepCopy()))).CronJob(context.Background(), "default", "nightly")
		require.NoError(t, err)
		return detail.NextScheduleTime
	}
	parsed, err := time.Parse(time.RFC3339, next(nil))
	require.NoError(t, err)
	require.Equal(t, 12, parsed.UTC().Hour())
	require.Empty(t, next(ptr.To("Mars/Olympus")), "Kubernetes never runs a CronJob whose time zone it does not know")
}

func TestCronJobReportsOnlyJobsThatFailed(t *testing.T) {
	cronJob := testsupport.CronJobFixture("default", "nightly")
	cronJob.UID = types.UID("cron-nightly")
	started := time.Now().Add(-3 * time.Hour)
	run := func(name string, status batchv1.JobStatus) *batchv1.Job {
		owned := testsupport.JobFixture("default", name)
		owned.UID = types.UID(name)
		owned.OwnerReferences = []metav1.OwnerReference{{APIVersion: "batch/v1", Kind: "CronJob", Name: cronJob.Name, UID: cronJob.UID, Controller: ptrTo(true)}}
		owned.Spec.BackoffLimit = ptr.To(int32(1))
		status.StartTime = &metav1.Time{Time: started}
		owned.Status = status
		return owned
	}
	retried := run("retried", batchv1.JobStatus{Failed: 1, Succeeded: 1, CompletionTime: &metav1.Time{Time: started.Add(time.Minute)},
		Conditions: []batchv1.JobCondition{{Type: batchv1.JobComplete, Status: corev1.ConditionTrue}}})
	describe := func(jobs ...runtime.Object) *cronjob.CronJobDetails {
		client := cgofake.NewClientset(append(jobs, cronJob.DeepCopy())...)
		detail, err := cronjob.NewService(newDeps(t, client)).CronJob(context.Background(), "default", "nightly")
		require.NoError(t, err)
		return detail
	}
	require.Nil(t, describe(retried).LastFailureTime, "a Job that succeeded on a retry did not fail")

	failedAt := metav1.NewTime(started.Add(5 * time.Minute).Truncate(time.Second))
	detail := describe(retried, run("failed", batchv1.JobStatus{Failed: 2,
		Conditions: []batchv1.JobCondition{{Type: batchv1.JobFailed, Status: corev1.ConditionTrue, LastTransitionTime: failedAt}}}))
	require.True(t, failedAt.Equal(detail.LastFailureTime))
	for _, owned := range detail.Jobs {
		if owned.Name == "failed" {
			require.InDelta(t, 300, owned.DurationSeconds, 1, "a failed Job must not look as if it were still running")
		}
	}
}

// Kubernetes also refuses an Indexed Job whose name with its highest index at the
// end does not fit into a pod's host name, of 63 characters.
func TestTriggerManualJobLeavesRoomForTheIndex(t *testing.T) {
	cronJob := testsupport.CronJobFixture("default", "an-indexed-cronjob-with-a-longish-name")
	indexed, completions := batchv1.IndexedCompletion, int32(1000)
	cronJob.Spec.JobTemplate.Spec.CompletionMode = &indexed
	cronJob.Spec.JobTemplate.Spec.Completions = &completions
	created, err := cronjob.TriggerManualJob(context.Background(), cgofake.NewClientset(cronJob), "default", cronJob.Name)
	require.NoError(t, err)
	require.Empty(t, validation.IsDNS1123Label(created+"-999"), created)
}

// Two clicks in one second, or two CronJobs whose long names begin alike, must each
// start a Job.
func TestTriggersInTheSameSecondEachStartAJob(t *testing.T) {
	const begin = "a-cronjob-with-a-name-as-long-as-kubernetes-allo"
	client := cgofake.NewClientset(testsupport.CronJobFixture("default", begin+"ws-1"), testsupport.CronJobFixture("default", begin+"ws-2"))
	for _, name := range []string{begin + "ws-1", begin + "ws-1", begin + "ws-2"} {
		_, err := cronjob.TriggerManualJob(context.Background(), client, "default", name)
		require.NoError(t, err)
	}
	jobs, err := client.BatchV1().Jobs("default").List(context.Background(), metav1.ListOptions{})
	require.NoError(t, err)
	require.Len(t, jobs.Items, 3)
}

// Job names become a pod label, which holds 63 characters. CronJob names go to 52.
func TestTriggerManualJobKeepsLongNamesValid(t *testing.T) {
	for _, name := range []string{"nightly", "a-cronjob-with-a-name-as-long-as-kubernetes-allows52", "cronjob-name-whose-cut-would-end-on-a-da-sh-character"[:52]} {
		client := cgofake.NewClientset(testsupport.CronJobFixture("default", name))
		created, err := cronjob.TriggerManualJob(context.Background(), client, "default", name)
		require.NoError(t, err)
		require.Empty(t, validation.IsDNS1123Label(created), created)
		require.Contains(t, created, "-manual-")
		require.NotContains(t, created, "--")
	}
}
