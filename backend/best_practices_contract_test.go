/*
 * backend/best_practices_contract_test.go
 *
 * Verifies the generated frontend Best Practices check table is current.
 */

package backend

import (
	"os"
	"testing"

	"github.com/luxury-yacht/app/backend/internal/genbestpractices"
)

func TestGeneratedBestPracticeChecksAreCurrent(t *testing.T) {
	want, err := genbestpractices.Render()
	if err != nil {
		t.Fatalf("render frontend best practice checks: %v", err)
	}
	got, err := os.ReadFile("../frontend/src/shared/bestPractices/bestPracticeChecks.generated.ts")
	if err != nil {
		t.Fatalf("read generated frontend best practice checks: %v", err)
	}
	if string(got) != string(want) {
		t.Fatal("generated frontend best practice checks are stale; run `go generate ./backend`")
	}
}
