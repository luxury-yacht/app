package snapshot

import (
	"slices"
	"testing"

	"github.com/luxury-yacht/app/backend/bestpractices"
	"github.com/luxury-yacht/app/backend/refresh/ingest"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
)

// hostNetworkTemplate fails host namespaces, which identifies the template a
// projector checked.
func hostNetworkTemplate() corev1.PodTemplateSpec {
	return corev1.PodTemplateSpec{Spec: corev1.PodSpec{HostNetwork: true, Containers: []corev1.Container{{Name: "app", Image: "app:1"}}}}
}

func projectedPractices(t *testing.T, project ingest.ProjectFunc, obj runtime.Object) bestpractices.Result {
	t.Helper()
	raw, err := project(obj)
	if err != nil {
		t.Fatalf("project: %v", err)
	}
	result, ok := raw.(ingest.Bundle).Practices.(bestpractices.Result)
	if !ok {
		t.Fatalf("Practices half is %T, want bestpractices.Result", raw.(ingest.Bundle).Practices)
	}
	return result
}

func failedCheckIDs(result bestpractices.Result) []bestpractices.CheckID {
	ids := make([]bestpractices.CheckID, 0, len(result.Failures))
	for _, failure := range result.Failures {
		ids = append(ids, failure.Check)
	}
	return ids
}

// Intake must check each workload's own pod template, so the view reports
// what the template says.
func TestProjectorsCarryTheirPodTemplateCheckResults(t *testing.T) {
	meta := ClusterMeta{ClusterID: "c-1"}
	objectMeta := metav1.ObjectMeta{Namespace: "apps", Name: "web", UID: "u-1"}
	cases := []struct {
		name    string
		project ingest.ProjectFunc
		obj     runtime.Object
	}{
		{"Deployment", NewDeploymentIngestProjector(meta), &appsv1.Deployment{ObjectMeta: objectMeta, Spec: appsv1.DeploymentSpec{Template: hostNetworkTemplate()}}},
		{"StatefulSet", NewStatefulSetIngestProjector(meta), &appsv1.StatefulSet{ObjectMeta: objectMeta, Spec: appsv1.StatefulSetSpec{Template: hostNetworkTemplate()}}},
		{"DaemonSet", NewDaemonSetIngestProjector(meta), &appsv1.DaemonSet{ObjectMeta: objectMeta, Spec: appsv1.DaemonSetSpec{Template: hostNetworkTemplate()}}},
		{"Job", NewJobIngestProjector(meta), &batchv1.Job{ObjectMeta: objectMeta, Spec: batchv1.JobSpec{Template: hostNetworkTemplate()}}},
		{"CronJob", NewCronJobIngestProjector(meta), &batchv1.CronJob{ObjectMeta: objectMeta, Spec: batchv1.CronJobSpec{
			JobTemplate: batchv1.JobTemplateSpec{Spec: batchv1.JobSpec{Template: hostNetworkTemplate()}},
		}}},
		{"bare Pod", NewPodIngestProjector(meta, PodOwnerSources{}), &corev1.Pod{ObjectMeta: objectMeta, Spec: hostNetworkTemplate().Spec}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			result := projectedPractices(t, tc.project, tc.obj)
			if result.Delegated || !slices.Contains(failedCheckIDs(result), bestpractices.CheckHostNamespaces) {
				t.Fatalf("result = %+v, want the template's host namespaces failure", result)
			}
		})
	}
}

// Replicas share their controller's template, so intake does not check them.
func TestProjectorsDelegateReplicasToTheirTemplate(t *testing.T) {
	meta := ClusterMeta{ClusterID: "c-1"}
	controller := func(apiVersion, kind string) []metav1.OwnerReference {
		return []metav1.OwnerReference{{APIVersion: apiVersion, Kind: kind, Name: "owner", Controller: ptr.To(true)}}
	}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "apps", Name: "web-abc", OwnerReferences: controller("apps/v1", "ReplicaSet")}, Spec: hostNetworkTemplate().Spec}
	job := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Namespace: "apps", Name: "nightly-1", OwnerReferences: controller("batch/v1", "CronJob")}, Spec: batchv1.JobSpec{Template: hostNetworkTemplate()}}
	if result := projectedPractices(t, NewPodIngestProjector(meta, PodOwnerSources{}), pod); !result.Delegated {
		t.Fatalf("ReplicaSet pod result = %+v, want delegated", result)
	}
	if result := projectedPractices(t, NewJobIngestProjector(meta), job); !result.Delegated {
		t.Fatalf("CronJob Job result = %+v, want delegated", result)
	}
}
