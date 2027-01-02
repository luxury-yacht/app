//go:build !headless

package backend

import (
	"go/ast"
	"go/parser"
	"go/token"
	"reflect"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDesktopServiceCommandsDelegateToTheirDeclaredOwners(t *testing.T) {
	expectedOwners := map[string]struct {
		field string
		count int
	}{
		"FavoritesCommands":      {field: "favorites", count: 7},
		"UIStateCommands":        {field: "uiState", count: 7},
		"NamedWorkspaceCommands": {field: "namedWorkspaces", count: 7},
		"PreferencesCommands":    {field: "preferences", count: 15},
		"DataManagementCommands": {field: "dataManagement", count: 5},
		"ClusterAttentionCommands": {
			field: "attention", count: 7,
		},
		"WorkspaceCommands":      {field: "workspace", count: 6},
		"ClusterRuntimeCommands": {field: "clusterRuntime", count: 3},
		"ResourceCommands":       {field: "resources", count: 19},
		"NodeCostCommands":       {field: "nodeCosts", count: 2},
		"OperationsCommands":     {field: "operations", count: 15},
		"UpdateCommands":         {field: "updates", count: 6},
		"AppLogCommands":         {field: "logs", count: 5},
		"DesktopShellCommands":   {field: "desktopShell", count: 7},
		"PanelWindowCommands":    {field: "panelWindows", count: 28},
		"PanelMetricsCommands":   {field: "panelMetrics", count: 2},
	}

	service := reflect.TypeFor[DesktopService]()
	seen := make(map[string]string)
	for interfaceName, owner := range expectedOwners {
		field, found := service.FieldByName(owner.field)
		require.Truef(t, found, "missing %s", owner.field)
		require.Equal(t, reflect.Interface, field.Type.Kind(), owner.field)
		require.Equal(t, interfaceName, field.Type.Name(), owner.field)
		require.Equal(t, owner.count, field.Type.NumMethod(), interfaceName)
		for method := range field.Type.Methods() {
			if previous, duplicate := seen[method.Name]; duplicate {
				t.Fatalf("command %s belongs to both %s and %s", method.Name, previous, interfaceName)
			}
			seen[method.Name] = owner.field
		}
	}
	require.Len(t, seen, 141)
	_, declarations := backendProductionDeclarations(t)
	delegations := desktopCommandDelegations(declarations)
	verifyDesktopDelegations(t, seen, delegations)
}

func verifyDesktopDelegations(t *testing.T, seen, delegations map[string]string) {
	t.Helper()
	for method, owner := range seen {
		if delegations[method] != owner+"."+method {
			t.Errorf("%s must delegate only to %s.%s, got %q", method, owner, method, delegations[method])
		}
	}
	// The compiled method set also includes methods added through aliases or
	// embedded fields that a receiver-name scan cannot discover.
	for method := range reflect.TypeFor[*DesktopService]().Methods() {
		if _, declared := seen[method.Name]; !declared && !frameworkMethod(method.Name) {
			t.Errorf("undeclared DesktopService command %s", method.Name)
		}
	}
	require.Equal(t, len(seen), len(delegations))
}

func frameworkMethod(name string) bool {
	switch name {
	case "ServiceStartup", "ServiceShutdown", "ServeHTTP", "BindingModelAnchor":
		return true // Wails lifecycle, HTTP handler and generated DTO registration
	}
	return false
}

func desktopCommandDelegations(declarations []ast.Decl) map[string]string {
	result := make(map[string]string)
	for _, declaration := range declarations {
		function, ok := declaration.(*ast.FuncDecl)
		if !ok || backendReceiverName(function) != "DesktopService" {
			continue
		}
		if frameworkMethod(function.Name.Name) {
			continue
		}
		result[function.Name.Name] = desktopDelegation(function)
	}
	return result
}

// Caller validation can precede the command, but the transport must use its
// receiver exactly once, for the returned owner call (or a void command).
func desktopDelegation(function *ast.FuncDecl) string {
	receiver := function.Recv.List[0].Names
	if len(receiver) != 1 || function.Body == nil || len(function.Body.List) == 0 {
		return ""
	}
	uses := 0
	ast.Inspect(function.Body, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok && id.Name == receiver[0].Name {
			uses++
		}
		return true
	})
	if uses != 1 {
		return ""
	}
	body := function.Body.List
	var expr ast.Expr
	switch last := body[len(body)-1].(type) {
	case *ast.ReturnStmt:
		if len(last.Results) != 1 {
			return ""
		}
		expr = last.Results[0]
	case *ast.ExprStmt:
		expr = last.X
	}
	return delegatedMethod(expr, receiver[0].Name)
}

func delegatedMethod(expr ast.Expr, receiver string) string {
	call, ok := expr.(*ast.CallExpr)
	if !ok {
		return ""
	}
	method, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return ""
	}
	owner, ok := method.X.(*ast.SelectorExpr)
	if !ok {
		return ""
	}
	if name, ok := owner.X.(*ast.Ident); !ok || name.Name != receiver {
		return ""
	}
	return owner.Sel.Name + "." + method.Sel.Name
}

func TestDesktopCommandCannotHideAnotherOwnersWriteBeforeReturning(t *testing.T) {
	parsed, err := parser.ParseFile(token.NewFileSet(), "extra.go", `package backend
func (service *DesktopService) GetFavorites() ([]Favorite,error) {
	service.logs.ClearAppLogs()
	return service.favorites.GetFavorites()
}
func (service *DesktopService) DeleteFavorite(id string) error {
	return service.favorites.DeleteFavorite(id)
}`, 0)
	require.NoError(t, err)
	require.Equal(t, map[string]string{"GetFavorites": "", "DeleteFavorite": "favorites.DeleteFavorite"}, desktopCommandDelegations(parsed.Decls))
}
