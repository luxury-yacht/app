/*
 * backend/resources/job/model.go
 *
 * Job resource model: the single definition of a Job's intrinsic fields + status
 * presentation. Detail/object-map projections derive from it.
 */

package job

import (
	"fmt"
	"strconv"
	"time"

	"github.com/luxury-yacht/app/backend/resourcemodel"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// BuildResourceModel builds the Job resource model. Facts are owned by this
// package (job.Facts); the shared ResourceModel carries identity + status, and
// callers needing facts use BuildFacts.
func BuildResourceModel(clusterID string, job *batchv1.Job) resourcemodel.ResourceModel {
	status := BuildStatusPresentation(job)
	return resourcemodel.KubernetesResourceModel(clusterID, Identity, job.ObjectMeta, status)
}

// BuildFacts extracts the Job facts from the raw object.
func BuildFacts(job *batchv1.Job) Facts {
	completions := int32(1)
	if job.Spec.Completions != nil {
		completions = *job.Spec.Completions
	}
	parallelism := int32(1)
	if job.Spec.Parallelism != nil {
		parallelism = *job.Spec.Parallelism
	}
	backoffLimit := int32(6)
	if job.Spec.BackoffLimit != nil {
		backoffLimit = *job.Spec.BackoffLimit
	}
	completionMode := ""
	if job.Spec.CompletionMode != nil {
		completionMode = string(*job.Spec.CompletionMode)
	}
	suspended := job.Spec.Suspend != nil && *job.Spec.Suspend
	return Facts{
		PodTemplateFacts:        resourcemodel.BuildPodTemplateFacts(job.Spec.Template),
		DesiredReplicas:         completions,
		Active:                  job.Status.Active,
		Succeeded:               job.Status.Succeeded,
		Failed:                  job.Status.Failed,
		Suspended:               suspended,
		Parallelism:             parallelism,
		BackoffLimit:            backoffLimit,
		ActiveDeadlineSeconds:   job.Spec.ActiveDeadlineSeconds,
		TTLSecondsAfterFinished: job.Spec.TTLSecondsAfterFinished,
		CompletionMode:          completionMode,
		StartTime:               job.Status.StartTime,
		CompletionTime:          job.Status.CompletionTime,
		Selector:                jobSelector(job),
		Conditions:              conditionFacts(job.Status.Conditions),
	}
}

func jobSelector(job *batchv1.Job) map[string]string {
	if job.Spec.Selector == nil {
		return nil
	}
	return job.Spec.Selector.MatchLabels
}

// jobState is the "succeeded/desired" short state string.
func jobState(facts Facts) string {
	return fmt.Sprintf("%d/%d", facts.Succeeded, facts.DesiredReplicas)
}

// BuildStatusPresentation derives the Job status presentation.
func BuildStatusPresentation(job *batchv1.Job) resourcemodel.ResourceStatusPresentation {
	facts := BuildFacts(job)
	signals := jobSignals(facts)
	lifecycle := resourcemodel.ObjectLifecycle(job.ObjectMeta)
	if status, ok := resourcemodel.DeletingObjectStatus(job.ObjectMeta, jobState(facts), signals, lifecycle); ok {
		return status
	}
	if failed := trueCondition(job, batchv1.JobFailed); failed != nil {
		return resourcemodel.WorkloadConditionStatus(*failed, "Failed", "error", signals, lifecycle)
	}
	if complete := trueCondition(job, batchv1.JobComplete); complete != nil {
		return resourcemodel.WorkloadConditionStatus(*complete, "Completed", "ready", signals, lifecycle)
	}
	// The outcome is decided already, but some of its pods have not stopped yet.
	if failing := trueCondition(job, batchv1.JobFailureTarget); failing != nil {
		return resourcemodel.WorkloadConditionStatus(*failing, "Failing", "error", signals, lifecycle)
	}
	if status, ok := completedByCount(job, facts, signals, lifecycle); ok {
		return status
	}
	if completing := trueCondition(job, batchv1.JobSuccessCriteriaMet); completing != nil {
		return resourcemodel.WorkloadConditionStatus(*completing, "Completing", "ready", signals, lifecycle)
	}
	return unfinishedStatus(facts, signals, lifecycle)
}

func trueCondition(job *batchv1.Job, conditionType batchv1.JobConditionType) *resourcemodel.ConditionFacts {
	condition := findCondition(job, conditionType)
	if condition == nil || condition.Status != corev1.ConditionTrue {
		return nil
	}
	return &resourcemodel.ConditionFacts{
		Type: string(conditionType), Status: string(condition.Status), Reason: condition.Reason, Message: condition.Message,
	}
}

func completedByCount(job *batchv1.Job, facts Facts, signals []resourcemodel.ResourceStatusSignal, lifecycle resourcemodel.ResourceLifecycle) (resourcemodel.ResourceStatusPresentation, bool) {
	// Without a completion count the Job is done only when its workers have ended.
	workersRunning := job.Spec.Completions == nil && facts.Active > 0
	if facts.Succeeded < facts.DesiredReplicas || facts.DesiredReplicas <= 0 || workersRunning {
		return resourcemodel.ResourceStatusPresentation{}, false
	}
	return resourcemodel.ObjectSourceStatus("Completed", strconv.FormatInt(int64(facts.Succeeded), 10), "", "", "ready", signals, lifecycle), true
}

func unfinishedStatus(facts Facts, signals []resourcemodel.ResourceStatusSignal, lifecycle resourcemodel.ResourceLifecycle) resourcemodel.ResourceStatusPresentation {
	if facts.Suspended {
		return resourcemodel.ObjectSourceStatus("Suspended", "true", "Suspended", "", "warning", signals, lifecycle)
	}
	if facts.Active > 0 {
		return resourcemodel.ObjectSourceStatus("Running", strconv.FormatInt(int64(facts.Active), 10), "", "", "ready", signals, lifecycle)
	}
	if facts.Failed > 0 {
		// A Job that is out of retries has a condition that says so.
		return resourcemodel.ObjectSourceStatus("Retrying", strconv.FormatInt(int64(facts.Failed), 10), "", "", "warning", signals, lifecycle)
	}
	return resourcemodel.ObjectSourceStatus("Pending", strconv.FormatInt(int64(facts.Active), 10), "", "", "warning", signals, lifecycle)
}

// FailedAt returns when the Job ran out of retries or time, or nil if it has not.
func FailedAt(job *batchv1.Job) *metav1.Time {
	failed := findCondition(job, batchv1.JobFailed)
	if failed == nil || failed.Status != corev1.ConditionTrue {
		return nil
	}
	if failed.LastTransitionTime.IsZero() {
		return job.Status.StartTime
	}
	return &failed.LastTransitionTime
}

// RunTime returns how long the Job ran, or has been running so far. It is false
// for a Job that has not started.
func RunTime(job *batchv1.Job) (time.Duration, bool) {
	if job.Status.StartTime == nil {
		return 0, false
	}
	started := job.Status.StartTime.Time
	// Kubernetes sets a completion time only on success.
	if job.Status.CompletionTime != nil {
		return job.Status.CompletionTime.Sub(started), true
	}
	if failedAt := FailedAt(job); failedAt != nil {
		return failedAt.Sub(started), true
	}
	return time.Since(started), true
}

func jobSignals(facts Facts) []resourcemodel.ResourceStatusSignal {
	signals := []resourcemodel.ResourceStatusSignal{
		{Type: resourcemodel.StatusSignalResourceState, Name: "spec.completions", Status: strconv.FormatInt(int64(facts.DesiredReplicas), 10)},
		{Type: resourcemodel.StatusSignalResourceState, Name: "status.succeeded", Status: strconv.FormatInt(int64(facts.Succeeded), 10)},
		{Type: resourcemodel.StatusSignalResourceState, Name: "status.failed", Status: strconv.FormatInt(int64(facts.Failed), 10)},
		{Type: resourcemodel.StatusSignalResourceState, Name: "status.active", Status: strconv.FormatInt(int64(facts.Active), 10)},
		{Type: resourcemodel.StatusSignalResourceState, Name: "spec.suspend", Status: strconv.FormatBool(facts.Suspended)},
	}
	return append(signals, resourcemodel.ConditionSignals(facts.Conditions)...)
}

func conditionFacts(conditions []batchv1.JobCondition) []resourcemodel.ConditionFacts {
	facts := make([]resourcemodel.ConditionFacts, 0, len(conditions))
	for _, condition := range conditions {
		facts = append(facts, resourcemodel.ConditionFacts{
			Type:    string(condition.Type),
			Status:  string(condition.Status),
			Reason:  condition.Reason,
			Message: condition.Message,
		})
	}
	return facts
}

func findCondition(job *batchv1.Job, conditionType batchv1.JobConditionType) *batchv1.JobCondition {
	for i := range job.Status.Conditions {
		if job.Status.Conditions[i].Type == conditionType {
			return &job.Status.Conditions[i]
		}
	}
	return nil
}
