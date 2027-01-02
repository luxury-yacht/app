package main

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// go test reports a normal pass for a test whose body was removed. Inspect
// the registered declarations independently of the runner that counts passes.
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
	for pkg, tests := range checks {
		checkRegisteredTests(t, pkg, tests)
	}
}

func checkRegisteredTests(t *testing.T, pkg string, tests map[string]string) {
	t.Helper()
	paths, err := filepath.Glob(repositoryPath(pkg, "*_test.go"))
	require.NoError(t, err)
	for _, path := range paths {
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
		require.NoError(t, err)
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil {
				continue
			}
			if id, found := tests[fn.Name.Name]; found {
				require.Truef(t, canReportFailure(fn), "%s: %s must check a result or pass the test to a helper", id, fn.Name.Name)
				delete(tests, fn.Name.Name)
			}
		}
	}
	require.Emptyf(t, tests, "%s is missing registered tests", pkg)
}

// Accept helper-based checks and subtests as well as direct assertions.
// A log, fixture setup or an unconditional return is insufficient.
func canReportFailure(fn *ast.FuncDecl) bool {
	params := fn.Type.Params.List
	if len(params) != 1 || len(params[0].Names) != 1 || fn.Body == nil {
		return false
	}
	name := params[0].Names[0].Name
	for _, statement := range fn.Body.List {
		if _, stop := statement.(*ast.ReturnStmt); stop {
			return false
		}
		for node := range ast.Preorder(statement) {
			if call, ok := node.(*ast.CallExpr); ok && usesTestForCheck(call, name) {
				return true
			}
		}
	}
	return false
}

func usesTestForCheck(call *ast.CallExpr, name string) bool {
	for _, arg := range call.Args {
		if arg, ok := arg.(*ast.Ident); ok && arg.Name == name {
			return true
		}
	}
	method, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	receiver, ok := method.X.(*ast.Ident)
	if !ok || receiver.Name != name {
		return false
	}
	switch method.Sel.Name {
	case "Error", "Errorf", "Fatal", "Fatalf", "Fail", "FailNow", "Run":
		return true
	}
	return false
}

func TestGoEvidenceDistinguishesChecksFromSetup(t *testing.T) {
	for body, want := range map[string]bool{
		"": false,
		"test.Parallel(); test.Log(test.TempDir())": false,
		"return; test.Fatal()":                      false,
		"if !valid { test.Fail() }":                 true,
		"verify(test, result)":                      true,
	} {
		file, err := parser.ParseFile(token.NewFileSet(), "", "package guard\nfunc TestGuard(test *testing.T) {"+body+"}", 0)
		require.NoError(t, err)
		require.Equal(t, want, canReportFailure(file.Decls[0].(*ast.FuncDecl)), body)
	}
}
