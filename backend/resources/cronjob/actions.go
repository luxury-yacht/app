package cronjob

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/luxury-yacht/app/backend/resources/common"
	batchv1 "k8s.io/api/batch/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	utilrand "k8s.io/apimachinery/pkg/util/rand"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/kubernetes"
	"k8s.io/utils/ptr"
)

// TriggerManualJob creates a Job immediately from the named CronJob's jobTemplate,
// returning the created Job's name. The Job is owned by the CronJob.
func TriggerManualJob(ctx context.Context, client kubernetes.Interface, namespace, name string) (string, error) {
	cronJob, err := client.BatchV1().CronJobs(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return "", fmt.Errorf("failed to get cronjob %s/%s: %w", namespace, name, err)
	}
	if cronJob.Spec.Suspend != nil && *cronJob.Spec.Suspend {
		return "", fmt.Errorf("cannot trigger suspended cronjob %s/%s", namespace, name)
	}

	jobName := manualJobName(cronJob, time.Now())
	controller := true
	job := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      jobName,
			Namespace: namespace,
			Labels:    cronJob.Spec.JobTemplate.Labels,
			Annotations: map[string]string{
				"cronjob.kubernetes.io/instantiate": "manual",
			},
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: Identity.Group + "/" + Identity.Version,
				Kind:       Identity.Kind,
				Name:       cronJob.Name,
				UID:        cronJob.UID,
				Controller: &controller,
			}},
		},
		Spec: cronJob.Spec.JobTemplate.Spec,
	}
	for k, v := range cronJob.Spec.JobTemplate.Annotations {
		job.ObjectMeta.Annotations[k] = v
	}

	createdJob, err := client.BatchV1().Jobs(namespace).Create(ctx, job, metav1.CreateOptions{})
	if err != nil {
		return "", fmt.Errorf("failed to create job from cronjob %s/%s: %w", namespace, name, err)
	}
	return createdJob.Name, nil
}

// manualJobName shortens the CronJob's name when needed: Kubernetes copies a
// Job's name into a pod label and, for an Indexed Job, into the host name of each
// pod with its index, and rejects a Job whose name does not fit there. The random
// end tells apart Jobs that are triggered within one second.
func manualJobName(cronJob *batchv1.CronJob, at time.Time) string {
	suffix := "-manual-" + at.UTC().Format("20060102150405") + "-" + utilrand.String(5)
	room := validation.LabelValueMaxLength - len(suffix)
	if spec := cronJob.Spec.JobTemplate.Spec; ptr.Deref(spec.CompletionMode, batchv1.NonIndexedCompletion) == batchv1.IndexedCompletion {
		room -= len(fmt.Sprintf("-%d", ptr.Deref(spec.Completions, 1)-1))
	}
	name := cronJob.Name
	if len(name) > room {
		name = strings.TrimRight(name[:room], "-.")
	}
	return name + suffix
}

// SetSuspend patches the named CronJob's spec.suspend. A non-empty uid limits it to
// that object.
func SetSuspend(ctx context.Context, client kubernetes.Interface, namespace, name, uid string, suspend bool) error {
	patchBytes, err := json.Marshal(common.SpecPatchForUID(map[string]any{"suspend": suspend}, uid))
	if err != nil {
		return fmt.Errorf("failed to marshal suspend patch: %w", err)
	}
	if _, err := client.BatchV1().CronJobs(namespace).Patch(ctx, name, types.StrategicMergePatchType, patchBytes, metav1.PatchOptions{}); err != nil {
		return fmt.Errorf("failed to update cronjob %s/%s suspend state: %w", namespace, name, err)
	}
	return nil
}
