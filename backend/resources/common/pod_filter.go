/*
 * backend/resources/common/pod_filter.go
 *
 * Shared pod-owner filtering used by workload detail builders and port-forward
 * target resolution.
 */

package common

import (
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// FilterPodsByControllerOwner selects the current controller's Pods for
// details and port forwarding. The selector can also match an older instance.
func FilterPodsByControllerOwner(podList *corev1.PodList, owner metav1.Object, gvk schema.GroupVersionKind) []corev1.Pod {
	if podList == nil {
		return nil
	}

	var filtered []corev1.Pod
	want := metav1.NewControllerRef(owner, gvk)
	for i := range podList.Items {
		pod := &podList.Items[i]
		controller := metav1.GetControllerOfNoCopy(pod)
		if controller != nil && pod.Namespace == owner.GetNamespace() && controller.APIVersion == want.APIVersion &&
			controller.Kind == want.Kind && controller.Name == want.Name && controller.UID != "" && controller.UID == want.UID {
			filtered = append(filtered, *pod)
		}
	}
	return filtered
}
