package customresource

import (
	"fmt"
	"slices"
	"strings"

	"github.com/luxury-yacht/app/backend/objectaction"
	"github.com/luxury-yacht/app/backend/resourcekind"
	"github.com/luxury-yacht/app/backend/resources/argocd"
	"github.com/luxury-yacht/app/backend/resources/flux"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// FamilyActions are the object actions every add-on family declares.
var FamilyActions = slices.Concat(argocd.Actions, flux.Actions)

// FamilyWebLinks are the web-UI pages every add-on family declares; the
// generator emits their labels.
var FamilyWebLinks = slices.Concat(argocd.WebLinks)

func declaredFor(definition objectaction.FamilyActionDefinition, family, kind string) bool {
	return family != "" && definition.Family == family && slices.Contains(definition.Kinds, kind)
}

// ResolveFamilyAction returns the family action with this ID when it is declared
// for objects of this group, kind and scope.
func ResolveFamilyAction(id, group, kind string, namespaced bool) (objectaction.FamilyActionDefinition, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return objectaction.FamilyActionDefinition{}, fmt.Errorf("family action requires familyActionId")
	}
	index := slices.IndexFunc(FamilyActions, func(definition objectaction.FamilyActionDefinition) bool {
		return definition.ID == id
	})
	if index < 0 {
		return objectaction.FamilyActionDefinition{}, fmt.Errorf("unknown family action %q", id)
	}
	definition := FamilyActions[index]
	if !declaredFor(definition, resourcekind.FamilyForResource(group, kind, namespaced), kind) {
		return objectaction.FamilyActionDefinition{}, fmt.Errorf("family action %q does not apply to %s %s", id, group, kind)
	}
	return definition, nil
}

// FamilyActionOffered reports whether the action applies to the object in its
// current state.
func FamilyActionOffered(definition objectaction.FamilyActionDefinition, object *unstructured.Unstructured) bool {
	return definition.Offered == nil || definition.Offered(object)
}

// FamilyActionDisabledReason is why the live object cannot take the action now,
// or "" when it can.
func FamilyActionDisabledReason(definition objectaction.FamilyActionDefinition, object *unstructured.Unstructured) string {
	if definition.DisabledReason == nil {
		return ""
	}
	return definition.DisabledReason(object)
}

// familyActionAvailability lists the family actions declared for and offered to
// this object, in declaration order, each with the reason it is unavailable, if
// any.
func familyActionAvailability(family string, object *unstructured.Unstructured) []objectaction.FamilyActionAvailability {
	var available []objectaction.FamilyActionAvailability
	for _, definition := range FamilyActions {
		if declaredFor(definition, family, object.GetKind()) && FamilyActionOffered(definition, object) {
			available = append(available, objectaction.FamilyActionAvailability{
				ID: definition.ID, DisabledReason: FamilyActionDisabledReason(definition, object),
			})
		}
	}
	return available
}
