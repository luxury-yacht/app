package objectcatalog

import (
	"strings"

	"github.com/luxury-yacht/app/backend/resources/crdfacts"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

func reportedBuiltinHealth(item metav1.Object) (reportedStatusValues, bool) {
	switch object := item.(type) {
	case *autoscalingv2.HorizontalPodAutoscaler:
		return conditionHealth(hpaFailures(object)), true
	case *corev1.PersistentVolumeClaim:
		return newReportedStatusValues(map[string][]string{ReportedStatusHealth: reportedValue(string(object.Status.Phase))}), true
	default:
		return reportedStatusValues{}, false
	}
}

func hpaFailures(hpa *autoscalingv2.HorizontalPodAutoscaler) []string {
	var failures []string
	for _, condition := range hpa.Status.Conditions {
		if condition.Status == corev1.ConditionFalse && condition.Reason != "ScalingDisabled" &&
			(condition.Type == autoscalingv2.AbleToScale || condition.Type == autoscalingv2.ScalingActive) {
			failures = append(failures, string(condition.Type))
		}
	}
	return failures
}

func reportedUnstructuredHealth(object *unstructured.Unstructured) (reportedStatusValues, bool) {
	switch object.GroupVersionKind().GroupKind() {
	case schema.GroupKind{Group: "autoscaling", Kind: "HorizontalPodAutoscaler"}:
		return convertedReportedHealth(object, &autoscalingv2.HorizontalPodAutoscaler{})
	case schema.GroupKind{Kind: "PersistentVolumeClaim"}:
		return convertedReportedHealth(object, &corev1.PersistentVolumeClaim{})
	case schema.GroupKind{Group: "external-secrets.io", Kind: "ExternalSecret"}:
		return externalSecretHealth(object), true
	case schema.GroupKind{Group: "cert-manager.io", Kind: "Certificate"}:
		return certificateHealth(object), true
	case schema.GroupKind{Group: "karpenter.sh", Kind: "NodeClaim"}:
		return nodeClaimHealth(object), true
	default:
		return reportedStatusValues{}, false
	}
}

func convertedReportedHealth(object *unstructured.Unstructured, target metav1.Object) (reportedStatusValues, bool) {
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(object.Object, target); err != nil {
		return reportedStatusValues{}, false
	}
	return reportedBuiltinHealth(target)
}

func conditionHealth(failures []string) reportedStatusValues {
	return newReportedStatusValues(map[string][]string{ReportedStatusConditions: failures})
}

func externalSecretHealth(object *unstructured.Unstructured) reportedStatusValues {
	ready := crdfacts.FindCondition(crdfacts.Conditions(object), "Ready")
	if ready != nil && ready.Status == "False" && ready.Presentation != "progressing" && object.GetDeletionTimestamp() == nil {
		return conditionHealth([]string{"Ready"})
	}
	return reportedStatusValues{}
}

func certificateHealth(object *unstructured.Unstructured) reportedStatusValues {
	if object.GetDeletionTimestamp() != nil {
		return reportedStatusValues{}
	}
	var failures []string
	issuing := crdfacts.FindCondition(crdfacts.Conditions(object), "Issuing")
	if issuing != nil && issuing.Status == "False" && issuing.Presentation != "progressing" &&
		(strings.EqualFold(issuing.Reason, "Failed") || crdfacts.Text(object.Object, "status", "lastFailureTime") != "") {
		failures = append(failures, "Issuing")
	}
	return newReportedStatusValues(map[string][]string{
		ReportedStatusConditions: failures,
		ReportedStatusExpiration: reportedValue(crdfacts.Text(object.Object, "status", "notAfter")),
		ReportedStatusRenewal:    reportedValue(crdfacts.Text(object.Object, "status", "renewalTime")),
	})
}

func nodeClaimHealth(object *unstructured.Unstructured) reportedStatusValues {
	if object.GetDeletionTimestamp() != nil {
		return reportedStatusValues{}
	}
	conditions := crdfacts.Conditions(object)
	for _, stage := range []string{"Launched", "Registered", "Initialized"} {
		condition := crdfacts.FindCondition(conditions, stage)
		if condition != nil && condition.Status != "True" {
			return conditionHealth([]string{stage})
		}
	}
	return reportedStatusValues{}
}
