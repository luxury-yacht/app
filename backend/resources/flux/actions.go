/*
 * backend/resources/flux/actions.go
 *
 * The object actions Flux's kinds offer: Reconcile, Suspend and Resume, written
 * as the flux CLI writes them (flux2 cmd/flux reconcile.go, suspend.go, resume.go).
 */

package flux

import (
	"time"

	"github.com/luxury-yacht/app/backend/objectaction"
	"github.com/luxury-yacht/app/backend/resourcekind"
	"github.com/luxury-yacht/app/backend/resources/crdfacts"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// reconcileAnnotation asks a Flux controller to reconcile now; it records the
// request it handled in status.lastHandledReconcileAt.
const reconcileAnnotation = "reconcile.fluxcd.io/requestedAt"

// Actions are the object actions Flux's kinds offer.
var Actions = []objectaction.FamilyActionDefinition{
	{
		ID: "flux-reconcile", Label: "Reconcile", Family: resourcekind.FluxFamily, Kinds: Kinds,
		DisabledReason: reconcileDisabledReason,
		Patch: func(*unstructured.Unstructured) map[string]any {
			return map[string]any{"metadata": map[string]any{"annotations": map[string]any{
				reconcileAnnotation: time.Now().Format(time.RFC3339Nano),
			}}}
		},
	},
	suspendAction("flux-suspend", "Suspend", true),
	suspendAction("flux-resume", "Resume", false),
}

// suspendAction sets spec.suspend, offered only to an object it would change: an
// active one to suspend, a suspended one to resume. An OCI HelmRepository is
// neither, since Flux ignores its spec.suspend.
func suspendAction(id, label string, suspend bool) objectaction.FamilyActionDefinition {
	from := ReconcileActive
	if !suspend {
		from = ReconcileSuspended
	}
	return objectaction.FamilyActionDefinition{
		ID: id, Label: label, Family: resourcekind.FluxFamily, Kinds: Kinds,
		Offered: func(object *unstructured.Unstructured) bool { return reconcileState(object) == from },
		Patch: func(*unstructured.Unstructured) map[string]any {
			return map[string]any{"spec": map[string]any{"suspend": suspend}}
		},
	}
}

// reconcileDisabledReason holds off a request Flux would not act on: a suspended
// object is not reconciled, an OCI HelmRepository has no reconciler (`flux
// reconcile` refuses it as static), and a second request waits until the
// controller has handled the first.
func reconcileDisabledReason(object *unstructured.Unstructured) string {
	switch reconcileState(object) {
	case ReconcileSuspended:
		return "Flux does not reconcile a suspended object."
	case "":
		return "Flux does not reconcile an OCI HelmRepository."
	}
	if requested := object.GetAnnotations()[reconcileAnnotation]; requested != "" &&
		requested != crdfacts.Text(object.Object, "status", "lastHandledReconcileAt") {
		return "A reconcile is already pending."
	}
	return ""
}
