//go:build !headless

package backend

import (
	"go/ast"
	"go/parser"
	"go/token"
	"reflect"
	"slices"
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
	for owner, function := range backendMethods(declarations) {
		if owner != "DesktopService" {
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
	return delegatedMethod(function, expr, receiver[0].Name)
}

func delegatedMethod(function *ast.FuncDecl, expr ast.Expr, receiver string) string {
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
	if !forwardsCommandArguments(function, owner.Sel.Name, call.Args) {
		return ""
	}
	return owner.Sel.Name + "." + method.Sel.Name
}

// A call to the correct owner can still silently swap two strings, replace
// the requested cluster, or introduce an unrelated side effect.
func forwardsCommandArguments(function *ast.FuncDecl, owner string, args []ast.Expr) bool {
	var params []string
	for _, field := range function.Type.Params.List {
		for _, name := range field.Names {
			params = append(params, name.Name)
		}
	}
	body := function.Body.List
	before := body[:len(body)-1]
	name := function.Name.Name
	switch {
	case name == "ExecuteApplicationMenuCommand":
		// The menu resolves the sender from the native context. Its actual
		// name and rejection without a sender are covered by panel tests.
		return len(params) == 2 && len(args) == 2 && commandIdentifier(args[0]) != "" && commandIdentifier(args[1]) == params[1]
	case owner == "panelWindows" || owner == "namedWorkspaces" && name != "ListNamedWorkspaces" || name == "ApplyClusterWorkspace":
		if !validatesWindow(name, before, params) {
			return false
		}
		params = forwardedWindowParams(name, params)
	case len(before) != 0:
		return false
	}
	return slices.EqualFunc(args, params, func(arg ast.Expr, param string) bool {
		return commandIdentifier(arg) == param
	})
}

func commandIdentifier(expr ast.Expr) string {
	if id, ok := ast.Unparen(expr).(*ast.Ident); ok {
		return id.Name
	}
	return ""
}

func forwardedWindowParams(name string, params []string) []string {
	switch name {
	case "SaveNamedWorkspace", "OpenNamedWorkspace", "CloseClusterView":
		return params // these operations also need the caller's cancellation
	case "DeleteNamedWorkspace", "RenameNamedWorkspace":
		return params[2:] // both the context and the sender are transport-only
	default:
		return params[1:]
	}
}

func validatesWindow(name string, before []ast.Stmt, params []string) bool {
	steps := 1
	if name == "ApplyClusterWorkspace" {
		steps++ // also checks the page generation
	}
	if len(before) != steps || len(params) < 2 {
		return false
	}
	guard, ok := before[0].(*ast.IfStmt)
	if !ok || guard.Else != nil || len(guard.Body.List) != 1 {
		return false
	}
	if _, returns := guard.Body.List[0].(*ast.ReturnStmt); !returns {
		return false
	}
	check := windowValidationCall(guard)
	if check == nil || commandIdentifier(check.Args[0]) != params[0] {
		return false
	}
	if name == "ApplyClusterWorkspace" {
		selector, ok := check.Args[1].(*ast.SelectorExpr)
		return ok && commandIdentifier(selector.X) == params[1] && selector.Sel.Name == "WindowID"
	}
	return commandIdentifier(check.Args[1]) == params[1]
}

func windowValidationCall(guard *ast.IfStmt) *ast.CallExpr {
	assignment, ok := guard.Init.(*ast.AssignStmt)
	if !ok || len(assignment.Rhs) != 1 || len(assignment.Lhs) != 1 {
		return nil
	}
	condition, ok := guard.Cond.(*ast.BinaryExpr)
	if !ok || condition.Op != token.NEQ || commandIdentifier(condition.X) != commandIdentifier(assignment.Lhs[0]) || commandIdentifier(condition.Y) != "nil" {
		return nil
	}
	check, ok := assignment.Rhs[0].(*ast.CallExpr)
	if !ok || commandIdentifier(check.Fun) != "validatePanelCommandCaller" || len(check.Args) != 2 {
		return nil
	}
	return check
}

func TestDesktopCommandCannotHideAnotherOwnersWriteBeforeReturning(t *testing.T) {
	parsed, err := parser.ParseFile(token.NewFileSet(), "extra.go", `package backend
func (service *DesktopService) GetFavorites() ([]Favorite,error) {
	service.logs.ClearAppLogs()
	return service.favorites.GetFavorites()
}
type transport = DesktopService
func (service *transport) GetFavoriteClusters() ([]string, error) {
    updateLastCluster()
    return service.favorites.GetFavoriteClusters()
}
func (s *DesktopService) GetClusterFindingIgnores(clusterID, domain string) (*ClusterFindingIgnores,error) {
    return s.attention.GetClusterFindingIgnores(domain,clusterID)
}
func (s *DesktopService) GetClusterAllowedNamespaces(clusterID string) ([]string,error) {
    return s.workspace.GetClusterAllowedNamespaces("other")
}
func (s *DesktopService) OpenClusterWindow(ctx context.Context, windowName, clusterID string) error {
    return s.panelWindows.OpenClusterWindow(windowName, clusterID)
}
func (s *DesktopService) ClosePanelWorkspaceObject(ctx context.Context, windowName, clusterID, panelID string) error {
    if err := validatePanelCommandCaller(ctx, windowName); err != nil { return err }
    return s.panelWindows.ClosePanelWorkspaceObject(windowName, clusterID, panelID)
}
func (service *DesktopService) DeleteFavorite(id string) error {
	return service.favorites.DeleteFavorite(id)
}`, 0)
	require.NoError(t, err)
	require.Equal(t, map[string]string{
		"GetFavorites": "", "GetFavoriteClusters": "", "GetClusterFindingIgnores": "", "GetClusterAllowedNamespaces": "", "OpenClusterWindow": "",
		"DeleteFavorite": "favorites.DeleteFavorite", "ClosePanelWorkspaceObject": "panelWindows.ClosePanelWorkspaceObject",
	}, desktopCommandDelegations(parsed.Decls))
}
