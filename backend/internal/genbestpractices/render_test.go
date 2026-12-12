package genbestpractices

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/luxury-yacht/app/backend/bestpractices"
)

// renderedChecks decodes the check table literal the frontend imports.
func renderedChecks(t *testing.T) map[string]generatedCheck {
	t.Helper()
	generated, err := Render()
	if err != nil {
		t.Fatalf("render best practice checks: %v", err)
	}
	_, rest, found := strings.Cut(string(generated), "BEST_PRACTICE_CHECKS: Readonly<Record<string, BestPracticeCheckDefinition>> = ")
	literal, _, closed := strings.Cut(rest, ";\n")
	if !found || !closed {
		t.Fatal("generated table has no BEST_PRACTICE_CHECKS literal")
	}
	var checks map[string]generatedCheck
	if err := json.Unmarshal([]byte(literal), &checks); err != nil {
		t.Fatalf("decode check table: %v", err)
	}
	return checks
}

// The frontend shows a finding's severity, why it matters and how to fix it
// from this table, keyed by the check ID the finding carries, so every
// registered check must be in it exactly as the registry defines it.
func TestRenderCarriesEveryCheckAsTheRegistryDefinesIt(t *testing.T) {
	rendered := renderedChecks(t)
	checks := bestpractices.Checks()
	if len(rendered) != len(checks) {
		t.Fatalf("rendered %d checks, registry has %d", len(rendered), len(checks))
	}
	for _, check := range checks {
		got, ok := rendered[string(check.ID)]
		if !ok {
			t.Errorf("%s is missing", check.ID)
			continue
		}
		want := generatedCheck{
			Label: check.Label, Category: string(check.Category), Severity: string(check.Severity),
			Why: check.Why, Fix: check.Fix, Example: check.Example,
		}
		if got.Label != want.Label || got.Category != want.Category || got.Severity != want.Severity ||
			got.Why != want.Why || got.Example != want.Example || strings.Join(got.Fix, "\n") != strings.Join(want.Fix, "\n") {
			t.Errorf("%s = %+v, want %+v", check.ID, got, want)
		}
	}
}

// The severity type lists the registry's severities, worst first.
func TestRenderTypesSeverityFromTheRegistry(t *testing.T) {
	generated, err := Render()
	if err != nil {
		t.Fatalf("render best practice checks: %v", err)
	}
	if !strings.Contains(string(generated), "export type BestPracticeSeverity = 'high' | 'medium' | 'low';") {
		t.Fatal("generated table does not type the registry's severities")
	}
}

// Cards name a finding's category, so the table labels every category.
func TestRenderLabelsEveryCategory(t *testing.T) {
	generated, err := Render()
	if err != nil {
		t.Fatalf("render best practice checks: %v", err)
	}
	_, rest, found := strings.Cut(string(generated), "BEST_PRACTICE_CATEGORY_LABELS: Readonly<Record<string, string>> = ")
	literal, _, closed := strings.Cut(rest, ";\n")
	if !found || !closed {
		t.Fatal("generated table has no BEST_PRACTICE_CATEGORY_LABELS literal")
	}
	var labels map[string]string
	if err := json.Unmarshal([]byte(literal), &labels); err != nil {
		t.Fatalf("decode category labels: %v", err)
	}
	categories := bestpractices.Categories()
	if len(labels) != len(categories) {
		t.Fatalf("rendered %d categories, registry has %d", len(labels), len(categories))
	}
	for _, category := range categories {
		if labels[string(category.ID)] != category.Label {
			t.Errorf("%s label = %q, want %q", category.ID, labels[string(category.ID)], category.Label)
		}
	}
}
