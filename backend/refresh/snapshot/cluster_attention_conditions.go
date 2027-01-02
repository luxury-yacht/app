package snapshot

import (
	"github.com/luxury-yacht/app/backend/kind/observation"
	"github.com/luxury-yacht/app/backend/kind/streamrows"
	corev1 "k8s.io/api/core/v1"
)

func podSchedulingFailure(pod *corev1.Pod) string {
	if pod.Spec.NodeName != "" || pod.Status.Phase != corev1.PodPending || pod.DeletionTimestamp != nil {
		return ""
	}
	for _, condition := range pod.Status.Conditions {
		if condition.Type == corev1.PodScheduled && condition.Status == corev1.ConditionFalse &&
			(condition.Reason == corev1.PodReasonUnschedulable || condition.Reason == corev1.PodReasonSchedulerError) {
			return firstNonEmpty(condition.Message, condition.Reason)
		}
	}
	return ""
}

func podAttentionConditionCauses(pod streamrows.PodAggregate) []AttentionCause {
	if pod.SchedulingFailure == "" {
		return nil
	}
	return []AttentionCause{signalCause(attentionSignalPodUnschedulable, attentionPolicyForSignal(attentionSignalPodUnschedulable), pod.SchedulingFailure)}
}

var attentionNodeConditions = map[corev1.NodeConditionType]attentionSignal{
	corev1.NodeDiskPressure:       attentionSignalNodeDiskPressure,
	corev1.NodeMemoryPressure:     attentionSignalNodeMemoryPressure,
	corev1.NodePIDPressure:        attentionSignalNodePIDPressure,
	corev1.NodeNetworkUnavailable: attentionSignalNodeNetworkUnavailable,
}

func nodeAttentionConditions(conditions []corev1.NodeCondition) []corev1.NodeCondition {
	var active []corev1.NodeCondition
	for _, condition := range conditions {
		if condition.Status == corev1.ConditionTrue && attentionNodeConditions[condition.Type] != "" {
			active = append(active, condition)
		}
	}
	return active
}

func nodeAttentionConditionCauses(aggregate observation.Value) []AttentionCause {
	node, ok := nodeObservation.Read(aggregate)
	if !ok || len(node.AttentionConditions) == 0 {
		return nil
	}
	causes := make([]AttentionCause, 0, len(node.AttentionConditions))
	for _, condition := range node.AttentionConditions {
		signal := attentionNodeConditions[condition.Type]
		causes = append(causes, signalCause(signal, attentionPolicyForSignal(signal), firstNonEmpty(condition.Message, condition.Reason, string(condition.Type))))
	}
	return causes
}
