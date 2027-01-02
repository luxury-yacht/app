/*
 * backend/resources/common/pod_filter_test.go
 *
 * Tests for shared pod-owner filtering.
 */

package common

import (
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestFilterPodsByControllerOwner(t *testing.T) {
	ctrl := true
	notCtrl := false
	ref := func(kind, name string, controller *bool) metav1.OwnerReference {
		return metav1.OwnerReference{APIVersion: "apps/v1", Kind: kind, Name: name, UID: "current", Controller: controller}
	}
	pod := func(name string, owners ...metav1.OwnerReference) corev1.Pod {
		return corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "team", Name: name, OwnerReferences: owners}}
	}
	list := &corev1.PodList{Items: []corev1.Pod{
		pod("match", ref("DaemonSet", "ds", &ctrl)),
		pod("wrongKind", ref("ReplicaSet", "ds", &ctrl)),
		pod("wrongName", ref("DaemonSet", "other", &ctrl)),
		pod("notController", ref("DaemonSet", "ds", &notCtrl)),
		pod("noOwner"),
		pod("otherAPI", metav1.OwnerReference{APIVersion: "custom/v1", Kind: "DaemonSet", Name: "ds", UID: "current", Controller: &ctrl}),
	}}

	owner := &appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Namespace: "team", Name: "ds", UID: "current"}}
	gvk := appsv1.SchemeGroupVersion.WithKind("DaemonSet")
	got := FilterPodsByControllerOwner(list, owner, gvk)
	if len(got) != 1 || got[0].Name != "match" {
		names := make([]string, len(got))
		for i, p := range got {
			names[i] = p.Name
		}
		t.Fatalf("expected [match], got %v", names)
	}

	if FilterPodsByControllerOwner(nil, owner, gvk) != nil {
		t.Fatal("nil podList should return nil")
	}
}
