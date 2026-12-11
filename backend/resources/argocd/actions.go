package argocd

import (
	"github.com/luxury-yacht/app/backend/objectaction"
	"github.com/luxury-yacht/app/backend/resourcekind"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// refreshAnnotation asks Argo CD to compare an Application with its source again;
// "hard" also renders the manifests again. The controller removes it once it has
// refreshed (Argo CD docs, annotations and labels).
const refreshAnnotation = "argocd.argoproj.io/refresh"

// Actions are the object actions Argo CD's kinds offer.
var Actions = []objectaction.FamilyActionDefinition{
	refreshAction("argocd-refresh", "Refresh", "normal"),
	refreshAction("argocd-hard-refresh", "Hard Refresh", "hard"),
}

func refreshAction(id, label, mode string) objectaction.FamilyActionDefinition {
	return objectaction.FamilyActionDefinition{
		ID: id, Label: label, Family: resourcekind.ArgoCDFamily, Kinds: []string{"Application"},
		DisabledReason: refreshDisabledReason,
		Patch: func(*unstructured.Unstructured) map[string]any {
			return map[string]any{"metadata": map[string]any{"annotations": map[string]any{refreshAnnotation: mode}}}
		},
	}
}

// refreshDisabledReason holds off a second refresh until Argo CD has taken the
// first one, which it shows by removing the annotation.
func refreshDisabledReason(object *unstructured.Unstructured) string {
	if _, pending := object.GetAnnotations()[refreshAnnotation]; pending {
		return "A refresh is already pending."
	}
	return ""
}
