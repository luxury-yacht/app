// Sample tests for the evidence checker. Only the test collector reads this package.
package evidence

import (
	"slices"
	"testing"
)

func TestAlias(t *testing.T) {
	result := t
	if result.Name() == "" {
		result.Error("missing test name")
	}
}

func TestForward(t *testing.T) { checkName(t.Name(), t.Error) }

func checkName(name string, report func(...any)) {
	if name == "" {
		report("missing test name")
	}
}

func TestHelper(t *testing.T) { t.Run("child", verify) }
func verify(t *testing.T) {
	t.Helper()
	if t.Name() == "" {
		t.Fatal("missing test name")
	}
}

func TestIterator(t *testing.T) {
	for name := range slices.Values([]string{t.Name()}) {
		if name == "" {
			t.Error("missing test name")
		}
	}
}

func TestLog(t *testing.T) { t.Log(t) }
func TestUncalled(t *testing.T) {
	check := func() { t.Error("never invoked") }
	_ = check
}

func TestEmptyChild(t *testing.T) {
	verify(t)
	t.Run("empty", func(t *testing.T) { t.Log("TODO") })
}
func TestSetup(t *testing.T) { setup(t) }
func setup(t *testing.T)     { t.Helper(); t.Log("ready") }

func TestDisabled(t *testing.T) {
	const disabled = true
	if !disabled {
		t.Error("unreachable")
	}
}
