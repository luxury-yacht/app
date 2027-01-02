/*
 * backend/resources/replicaset/details_test.go
 *
 * Tests for the ReplicaSet detail service (co-located with the kind).
 */

package replicaset_test

import (
	"context"
	"testing"

	"github.com/luxury-yacht/app/backend/resources/replicaset"
	"github.com/luxury-yacht/app/backend/testsupport"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	cgofake "k8s.io/client-go/kubernetes/fake"
	"k8s.io/utils/ptr"
)

func TestReplicaSetServiceReplicaSet(t *testing.T) {
	deployment := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "web",
			Namespace: "default",
			Annotations: map[string]string{
				"deployment.kubernetes.io/revision": "2",
			},
		},
	}

	replicas := int32(2)
	replicaSet := &appsv1.ReplicaSet{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "web-rs",
			Namespace: "default",
			Labels:    map[string]string{"app": "web"},
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: "apps/v1",
				Kind:       "Deployment",
				Name:       deployment.Name,
				Controller: ptr.To(true),
			}},
			Annotations: map[string]string{
				"deployment.kubernetes.io/revision": "2",
			},
		},
		Spec: appsv1.ReplicaSetSpec{
			Replicas: &replicas,
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "web"}},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "web"}},
				Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "web", Image: "nginx"}}},
			},
		},
		Status: appsv1.ReplicaSetStatus{
			Replicas:          2,
			ReadyReplicas:     1,
			AvailableReplicas: 1,
		},
	}
	replicaSet.UID = types.UID("replicaset-web")

	podA := testsupport.PodFixture(
		"default",
		"web-0",
		testsupport.PodWithOwner("ReplicaSet", replicaSet.Name, true),
		testsupport.PodWithLabels(map[string]string{"app": "web"}),
	)
	podB := testsupport.PodFixture(
		"default",
		"web-1",
		testsupport.PodWithOwner("ReplicaSet", replicaSet.Name, true),
		testsupport.PodWithLabels(map[string]string{"app": "web"}),
	)

	if len(podA.OwnerReferences) > 0 {
		podA.OwnerReferences[0].UID = replicaSet.UID
		podA.OwnerReferences[0].Controller = ptr.To(true)
	}
	if len(podB.OwnerReferences) > 0 {
		podB.OwnerReferences[0].UID = replicaSet.UID
		podB.OwnerReferences[0].Controller = ptr.To(true)
	}

	unverified := podA.DeepCopy()
	unverified.Name, unverified.OwnerReferences[0].UID = "web-unverified", ""
	client := cgofake.NewClientset(deployment.DeepCopy(), replicaSet.DeepCopy(), podA.DeepCopy(), podB.DeepCopy(), unverified)
	deps := testsupport.NewResourceDependencies(
		testsupport.WithDepsKubeClient(client),
	)

	service := replicaset.NewService(deps)
	details, err := service.ReplicaSet(context.Background(), "default", "web-rs")
	if err != nil {
		t.Fatalf("ReplicaSet returned error: %v", err)
	}
	if details == nil {
		t.Fatalf("ReplicaSet returned nil details")
	}
	if details.Name != "web-rs" {
		t.Fatalf("expected ReplicaSet name 'web-rs', got %s", details.Name)
	}
	if details.Replicas != "2/2" {
		t.Fatalf("expected replicas '2/2', got %s", details.Replicas)
	}
	if details.Ready != "1/2" {
		t.Fatalf("expected ready '1/2', got %s", details.Ready)
	}
	if !details.IsActive {
		t.Fatalf("expected ReplicaSet to be active")
	}
	if len(details.Pods) != 2 {
		t.Fatalf("expected 2 pods, got %d", len(details.Pods))
	}
	if len(details.Containers) != 1 {
		t.Fatalf("expected 1 container, got %d", len(details.Containers))
	}
}

func TestReplicaSetServiceReplicaSetInactiveRevision(t *testing.T) {
	deployment := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "web",
			Namespace: "default",
			Annotations: map[string]string{
				"deployment.kubernetes.io/revision": "2",
			},
		},
	}

	replicaSet := &appsv1.ReplicaSet{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "web-rs",
			Namespace: "default",
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: "apps/v1",
				Kind:       "Deployment",
				Name:       deployment.Name,
				Controller: ptr.To(true),
			}},
			Annotations: map[string]string{
				"deployment.kubernetes.io/revision": "1",
			},
		},
		Spec: appsv1.ReplicaSetSpec{
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "web"}},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "web"}},
				Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "web", Image: "nginx"}}},
			},
		},
		Status: appsv1.ReplicaSetStatus{Replicas: 1, ReadyReplicas: 1},
	}

	client := cgofake.NewClientset(deployment.DeepCopy(), replicaSet.DeepCopy())
	deps := testsupport.NewResourceDependencies(
		testsupport.WithDepsKubeClient(client),
	)

	service := replicaset.NewService(deps)
	details, err := service.ReplicaSet(context.Background(), "default", "web-rs")
	if err != nil {
		t.Fatalf("ReplicaSet returned error: %v", err)
	}
	if details == nil {
		t.Fatalf("ReplicaSet returned nil details")
	}
	if details.IsActive {
		t.Fatalf("expected ReplicaSet to be inactive")
	}

	// A revision comparison with a replacement Deployment cannot determine
	// the activity of the previous Deployment's ReplicaSet.
	replicaSet.OwnerReferences[0].UID = "old"
	deployment.UID = "new"
	service = replicaset.NewService(testsupport.NewResourceDependencies(
		testsupport.WithDepsKubeClient(cgofake.NewClientset(deployment, replicaSet)),
	))
	details, err = service.ReplicaSet(t.Context(), replicaSet.Namespace, replicaSet.Name)
	if err != nil || !details.IsActive {
		t.Fatalf("a replacement Deployment hid the old ReplicaSet's utilization: %v", err)
	}
}
