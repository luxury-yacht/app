package backend

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// Raw clients can start a second watch without constructing an informer.
// Reuse the ownership check's type information so fields named Watch, or
// callbacks with another result type, remain usable.
func protectClusterWatches(info *types.Info, rules map[types.Object][]string) {
	for _, obj := range info.Uses {
		if owner := clusterWatchOwner(obj); owner != "" {
			rules[obj] = []string{owner}
		}
	}
}

func clusterWatchOwner(obj types.Object) string {
	const ingest = backendPackage + "/refresh/ingest."
	switch obj.Name() {
	case "Run", "RunWithContext", "ListAndWatch", "ListAndWatchWithContext":
		return feedRunner(obj)

	case "Watch", "WatchWithContext":
		if !returnsKubernetesWatch(obj) {
			return ""
		}
		if obj.Name() == "WatchWithContext" {
			return ingest + "resumeFromResourceVersion"
		}
		return ingest + "dynamicListWatch"
	case "NewListWatchFromClient", "NewFilteredListWatchFromClient":
		if obj.Pkg() != nil && obj.Pkg().Path() == "k8s.io/client-go/tools/cache" {
			return ingest + "IngestManager"
		}
	case "WatchFunc", "WatchFuncWithContext":
		if field, ok := obj.(*types.Var); ok && field.IsField() && field.Pkg().Path() == "k8s.io/client-go/tools/cache" {
			return ingest + "dynamicListWatch"
		}
	}
	return ""
}

// Starting another run on an existing source also opens another watch.
func feedRunner(obj types.Object) string {
	fn, ok := obj.(*types.Func)
	if !ok || fn.Pkg() == nil || fn.Pkg().Path() != "k8s.io/client-go/tools/cache" || fn.Signature().Recv() == nil {
		return ""
	}
	switch types.TypeString(fn.Signature().Recv().Type(), nil) {
	case "*k8s.io/client-go/tools/cache.Reflector":
		return backendPackage + "/refresh/ingest.runIngestPartition"
	case "k8s.io/client-go/tools/cache.SharedInformer", "k8s.io/client-go/tools/cache.Controller":
		return backendPackage + "/refresh/containerlogsstream.containerLogRun"
	}
	return ""
}

func returnsKubernetesWatch(obj types.Object) bool {
	fn, ok := obj.(*types.Func)
	if !ok || fn.Pkg() != nil && fn.Pkg().Path() == "k8s.io/apimachinery/pkg/watch" && fn.Signature().Params().Len() == 0 {
		// watch.Broadcaster.Watch() subscribes locally, without an API call.
		return false
	}
	results := fn.Signature().Results()
	return results.Len() > 0 && types.TypeString(types.Unalias(results.At(0).Type()), (*types.Package).Path) == "k8s.io/apimachinery/pkg/watch.Interface"
}

// Every built-in kind reaches the app through one feed, its owned reflector
// (docs/architecture/data-layer.md). A dynamic or per-kind informer can
// duplicate the same watch as a shared typed-informer factory.
func TestProductionCodeHasOneFeedTechnology(t *testing.T) {
	var violations []string
	err := filepath.WalkDir("..", func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		switch filepath.ToSlash(path) {
		case "../.git", "../frontend/node_modules", "../vendor":
			return filepath.SkipDir
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		files := token.NewFileSet()
		parsed, parseErr := parser.ParseFile(files, path, nil, parser.SkipObjectResolution)
		if parseErr != nil {
			return parseErr
		}
		for _, violation := range extraFeedSources(strings.TrimPrefix(filepath.ToSlash(path), "../backend/"), files, parsed) {
			violations = append(violations, path+": "+violation)
		}
		return nil
	})
	require.NoError(t, err)
	require.Empty(t, violations)
}

func extraFeedSources(path string, files *token.FileSet, parsed *ast.File) []string {
	imports, violations := feedImports(parsed.Imports)
	var info types.Info
	if len(imports) > 0 {
		// Resolve local shadows even on platform files not built on this host.
		// Unresolved package names still go through the import rules.
		info.Uses = make(map[*ast.Ident]types.Object)
		config := types.Config{Error: func(error) { /* checked in the normal build */ }}
		_, _ = config.Check(parsed.Name.Name, files, []*ast.File{parsed}, &info)
	}

	for _, declaration := range parsed.Decls {
		var function string
		if fn, ok := declaration.(*ast.FuncDecl); ok {
			function = fn.Name.Name
		}
		ast.Inspect(declaration, func(node ast.Node) bool {
			if name := feedReference(node, imports, info.Uses); extraFeedSource(path, function, name) {
				violations = append(violations, name)
			}
			return true
		})
	}
	return violations
}

func feedImports(specs []*ast.ImportSpec) (map[string]bool, []string) {
	imports := make(map[string]bool)
	var violations []string
	for _, spec := range specs {
		source, _ := strconv.Unquote(spec.Path.Value)
		switch source {
		case "k8s.io/client-go/informers", "k8s.io/client-go/dynamic/dynamicinformer", "k8s.io/client-go/metadata/metadatainformer":
			violations = append(violations, "imports "+source)
		}
		if source == "k8s.io/client-go/tools/cache" || source == "k8s.io/client-go/tools/watch" || strings.HasPrefix(source, "k8s.io/client-go/informers/") ||
			strings.HasPrefix(source, "k8s.io/apiextensions-apiserver/pkg/client/informers/") {
			name := filepath.Base(source)
			if spec.Name != nil {
				name = spec.Name.Name
			}
			imports[name] = true
		}
	}
	return imports, violations
}

func feedReference(node ast.Node, imports map[string]bool, uses map[*ast.Ident]types.Object) string {
	switch n := node.(type) {
	case *ast.SelectorExpr:
		if pkg, ok := n.X.(*ast.Ident); ok && imports[pkg.Name] {
			if _, local := uses[pkg].(*types.Var); local {
				return ""
			}
			return n.Sel.Name
		}
	case *ast.Ident:
		if n.Name == "SharedInformerFactory" || n.Name == "IngestOwned" || imports["."] {
			return n.Name
		}
	}
	return ""
}

// Inspect identifiers, including saved constructor values and dot imports.
// The per-session log Pod watch is the sole live informer boundary.
func extraFeedSource(path, function, name string) bool {
	switch name {
	case "SharedInformerFactory", "IngestOwned", "New":
		return true
	// UntilWithoutRetry only consumes an existing watch. These helpers
	// create their own, even if the caller never invokes Watch directly.
	case "Until", "UntilWithSync", "NewRetryWatcher", "NewRetryWatcherWithContext",
		"NewIndexerInformerWatcher", "NewIndexerInformerWatcherWithLogger":
		return true
	}
	if !strings.HasPrefix(name, "New") {
		return false
	}
	switch name {
	case "NewSharedInformerFactory", "NewSharedInformerFactoryWithOptions", "NewFilteredSharedInformerFactory":
		return true
	case "NewTypedSharedIndexInformer":
		// This adapter wraps the supplied informer and creates no source.
		return false
	case "NewFilteredPodInformer":
		return path != "refresh/containerlogsstream/streamer.go" || function != "startPodInformer"
	case "NewNamedReflector":
		return path != "refresh/ingest/manager.go" || function != "addPartition"
	}
	base := strings.TrimSuffix(name, "WithOptions")
	return strings.HasSuffix(base, "Informer") || strings.HasSuffix(base, "Reflector")
}

func TestSingleFeedRejectsIndependentWatchesWithoutBlockingCacheReads(t *testing.T) {
	files := token.NewFileSet()
	parsed, err := parser.ParseFile(files, "feature.go", `package feature
import (
	dynamic "k8s.io/client-go/dynamic/dynamicinformer"
	pods "k8s.io/client-go/informers/core/v1"
	kc "k8s.io/client-go/tools/cache"
    wt "k8s.io/client-go/tools/watch"
    crd "k8s.io/apiextensions-apiserver/pkg/client/informers/externalversions"
    api "k8s.io/apiextensions-apiserver/pkg/client/informers/externalversions/apiextensions/v1"
)
var extension = crd.NewSharedInformerFactory
var definitions = api.NewCustomResourceDefinitionInformer
var typedReader = kc.NewTypedSharedIndexInformer
func local(kc struct{ New func() }) { kc.New() }
var factory = dynamic.NewDynamicSharedInformerFactory
var watch = pods.NewFilteredPodInformer
var other = kc.NewSharedIndexInformerWithOptions
var reflector = kc.NewNamedReflector
var controller = kc.New
var key = kc.MetaNamespaceKeyFunc
var retry = wt.NewRetryWatcherWithContext
var index = wt.NewIndexerInformerWatcher
var watchAndWait = wt.UntilWithSync
var wait = wt.UntilWithoutRetry
func NewDateInformer() {}`, parser.SkipObjectResolution)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{
		"NewSharedInformerFactory", "NewCustomResourceDefinitionInformer", "imports k8s.io/client-go/dynamic/dynamicinformer", "NewFilteredPodInformer", "NewSharedIndexInformerWithOptions", "NewNamedReflector", "New", "NewRetryWatcherWithContext", "NewIndexerInformerWatcher", "UntilWithSync",
	}, extraFeedSources("feature.go", files, parsed))
}
