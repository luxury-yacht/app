package backend

import (
	"go/ast"
	"go/token"
	"go/types"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/tools/go/packages"
)

const (
	backendPackage   = "github.com/luxury-yacht/app/backend"
	directoryPackage = "github.com/luxury-yacht/app/internal/panelwindow"
	ownershipFixture = backendPackage + "/testdata/ownership"
)

// Discover new consumers too. Only type-check the owners and packages that
// import the directory, keeping unrelated packages out of the syntax load.
func directoryPackages(t *testing.T) []*packages.Package {
	t.Helper()
	inventory, err := packages.Load(&packages.Config{Mode: packages.NeedName | packages.NeedImports, Context: t.Context()}, "../...")
	require.NoError(t, err)
	paths := []string{backendPackage, directoryPackage, ownershipFixture}
	for _, pkg := range inventory {
		if pkg.PkgPath != backendPackage && pkg.Imports[directoryPackage] != nil {
			paths = append(paths, pkg.PkgPath)
		}
	}
	loaded, err := packages.Load(&packages.Config{Mode: packages.LoadSyntax, Context: t.Context()}, paths...)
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
	rules := make(map[types.Object][]string)
	for _, pkg := range owners {
		switch pkg.PkgPath {
		case backendPackage:
			protectDirectory(t, rules, pkg.Types, "clusterSessions", "backend.clusterSessions",
				"byID", "workspaceRevision", "putLocked", "setClientLocked", "transitionLocked")
		case directoryPackage:
			protectDirectory(t, rules, pkg.Types, "WorkspaceDirectory", "panelwindow.WorkspaceDirectory",
				"windows", "panels", "setAside", "viewMoves", "revision", "viewRevision", "tableRevision")
			protectDirectory(t, rules, pkg.Types, "WorkspaceDirectory", "backend.WorkspaceCoordinator",
				"SelectOnPage", "SetWindowClusters", "CommitViewTransfer", "CloseWorkspaceWindow")
			protectDirectory(t, rules, pkg.Types, "WorkspaceDirectory", "appwindow.Registry",
				"ApplyWorkspaceCommand", "BeginWorkspacePage", "ForgetWorkspacePage", "MarkClusterWindowOpen")
			constructor := pkg.Types.Scope().Lookup("NewWorkspaceDirectory")
			require.NotNil(t, constructor)
			rules[constructor] = []string{"backend.WorkspaceCoordinator", "appwindow.NewRegistry"}
		}
	}
	var caught []string
	for _, pkg := range owners {
		for _, access := range directoryViolations(pkg, rules) {
			if pkg.PkgPath == ownershipFixture {
				caught = append(caught, access.caller+"."+access.member)
				continue
			}
			t.Errorf("%s: %s accesses %s directly; route through %s", access.position, access.caller, access.member, strings.Join(access.owners, " or "))
		}
	}
	require.ElementsMatch(t, []string{"ownership.bypass.SetWindowClusters", "ownership.bypass.NewWorkspaceDirectory"},
		caught, "detect the extra writer and directory in testdata/ownership, while allowing the reader")
}

func protectDirectory(t *testing.T, rules map[types.Object][]string, pkg *types.Package, directory, owner string, members ...string) {
	t.Helper()
	decl := pkg.Scope().Lookup(directory)
	require.NotNil(t, decl)
	for _, name := range members {
		obj, _, _ := types.LookupFieldOrMethod(decl.Type(), true, pkg, name)
		require.NotNilf(t, obj, "update the ownership rule for %s.%s", directory, name)
		rules[obj] = []string{owner}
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
				id, ok := node.(*ast.Ident)
				if !ok {
					return true
				}
				allowed := rules[pkg.TypesInfo.Uses[id]]
				if len(allowed) > 0 && !slices.Contains(allowed, caller) {
					found = append(found, directoryViolation{pkg.Fset.Position(id.Pos()), caller, id.Name, allowed})
				}
				return true
			})
		}
	}
	return found
}

func directoryCaller(pkg *packages.Package, decl ast.Decl) string {
	fn, ok := decl.(*ast.FuncDecl)
	if !ok {
		return pkg.Name + " initialization"
	}
	if fn.Recv == nil {
		if pkg.Name == "panelwindow" && fn.Name.Name == "NewWorkspaceDirectory" {
			return "panelwindow.WorkspaceDirectory"
		}
		return pkg.Name + "." + fn.Name.Name
	}
	receiver := pkg.TypesInfo.TypeOf(fn.Recv.List[0].Type)
	return strings.TrimPrefix(types.TypeString(receiver, (*types.Package).Name), "*")
}
