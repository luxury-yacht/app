package backend

import (
	"go/ast"
	"go/token"
	"go/types"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/tools/go/packages"
)

const (
	backendPackage   = "github.com/luxury-yacht/app/backend"
	directoryPackage = "github.com/luxury-yacht/app/internal/panelwindow"
	windowPackage    = "github.com/luxury-yacht/app/internal/appwindow"
	ownershipFixture = backendPackage + "/testdata/ownership"
)

// A consumer can write through a small local interface without importing
// panelwindow. Check all first-party packages in one Go type universe.
func directoryPackages(t *testing.T) []*packages.Package {
	t.Helper()
	// main.go embeds the frontend. Supply an in-memory asset so a clean
	// checkout can still type-check main without building the UI first.
	asset, err := filepath.Abs("../frontend/dist/ownership.txt")
	require.NoError(t, err)
	loaded, err := packages.Load(&packages.Config{
		Mode: packages.LoadSyntax, Context: t.Context(),
		Overlay: map[string][]byte{asset: []byte("ownership")},
	}, "../...", ownershipFixture)
	require.NoError(t, err)
	for _, pkg := range loaded {
		require.Empty(t, pkg.Errors, pkg.PkgPath)
	}
	return loaded
}

// Direct writes skip the session transition's generation check or the
// workspace writer's membership/page checks. Resolve Go objects so aliases
// and saved method values count, but other types' same-named fields do not.
func TestSessionAndWorkspaceOwnership(t *testing.T) {
	owners := directoryPackages(t)
	rules := directoryRules(t, owners)
	var caught []string
	for _, pkg := range owners {
		for _, access := range directoryViolations(pkg, rules) {
			if pkg.PkgPath == ownershipFixture {
				caught = append(caught, strings.TrimPrefix(access.caller, ownershipFixture+".")+"."+access.member)
				continue
			}
			t.Errorf("%s: %s accesses %s directly; route through %s", access.position, access.caller, access.member, strings.Join(access.owners, " or "))
		}
	}
	require.ElementsMatch(t, []string{
		"bypass.SetWindowClusters", "bypass.NewWorkspaceDirectory",
		"bypass.ForgetAllWorkspacePages", "bypass.RemoveWindow",
		"indirect.SetWindowClusters",
		"unownedWatches.Watch", "unownedWatches.Watch", "unownedWatches.NewListWatchFromClient", "unownedWatches.WatchWithContext",
		"unownedWatches.WatchFunc", "unownedWatches.WatchFuncWithContext",
		"secondDirectory.WorkspaceDirectory", "secondDirectory.WorkspaceDirectory", "secondDirectory.WorkspaceDirectory",
	}, caught, "detect the extra writers and directories in testdata/ownership, while allowing the reader")
}

func directoryRules(t *testing.T, packages []*packages.Package) map[types.Object][]string {
	t.Helper()
	const coordinator = backendPackage + ".WorkspaceCoordinator"
	const registry = windowPackage + ".Registry"
	const directory = directoryPackage + ".WorkspaceDirectory"
	rules := make(map[types.Object][]string)
	for _, pkg := range packages {
		protectClusterWatches(pkg.TypesInfo, rules)
		switch pkg.PkgPath {
		case backendPackage:
			protectSessions(t, rules, pkg.Types)
		case directoryPackage:
			protectDirectoryState(t, rules, pkg.Types, "WorkspaceDirectory")
			protectDirectory(t, rules, pkg.Types, "WorkspaceDirectory", []string{directory}, "RetainWindowCluster")
			protectDirectory(t, rules, pkg.Types, "WorkspaceDirectory", []string{directory, directoryPackage + ".WorkspaceReservation"},
				"mu", "reservations")
			protectDirectory(t, rules, pkg.Types, "WorkspaceDirectory", []string{coordinator},
				"SelectOnPage", "SetWindowClusters", "CommitViewTransfer", "CloseWorkspaceWindow", "ForgetAllWorkspacePages", "WithClusterRemovalGuards")
			protectDirectory(t, rules, pkg.Types, "WorkspaceDirectory", []string{registry},
				"ApplyWorkspaceCommand", "BeginWorkspacePage", "ForgetWorkspacePage", "MarkClusterWindowOpen",
				"RemoveWindow", "RetainWindow", "RestoreWindow", "PlaceNamedWorkspaceGroup", "ClearForNamedWorkspace",
				"CloseClearedWorkspace", "RestoreClearedWorkspace", "Open", "ClosePanel", "PublishWindow", "ReserveCluster",
				"BeginGroupTransfer", "BeginViewTransfer", "CommitGroupTransfer", "CancelGroupTransfer")
			protectDirectory(t, rules, pkg.Types, "WorkspaceDirectory", []string{coordinator, registry}, "RemoveCluster")
			protectDirectory(t, rules, pkg.Types, "WorkspaceDirectory", []string{backendPackage + ".UIStateStore"}, "ResetTableLayouts")
			protectDirectory(t, rules, pkg.Types, "WorkspaceDirectory", []string{backendPackage + ".NewPanelMetricsService"}, "SetPanelRemovalHandler")
			protectDirectory(t, rules, pkg.Types, "WorkspaceDirectory", []string{windowPackage + ".NewRegistry"}, "SetClusterRemovalHandlers")
			constructor := pkg.Types.Scope().Lookup("NewWorkspaceDirectory")
			require.NotNil(t, constructor)
			rules[constructor] = []string{coordinator, windowPackage + ".NewRegistry"}
			rules[pkg.Types.Scope().Lookup("WorkspaceDirectory")] = []string{directory}
		}
	}
	return rules
}

// Calling a transition directly can retire a replacement client's resources
// just as easily as changing the directory field behind the owner's back.
func protectSessions(t *testing.T, rules map[types.Object][]string, pkg *types.Package) {
	t.Helper()
	const sessions = backendPackage + ".clusterSessions"
	protectDirectoryState(t, rules, pkg, "clusterSessions")
	// The engine supplies the shared directory. The standalone gateway's
	// constructor creates a private projection when no engine is supplied.
	rules[pkg.Scope().Lookup("clusterSessions")] = []string{backendPackage + ".newEngine", backendPackage + ".newResourceGateway"}
	protectDirectory(t, rules, pkg, "clusterSessions", []string{sessions, backendPackage + ".newEngine"}, "clock")
	protect := func(owner string, members ...string) {
		protectDirectory(t, rules, pkg, "clusterSessions", []string{sessions, backendPackage + "." + owner}, members...)
	}
	protect("ClusterRuntimeManager", "close", "replaceClient", "installClient", "removeUnselected", "retireConnection",
		"apiUsageFor", "acceptHealth", "beginAuthentication", "interruptAuthentication", "settleNamespaces",
		"cancelOperations", "recordKubeconfig", "forgetKubeconfig",
		"requireKubeconfig", "setRateLimits", "transportFailed", "startTransportRebuild", "finishTransportRebuild")
	protect("clusterLifecycle", "transition")
	protect("clusterOperationCoordinator", "acquireOperation", "releaseOperation")
	protect("ClusterWorkspaceProjection", "markWorkspaceChanged", "incrementClusterScopeRevision", "setClusterPausedAt")
	protect("RefreshCoordinator", "replaceRefresh", "replaceAllRefresh")
	protect("ResourceGateway", "clearRules", "rulesFor")
	protect("newApplicationOperationsCoordinator", "transportSucceeded")
	protectDirectory(t, rules, pkg, "clusterSessions", []string{sessions}, "markSlow")
	protectDirectory(t, rules, pkg, "clusterSessions", []string{sessions, backendPackage + ".RefreshCoordinator", backendPackage + ".refreshResourceProjection"}, "replaceCatalog", "catalogs")
}

// Fields and lock-requiring helpers stay private to the directory by
// default. Explicit collaborators are registered after this step.
func protectDirectoryState(t *testing.T, rules map[types.Object][]string, pkg *types.Package, name string) {
	t.Helper()
	decl := pkg.Scope().Lookup(name)
	require.NotNil(t, decl)
	directory := decl.Type().(*types.Named)
	owner := []string{pkg.Path() + "." + name}
	for field := range directory.Underlying().(*types.Struct).Fields() {
		rules[field] = owner
	}
	for method := range directory.Methods() {
		if strings.HasSuffix(method.Name(), "Locked") {
			rules[method] = owner
		}
	}
}

func protectDirectory(t *testing.T, rules map[types.Object][]string, pkg *types.Package, directory string, owners []string, members ...string) {
	t.Helper()
	decl := pkg.Scope().Lookup(directory)
	require.NotNil(t, decl)
	for _, name := range members {
		obj, _, _ := types.LookupFieldOrMethod(decl.Type(), true, pkg, name)
		require.NotNilf(t, obj, "update the ownership rule for %s.%s", directory, name)
		rules[obj] = owners
	}
}

type directoryViolation struct {
	position       token.Position
	caller, member string
	owners         []string
}

func directoryViolations(pkg *packages.Package, rules map[types.Object][]string) []directoryViolation {
	var found []directoryViolation
	for _, file := range pkg.Syntax {
		for _, decl := range file.Decls {
			caller := directoryCaller(pkg, decl)
			ast.Inspect(decl, func(node ast.Node) bool {
				obj := directoryAccess(pkg.TypesInfo, node, rules)
				allowed := rules[obj]
				if len(allowed) > 0 && !slices.Contains(allowed, caller) {
					found = append(found, directoryViolation{pkg.Fset.Position(node.Pos()), caller, obj.Name(), allowed})
				}
				return true
			})
		}
	}
	return found
}

func directoryAccess(info *types.Info, node ast.Node, rules map[types.Object][]string) types.Object {
	var allocated ast.Expr
	switch n := node.(type) {
	case *ast.Ident:
		obj := info.Uses[n]
		if _, ok := obj.(*types.TypeName); ok {
			return nil // a reference to the type need not create a second directory
		}
		if method, ok := obj.(*types.Func); ok {
			return directoryMethod(method, rules)
		}
		return obj
	case *ast.CompositeLit:
		allocated = n
	case *ast.ValueSpec:
		allocated = n.Type
	case *ast.Field:
		allocated = n.Type
	case *ast.CallExpr:
		if id, ok := n.Fun.(*ast.Ident); ok {
			switch info.Uses[id] {
			case types.Universe.Lookup("new"), types.Universe.Lookup("make"):
				allocated = n.Args[0]
			}
		}
	}
	if allocated != nil {
		return allocatedDirectory(info.TypeOf(allocated))
	}
	return nil
}

func allocatedDirectory(typ types.Type) types.Object {
	switch value := types.Unalias(typ).(type) {
	case *types.Named:
		return value.Obj()
	case *types.Array:
		return allocatedDirectory(value.Elem())
	case *types.Slice:
		return allocatedDirectory(value.Elem())
	case *types.Map:
		return allocatedDirectory(value.Elem())
	}
	return nil // A pointer or collection of pointers shares the directory.
}

// Match interface methods only when the protected receiver implements the
// entire interface. An unrelated struct's same-named method remains legal.
func directoryMethod(method *types.Func, rules map[types.Object][]string) types.Object {
	receiver := method.Signature().Recv()
	if receiver == nil {
		return method
	}
	contract, ok := receiver.Type().Underlying().(*types.Interface)
	if !ok {
		return method
	}
	for obj := range rules {
		candidate, ok := obj.(*types.Func)
		if ok && candidate.Name() == method.Name() && candidate.Signature().Recv() != nil &&
			types.Implements(candidate.Signature().Recv().Type(), contract) {
			return candidate
		}
	}
	return method
}

func directoryCaller(pkg *packages.Package, decl ast.Decl) string {
	fn, ok := decl.(*ast.FuncDecl)
	if !ok {
		return pkg.PkgPath + " initialization"
	}
	if fn.Recv == nil {
		if pkg.PkgPath == directoryPackage && fn.Name.Name == "NewWorkspaceDirectory" {
			return directoryPackage + ".WorkspaceDirectory"
		}
		return pkg.PkgPath + "." + fn.Name.Name
	}
	receiver := pkg.TypesInfo.TypeOf(fn.Recv.List[0].Type)
	return strings.TrimPrefix(types.TypeString(receiver, (*types.Package).Path), "*")
}
