//go:build !headless

package backend

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestApplicationRuntimeIsReferenceOnly(t *testing.T) {
	runtime := NewApplicationRuntime(nil)
	require.NotNil(t, runtime)

	require.NotNil(t, runtime.engineComponents)
	for _, runtimeType := range []reflect.Type{reflect.TypeOf(ApplicationRuntime{}), reflect.TypeOf(engineComponents{})} {
		require.Zero(t, runtimeType.NumMethod(), "the composition root must not own behavior")
		for index := 0; index < runtimeType.NumField(); index++ {
			field := runtimeType.Field(index)
			require.Equalf(t, reflect.Pointer, field.Type.Kind(), "composition field %s must be a component reference", field.Name)
			require.Truef(t, field.IsExported() || field.Anonymous && field.Type == reflect.TypeOf((*engineComponents)(nil)), "composition field %s must be wired directly without root accessors", field.Name)
		}
	}
}

// Include every production source file, including platform-specific wiring.
func backendProductionDeclarations(t *testing.T) (*token.FileSet, []ast.Decl) {
	t.Helper()
	paths, err := filepath.Glob("*.go")
	require.NoError(t, err)
	files := token.NewFileSet()
	var declarations []ast.Decl
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		parsed, parseErr := parser.ParseFile(files, path, nil, parser.SkipObjectResolution)
		require.NoError(t, parseErr)
		declarations = append(declarations, parsed.Decls...)
	}
	return files, declarations
}

func TestBackendOwnersDoNotRetainTheCompositionRoot(t *testing.T) {
	files, declarations := backendProductionDeclarations(t)
	structures, aliases := backendTypeDeclarations(declarations)
	for _, named := range structures {
		for _, field := range named.Type.(*ast.StructType).Fields.List {
			if !compositionField(named.Name.Name, field) && referencesRoot(field.Type, aliases, map[string]bool{}) {
				t.Errorf("%s: %s must receive focused collaborators, never the composition root", files.Position(field.Pos()), named.Name.Name)
			}
		}
	}
}

func backendTypeDeclarations(declarations []ast.Decl) ([]*ast.TypeSpec, map[string]ast.Expr) {
	aliases := make(map[string]ast.Expr)
	var structures []*ast.TypeSpec
	for _, declaration := range declarations {
		general, ok := declaration.(*ast.GenDecl)
		if !ok || general.Tok != token.TYPE {
			continue
		}
		for _, spec := range general.Specs {
			named := spec.(*ast.TypeSpec)
			if _, ok := named.Type.(*ast.StructType); ok {
				structures = append(structures, named)
			} else {
				aliases[named.Name.Name] = named.Type
			}
		}
	}
	return structures, aliases
}

func compositionField(name string, field *ast.Field) bool {
	if !isPointerToIdentifier(field.Type, "engineComponents") {
		return false
	}
	return name == "ApplicationRuntime" && len(field.Names) == 0 ||
		name == "HeadlessEngine" && len(field.Names) == 1 && field.Names[0].Name == "core"
}

// Inspect containers and package-local aliases; a field referencing an
// unrelated package's same-named type is not a reference to this root.
func referencesRoot(expr ast.Expr, aliases map[string]ast.Expr, visited map[string]bool) bool {
	found := false
	ast.Inspect(expr, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.SelectorExpr:
			return false
		case *ast.Ident:
			name := node.Name
			if name == "ApplicationRuntime" || name == "engineComponents" || name == "HeadlessEngine" {
				found = true
			} else if aliases[name] != nil && !visited[name] {
				visited[name] = true
				found = found || referencesRoot(aliases[name], aliases, visited)
			}
		}
		return !found
	})
	return found
}

func backendOwnerTypes() []reflect.Type {
	return []reflect.Type{
		reflect.TypeFor[ApplicationLifecycle](),
		reflect.TypeFor[AppLogService](),
		reflect.TypeFor[ClusterAttentionService](),
		reflect.TypeFor[ClusterRuntimeManager](),
		reflect.TypeFor[ClusterWorkspaceProjection](),
		reflect.TypeFor[DataManagementCoordinator](),
		reflect.TypeFor[DesktopService](),
		reflect.TypeFor[DesktopShell](),
		reflect.TypeFor[ErrorReportingService](),
		reflect.TypeFor[FavoritesService](),
		reflect.TypeFor[NamedWorkspaceService](),
		reflect.TypeFor[NodeCostService](),
		reflect.TypeFor[OperationsCoordinator](),
		reflect.TypeFor[PanelMetricsService](),
		reflect.TypeFor[PreferencesService](),
		reflect.TypeFor[RefreshCoordinator](),
		reflect.TypeFor[ResourceGateway](),
		reflect.TypeFor[UIStateStore](),
		reflect.TypeFor[UpdateCoordinator](),
		reflect.TypeFor[WorkspaceCoordinator](),
	}
}

func TestBackendOwnersDoNotEmbedOtherOwners(t *testing.T) {
	owners := backendOwnerTypes()
	for _, owner := range owners {
		for field := range owner.Fields() {
			if !field.Anonymous {
				continue
			}
			fieldType := field.Type
			if fieldType.Kind() == reflect.Pointer {
				fieldType = fieldType.Elem()
			}
			require.NotContains(t, owners, fieldType, "%s embeds %s", owner.Name(), fieldType.Name())
		}
	}
}

func TestBackendOwnersReferenceOtherOwnersOnlyThroughInterfaces(t *testing.T) {
	owners := backendOwnerTypes()
	protected := append(owners, reflect.TypeFor[ApplicationRuntime](), reflect.TypeFor[HeadlessEngine](), reflect.TypeFor[engineComponents]())
	for _, owner := range owners {
		for field := range owner.Fields() {
			if target := concreteOwner(field.Type, protected, map[reflect.Type]bool{}); target != nil {
				t.Errorf("%s.%s references %s; owner dependencies must be consumer-defined interfaces", owner.Name(), field.Name, target.Name())
			}
		}
	}
}

func TestOwnerDependenciesRejectConcreteServicesBehindContainers(t *testing.T) {
	owners := backendOwnerTypes()
	resolve := func(field reflect.Type) reflect.Type { return concreteOwner(field, owners, map[reflect.Type]bool{}) }
	require.Equal(t, reflect.TypeFor[ResourceGateway](), resolve(reflect.TypeFor[map[string]*ResourceGateway]()))
	require.Equal(t, reflect.TypeFor[NamedWorkspaceService](), resolve(reflect.TypeFor[func() *NamedWorkspaceService]()))
	require.Nil(t, resolve(reflect.TypeFor[map[string]ResourceCommands]()))
}

func concreteOwner(field reflect.Type, owners []reflect.Type, visited map[reflect.Type]bool) reflect.Type {
	if visited[field] {
		return nil
	}
	visited[field] = true
	if slices.Contains(owners, field) {
		return field
	}
	for _, nested := range dependencyTypes(field) {
		if owner := concreteOwner(nested, owners, visited); owner != nil {
			return owner
		}
	}
	return nil
}

// Follow local dependency bundles and providers, stopping at the consumer's
// interface instead of examining the implementing service.
func dependencyTypes(field reflect.Type) []reflect.Type {
	switch field.Kind() {
	case reflect.Map:
		return []reflect.Type{field.Key(), field.Elem()}
	case reflect.Pointer, reflect.Slice, reflect.Array, reflect.Chan:
		return []reflect.Type{field.Elem()}
	case reflect.Func:
		return slices.AppendSeq(slices.Collect(field.Ins()), field.Outs())
	case reflect.Struct:
		if field.PkgPath() != "" && field.PkgPath() != backendPackage {
			return nil
		}
		var nested []reflect.Type
		for member := range field.Fields() {
			nested = append(nested, member.Type)
		}
		return nested
	}
	return nil
}

func TestApplicationRuntimeUsesOwnerConstructorsInsteadOfFieldPoking(t *testing.T) {
	parsed, err := parser.ParseFile(token.NewFileSet(), "app.go", nil, 0)
	require.NoError(t, err)

	owners := map[string]struct{}{
		"ClusterRuntime": {},
		"Refresh":        {},
		"Workspace":      {},
	}
	var violations []string
	ast.Inspect(parsed, func(node ast.Node) bool {
		assignment, ok := node.(*ast.AssignStmt)
		if !ok {
			return true
		}
		for _, expression := range assignment.Lhs {
			selector, ok := expression.(*ast.SelectorExpr)
			if !ok {
				continue
			}
			if identifier, ok := selector.X.(*ast.Ident); ok && identifier.Name == "lifecycle" {
				violations = append(violations, "ApplicationLifecycle."+selector.Sel.Name)
				continue
			}
			ownerSelector, ok := selector.X.(*ast.SelectorExpr)
			if !ok {
				continue
			}
			root, ok := ownerSelector.X.(*ast.Ident)
			if !ok || root.Name != "runtime" {
				continue
			}
			if _, tracked := owners[ownerSelector.Sel.Name]; tracked {
				violations = append(violations, ownerSelector.Sel.Name+"."+selector.Sel.Name)
			}
		}
		return true
	})

	sort.Strings(violations)
	require.Empty(t, violations, "owners must receive dependencies through constructors")
}

func TestApplicationRuntimeHasNoPostConstructionBinding(t *testing.T) {
	parsed, err := parser.ParseFile(token.NewFileSet(), "app.go", nil, 0)
	require.NoError(t, err)

	var violations []string
	ast.Inspect(parsed, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		selector, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		name := selector.Sel.Name
		if name == "Bind" || strings.HasPrefix(name, "Configure") || strings.HasPrefix(name, "configure") {
			violations = append(violations, name)
		}
		return true
	})

	sort.Strings(violations)
	require.Empty(t, violations, "production owners must be complete when their constructors return")
}

func TestBootstrapDoesNotConfigureOwnersAfterRuntimeConstruction(t *testing.T) {
	source, err := os.ReadFile("../internal/bootstrap/composition.go")
	require.NoError(t, err)

	for _, forbidden := range []string{
		"ConfigureApplicationUpdates",
		"ConfigureWorkspaceWindowCreator",
	} {
		require.NotContains(t, string(source), forbidden,
			"composition options must be supplied before NewApplicationRuntime returns")
	}
}

func TestProductionDoesNotUseProcessGlobalNodeMaintenanceState(t *testing.T) {
	var violations []string
	err := filepath.Walk(".", func(path string, info os.FileInfo, walkErr error) error {
		require.NoError(t, walkErr)
		if info.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		source, readErr := os.ReadFile(path)
		require.NoError(t, readErr)
		if strings.Contains(string(source), "GlobalStore") {
			violations = append(violations, path)
		}
		return nil
	})
	require.NoError(t, err)
	sort.Strings(violations)
	require.Empty(t, violations, "node-maintenance state must be composed once and injected into every producer and consumer")
}

func TestOwnerFixturesDoNotConfigureOwnersByPrivateFieldAssignment(t *testing.T) {
	source, err := os.ReadFile("owner_fixtures_test.go")
	require.NoError(t, err)

	for _, forbidden := range []string{
		".Lifecycle.clusterRuntime =",
		".Lifecycle.refresh =",
		".Lifecycle.workspace =",
		".Lifecycle.operations =",
		".Lifecycle.preferences =",
		".Lifecycle.errorReporting =",
		".Lifecycle.updates =",
		".Preferences.effects =",
		".Preferences.logger =",
	} {
		require.NotContains(t, string(source), forbidden,
			"shared fixtures must mirror production constructor wiring")
	}
}

func TestAppGoContainsCompositionOnly(t *testing.T) {
	parsed, err := parser.ParseFile(token.NewFileSet(), "app.go", nil, 0)
	require.NoError(t, err)

	var violations []string
	for _, declaration := range parsed.Decls {
		switch declaration := declaration.(type) {
		case *ast.FuncDecl:
			if declaration.Recv != nil || declaration.Name.Name != "NewApplicationRuntime" {
				violations = append(violations, "function "+declaration.Name.Name)
			}
		case *ast.GenDecl:
			if declaration.Tok != token.TYPE {
				continue
			}
			for _, specification := range declaration.Specs {
				typeSpec, ok := specification.(*ast.TypeSpec)
				if ok && typeSpec.Name.Name != "ApplicationRuntime" && typeSpec.Name.Name != "ApplicationRuntimeOptions" {
					violations = append(violations, "type "+typeSpec.Name.Name)
				}
			}
		}
	}

	sort.Strings(violations)
	require.Empty(t, violations, "app.go must contain only the composition result and composition function")
}

func TestLegacyPreferenceCompatibilityMethodsRemainAbsent(t *testing.T) {
	forbidden := map[string]struct{}{
		"GetAppearanceModeInfo":                       {},
		"SetAccentColor":                              {},
		"SetAppearanceMode":                           {},
		"SetAutoRefreshEnabled":                       {},
		"SetBackgroundRefreshEnabled":                 {},
		"SetDefaultObjectPanelPosition":               {},
		"SetDimInactiveNamespaces":                    {},
		"SetExclusiveNamespaces":                      {},
		"SetGridTablePersistenceMode":                 {},
		"SetKubernetesClientBurst":                    {},
		"SetKubernetesClientQPS":                      {},
		"SetLinkColor":                                {},
		"SetObjPanelLogsAPITimestampFormat":           {},
		"SetObjPanelLogsAPITimestampUseLocalTimeZone": {},
		"SetObjPanelLogsBufferMaxSize":                {},
		"SetObjPanelLogsTargetGlobalLimit":            {},
		"SetObjPanelLogsTargetPerScopeLimit":          {},
		"SetObjectPanelLayout":                        {},
		"SetPaletteTint":                              {},
		"SetPermissionSSRRFetchConcurrency":           {},
		"SetUseShortResourceNames":                    {},
	}

	parsed, err := parser.ParseFile(token.NewFileSet(), "preferences_settings.go", nil, 0)
	require.NoError(t, err)
	var violations []string
	for _, declaration := range parsed.Decls {
		function, ok := declaration.(*ast.FuncDecl)
		if !ok || function.Recv == nil {
			continue
		}
		if _, forbiddenMethod := forbidden[function.Name.Name]; forbiddenMethod {
			violations = append(violations, function.Name.Name)
		}
	}

	sort.Strings(violations)
	require.Empty(t, violations, "tests must exercise UpdateAppPreferences instead of production-only compatibility methods")
}

func TestLegacyAppPrefixedProductionFilesRemainAbsent(t *testing.T) {
	paths, err := filepath.Glob("app_*.go")
	require.NoError(t, err)

	allowed := map[string]struct{}{
		"app_log_service.go":          {},
		"app_log_service_commands.go": {},
	}
	var violations []string
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		if _, ok := allowed[filepath.Base(path)]; !ok {
			violations = append(violations, filepath.Base(path))
		}
	}

	require.Empty(t, violations, "production files must be named for their focused owner")
}

func TestProductionFilesBelongToOneStateOwner(t *testing.T) {
	ownerNames := make(map[string]struct{})
	for _, owner := range backendOwnerTypes() {
		ownerNames[owner.Name()] = struct{}{}
	}
	files, declarations := backendProductionDeclarations(t)
	owners := make(map[string]string)
	for _, declaration := range declarations {
		function, ok := declaration.(*ast.FuncDecl)
		if !ok {
			continue
		}
		name := backendReceiverName(function)
		if _, tracked := ownerNames[name]; !tracked {
			continue
		}
		path := files.PositionFor(function.Pos(), false).Filename
		if previous := owners[path]; previous != "" && previous != name {
			t.Errorf("%s has methods on %s and %s; each production file must have one state owner", path, previous, name)
		}
		owners[path] = name
	}
}

func backendReceiverName(function *ast.FuncDecl) string {
	if function.Recv == nil {
		return ""
	}
	receiver := ast.Unparen(function.Recv.List[0].Type)
	if pointer, ok := receiver.(*ast.StarExpr); ok {
		receiver = ast.Unparen(pointer.X)
	}
	if name, ok := receiver.(*ast.Ident); ok {
		return name.Name
	}
	return ""
}

func isPointerToIdentifier(expression ast.Expr, name string) bool {
	pointer, ok := expression.(*ast.StarExpr)
	if !ok {
		return false
	}
	identifier, ok := pointer.X.(*ast.Ident)
	return ok && identifier.Name == name
}

func TestApplicationRuntimeIsReservedForCompositionAndLifecycleTests(t *testing.T) {
	allowed := map[string]struct{}{
		"application_lifecycle_init_test.go":       {},
		"application_lifecycle_test.go":            {},
		"desktop_shell_runtime_test.go":            {},
		"application_runtime_contract_test.go":     {},
		"application_runtime_construction_test.go": {},
	}
	paths, err := filepath.Glob("*_test.go")
	require.NoError(t, err)

	var violations []string
	for _, path := range paths {
		if _, ok := allowed[filepath.Base(path)]; ok {
			continue
		}
		parsed, parseErr := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		require.NoError(t, parseErr)
		usesRuntime := false
		ast.Inspect(parsed, func(node ast.Node) bool {
			identifier, ok := node.(*ast.Ident)
			if !ok {
				return true
			}
			switch identifier.Name {
			case "ApplicationRuntime", "NewApplicationRuntime":
				usesRuntime = true
				return false
			default:
				return true
			}
		})
		if usesRuntime {
			violations = append(violations, filepath.Base(path))
		}
	}
	sort.Strings(violations)
	require.Empty(t, violations, "domain tests must construct focused owner fixtures, not the full application runtime")
}
