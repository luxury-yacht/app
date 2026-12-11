package genobjectactions

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/luxury-yacht/app/backend/resources/customresource"
)

// Per-kind action eligibility is generated into the kind facets table
// (genkindfacets); this catalog carries only the action vocabulary.
func TestRenderIncludesBackendActionVocabulary(t *testing.T) {
	generated, err := Render()
	if err != nil {
		t.Fatalf("render object actions: %v", err)
	}
	contract := string(generated)

	for _, expected := range []string{
		"export const OBJECT_ACTION_IDS",
		`"backendAction":"restart"`,
		`"backendAction":"startDrain"`,
		"export const NODE_ACTION_PERMISSIONS",
	} {
		if !strings.Contains(contract, expected) {
			t.Errorf("generated contract missing %q", expected)
		}
	}
	for _, unexpected := range []string{"kindCapabilities", "OBJECT_ACTION_KIND_CAPABILITIES"} {
		if strings.Contains(contract, unexpected) {
			t.Errorf("generated contract still carries per-kind data %q", unexpected)
		}
	}
}

// renderedCatalog decodes the catalog literal the frontend imports.
func renderedCatalog(t *testing.T) generatedCatalog {
	t.Helper()
	generated, err := Render()
	if err != nil {
		t.Fatalf("render object actions: %v", err)
	}
	_, rest, found := strings.Cut(string(generated), "const catalog = ")
	literal, _, closed := strings.Cut(rest, " as const;")
	if !found || !closed {
		t.Fatal("generated contract has no catalog literal")
	}
	var catalog generatedCatalog
	if err := json.Unmarshal([]byte(literal), &catalog); err != nil {
		t.Fatalf("decode catalog literal: %v", err)
	}
	return catalog
}

// Copy Files opens a frontend dialog instead of going through RunObjectAction,
// so it is in the vocabulary without a backend action, and it is gated by the
// pod exec grants: either verb on core/v1 pods/exec in the pod's namespace.
func TestRenderOffersCopyFilesGatedByEitherPodExecGrant(t *testing.T) {
	catalog := renderedCatalog(t)

	const id = "copy-files"
	if got := catalog.IDs["copyFiles"]; got != id {
		t.Fatalf("copyFiles id = %q, want %q", got, id)
	}
	definition, ok := catalog.Definitions[id]
	if !ok {
		t.Fatalf("no definition for %q", id)
	}
	if definition.BackendAction != "" {
		t.Errorf("Copy Files runs backend action %q; it must not go through RunObjectAction", definition.BackendAction)
	}
	for _, mutating := range catalog.MutatingIDs {
		if mutating == id {
			t.Errorf("%q is listed as a RunObjectAction action", id)
		}
	}

	verbs := map[string]bool{}
	for _, entry := range catalog.PodExecPermissions {
		permission := entry["permission"]
		verbs[permission.Verb] = true
		group := "<absent>"
		if permission.Group != nil {
			group = *permission.Group
		}
		if group != "" || permission.Version != "v1" || permission.ResourceKind != "Pod" || permission.Subresource != "exec" {
			t.Errorf("exec grant %q targets %s/%s %s/%s, want core/v1 Pod/exec", permission.ID, group, permission.Version, permission.ResourceKind, permission.Subresource)
		}
		// The permission store answers per namespace, never per object name.
		if !permission.Namespace || permission.Name {
			t.Errorf("exec grant %q is scoped namespace=%t name=%t, want the pod's namespace only", permission.ID, permission.Namespace, permission.Name)
		}
		if permission.Slot != "copyFiles" {
			t.Errorf("exec grant %q fills slot %q, want copyFiles", permission.ID, permission.Slot)
		}
	}
	if len(verbs) != 2 || !verbs["get"] || !verbs["create"] {
		t.Errorf("exec grant verbs = %v, want get and create", verbs)
	}
}

// Edit YAML opens the object panel's YAML tab in edit mode instead of going
// through RunObjectAction, so it has no backend action. Its menu item is gated
// by patch on the object itself, the verb the YAML save checks.
func TestRenderOffersEditYAMLGatedByPatchOnTheObject(t *testing.T) {
	catalog := renderedCatalog(t)

	const id = "edit-yaml"
	if got := catalog.IDs["editYaml"]; got != id {
		t.Fatalf("editYaml id = %q, want %q", got, id)
	}
	definition, ok := catalog.Definitions[id]
	if !ok {
		t.Fatalf("no definition for %q", id)
	}
	if definition.BackendAction != "" {
		t.Errorf("Edit YAML runs backend action %q; it must not go through RunObjectAction", definition.BackendAction)
	}
	for _, mutating := range catalog.MutatingIDs {
		if mutating == id {
			t.Errorf("%q is listed as a RunObjectAction action", id)
		}
	}
	permission := definition.Permission
	if permission == nil {
		t.Fatal("Edit YAML carries no permission")
	}
	if permission.Verb != "patch" || permission.Slot != "editYaml" {
		t.Errorf("Edit YAML permission = %s in slot %q, want patch in slot editYaml", permission.Verb, permission.Slot)
	}
	// The object's own kind and identity, not a fixed resource.
	if permission.Group != nil || permission.ResourceKind != "" || permission.Subresource != "" {
		t.Errorf("Edit YAML permission targets a fixed resource %+v, want the object itself", *permission)
	}
	if !permission.Namespace || !permission.Name {
		t.Errorf("Edit YAML permission is scoped namespace=%t name=%t, want the object's namespace and name", permission.Namespace, permission.Name)
	}
}

// frontendOnlyDefinition returns the catalog entry for an action the frontend
// handles itself, failing when it is missing or goes through RunObjectAction.
func frontendOnlyDefinition(t *testing.T, catalog generatedCatalog, key, id string) generatedDefinition {
	t.Helper()
	if got := catalog.IDs[key]; got != id {
		t.Fatalf("%s id = %q, want %q", key, got, id)
	}
	definition, ok := catalog.Definitions[id]
	if !ok {
		t.Fatalf("no definition for %q", id)
	}
	if definition.BackendAction != "" {
		t.Errorf("%q runs backend action %q; it must not go through RunObjectAction", id, definition.BackendAction)
	}
	return definition
}

// Open Logs opens the object panel's Logs tab. Container logs are read from
// pods, so it is gated by get on core/v1 pods/log, the check the panel's Logs
// tab makes: the pod's own, or any pod's in the namespace for the pods an
// object owns.
func TestRenderOffersOpenLogsGatedByGetOnPodLogs(t *testing.T) {
	permission := frontendOnlyDefinition(t, renderedCatalog(t), "viewLogs", "view-logs").Permission
	if permission == nil {
		t.Fatal("Open Logs carries no permission")
	}
	if permission.Verb != "get" || permission.Slot != "viewLogs" {
		t.Errorf("Open Logs permission = %s in slot %q, want get in slot viewLogs", permission.Verb, permission.Slot)
	}
	if permission.Group == nil || *permission.Group != "" || permission.Version != "v1" ||
		permission.ResourceKind != "Pod" || permission.Subresource != "log" {
		t.Errorf("Open Logs permission targets %+v, want core/v1 pods/log", *permission)
	}
	if !permission.Namespace || !permission.Name {
		t.Errorf("Open Logs permission is scoped namespace=%t name=%t, want the namespace and the pod's name", permission.Namespace, permission.Name)
	}
}

// Open Events opens the object panel's Events tab, which needs no grant beyond
// the panel's own.
func TestRenderOffersOpenEventsWithoutAGrant(t *testing.T) {
	definition := frontendOnlyDefinition(t, renderedCatalog(t), "viewEvents", "view-events")
	if definition.Permission != nil {
		t.Errorf("Open Events carries permission %+v, want none", *definition.Permission)
	}
}

// Open Shell opens a pod's Shell tab without starting a session, so it has no
// backend action and no permission of its own: the pod exec grants that gate
// Copy Files and the Shell tab gate it.
func TestRenderOffersOpenShellWithoutABackendAction(t *testing.T) {
	definition := frontendOnlyDefinition(t, renderedCatalog(t), "viewShell", "view-shell")
	if definition.Permission != nil {
		t.Errorf("Open Shell carries permission %+v, want the pod exec grants", *definition.Permission)
	}
}

// Add-on families declare their actions in the backend. They all run as one
// generic RunObjectAction action that carries the family action's ID and is
// gated by patch on the object itself, its own discovered kind and identity.
func TestRenderOffersFamilyActionsAsOneGenericPatchAction(t *testing.T) {
	catalog := renderedCatalog(t)

	const id = "family-action"
	if got := catalog.IDs["familyAction"]; got != id {
		t.Fatalf("familyAction id = %q, want %q", got, id)
	}
	definition, ok := catalog.Definitions[id]
	if !ok {
		t.Fatalf("no definition for %q", id)
	}
	if definition.BackendAction != "familyAction" || catalog.Actions["familyAction"] != "familyAction" {
		t.Errorf("family actions run backend action %q, want familyAction", definition.BackendAction)
	}
	if definition.PayloadFields == nil || len(*definition.PayloadFields) != 1 || (*definition.PayloadFields)[0] != "familyActionId" {
		t.Errorf("family action payload = %v, want [familyActionId]", definition.PayloadFields)
	}
	permission := definition.Permission
	if permission == nil || permission.Verb != "patch" {
		t.Fatalf("family action permission = %+v, want patch", permission)
	}
	if permission.Group != nil || permission.ResourceKind != "" || !permission.Namespace || !permission.Name {
		t.Errorf("family action permission %+v must target the object itself", *permission)
	}
}

// The frontend labels every family action the backend can offer from this
// vocabulary, so each declared ID appears with a label.
func TestRenderLabelsEveryDeclaredFamilyAction(t *testing.T) {
	catalog := renderedCatalog(t)

	if len(customresource.FamilyActions) == 0 {
		t.Fatal("no family actions are declared")
	}
	for _, declared := range customresource.FamilyActions {
		generated, ok := catalog.FamilyActions[declared.ID]
		if !ok || generated.Label == "" {
			t.Errorf("family action %q has no generated label", declared.ID)
		}
	}
}
