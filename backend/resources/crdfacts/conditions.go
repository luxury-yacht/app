package crdfacts

import "k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

type Condition struct {
	Type               string `json:"type"`
	Status             string `json:"status"`
	Reason             string `json:"reason,omitempty"`
	Message            string `json:"message,omitempty"`
	LastTransitionTime string `json:"lastTransitionTime,omitempty"`
	ObservedGeneration *int64 `json:"observedGeneration,omitempty"`
	Presentation       string `json:"presentation"`
}

// Conditions are object's status conditions; one recorded for an earlier
// generation is progressing (IsCurrent).
func Conditions(object *unstructured.Unstructured) []Condition {
	conditions := RecordedConditions(object)
	for index := range conditions {
		if !IsCurrent(object, conditions[index]) {
			conditions[index].Presentation = "progressing"
		}
	}
	return conditions
}

// RecordedConditions are object's status conditions as its controller recorded
// them, whatever generation each describes: for an object its controller
// leaves alone after a spec change.
func RecordedConditions(object *unstructured.Unstructured) []Condition {
	values, _, _ := unstructured.NestedSlice(object.Object, "status", "conditions")
	var result []Condition
	for _, value := range values {
		condition := Read[Condition](map[string]any{"condition": value}, "condition")
		if condition == nil || condition.Type == "" {
			continue
		}
		condition.Presentation = conditionPresentation(*condition)
		result = append(result, *condition)
	}
	return result
}

// IsCurrent reports whether condition describes object's current spec: it was
// recorded for the object's generation, or records none. Conditions presents
// the others as progressing, since the controller has yet to act on the change.
func IsCurrent(object *unstructured.Unstructured, condition Condition) bool {
	return condition.ObservedGeneration == nil || *condition.ObservedGeneration >= object.GetGeneration()
}

func conditionPresentation(condition Condition) string {
	if condition.Status != "True" && condition.Status != "False" {
		return "unknown"
	}
	if condition.Type == "Denied" {
		if condition.Status == "True" {
			return "error"
		}
		return "ready"
	}
	if condition.Type == "Issuing" {
		if condition.Status == "True" {
			return "progressing"
		}
		return "ready"
	}
	if condition.Status == "True" {
		return "ready"
	}
	return "warning"
}

func FindCondition(conditions []Condition, name string) *Condition {
	for i := range conditions {
		if conditions[i].Type == name {
			return &conditions[i]
		}
	}
	return nil
}

func Readiness(conditions []Condition, names ...string) (state, label, presentation string) {
	for _, name := range names {
		condition := FindCondition(conditions, name)
		if condition == nil {
			continue
		}
		if condition.Presentation == "progressing" {
			return condition.Status, "Reconciling", "progressing"
		}
		switch condition.Status {
		case "True":
			return condition.Status, "Ready", "ready"
		case "False":
			return condition.Status, "Not Ready", "warning"
		default:
			return condition.Status, "Unknown", "unknown"
		}
	}
	return "unknown", "Unknown", "unknown"
}
