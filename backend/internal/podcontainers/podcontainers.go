// Package podcontainers classifies the containers a pod spec declares.
package podcontainers

import (
	"iter"

	corev1 "k8s.io/api/core/v1"
)

// LongRunning yields the containers that run for as long as the pod does: the
// regular ones, then the sidecars. A sidecar is an init container that keeps
// running, so its readiness and resources count like a regular container's.
func LongRunning(spec *corev1.PodSpec) iter.Seq[*corev1.Container] {
	return func(yield func(*corev1.Container) bool) {
		for i := range spec.Containers {
			if !yield(&spec.Containers[i]) {
				return
			}
		}
		for i := range spec.InitContainers {
			container := &spec.InitContainers[i]
			sidecar := container.RestartPolicy != nil && *container.RestartPolicy == corev1.ContainerRestartPolicyAlways
			if sidecar && !yield(container) {
				return
			}
		}
	}
}
