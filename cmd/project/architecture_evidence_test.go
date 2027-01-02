package main

import (
	"encoding/json"
	"go/constant"
	"iter"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/tools/go/packages"
	"golang.org/x/tools/go/ssa"
	"golang.org/x/tools/go/ssa/ssautil"
)

// A successful go test result does not tell us whether the test can fail.
// Inspect the compiled test variant, so build tags, aliases and callbacks
// have the same meaning here as when the registered tests execute.
func TestRegisteredGoChecksCanFail(t *testing.T) {
	var inventory map[string][2]string
	require.NoError(t, json.Unmarshal(readTestFileBytes(t, repositoryPath("frontend", "scripts", "architecture-checks.json")), &inventory))
	checks := make(map[string]map[string]string)
	for id, entry := range inventory {
		pkg, name := entry[0], entry[1]
		if strings.Contains(pkg, ".test.") {
			continue
		}
		if checks[pkg] == nil {
			checks[pkg] = make(map[string]string)
		}
		checks[pkg][name] = id
	}
	require.NotEmpty(t, checks)
	for pkg, code := range compiledTests(t, slices.Collect(maps.Keys(checks))) {
		checkTestFunctions(t, code, checks[pkg])
	}
	for pkg, missing := range checks {
		require.Emptyf(t, missing, "%s is missing registered tests", pkg)
	}
}

func checkTestFunctions(t *testing.T, code *ssa.Package, checks map[string]string) {
	t.Helper()
	for name, id := range checks {
		if fn := code.Func(name); fn != nil {
			if !canReportFailure(fn) {
				t.Errorf("%s: %s must exercise a check, including its subtests", id, name)
			}
			delete(checks, name)
		}
	}
}

func compiledTests(t *testing.T, paths []string) iter.Seq2[string, *ssa.Package] {
	t.Helper()
	const prefix = "github.com/luxury-yacht/app/"
	patterns := make([]string, 0, len(paths))
	for _, pkg := range paths {
		patterns = append(patterns, prefix+pkg)
	}
	loaded, err := packages.Load(&packages.Config{Mode: packages.LoadSyntax | packages.NeedForTest, Tests: true, Context: t.Context(), Dir: repositoryPath(".")}, patterns...)
	require.NoError(t, err)
	var tests []*packages.Package
	for _, pkg := range loaded {
		require.Empty(t, pkg.Errors, pkg.ID)
		if pkg.ForTest != "" && (pkg.PkgPath == pkg.ForTest || pkg.PkgPath == pkg.ForTest+"_test") {
			tests = append(tests, pkg)
		}
	}
	_, code := ssautil.Packages(tests, 0)
	return func(yield func(string, *ssa.Package) bool) {
		for i, pkg := range code {
			pkg.Build()
			if !yield(strings.TrimPrefix(tests[i].ForTest, prefix), pkg) {
				return
			}
		}
	}
}

// Look only at reachable calls. Reading a test handle, logging it, or
// constructing a closure containing an assertion is not a check.
func canReportFailure(fn *ssa.Function) bool {
	return checksResult(fn, make(map[*ssa.Function]bool))
}

func checksResult(fn *ssa.Function, seen map[*ssa.Function]bool) bool {
	if fn == nil || seen[fn] {
		return false
	}
	seen[fn] = true
	defer delete(seen, fn)
	checked := false
	for call := range reachableCalls(fn) {
		target := call.StaticCallee()
		if startsSubtest(target) {
			child := callback(call.Args[len(call.Args)-1])
			if child != nil && !checksResult(child, seen) {
				return false
			}
			checked = checked || child != nil
			continue
		}
		checked = checked || checksCall(call, seen)
	}
	return checked
}

func callback(v ssa.Value) *ssa.Function {
	switch fn := v.(type) {
	case *ssa.Function:
		return fn
	case *ssa.MakeClosure:
		return fn.Fn.(*ssa.Function)
	}
	return nil
}

func checksCall(call *ssa.CallCommon, seen map[*ssa.Function]bool) bool {
	if fn := call.StaticCallee(); fn != nil && (reportsFailure(fn) || checksResult(fn, seen)) {
		return true
	}
	// Iterators, cleanup and higher order checks receive the function
	// containing the assertion as a callback.

	for _, arg := range call.Args {
		if fn := callback(arg); fn != nil && (reportsFailure(fn) || checksResult(fn, seen)) {
			return true
		}
	}
	return false
}

func methodPackage(fn *ssa.Function) string {
	if obj := fn.Object(); obj != nil && obj.Pkg() != nil {
		return obj.Pkg().Path()
	}
	return ""
}

func startsSubtest(fn *ssa.Function) bool {
	return fn != nil && methodPackage(fn) == "testing" && fn.Object().Name() == "Run"
}

func reportsFailure(fn *ssa.Function) bool {
	switch methodPackage(fn) {
	case "testing":
		return slices.Contains([]string{"Error", "Errorf", "Fatal", "Fatalf", "Fail", "FailNow"}, fn.Object().Name())
	case "github.com/stretchr/testify/assert", "github.com/stretchr/testify/require":
		return fn.Object().Name() != "New"
	}
	return false
}

func reachableCalls(fn *ssa.Function) iter.Seq[*ssa.CallCommon] {
	return func(yield func(*ssa.CallCommon) bool) {
		for _, block := range reachableBlocks(fn) {
			for _, inst := range block.Instrs {
				if call, ok := inst.(ssa.CallInstruction); ok && !yield(call.Common()) {
					return
				}
			}
		}
	}
}

// Constant branches can survive lowering to SSA. Ignore disabled checks
// and visit each block at most once, including loop bodies.
func reachableBlocks(fn *ssa.Function) []*ssa.BasicBlock {
	if len(fn.Blocks) == 0 {
		return nil
	}
	blocks := []*ssa.BasicBlock{fn.Blocks[0]}
	seen := map[*ssa.BasicBlock]bool{blocks[0]: true}
	for i := 0; i < len(blocks); i++ {
		for _, next := range successors(blocks[i]) {
			if !seen[next] {
				seen[next] = true
				blocks = append(blocks, next)
			}
		}
	}
	return blocks
}

func successors(b *ssa.BasicBlock) []*ssa.BasicBlock {
	if branch, ok := b.Instrs[len(b.Instrs)-1].(*ssa.If); ok {
		if c, ok := branch.Cond.(*ssa.Const); ok && c.Value != nil && c.Value.Kind() == constant.Bool {
			if constant.BoolVal(c.Value) {
				return b.Succs[:1]
			}
			return b.Succs[1:]
		}
	}
	return b.Succs
}

// These are real compiled examples in an isolated test package. They
// exercise verification without disabling a guarantee in this checkout.
func TestGoEvidenceDistinguishesChecksFromSetup(t *testing.T) {
	const fixture = "cmd/project/testdata/evidence"
	var inspected bool
	for _, code := range compiledTests(t, []string{fixture}) {
		inspected = true
		for name, want := range map[string]bool{
			"TestAlias": true, "TestForward": true, "TestHelper": true, "TestIterator": true,
			"TestLog": false, "TestUncalled": false, "TestEmptyChild": false, "TestSetup": false, "TestDisabled": false,
		} {
			fn := code.Func(name)
			require.NotNil(t, fn, name)
			require.Equal(t, want, canReportFailure(fn), name)
		}
	}
	require.True(t, inspected)
}
