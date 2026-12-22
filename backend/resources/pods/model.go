/*
 * backend/resources/pods/model.go
 *
 * Pod resource model: the single definition of a Pod's intrinsic fields + status
 * presentation (phase, container readiness, init/container waiting+terminated
 * reasons, eviction, termination). Table/detail/object-map projections derive from
 * it. Shared model primitives come from resourcemodel.
 */

package pods

import (
	"fmt"
	"slices"
	"strings"

	"github.com/luxury-yacht/app/backend/resourcemodel"
	corev1 "k8s.io/api/core/v1"
)

// BuildResourceModel builds the Pod resource model. Facts are owned by this package
// (pods.Facts); callers needing facts use BuildFacts.
func BuildResourceModel(clusterID string, pod *corev1.Pod) resourcemodel.ResourceModel {
	status := statusPresentation(pod)
	return resourcemodel.KubernetesResourceModel(clusterID, Identity, pod.ObjectMeta, status)
}

// BuildFacts derives shared pod facts that table, detail, and map projections can
// reuse without re-counting container readiness differently.
func BuildFacts(pod *corev1.Pod) Facts {
	ready, total, restarts := readinessFacts(pod)
	conditions := make([]resourcemodel.ConditionFacts, 0, len(pod.Status.Conditions))
	for _, condition := range pod.Status.Conditions {
		conditions = append(conditions, resourcemodel.ConditionFacts{
			Type:               string(condition.Type),
			Status:             string(condition.Status),
			Reason:             condition.Reason,
			Message:            condition.Message,
			LastTransitionTime: condition.LastTransitionTime,
		})
	}
	return Facts{
		Phase:           string(pod.Status.Phase),
		NodeName:        pod.Spec.NodeName,
		PodIP:           pod.Status.PodIP,
		ReadyContainers: ready,
		TotalContainers: total,
		RestartCount:    restarts,
		Conditions:      conditions,
	}
}

func statusPresentation(pod *corev1.Pod) resourcemodel.ResourceStatusPresentation {
	facts := BuildFacts(pod)
	lifecycle := resourcemodel.ObjectLifecycle(pod.ObjectMeta)
	state := phaseState(pod)
	signals := statusSignals(pod, facts)
	if status, ok := resourcemodel.DeletingObjectStatus(pod.ObjectMeta, state, signals, lifecycle); ok {
		return status
	}

	if pod.Status.Phase == corev1.PodFailed && pod.Status.Reason == "Evicted" {
		return resourcemodel.ObjectSourceStatus("Evicted", state, "Evicted", "", "error", signals, lifecycle)
	}
	// Once the pod is initialized its containers speak for it. Only a sidecar can
	// still have something to report among the init containers.
	sources := []func(*corev1.Pod) (string, string, string, bool){initContainerStatusPresentation, containerStatusPresentation}
	if podInitialized(pod) {
		slices.Reverse(sources)
	}
	for _, source := range sources {
		if label, reason, presentation, ok := source(pod); ok {
			return resourcemodel.ObjectSourceStatus(label, state, reason, "", presentation, signals, lifecycle)
		}
	}
	return resourcemodel.ObjectSourceStatus(state, state, "", "", phasePresentation(pod.Status.Phase, facts), signals, lifecycle)
}

func podInitialized(pod *corev1.Pod) bool {
	return pod.Status.Phase == corev1.PodSucceeded || slices.ContainsFunc(pod.Status.Conditions, func(condition corev1.PodCondition) bool {
		return condition.Type == corev1.PodInitialized && condition.Status == corev1.ConditionTrue
	})
}

// readinessContainers names the containers Kubernetes counts in the pod's
// readiness: the regular ones and the sidecars, which are init containers that
// keep running. A pod without a spec falls back to the containers it reports.
func readinessContainers(pod *corev1.Pod) map[string]struct{} {
	names := map[string]struct{}{}
	for _, container := range pod.Spec.Containers {
		names[container.Name] = struct{}{}
	}
	for _, container := range pod.Spec.InitContainers {
		if container.RestartPolicy != nil && *container.RestartPolicy == corev1.ContainerRestartPolicyAlways {
			names[container.Name] = struct{}{}
		}
	}
	if len(pod.Spec.Containers) == 0 {
		for _, status := range pod.Status.ContainerStatuses {
			names[status.Name] = struct{}{}
		}
	}
	return names
}

func readinessFacts(pod *corev1.Pod) (ready int32, total int32, restarts int32) {
	counted := readinessContainers(pod)
	statuses := slices.Concat(pod.Status.ContainerStatuses, pod.Status.InitContainerStatuses, pod.Status.EphemeralContainerStatuses)
	for _, status := range statuses {
		if _, counts := counted[status.Name]; counts && status.Ready {
			ready++
		}
		restarts += status.RestartCount
	}
	return ready, int32(len(counted)), restarts
}

func statusSignals(pod *corev1.Pod, facts Facts) []resourcemodel.ResourceStatusSignal {
	signals := make([]resourcemodel.ResourceStatusSignal, 0, len(pod.Status.Conditions)+2)
	if pod.Status.Phase != "" {
		signals = append(signals, resourcemodel.ResourceStatusSignal{
			Type:   resourcemodel.StatusSignalPhase,
			Name:   "status.phase",
			Status: string(pod.Status.Phase),
			Reason: pod.Status.Reason,
		})
	}
	signals = append(signals, resourcemodel.ResourceStatusSignal{
		Type:   resourcemodel.StatusSignalReadiness,
		Name:   "containers",
		Status: fmt.Sprintf("%d/%d", facts.ReadyContainers, facts.TotalContainers),
	})
	return append(signals, resourcemodel.ConditionSignals(facts.Conditions)...)
}

func initContainerStatusPresentation(pod *corev1.Pod) (label, reason, presentation string, ok bool) {
	for _, status := range pod.Status.InitContainerStatuses {
		if status.State.Terminated != nil && status.State.Terminated.ExitCode != 0 {
			reason := status.State.Terminated.Reason
			if reason == "" {
				reason = "Error"
			}
			return "Init:" + reason, reason, "error", true
		}
		if status.State.Waiting != nil && status.State.Waiting.Reason != "" && status.State.Waiting.Reason != "PodInitializing" {
			reason := status.State.Waiting.Reason
			return "Init:" + reason, reason, reasonPresentation(reason), true
		}
	}
	return "", "", "", false
}

func containerStatusPresentation(pod *corev1.Pod) (label, reason, presentation string, ok bool) {
	for _, status := range pod.Status.ContainerStatuses {
		if status.State.Waiting != nil && status.State.Waiting.Reason != "" {
			reason := status.State.Waiting.Reason
			return reason, reason, reasonPresentation(reason), true
		}
		if terminated := status.State.Terminated; terminated != nil && terminated.Reason != "" && terminated.Reason != completedReason {
			presentation := reasonPresentation(terminated.Reason)
			if terminated.ExitCode != 0 {
				presentation = "error"
			}
			return terminated.Reason, terminated.Reason, presentation, true
		}
	}
	if allContainersCompleted(pod) {
		return completedReason, completedReason, "ready", true
	}
	return "", "", "", false
}

const completedReason = "Completed"

// allContainersCompleted is false while another container of the pod runs: a
// finished container then says nothing about the pod.
func allContainersCompleted(pod *corev1.Pod) bool {
	statuses := pod.Status.ContainerStatuses
	return pod.Status.Phase != corev1.PodFailed && len(statuses) > 0 && !slices.ContainsFunc(statuses, func(status corev1.ContainerStatus) bool {
		return status.State.Terminated == nil || status.State.Terminated.Reason != completedReason
	})
}

func phaseState(pod *corev1.Pod) string {
	if pod.Status.Phase != "" {
		return string(pod.Status.Phase)
	}
	return string(corev1.PodUnknown)
}

func phasePresentation(phase corev1.PodPhase, facts Facts) string {
	switch phase {
	case corev1.PodRunning:
		if facts.TotalContainers == 0 || facts.ReadyContainers < facts.TotalContainers {
			return "warning"
		}
		return "ready"
	case corev1.PodSucceeded:
		return "ready"
	case corev1.PodPending:
		return "warning"
	case corev1.PodFailed:
		return "error"
	case corev1.PodUnknown:
		return "unknown"
	default:
		return "unknown"
	}
}

func reasonPresentation(reason string) string {
	normalized := strings.ToLower(reason)
	switch normalized {
	case "containercreating", "podinitializing":
		return "warning"
	}
	if strings.Contains(normalized, "crashloop") ||
		strings.Contains(normalized, "imagepull") ||
		strings.Contains(normalized, "errimagepull") ||
		strings.Contains(normalized, "error") ||
		strings.Contains(normalized, "evicted") ||
		strings.Contains(normalized, "failed") {
		return "error"
	}
	return "warning"
}
