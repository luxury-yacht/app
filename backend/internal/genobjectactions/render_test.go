package genobjectactions

import (
	"encoding/json"
	"strings"
	"testing"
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
