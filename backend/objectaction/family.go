package objectaction

import "k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

// FamilyActionDefinition is an object action an add-on family declares for some
// of its kinds. Every family action runs as the generic FamilyAction: the backend
// checks patch on the object, re-checks availability on the live object, and
// sends Patch held to the object's UID and the version it judged.
type FamilyActionDefinition struct {
	// ID is unique across families; the frontend sends it back to run the action.
	ID    string
	Label string
	// Family and Kinds name the objects the action is declared for.
	Family string
	Kinds  []string
	// Offered reports whether the action applies to the object in its current
	// state, as Suspend applies only to an object that is not suspended. An
	// object lists only the actions it is offered, and the backend refuses one
	// the live object no longer is. Nil offers the action to every object of its
	// kinds.
	Offered func(object *unstructured.Unstructured) bool
	// DisabledReason says why the live object cannot take the action now, or
	// returns "" when it can.
	DisabledReason func(object *unstructured.Unstructured) string
	// Patch is the JSON merge patch the action sends. The caller adds the UID and version guards.
	Patch func(object *unstructured.Unstructured) map[string]any
}

// FamilyActionAvailability is one family action an object offers, as its
// details report it. A non-empty DisabledReason shows the action disabled.
type FamilyActionAvailability struct {
	ID             string `json:"id"`
	DisabledReason string `json:"disabledReason,omitempty"`
}

// FamilyWebLinkDefinition is a page of an add-on's own web UI that a family
// offers for some of its objects. Opening one writes nothing to the cluster, so it
// needs no permission and never runs through RunObjectAction. The family decides
// which objects offer it and builds the address from what the cluster holds.
type FamilyWebLinkDefinition struct {
	// ID is unique across families; the generator emits Label under it.
	ID    string
	Label string
}

// FamilyWebLink is one web page an object offers, as its details or hydrated row
// report it. A family offers a link only when it can build the page's address.
type FamilyWebLink struct {
	ID  string `json:"id"`
	URL string `json:"url"`
}
