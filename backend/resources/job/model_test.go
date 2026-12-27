package job_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/luxury-yacht/app/backend/resources/job"
)

func ptrInt32(v int32) *int32 { return &v }

// TestBuildResourceModelStatus covers the Job status presentation that moved here
// with the model (was a case in resourcemodel's workload status test).
func TestBuildResourceModelStatus(t *testing.T) {
	suspend := true
	tests := []struct {
		name             string
		job              *batchv1.Job
		wantState        string
		wantLabel        string
		wantPresentation string
	}{
		{
			name: "completed",
			job: &batchv1.Job{
				ObjectMeta: metav1.ObjectMeta{Name: "batch-job", Namespace: "default"},
				Spec:       batchv1.JobSpec{Completions: ptrInt32(1)},
				Status: batchv1.JobStatus{
					Succeeded: 1,
					Conditions: []batchv1.JobCondition{{
						Type:   batchv1.JobComplete,
						Status: corev1.ConditionTrue,
					}},
				},
			},
			wantState:        "True",
			wantLabel:        "Completed",
			wantPresentation: "ready",
		},
		{
			name: "suspended",
			job: &batchv1.Job{
				ObjectMeta: metav1.ObjectMeta{Name: "batch-job", Namespace: "default"},
				Spec:       batchv1.JobSpec{Completions: ptrInt32(1), Suspend: &suspend},
			},
			wantState:        "true",
			wantLabel:        "Suspended",
			wantPresentation: "warning",
		},
		{
			name: "work queue with workers still running",
			job: &batchv1.Job{
				ObjectMeta: metav1.ObjectMeta{Name: "batch-job", Namespace: "default"},
				Spec:       batchv1.JobSpec{Parallelism: ptrInt32(3)},
				Status:     batchv1.JobStatus{Succeeded: 1, Active: 2},
			},
			wantState:        "2",
			wantLabel:        "Running",
			wantPresentation: "ready",
		},
		{
			name: "waiting to retry a failed pod",
			job: &batchv1.Job{
				ObjectMeta: metav1.ObjectMeta{Name: "batch-job", Namespace: "default"},
				Status:     batchv1.JobStatus{Failed: 1},
			},
			wantState:        "1",
			wantLabel:        "Retrying",
			wantPresentation: "warning",
		},
		{
			name: "out of retries",
			job: &batchv1.Job{
				ObjectMeta: metav1.ObjectMeta{Name: "batch-job", Namespace: "default"},
				Status: batchv1.JobStatus{
					Failed:     1,
					Conditions: []batchv1.JobCondition{{Type: batchv1.JobFailed, Status: corev1.ConditionTrue, Reason: "BackoffLimitExceeded"}},
				},
			},
			wantState:        "True",
			wantLabel:        "Failed",
			wantPresentation: "error",
		},
		// Kubernetes decides that a Job has failed before its last pods have stopped.
		{
			name: "out of retries while its pods stop",
			job: &batchv1.Job{
				ObjectMeta: metav1.ObjectMeta{Name: "batch-job", Namespace: "default"},
				Status: batchv1.JobStatus{
					Failed:     1,
					Conditions: []batchv1.JobCondition{{Type: batchv1.JobFailureTarget, Status: corev1.ConditionTrue, Reason: "BackoffLimitExceeded"}},
				},
			},
			wantState:        "True",
			wantLabel:        "Failing",
			wantPresentation: "error",
		},
		{
			name: "out of time while its pods stop",
			job: &batchv1.Job{
				ObjectMeta: metav1.ObjectMeta{Name: "batch-job", Namespace: "default"},
				Status: batchv1.JobStatus{
					Conditions: []batchv1.JobCondition{{Type: batchv1.JobFailureTarget, Status: corev1.ConditionTrue, Reason: "DeadlineExceeded"}},
				},
			},
			wantState:        "True",
			wantLabel:        "Failing",
			wantPresentation: "error",
		},
		{
			name: "success rule met while its other pods stop",
			job: &batchv1.Job{
				ObjectMeta: metav1.ObjectMeta{Name: "batch-job", Namespace: "default"},
				Spec:       batchv1.JobSpec{Completions: ptrInt32(3)},
				Status: batchv1.JobStatus{
					Succeeded: 1, Failed: 1,
					Conditions: []batchv1.JobCondition{{Type: batchv1.JobSuccessCriteriaMet, Status: corev1.ConditionTrue, Reason: "SuccessPolicy"}},
				},
			},
			wantState:        "True",
			wantLabel:        "Completing",
			wantPresentation: "ready",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			model := job.BuildResourceModel("cluster-a", tt.job)
			require.Equal(t, "batch", model.Ref.Group)
			require.Equal(t, "v1", model.Ref.Version)
			require.Equal(t, "Job", model.Ref.Kind)
			require.Equal(t, "jobs", model.Ref.Resource)
			require.Equal(t, tt.wantState, model.Status.State)
			require.Equal(t, tt.wantLabel, model.Status.Label)
			require.Equal(t, tt.wantPresentation, model.Status.Presentation)
		})
	}
}
