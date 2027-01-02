package main

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func repositoryPath(elements ...string) string {
	return filepath.Join(append([]string{"..", ".."}, elements...)...)
}

func readDesktopStartupSource(t *testing.T) string {
	t.Helper()
	return strings.Join([]string{
		readTestFile(t, repositoryPath("internal", "bootstrap", "composition.go")),
		readTestFile(t, repositoryPath("internal", "bootstrap", "run.go")),
		readTestFile(t, repositoryPath("internal", "appwindow", "bridge.go")),
	}, "\n")
}

func TestWailsBindingsUseInterfaces(t *testing.T) {
	taskfile, err := os.ReadFile(repositoryPath("build", "Taskfile.yml"))
	require.NoError(t, err)

	bindingCommand := "wails3 generate bindings"
	commandOffset := strings.Index(string(taskfile), bindingCommand)
	require.NotEqual(t, -1, commandOffset)
	commandLine := strings.Split(string(taskfile)[commandOffset:], "\n")[0]
	require.Contains(t, commandLine, " -i")
}

func TestResourceBoundaryIsOwnedByResourceGateway(t *testing.T) {
	runtimeSource := readTestFile(t, repositoryPath("backend", "app.go"))
	engineSource := readTestFile(t, repositoryPath("backend", "engine.go"))
	gatewaySource := readTestFile(t, repositoryPath("backend", "resource_gateway.go"))
	mainSource := readDesktopStartupSource(t)

	require.Contains(t, gatewaySource, "type ResourceGateway struct {")
	require.Regexp(t, `Resources\s+\*ResourceGateway`, engineSource)
	require.Regexp(t, `Resources:\s+resources`, engineSource)
	require.NotRegexp(t, `Resources\s+\*ResourceGateway`, runtimeSource)
	require.NotContains(t, runtimeSource, "newResourceGateway(")
	require.Regexp(t, `type ApplicationRuntime struct \{\s+\*engineComponents\s`, runtimeSource)
	require.Regexp(t, `Resources:\s+backendRuntime\.Resources`, mainSource)
}

func TestWailsProjectUsesFreshInitBuildDefaults(t *testing.T) {
	rootTaskfile, err := os.ReadFile(repositoryPath("Taskfile.yml"))
	require.NoError(t, err)
	require.Contains(t, string(rootTaskfile), `BIN_DIR: "bin"`)
	require.Contains(t, string(rootTaskfile), `PACKAGE_MANAGER: '{{.PACKAGE_MANAGER | default "npm"}}'`)
	require.Contains(t, string(rootTaskfile), `VITE_PORT: "{{.WAILS_VITE_PORT | default 9245}}"`)

	config, err := os.ReadFile(repositoryPath("build", "config.yml"))
	require.NoError(t, err)
	require.NotContains(t, string(config), "build/bin")
}

func TestUnsignedInstallTaskPreservesExpectedWorkflow(t *testing.T) {
	rootTaskfile := readTestFile(t, repositoryPath("Taskfile.yml"))
	require.Contains(t, rootTaskfile, "install:unsigned:")
	require.Contains(t, rootTaskfile, `task: "{{OS}}:install:unsigned"`)

	for platform, buildDependency := range map[string]string{
		"darwin":  "package",
		"linux":   "build",
		"windows": "build",
	} {
		taskfile := readTestFile(t, repositoryPath("build", platform, "Taskfile.yml"))
		require.Contains(t, taskfile, "install:unsigned:")
		require.Contains(t, taskfile, "task: "+buildDependency)
		require.Contains(t, taskfile, "go run ./cmd/project install-unsigned")
	}
}

func TestPlatformBuildManifestsUseCanonicalProjectMetadata(t *testing.T) {
	nfpmConfig := readTestFile(t, repositoryPath("build", "linux", "nfpm", "nfpm.yaml"))
	require.Contains(t, nfpmConfig, `version: "__APP_VERSION__"`)
	require.Contains(t, nfpmConfig, `name: "__APP_BINARY_NAME__"`)
	require.Contains(t, nfpmConfig, `description: "__APP_DESCRIPTION__"`)
	require.Contains(t, nfpmConfig, `vendor: "__APP_COMPANY__"`)
	require.Contains(t, nfpmConfig, `maintainer: "__APP_MAINTAINER__"`)
	require.NotContains(t, nfpmConfig, "GIT_COMMITTER")

	linuxDesktop := readTestFile(t, repositoryPath("build", "linux", "desktop"))
	require.Contains(t, linuxDesktop, "Name=__APP_NAME__")
	require.Contains(t, linuxDesktop, "Comment=__APP_DESCRIPTION__")
	require.Contains(t, linuxDesktop, "Exec=/usr/local/bin/__APP_BINARY_NAME__ %u")
	require.Contains(t, linuxDesktop, "Icon=__APP_BINARY_NAME__")

	linuxTaskfile := readTestFile(t, repositoryPath("build", "linux", "Taskfile.yml"))
	require.Contains(t, linuxTaskfile, "common:prepare:build-manifests")
	require.Contains(t, linuxTaskfile, "bin/build-manifests/linux/nfpm.yaml")
	require.Contains(t, linuxTaskfile, "bin/build-manifests/linux/app.desktop")

	for _, path := range []string{
		"build/darwin/Info.plist",
		"build/darwin/Info.dev.plist",
	} {
		manifest := readTestFile(t, repositoryPath(path))
		require.Contains(t, manifest, "<string>__APP_BINARY_NAME__</string>")
		require.Equalf(t, 2, strings.Count(manifest, "__APP_VERSION__"), "%s must derive both bundle versions", path)
		require.Contains(t, manifest, "<string>__APP_NAME__</string>")
		require.Contains(t, manifest, "<string>__APP_COPYRIGHT__</string>")
		require.Contains(t, manifest, "<string>__APP_COMMENTS__</string>")
	}

	windowsManifest := readTestFile(t, repositoryPath("build", "windows", "wails.exe.manifest"))
	require.Contains(t, windowsManifest, `name="__APP_IDENTIFIER__" version="__APP_VERSION__"`)

	windowsInfo := readTestFile(t, repositoryPath("build", "windows", "info.json"))
	require.Equal(t, 2, strings.Count(windowsInfo, "__APP_VERSION__"))
	for _, placeholder := range []string{
		"__APP_COMPANY__",
		"__APP_DESCRIPTION__",
		"__APP_COPYRIGHT__",
		"__APP_NAME__",
		"__APP_COMMENTS__",
	} {
		require.Contains(t, windowsInfo, placeholder)
	}

	windowsTools := readTestFile(t, repositoryPath("build", "windows", "nsis", "wails_tools.nsh"))
	require.Contains(t, windowsTools, `!define INFO_PRODUCTVERSION "__APP_VERSION__"`)
	require.Contains(t, windowsTools, `!define INFO_PROJECTNAME "__APP_BINARY_NAME__"`)
	require.Contains(t, windowsTools, `!define INFO_COMPANYNAME "__APP_COMPANY__"`)
	require.Contains(t, windowsTools, `!define INFO_PRODUCTNAME "__APP_NAME__"`)
	require.Contains(t, windowsTools, `!define INFO_COPYRIGHT "__APP_COPYRIGHT__"`)
	require.NotRegexp(t, `!define INFO_PRODUCTVERSION\s+"[v0-9]`, windowsTools)

	windowsMetadata := readTestFile(t, repositoryPath("build", "windows", "nsis", "project_metadata.nsh"))
	for _, placeholder := range []string{
		"__APP_COMPANY__",
		"__APP_BINARY_NAME__",
		"__APP_DESCRIPTION__",
		"__APP_COPYRIGHT__",
		"__APP_NAME__",
		"__APP_VERSION__",
		"__WINDOWS_VERSION__",
	} {
		require.Contains(t, windowsMetadata, placeholder)
	}

	windowsInstaller := readTestFile(t, repositoryPath("build", "windows", "nsis", "project.nsi"))
	require.Contains(t, windowsInstaller, `!include "..\..\..\bin\build-manifests\windows\nsis\project_metadata.nsh"`)
	require.Contains(t, windowsInstaller, `VIAddVersionKey "FileDescription" "${INFO_PRODUCTDESCRIPTION}"`)

	darwinTaskfile := readTestFile(t, repositoryPath("build", "darwin", "Taskfile.yml"))
	require.Contains(t, darwinTaskfile, "common:prepare:build-manifests")
	require.Contains(t, darwinTaskfile, "bin/build-manifests/darwin/Info.plist")
	require.Contains(t, darwinTaskfile, "bin/build-manifests/darwin/Info.dev.plist")

	windowsTaskfile := readTestFile(t, repositoryPath("build", "windows", "Taskfile.yml"))
	require.Contains(t, windowsTaskfile, "common:prepare:build-manifests")
	require.Contains(t, windowsTaskfile, "bin/build-manifests/windows/wails.exe.manifest")
	require.Contains(t, windowsTaskfile, "bin/build-manifests/windows/info.json")
	require.Contains(t, windowsTaskfile, `--input "{{.BIN_DIR}}/{{.APP_NAME}}-*-windows-{{.ARCH}}-*-installer.exe"`)
	require.NotContains(t, windowsTaskfile, `--input "build/windows/nsis/{{.APP_NAME}}-installer.exe"`)

	commonTaskfile := readTestFile(t, repositoryPath("build", "Taskfile.yml"))
	for _, flag := range []string{
		`-name "__APP_BINARY_NAME__"`,
		`-binaryname "__APP_BINARY_NAME__"`,
		`-productcompany "__APP_COMPANY__"`,
		`-productname "__APP_NAME__"`,
		`-productidentifier "__APP_IDENTIFIER__"`,
		`-productdescription "__APP_DESCRIPTION__"`,
		`-productcopyright "__APP_COPYRIGHT__"`,
		`-productcomments "__APP_COMMENTS__"`,
		`-productversion "__APP_VERSION__"`,
	} {
		require.Contains(t, commonTaskfile, flag)
	}

	rootTaskfile := readTestFile(t, repositoryPath("Taskfile.yml"))
	require.Contains(t, rootTaskfile, "sh: go run ./cmd/project binary-name")
	require.NotContains(t, rootTaskfile, `APP_NAME: "luxury-yacht"`)

	metadata, err := readProjectMetadata(repositoryPath("build", "config.yml"))
	require.NoError(t, err)
	manifestPaths := []string{
		"build/darwin/Info.plist",
		"build/darwin/Info.dev.plist",
		"build/linux/desktop",
		"build/linux/metainfo.xml",
		"build/linux/nfpm/nfpm.yaml",
		"build/windows/info.json",
		"build/windows/wails.exe.manifest",
		"build/windows/nsis/project.nsi",
		"build/windows/nsis/project_metadata.nsh",
		"build/windows/nsis/wails_tools.nsh",
	}
	canonicalValues := []string{
		metadata.Info.CompanyName,
		metadata.Info.ProductName,
		metadata.Info.ProductIdentifier,
		metadata.Info.Description,
		metadata.Info.Copyright,
		metadata.Info.Comments,
		metadata.LuxuryYacht.Maintainer,
	}
	hardcodedVersion := regexp.MustCompile(`(^|[^0-9.])` + regexp.QuoteMeta(metadata.Info.Version) + `([^0-9.]|$)`)
	for _, path := range manifestPaths {
		manifest := readTestFile(t, repositoryPath(path))
		for _, value := range canonicalValues {
			require.NotContainsf(t, manifest, value, "%s must not hardcode metadata from build/config.yml", path)
		}
		require.NotRegexpf(t, hardcodedVersion, manifest, "%s must not hardcode info.version from build/config.yml", path)
	}
	for _, path := range []string{
		"build/darwin/Info.plist",
		"build/darwin/Info.dev.plist",
		"build/linux/desktop",
		"build/windows/nsis/project_metadata.nsh",
		"build/windows/nsis/wails_tools.nsh",
	} {
		manifest := readTestFile(t, repositoryPath(path))
		require.NotContainsf(t, manifest, "luxury-yacht", "%s must not hardcode the binary name", path)
	}
	require.NotContains(t, nfpmConfig, `name: "luxury-yacht"`)
	require.NotContains(t, nfpmConfig, `./bin/luxury-yacht`)
	require.NotContains(t, nfpmConfig, `/usr/local/bin/luxury-yacht`)
}

func TestWailsProjectUsesFrameworkSingleInstanceHandling(t *testing.T) {
	mainSource := readDesktopStartupSource(t)
	require.Contains(t, mainSource, "&application.SingleInstanceOptions{")
	require.Contains(t, mainSource, "applicationProductIdentifier = updateidentity.ProductIdentifier")
	require.Contains(t, mainSource, "OnSecondInstanceLaunch: windowBridge.OnSecondInstanceLaunch")
	require.Contains(t, mainSource, "bridge.registry.FocusMostRecent()")
	require.NotContains(t, mainSource, "SecondLaunchCoordinator")

	buildConfig := readTestFile(t, repositoryPath("build", "config.yml"))
	require.Contains(t, buildConfig, `productIdentifier: "app.luxury-yacht.desktop"`)

	_, err := os.Stat(repositoryPath("internal", "desktop", "single_instance.go"))
	require.ErrorIs(t, err, os.ErrNotExist)
}

func TestNewWindowUsesTheInProcessPeerRegistry(t *testing.T) {
	for _, root := range []string{"backend", filepath.Join("frontend", "src")} {
		err := filepath.Walk(repositoryPath(root), func(path string, info os.FileInfo, walkErr error) error {
			require.NoError(t, walkErr)
			if info.IsDir() || strings.Contains(info.Name(), "_test.") || strings.Contains(info.Name(), ".test.") {
				return nil
			}
			switch filepath.Ext(path) {
			case ".go", ".ts", ".tsx", ".css":
			default:
				return nil
			}

			contents := strings.ToLower(readTestFile(t, path))
			require.NotContainsf(t, contents, "spawnnewwindow", "%s contains the legacy process-spawn callback", path)
			return nil
		})
		require.NoError(t, err)
	}

	menuSource := strings.ToLower(readTestFile(t, repositoryPath("backend", "menu.go")))
	require.Contains(t, menuSource, `"new window", "cmdorctrl+n"`)
	registrySource := readTestFile(t, repositoryPath("internal", "appwindow", "registry.go"))
	require.Contains(t, registrySource, "Window.NewWithOptions")
	require.NotContains(t, strings.ToLower(registrySource), "spawnnewwindow")
}

func TestWailsApplicationIsInjectedDirectlyWithoutDesktopAdapter(t *testing.T) {
	mainSource := readDesktopStartupSource(t)
	windowSource := readTestFile(t, repositoryPath("internal", "appwindow", "registry.go"))
	runtimeSource := readTestFile(t, repositoryPath("backend", "desktop_shell_runtime.go"))
	menuSource := readTestFile(t, repositoryPath("backend", "menu.go"))
	_, desktopErr := os.Stat(repositoryPath("internal", "desktop"))
	require.NoError(t, validateDirectWailsComposition(mainSource, windowSource, runtimeSource, menuSource, desktopErr == nil))
	require.Contains(t, windowSource, "type lifecycleBackend interface {")
	require.NotContains(t, windowSource, "ApplicationRuntime")
	require.Contains(t, mainSource, "appwindow.NewRegistry(wailsApp, backendRuntime.Lifecycle)")
}

func TestDesktopServiceOwnsTheWailsBoundaryWithoutTheCompositionRoot(t *testing.T) {
	source := readTestFile(t, repositoryPath("backend", "desktop_service.go"))
	parsed, err := parser.ParseFile(token.NewFileSet(), "desktop_service.go", source, parser.ParseComments)
	require.NoError(t, err)

	foundService := false
	for _, declaration := range parsed.Decls {
		general, ok := declaration.(*ast.GenDecl)
		if !ok || general.Tok != token.TYPE {
			continue
		}
		for _, specification := range general.Specs {
			typeSpec, ok := specification.(*ast.TypeSpec)
			if !ok || typeSpec.Name.Name != "DesktopService" {
				continue
			}
			foundService = true
			serviceStruct, ok := typeSpec.Type.(*ast.StructType)
			require.True(t, ok)
			for _, field := range serviceStruct.Fields.List {
				require.False(t, isNamedPointer(field.Type, "ApplicationRuntime"), "DesktopService must not retain *ApplicationRuntime")
			}
		}
	}
	require.True(t, foundService)
	require.Contains(t, source, "//wails:inject t*:void BindingModelAnchor;")
	require.NotContains(t, readTestFile(t, repositoryPath("backend", "app.go")), "//wails:inject")
}

func TestOperationsCoordinatorOwnsLiveOperationState(t *testing.T) {
	coordinatorSource := readTestFile(t, repositoryPath("backend", "operations_coordinator.go"))
	compactCoordinatorSource := strings.Join(strings.Fields(coordinatorSource), " ")

	for _, owned := range []string{
		"shellSessions map[string]*shellSession",
		"shellSessionsMu sync.Mutex",
		"portForwardSessions map[string]*portForwardSessionInternal",
		"portForwardSessionsMu sync.Mutex",
		"runtimeOperations *runtimeOperationRegistry",
		"runtimeOperationsMu sync.Mutex",
	} {
		require.Contains(t, compactCoordinatorSource, owned)
	}

	mainSource := readDesktopStartupSource(t)
	require.Contains(t, mainSource, "operationsCoordinator := backendRuntime.Operations")
	require.Contains(t, mainSource, "Operations:     operationsCoordinator,")
}

func TestApplicationRuntimeComposesLeafOwners(t *testing.T) {
	runtimeSource := strings.Join(strings.Fields(readTestFile(t, repositoryPath("backend", "app.go"))), " ")
	engineSource := strings.Join(strings.Fields(readTestFile(t, repositoryPath("backend", "engine.go"))), " ")
	require.Contains(t, runtimeSource, "engine := newEngine(")
	require.Contains(t, runtimeSource, "engineComponents: engine,")
	require.Contains(t, engineSource, "func OpenEngine(")
	require.NotContains(t, engineSource, "github.com/wailsapp/")
	for _, owner := range []string{
		"Preferences *PreferencesService",
		"Attention *ClusterAttentionService",
		"NodeMaintenance *nodemaintenance.Store",
		"ClusterRuntime *ClusterRuntimeManager",
		"ClusterWorkspace *ClusterWorkspaceProjection",
		"Refresh *RefreshCoordinator",
		"Workspace *WorkspaceCoordinator",
		"Operations *OperationsCoordinator",
	} {
		require.Contains(t, engineSource, owner)
		require.NotContains(t, runtimeSource, owner)
	}
	for _, owner := range []string{
		"DesktopShell *DesktopShell",
		"Favorites *FavoritesService",
		"UIState *UIStateStore",
		"AppLogs *AppLogService",
		"ErrorReporting *ErrorReportingService",
		"Updates *UpdateCoordinator",
		"DataManagement *DataManagementCoordinator",
	} {
		require.Contains(t, runtimeSource, owner)
		require.NotContains(t, engineSource, owner)
	}

	mainSource := readDesktopStartupSource(t)
	compactMainSource := strings.Join(strings.Fields(mainSource), " ")
	require.Contains(t, compactMainSource, "windowBridge := &appwindow.Bridge{}")
	require.Contains(t, compactMainSource, "backend.NewApplicationRuntime(wailsApp, windowRuntimeOptions(windowBridge,")
	require.Contains(t, compactMainSource, "Reporter: reporter,")
	require.Contains(t, compactMainSource, "ApplicationUpdates: updates,")
	require.Contains(t, compactMainSource, "CreateWorkspaceWindow: bridge.CreateWorkspaceWindow,")
	require.Contains(t, compactMainSource, "NativeWindowDescriptor: bridge.NativeWindowDescriptor,")
	require.Contains(t, compactMainSource, "BeginPanelWindowOpen: bridge.BeginPanelWindowOpen,")
	require.Contains(t, compactMainSource, "AcknowledgePanelReady: bridge.AcknowledgePanelReady,")
	require.Contains(t, compactMainSource, "PublishPanelGroup: bridge.PublishPanelGroup,")
	require.Contains(t, compactMainSource, "RequestPanelTabClose: bridge.RequestPanelTabClose,")
	require.Contains(t, compactMainSource, "PanelWorkspace: bridge,")
	require.Contains(t, mainSource, "desktopShell := backendRuntime.DesktopShell")
	require.Contains(t, mainSource, "Preferences:    backendRuntime.Preferences,")
	require.Contains(t, mainSource, "Updates:        backendRuntime.Updates,")
	require.Contains(t, mainSource, "DesktopShell:   desktopShell,")
	require.Contains(t, mainSource, "PanelWindows:   desktopShell,")
	require.Contains(t, mainSource, "backend.InitializeErrorReporting(composition.preferences, composition.reporting)")
}

func TestDirectWailsCompositionContractRejectsBoundaryRegressions(t *testing.T) {
	mainSource := readDesktopStartupSource(t)
	windowSource := readTestFile(t, repositoryPath("internal", "appwindow", "registry.go"))
	runtimeSource := readTestFile(t, repositoryPath("backend", "desktop_shell_runtime.go"))
	menuSource := readTestFile(t, repositoryPath("backend", "menu.go"))

	tests := map[string]struct {
		main          string
		window        string
		runtime       string
		menu          string
		desktopExists bool
	}{
		"missing direct application injection": {
			main: strings.Replace(mainSource, "backend.NewApplicationRuntime(wailsApp, windowRuntimeOptions(windowBridge,", "backend.NewApplicationRuntime(nil, windowRuntimeOptions(windowBridge,", 1), window: windowSource, runtime: runtimeSource, menu: menuSource,
		},
		"native adapter": {
			main: strings.Replace(mainSource, "backend.NewApplicationRuntime(wailsApp, windowRuntimeOptions(windowBridge,", "backend.NewAdapter(wailsApp, windowRuntimeOptions(windowBridge,", 1), window: windowSource, runtime: runtimeSource, menu: menuSource,
		},
		"missing generated service registration": {
			main: strings.Replace(mainSource, "wailsApp.RegisterService(", "wailsApp.RegisterBackend(", 1), window: windowSource, runtime: runtimeSource, menu: menuSource,
		},
		"missing desktop service construction": {
			main: strings.Replace(mainSource, "backend.NewDesktopService(", "backend.NewBackendService(", 1), window: windowSource, runtime: runtimeSource, menu: menuSource,
		},
		"implementation registered directly": {
			main: strings.Replace(mainSource, "\t\tdesktopService,", "\t\tbackendRuntime.Resources,", 1), window: windowSource, runtime: runtimeSource, menu: menuSource,
		},
		"desktop interface": {
			main: mainSource, window: windowSource, runtime: runtimeSource + "\ntype Desktop interface{}\n", menu: menuSource,
		},
		"menu model": {
			main: mainSource, window: windowSource, runtime: runtimeSource, menu: menuSource + "\ntype MenuModel struct{}\n",
		},
		"desktop package": {
			main: mainSource, window: windowSource, runtime: runtimeSource, menu: menuSource, desktopExists: true,
		},
		"missing runtime-ready hook": {
			main: mainSource, window: strings.ReplaceAll(windowSource, "events.Common.WindowRuntimeReady", "events.Common.WindowOpened"), runtime: runtimeSource, menu: menuSource,
		},
		"missing closing hook": {
			main: mainSource, window: strings.ReplaceAll(windowSource, "events.Common.WindowClosing", "events.Common.WindowClosed"), runtime: runtimeSource, menu: menuSource,
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			require.Error(t, validateDirectWailsComposition(test.main, test.window, test.runtime, test.menu, test.desktopExists))
		})
	}
}

func TestCredentialExecDispatchPrecedesAppTempRootConfiguration(t *testing.T) {
	mainSource := readDesktopStartupSource(t)
	require.NoError(t, validateCompositionOrdering(mainSource))
}

func TestCompositionOrderingContractRejectsReorderedFixtures(t *testing.T) {
	mainSource := readDesktopStartupSource(t)
	for _, markers := range [][2]string{
		{"backend.MaybeRunExecWrapper()", "updatetemp.ConfigureProcess()"},
		{"updatetemp.ConfigureProcess()", "reporter, reporterErr := sentryreporting.NewStartupReporter("},
		{"reporter, reporterErr := sentryreporting.NewStartupReporter(", "composition := newApplicationComposition("},
		{"composition := newApplicationComposition(", "backend.InitializeErrorReporting(composition.preferences, composition.reporting)"},
		{"backend.InitializeErrorReporting(composition.preferences, composition.reporting)", "composition.application.Run()"},
		{"backendRuntime = backend.NewApplicationRuntime(wailsApp, windowRuntimeOptions(windowBridge,", "\t\tbackend.ApplicationUpdateOptions{"},
		{"\t\tbackend.ApplicationUpdateOptions{", "desktopService = backend.NewDesktopService("},
		{"desktopService = backend.NewDesktopService(", "wailsApp.HandleStream(backend.RefreshResourceStreamName"},
		{"wailsApp.HandleStream(backend.RefreshResourceStreamName", "wailsApp.HandleStream(backend.RefreshContainerLogsStreamName"},
		{"wailsApp.HandleStream(backend.RefreshContainerLogsStreamName", "wailsApp.RegisterService("},
		{"wailsApp.RegisterService(", "windows = appwindow.NewRegistry("},
	} {
		before, after := markers[0], markers[1]
		t.Run(before+" before "+after, func(t *testing.T) {
			require.Error(t, validateCompositionOrdering(swapSourceMarkers(t, mainSource, before, after)))
		})
	}
}

func TestWailsTransportEventsAndPeerHooksHaveOneCompositionOwner(t *testing.T) {
	tests := map[string]struct {
		marker string
		owners []string
	}{
		"api route": {
			marker: `application.ServiceOptions{Route: "/api/v2", MarshalError: backend.MarshalBindingError}`,
			owners: []string{"internal/bootstrap/composition.go"},
		},
		"resource named stream": {
			marker: "wailsApp.HandleStream(backend.RefreshResourceStreamName",
			owners: []string{"internal/bootstrap/composition.go"},
		},
		"container logs named stream": {
			marker: "wailsApp.HandleStream(backend.RefreshContainerLogsStreamName",
			owners: []string{"internal/bootstrap/composition.go"},
		},
		"typed custom event registry": {
			marker: "application.RegisterEvent[",
			owners: []string{"backend/events.go"},
		},
		"degraded health event registration": {
			marker: "application.RegisterEvent[ClusterHealthEvent](clusterHealthDegradedEventName)",
			owners: []string{"backend/events.go"},
		},
		"healthy health event registration": {
			marker: "application.RegisterEvent[ClusterHealthEvent](clusterHealthHealthyEventName)",
			owners: []string{"backend/events.go"},
		},
		"scope event registration": {
			marker: "application.RegisterEvent[ClusterScopeChangedEvent](clusterScopeChangedEventName)",
			owners: []string{"backend/events.go"},
		},
		"degraded health event producer": {
			marker: "m.emitEvent(clusterHealthDegradedEventName",
			owners: []string{"backend/cluster_runtime_heartbeat.go"},
		},
		"healthy health event producer": {
			marker: "m.emitEvent(clusterHealthHealthyEventName",
			owners: []string{"backend/cluster_runtime_heartbeat.go"},
		},
		"scope event producer": {
			marker: "a.emitEvent(clusterScopeChangedEventName",
			owners: []string{"backend/workspace_namespace_scope.go"},
		},
		"peer runtime-ready hook": {
			marker: "window.OnWindowEvent(events.Common.WindowRuntimeReady",
			owners: []string{"internal/appwindow/registry.go"},
		},
		"peer closing hook": {
			marker: "window.RegisterHook(events.Common.WindowClosing",
			owners: []string{"internal/appwindow/registry.go"},
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, test.owners, productionGoFilesContaining(t, test.marker))
		})
	}
}

func validateDirectWailsComposition(mainSource, windowSource, runtimeSource, menuSource string, desktopExists bool) error {
	for description, required := range map[string]string{
		"direct application.App injection": "backend.NewApplicationRuntime(wailsApp, windowRuntimeOptions(windowBridge,",
		"desktop service construction":     "desktopService = backend.NewDesktopService(",
		"generated service registration":   "wailsApp.RegisterService(application.NewServiceWithOptions(\n\t\tdesktopService,",
		"runtime-ready peer-window hook":   "events.Common.WindowRuntimeReady",
		"closing peer-window hook":         "events.Common.WindowClosing",
		"application run call":             "composition.application.Run()",
	} {
		source := mainSource
		if strings.Contains(description, "peer-window") {
			source = windowSource
		}
		if !strings.Contains(source, required) {
			return fmt.Errorf("missing %s marker %q", description, required)
		}
	}
	if strings.Contains(mainSource, "NewAdapter") {
		return fmt.Errorf("native desktop adapter is prohibited")
	}
	if strings.Contains(mainSource, "application.NewServiceWithOptions(\n\t\tbackendRuntime.Resources,") {
		return fmt.Errorf("backend implementation must not be registered directly")
	}
	if strings.Contains(runtimeSource, "type Desktop interface") {
		return fmt.Errorf("native desktop interface is prohibited")
	}
	if strings.Contains(menuSource, "MenuModel") {
		return fmt.Errorf("parallel menu model is prohibited")
	}
	if desktopExists {
		return fmt.Errorf("internal/desktop package is prohibited")
	}
	return nil
}

func isNamedPointer(expression ast.Expr, name string) bool {
	pointer, ok := expression.(*ast.StarExpr)
	if !ok {
		return false
	}
	identifier, ok := pointer.X.(*ast.Ident)
	return ok && identifier.Name == name
}

func validateCompositionOrdering(mainSource string) error {
	for _, sequence := range [][]string{
		{
			"backend.MaybeRunExecWrapper()",
			"updatetemp.ConfigureProcess()",
			"reporter, reporterErr := sentryreporting.NewStartupReporter(",
			"composition := newApplicationComposition(",
			"backend.InitializeErrorReporting(composition.preferences, composition.reporting)",
			"composition.application.Run()",
		},
		{
			"backendRuntime = backend.NewApplicationRuntime(wailsApp, windowRuntimeOptions(windowBridge,",
			"\t\tbackend.ApplicationUpdateOptions{",
			"desktopService = backend.NewDesktopService(",
			"wailsApp.HandleStream(backend.RefreshResourceStreamName",
			"wailsApp.HandleStream(backend.RefreshContainerLogsStreamName",
			"wailsApp.RegisterService(",
			"windows = appwindow.NewRegistry(",
		},
	} {
		previousOffset := -1
		for _, marker := range sequence {
			offset := strings.Index(mainSource, marker)
			if offset < 0 {
				return fmt.Errorf("missing composition marker %q", marker)
			}
			if offset <= previousOffset {
				return fmt.Errorf("composition marker %q is out of order", marker)
			}
			previousOffset = offset
		}
	}
	return nil
}

func swapSourceMarkers(t *testing.T, source, before, after string) string {
	t.Helper()
	require.Contains(t, source, before)
	require.Contains(t, source, after)
	const beforePlaceholder = "__WAILS_BEFORE_MARKER__"
	const afterPlaceholder = "__WAILS_AFTER_MARKER__"
	require.NotContains(t, source, beforePlaceholder)
	require.NotContains(t, source, afterPlaceholder)
	source = strings.Replace(source, before, beforePlaceholder, 1)
	source = strings.Replace(source, after, afterPlaceholder, 1)
	source = strings.Replace(source, beforePlaceholder, after, 1)
	return strings.Replace(source, afterPlaceholder, before, 1)
}

func productionGoFilesContaining(t *testing.T, marker string) []string {
	t.Helper()
	root := repositoryPath()
	result := make([]string, 0)
	err := filepath.Walk(root, func(path string, info os.FileInfo, walkErr error) error {
		require.NoError(t, walkErr)
		if info.IsDir() {
			if path != root && strings.HasPrefix(info.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(path) != ".go" || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		if strings.Contains(readTestFile(t, path), marker) {
			relative, err := filepath.Rel(root, path)
			require.NoError(t, err)
			result = append(result, filepath.ToSlash(relative))
		}
		return nil
	})
	require.NoError(t, err)
	slices.Sort(result)
	return result
}

func TestWailsBuildPreparesProjectMetadata(t *testing.T) {
	taskfile, err := os.ReadFile(repositoryPath("build", "Taskfile.yml"))
	require.NoError(t, err)
	require.Contains(t, string(taskfile), "prepare:build:")
	require.Contains(t, string(taskfile), "go run ./cmd/project build-metadata")
	require.Contains(t, string(taskfile), "task: prepare:build")

	for _, path := range []string{"cmd/buildmeta", "internal/buildmeta"} {
		_, err := os.Stat(repositoryPath(path))
		require.ErrorIs(t, err, os.ErrNotExist)
	}
}

func TestWailsProjectBuildsOnlyOnNativePlatformRunners(t *testing.T) {
	for _, path := range []string{
		"Taskfile.yml",
		"build/Taskfile.yml",
		"build/darwin/Taskfile.yml",
		"build/linux/Taskfile.yml",
		"build/windows/Taskfile.yml",
	} {
		taskfile := readTestFile(t, repositoryPath(strings.Split(path, "/")...))
		require.NotContainsf(t, strings.ToLower(taskfile), "docker", "%s must not expose Docker builds", path)
	}

	_, err := os.Stat(repositoryPath("build", "docker"))
	require.ErrorIs(t, err, os.ErrNotExist)

	extensions := readTestFile(t, repositoryPath(".vscode", "extensions.json"))
	require.NotContains(t, strings.ToLower(extensions), "docker")
}

func TestBuildDownloadsAreHardened(t *testing.T) {
	appImageBuild := readTestFile(t, repositoryPath("build", "linux", "appimage", "build.sh"))
	require.NotContains(t, appImageBuild, "wget ")
	require.Contains(t, appImageBuild, `--proto "=https"`)
	require.NotContains(t, appImageBuild, "/continuous/")
	require.Contains(t, appImageBuild, "sha256sum -c -")
}

// Assets.car needs Xcode 26. A `generates` entry that a host never creates makes
// Task rerun the icons on every build there, rewriting the tracked icon files.
func TestIconGenerationStaysUpToDateWithoutXcode(t *testing.T) {
	var taskfile struct {
		Tasks map[string]struct {
			Generates []string `yaml:"generates"`
		} `yaml:"tasks"`
	}
	require.NoError(t, yaml.Unmarshal([]byte(readTestFile(t, repositoryPath("build", "Taskfile.yml"))), &taskfile))
	require.ElementsMatch(t,
		[]string{"darwin/icons.icns", "windows/icon.ico"},
		taskfile.Tasks["generate:icons"].Generates,
	)
}

func TestWailsProjectGeneratesModernMacOSIconAssets(t *testing.T) {
	taskfile, err := os.ReadFile(repositoryPath("build", "Taskfile.yml"))
	require.NoError(t, err)
	require.Contains(t, string(taskfile), "-iconcomposerinput appicon.icon")
	require.Contains(t, string(taskfile), "-macassetdir darwin")

	iconConfig, err := os.ReadFile(repositoryPath("build", "appicon.icon", "icon.json"))
	require.NoError(t, err)
	require.Contains(t, string(iconConfig), `"image-name" : "captain-k8s-color.png"`)

	icon, err := os.ReadFile(repositoryPath("build", "appicon.icon", "Assets", "captain-k8s-color.png"))
	require.NoError(t, err)
	legacyIcon, err := os.ReadFile(repositoryPath("build", "appicon.png"))
	require.NoError(t, err)
	require.Equal(t, legacyIcon, icon)

	config, err := os.ReadFile(repositoryPath("build", "config.yml"))
	require.NoError(t, err)
	require.Contains(t, string(config), `cfBundleIconName: "appicon"`)
	for _, path := range []string{"build/darwin/Info.plist", "build/darwin/Info.dev.plist"} {
		plist, err := os.ReadFile(repositoryPath(path))
		require.NoError(t, err)
		require.Contains(t, string(plist), "<key>CFBundleIconName</key>")
		require.Contains(t, string(plist), "<string>appicon</string>")
	}
}

func TestProjectTaskfileDefinesRequiredTasks(t *testing.T) {
	taskfile, err := os.ReadFile(repositoryPath("Taskfile.yml"))
	require.NoError(t, err)
	for _, task := range []string{
		"clean:all:",
		"qc:prerelease:",
		"test:backend-coverage:",
		"release:app:",
		"storybook:",
	} {
		require.Contains(t, string(taskfile), task)
	}
}

func TestDarwinGoChecksUseProductionDeploymentTarget(t *testing.T) {
	rootTaskfilePath := repositoryPath("Taskfile.yml")
	var rootTaskfile struct {
		Vars struct {
			DeploymentTarget string `yaml:"MACOS_DEPLOYMENT_TARGET"`
			DarwinCGOEnv     string `yaml:"DARWIN_CGO_ENV"`
		} `yaml:"vars"`
	}
	require.NoError(t, yaml.Unmarshal([]byte(readTestFile(t, rootTaskfilePath)), &rootTaskfile))
	require.Equal(t, "13.0", rootTaskfile.Vars.DeploymentTarget)
	require.Equal(t, `{{if eq OS "darwin"}}env MACOSX_DEPLOYMENT_TARGET={{.MACOS_DEPLOYMENT_TARGET}} CGO_CFLAGS="-mmacosx-version-min={{.MACOS_DEPLOYMENT_TARGET}}" CGO_LDFLAGS="-mmacosx-version-min={{.MACOS_DEPLOYMENT_TARGET}}" {{end}}`, rootTaskfile.Vars.DarwinCGOEnv)

	for task, command := range map[string]string{
		"test:backend":          "{{.DARWIN_CGO_ENV}}go test ./...",
		"test:backend-coverage": "{{.DARWIN_CGO_ENV}}go run ./cmd/project backend-coverage",
		"test:race":             "{{.DARWIN_CGO_ENV}}go test ./... -race",
	} {
		require.Contains(t, taskCommands(t, rootTaskfilePath, task), command, task)
	}

	var darwinTaskfile struct {
		Tasks map[string]struct {
			Env map[string]string `yaml:"env"`
		} `yaml:"tasks"`
	}
	darwinTaskfilePath := repositoryPath("build", "darwin", "Taskfile.yml")
	require.NoError(t, yaml.Unmarshal([]byte(readTestFile(t, darwinTaskfilePath)), &darwinTaskfile))
	require.Subset(t, darwinTaskfile.Tasks["build:native"].Env, map[string]string{
		"CGO_CFLAGS":               "-mmacosx-version-min={{.MACOS_DEPLOYMENT_TARGET}}",
		"CGO_LDFLAGS":              "-mmacosx-version-min={{.MACOS_DEPLOYMENT_TARGET}}",
		"MACOSX_DEPLOYMENT_TARGET": "{{.MACOS_DEPLOYMENT_TARGET}}",
	})
}

// Wails merges global env and vars even from namespaced platform taskfiles.
// The same file is often included by more than one platform.
func readCheckTasks(t *testing.T, file string, seen map[string]bool) map[string]yaml.Node {
	t.Helper()
	if seen[file] {
		return nil
	}
	seen[file] = true
	require.True(t, filepath.IsLocal(file), "check taskfiles must be part of the repository")
	var taskfile struct {
		Env      map[string]string
		Dotenv   []string
		Vars     map[string]any
		Includes map[string]string
		Tasks    map[string]yaml.Node
	}
	require.NoError(t, yaml.Unmarshal(readTestFileBytes(t, repositoryPath(file)), &taskfile))
	require.True(t, checksWorkingTree("", taskfile.Env), "%s environment changes the required checks", file)
	require.Empty(t, taskfile.Dotenv, "%s can override the required checks through local dotenv files", file)
	if file != "Taskfile.yml" {
		require.NotContains(t, taskfile.Vars, "DARWIN_CGO_ENV", "%s overrides the project Go command prefix", file)
	}
	for _, include := range taskfile.Includes {
		readCheckTasks(t, filepath.Join(filepath.Dir(file), include), seen)
	}
	return taskfile.Tasks
}

// Comparing the two lists alone would miss a guard removed from both at once.
func TestArchitectureChecksCannotDisappearFromBothGates(t *testing.T) {
	tasks := readCheckTasks(t, "Taskfile.yml", make(map[string]bool))
	commands := func(name string) []any {
		t.Helper()
		// Keep YAML task references distinct from shell strings. Wails runs cmd
		// in preference to task when a mapping accidentally contains both.
		var task struct {
			Dir         string
			Env         map[string]string
			Dotenv      []string
			Vars        map[string]any
			Cmds        []any
			IgnoreError bool `yaml:"ignore_error"`
			Platforms   []string
			Status      []string
			Sources     []any
		}
		node := tasks[name]
		require.NoError(t, node.Decode(&task), name)
		require.True(t, checksWorkingTree(task.Dir, task.Env), "%s must run the full checks in the current checkout", name)
		require.Empty(t, task.Dotenv, "%s must not inherit local configuration", name)
		require.NotContains(t, task.Vars, "DARWIN_CGO_ENV", "%s overrides the project Go command prefix", name)
		require.False(t, task.IgnoreError, "%s must propagate failures", name)
		require.Empty(t, task.Platforms, "%s must run on every platform", name)
		require.Empty(t, task.Status, "%s must run unconditionally", name)
		require.Empty(t, task.Sources, "%s must run on the current checkout", name)
		return task.Cmds
	}
	release := commands("qc:prerelease")
	ci := requiredCheckCommands(t, readWorkflow(t, "checks.yml"))
	for _, name := range []string{"qc:architecture", "test:frontend", "test:race"} {
		require.Contains(t, release, map[string]any{"task": name}, "keep %s in the prerelease gate", name)
		require.Contains(t, ci, "wails3 task "+name)
	}
	race := commands("test:race")
	require.Contains(t, race, "{{.DARWIN_CGO_ENV}}go test ./... -race")
	require.Contains(t, race, "go test -race -tags=headless ./backend ./cmd/engine-check -run 'Headless|EngineDiscovery'")
	require.Equal(t, []any{
		map[string]any{"task": "qc:lint"},
		map[string]any{"task": "qc:typecheck"},
		"{{.DARWIN_CGO_ENV}}node frontend/scripts/check-architecture.mjs go test -json -count=1",
	}, commands("qc:architecture"))

	// Fixture tests alone cannot detect a nested command that stops checking
	// the actual tree, such as running tsc with --noCheck.
	var pkg struct{ Scripts map[string]string }
	require.NoError(t, json.Unmarshal(readTestFileBytes(t, repositoryPath("frontend", "package.json")), &pkg))
	require.NotRegexp(t, `(?im)^\s*["']?script-shell["']?\s*=`, readTestFile(t, repositoryPath("frontend", ".npmrc")),
		"npm must execute the check scripts using the standard shell")
	for task, script := range map[string]string{"qc:lint": "check", "qc:typecheck": "typecheck", "test:frontend": "test"} {
		require.Contains(t, commands(task), "npm --prefix frontend run "+script, task)
	}
	for script, command := range map[string]string{
		"check":                            "biome check . && npm run check:error-reporting-boundaries && npm run check:biome-suppressions",
		"check:error-reporting-boundaries": "node scripts/check-error-reporting-boundaries.mjs",
		"check:biome-suppressions":         "node scripts/check-biome-suppressions.mjs",
		"typecheck":                        "tsc --noEmit",
		"test":                             "vitest run",
	} {
		require.Equal(t, command, pkg.Scripts[script], "npm run %s", script)
	}
}

// GOFLAGS also applies to go test. It can switch the source set, narrow the
// suite, print commands or compile without actually executing any tests.
func narrowsGoTests(flags string) bool {
	for _, flag := range strings.Fields(flags) {
		name, value, _ := strings.Cut(strings.Trim(flag, `"'`), "=")
		switch strings.TrimPrefix(strings.TrimLeft(name, "-"), "test.") {
		case "n", "c", "run", "skip", "list", "short", "exec", "overlay", "tags":
			return true
		case "count":
			count, err := strconv.ParseUint(value, 0, 64)
			if err != nil || count == 0 {
				return true
			}
		}
	}
	return strings.Contains(flags, "{{")
}

func checksWorkingTree(dir string, env map[string]string) bool {
	for key, value := range env {
		switch strings.ToUpper(strings.ReplaceAll(key, "-", "_")) {
		case "BIOME_CONFIG_PATH", "BIOME_BINARY", "NPM_CONFIG_SCRIPT_SHELL":
			return false
		case "GOFLAGS":
			if narrowsGoTests(value) {
				return false
			}
		}
	}
	return filepath.Clean(dir) == "."
}

// A custom shell can parse a script without executing it.
func checkShell(shell string) bool {
	return shell == "" || shell == "bash" || shell == "sh"
}

func (step releaseWorkflowStep) mandatory() bool {
	return step.If == "" && step.ContinueOnError == "" && checkShell(step.Shell) &&
		checksWorkingTree(step.WorkingDirectory, step.Env)
}

func (step releaseWorkflowStep) checksOutProposal() bool {
	options := step.With
	return step.Uses != "" && step.mandatory() && options["ref"] == "" && options["repository"] == "" &&
		filepath.Clean(options["path"]) == "." && options["sparse-checkout"] == ""
}

// The default merge checkout needs its first parent for the inventory diff.
func comparesPRBase(job string, checkout, step releaseWorkflowStep) bool {
	depth, err := strconv.Atoi(checkout.With["fetch-depth"])
	return job == "frontend" && step.Run == "wails3 task qc:architecture" &&
		step.Env["ARCHITECTURE_BASE"] == "${{ github.event.pull_request.base.sha }}" &&
		err == nil && (depth == 0 || depth >= 2)
}

func (job releaseWorkflowJob) checkedCommands(name string) []string {
	var runs []string
	var checkout releaseWorkflowStep
	for _, step := range job.Steps {
		if strings.HasPrefix(step.Uses, "actions/checkout@") {
			checkout = step
		}
		// A checkout of main itself silently runs only the old checks.
		if !checkout.checksOutProposal() {
			continue
		}
		if step.Run == "" || !step.mandatory() {
			continue
		}
		command := strings.TrimPrefix(step.Run, "dbus-run-session -- ")
		if command == "wails3 task qc:architecture" && !comparesPRBase(name, checkout, step) {
			continue
		}
		runs = append(runs, command)
	}
	return runs
}

func requiredCheckCommands(t *testing.T, workflow releaseWorkflowDefinition) []string {
	t.Helper()
	require.Equal(t, map[string]any{"branches": []any{"main"}}, workflow.On.Events["push"])
	require.True(t, checkShell(workflow.Defaults["run"]["shell"]))
	event, enabled := workflow.On.Events["pull_request"]
	filters, _ := event.(map[string]any)
	if !enabled || len(filters) > 0 || !checksWorkingTree(workflow.Defaults["run"]["working-directory"], workflow.Env) {
		return nil
	}
	var runs []string
	for name, job := range workflow.Jobs {
		require.Empty(t, job.If)
		if job.ContinueOnError == "" && checkShell(job.Defaults["run"]["shell"]) &&
			checksWorkingTree(job.Defaults["run"]["working-directory"], job.Env) {
			runs = append(runs, job.checkedCommands(name)...)
		}
	}
	return runs
}

func TestArchitectureCIRequiresTheProposedChangesForEveryPR(t *testing.T) {
	workflow := readWorkflow(t, "checks.yml")
	frontend := workflow.Jobs["frontend"]
	checkout := slices.IndexFunc(frontend.Steps, func(step releaseWorkflowStep) bool {
		return strings.HasPrefix(step.Uses, "actions/checkout@")
	})
	require.GreaterOrEqual(t, checkout, 0)
	options := frontend.Steps[checkout].With
	require.NotNil(t, options)
	const gate = "wails3 task qc:architecture"
	options["fetch-depth"] = "0"
	require.Contains(t, requiredCheckCommands(t, workflow), gate, "a full checkout also has the base")
	options["ref"] = "main"
	require.NotContains(t, requiredCheckCommands(t, workflow), gate, "checking main ignores the proposed changes")
	delete(options, "ref")
	workflow.On.Events["pull_request"] = map[string]any{"paths": []any{"frontend/**"}}
	require.NotContains(t, requiredCheckCommands(t, workflow), gate, "a backend-only PR must run the gate")
}

func TestArchitectureChecksRejectReducedExecutionScope(t *testing.T) {
	workflow := readWorkflow(t, "checks.yml")
	frontend := workflow.Jobs["frontend"]
	const gate = "wails3 task qc:architecture"
	index := slices.IndexFunc(frontend.Steps, func(step releaseWorkflowStep) bool { return step.Run == gate })
	require.GreaterOrEqual(t, index, 0)
	env := frontend.Steps[index].Env
	require.NotNil(t, env)
	env["GOFLAGS"] = "-mod=readonly -count=1"
	require.Contains(t, requiredCheckCommands(t, workflow), gate)
	for _, flags := range []string{"-mod=readonly -skip=Deployment", "-tags=headless", "-n", "-c", "-count=0"} {
		env["GOFLAGS"] = flags
		require.NotContains(t, requiredCheckCommands(t, workflow), gate, "%s can omit required Go cases", flags)
	}
	delete(env, "GOFLAGS")
	env["npm_config_script_shell"] = "/usr/bin/true"
	require.NotContains(t, requiredCheckCommands(t, workflow), gate, "npm must execute the selected scripts")
	delete(env, "npm_config_script_shell")
	env["BIOME_CONFIG_PATH"] = "./minimal"
	require.NotContains(t, requiredCheckCommands(t, workflow), gate, "lint must load the checked-in rules")
	delete(env, "BIOME_CONFIG_PATH")
	frontend.Defaults = map[string]map[string]string{"run": {"working-directory": "baseline"}}
	workflow.Jobs["frontend"] = frontend
	require.NotContains(t, requiredCheckCommands(t, workflow), gate, "a second checkout cannot stand in for the PR")
}

// A check that runs only locally or on a tag push lets a broken change merge and
// stop the release after its tag exists.
func TestPullRequestsRunEveryPrereleaseCheck(t *testing.T) {
	workflow := readWorkflow(t, "checks.yml")
	runs := requiredCheckCommands(t, workflow)
	for _, command := range taskCommands(t, repositoryPath("Taskfile.yml"), "qc:prerelease") {
		check := strings.TrimPrefix(command, "task: ")
		if check == "qc:lint-fix" {
			continue // It rewrites files before qc:lint, which reports what it would change.
		}
		require.Contains(t, runs, "wails3 task "+check)
	}

	// Windows code compiles elsewhere but only runs on Windows.
	windows := workflow.Jobs["windows"]
	require.Contains(t, windows.RunsOn, "windows")
	require.Equal(t, "wails3 task test:windows", windows.step("Test").Run)

	// A build regenerates the bindings, so checking them afterwards always passes.
	steps := workflow.Jobs["backend"].Steps
	runsTask := func(command string) int {
		return slices.IndexFunc(steps, func(step releaseWorkflowStep) bool { return step.Run == command })
	}
	bindings := runsTask("wails3 task qc:bindings")
	require.GreaterOrEqual(t, bindings, 0)
	require.Less(t, bindings, runsTask("wails3 build"))
}

func TestReleaseWorkflowUsesConfiguredVVersionTags(t *testing.T) {
	workflow := readTestFile(t, repositoryPath(".github", "workflows", "release.yml"))
	require.Contains(t, workflow, `- "v[1-9]*"`)
	require.NotContains(t, workflow, `- "[1-9]*"`)

	metadata, err := readProjectMetadata(repositoryPath("build", "config.yml"))
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(strings.ToLower(metadata.Info.Version), "v"))
}

func TestReleasePublishingJobsUseCanonicalMiseToolchain(t *testing.T) {
	workflow := readTestFile(t, repositoryPath(".github", "workflows", "release.yml"))
	setupAction := readTestFile(t, repositoryPath(".github", "actions", "setup-toolchain", "action.yaml"))
	prepareStart := strings.Index(workflow, "\n  prepare-release:\n")
	releaseStart := strings.Index(workflow, "\n  release:\n")
	updateSiteStart := strings.Index(workflow, "\n  update-site:\n")
	require.GreaterOrEqual(t, prepareStart, 0)
	require.Greater(t, releaseStart, prepareStart)
	require.Greater(t, updateSiteStart, releaseStart)
	prepareJob := workflow[prepareStart:releaseStart]
	releaseJob := workflow[releaseStart:updateSiteStart]
	updateSiteJob := workflow[updateSiteStart:]

	require.Contains(t, prepareJob, `install-linux-deps: "true"`)
	require.Contains(t, prepareJob, "wails3 task release:prepare-updater-manifest")
	require.Contains(t, releaseJob, `install-linux-deps: "true"`)
	require.Contains(t, updateSiteJob, `install-linux-deps: "true"`)
	require.Contains(t, updateSiteJob, "wails3 task release:site")
	require.Contains(t, releaseJob, "wails3 task release:app")
	require.NotContains(t, workflow, "setup-node:")
	require.NotContains(t, workflow, "install-wails:")

	require.Contains(t, setupAction, "uses: jdx/mise-action@v5")
	require.NotContains(t, setupAction, "install_args:")
	require.NotContains(t, setupAction, "setup-node:")
	require.NotContains(t, setupAction, "install-wails:")

	for _, command := range []string{
		"go run ./cmd/project prepare-release-updater-manifest",
		"go run ./cmd/project release-app",
		"go run ./cmd/project release-site",
	} {
		require.NotContains(t, workflow, command)
	}
}

func TestReleaseWorkflowValidatesTagBeforeTestsAndBuilds(t *testing.T) {
	workflow := readTestFile(t, repositoryPath(".github", "workflows", "release.yml"))
	require.NotContains(t, workflow, "  validate-release:\n")
	require.Contains(t, workflow, `RELEASE_TAG: ${{ github.ref_type == 'tag' && github.ref_name || '' }}`)
	require.Contains(t, workflow, "go run ./cmd/project validate-release-tag")
	require.Less(
		t,
		strings.Index(workflow, "      - name: Validate release tag"),
		strings.Index(workflow, "      - name: Run tests"),
	)
}

func TestReleaseWorkflowDryRunPreparesTheExactReleaseInputsWithoutPublishing(t *testing.T) {
	workflow := readTestFile(t, repositoryPath(".github", "workflows", "release.yml"))
	prepareStart := strings.Index(workflow, "\n  prepare-release:\n")
	releaseStart := strings.Index(workflow, "\n  release:\n")
	updateSiteStart := strings.Index(workflow, "\n  update-site:\n")
	require.GreaterOrEqual(t, prepareStart, 0)
	require.Greater(t, releaseStart, prepareStart)
	require.Greater(t, updateSiteStart, releaseStart)

	prepareJob := workflow[prepareStart:releaseStart]
	releaseJob := workflow[releaseStart:updateSiteStart]
	require.Contains(t, workflow, `description: "Create GitHub release (uncheck for full dry run)"`)
	require.Contains(t, prepareJob, "    needs:\n      - build-macos\n      - build-windows\n      - build-linux\n")
	require.Contains(t, prepareJob, "contents: read")
	require.Contains(t, prepareJob, "Download all artifacts")
	require.Contains(t, prepareJob, "wails3 task release:prepare-updater-manifest")
	require.Contains(t, prepareJob, `RELEASE_DRY_RUN: "true"`)
	require.Contains(t, prepareJob, "wails3 task release:app")
	require.Contains(t, prepareJob, "name: prepared-release-assets")
	require.NotContains(t, prepareJob, "GH_TOKEN:")

	require.Contains(t, releaseJob, "    needs:\n      - plan\n      - prepare-release\n")
	require.Contains(t, releaseJob, "if: ${{ needs.plan.outputs.publish == 'true' }}")
	require.Contains(t, releaseJob, "contents: write")
	require.Contains(t, releaseJob, "name: prepared-release-assets")
	require.Contains(t, releaseJob, `RELEASE_DRY_RUN: "false"`)
	require.Contains(t, releaseJob, "wails3 task release:app")
	require.NotContains(t, releaseJob, "release:prepare-updater-manifest")
}

func TestReleaseArtifactsPreserveVersionPlatformAndArchitectureIdentity(t *testing.T) {
	workflow := readTestFile(t, repositoryPath(".github", "workflows", "release.yml"))
	require.Contains(t, workflow, "bin/*-macos-*.dmg")
	require.Contains(t, workflow, "GOOS=darwin GOARCH=${{ matrix.arch }} RELEASE_FORMAT=dmg go run ./cmd/project release-artifact-name")
	require.Contains(t, workflow, "linux:generate:deb ARCH=${{ matrix.arch }}")
	require.Contains(t, workflow, "linux:generate:rpm ARCH=${{ matrix.arch }}")
	require.Contains(t, workflow, "linux:generate:portable ARCH=${{ matrix.arch }}")
	require.Contains(t, workflow, "bin/*-linux-*.tar.gz")

	linuxTaskfile := readTestFile(t, repositoryPath("build", "linux", "Taskfile.yml"))
	require.Contains(t, linuxTaskfile, "go run ./cmd/project release-artifact-name")

	windowsInstaller := readTestFile(t, repositoryPath("build", "windows", "nsis", "project.nsi"))
	require.Contains(t, windowsInstaller, `${INFO_PROJECTNAME}-${INFO_PRODUCTVERSION}-windows-${ARCH}-${WAILS_INSTALL_SCOPE_NAME}-installer.exe`)

	windowsTaskfile := readTestFile(t, repositoryPath("build", "windows", "Taskfile.yml"))
	require.Contains(t, windowsTaskfile, `{{.APP_NAME}}-*-windows-{{.ARCH}}-*-installer.exe`)
	require.Contains(t, windowsTaskfile, `INSTALL_SCOPE: '{{.INSTALL_SCOPE | default "user"}}'`)
	require.Contains(t, windowsTaskfile, `INSTALL_SCOPE: user`)
	require.Contains(t, windowsTaskfile, `INSTALL_SCOPE: machine`)
	require.Contains(t, windowsTaskfile, "create:updater:")
	require.Contains(t, windowsTaskfile, "create:updater:\n    deps:\n      - task: build")
	require.Contains(t, windowsTaskfile, "create:updater:from-built")
	require.Contains(t, windowsTaskfile, "go run ./cmd/project create-windows-updater-artifact")

	require.Contains(t, workflow, "bin/*-windows-${{ matrix.arch }}.exe")
	require.NotContains(t, workflow, "wails3 task windows:create:updater ARCH=${{ matrix.arch }}")
	require.Contains(t, workflow, "wails3 task release:validate-windows-updater")
}

// Each platform job builds one updater target per matrix leg, so together the
// three jobs must cover exactly the configured targets.
func TestReleaseBuildJobsCoverEveryUpdaterTarget(t *testing.T) {
	config, err := readProjectMetadata(repositoryPath("build", "config.yml"))
	require.NoError(t, err)
	jobs := readReleaseWorkflow(t).Jobs
	var built []string
	for _, build := range releaseBuildJobs {
		require.Equalf(t, "${{ matrix.runner }}", jobs[build.job].RunsOn, "job %s", build.job)
		for _, leg := range jobs[build.job].Strategy.Matrix.Include {
			require.NotEmptyf(t, leg["runner"], "job %s arch %s", build.job, leg["arch"])
			built = append(built, build.goos+"/"+leg["arch"])
		}
	}
	require.ElementsMatch(t, config.LuxuryYacht.UpdaterTargets, built)
}

func TestWindowsInstallerWritesScopedMarkerAndRefusesLegacyMachineSideBySideInstall(t *testing.T) {
	installer := readTestFile(t, repositoryPath("build", "windows", "nsis", "project.nsi"))
	require.Contains(t, installer, `File "/oname=luxury-yacht.install.json"`)
	require.Contains(t, installer, `ReadRegStr $0 HKLM "${UNINST_KEY}" "DisplayName"`)
	require.Contains(t, installer, `ReadRegStr $1 HKLM "${UNINST_KEY}" "DisplayIcon"`)
	require.Contains(t, installer, `ReadRegStr $2 HKLM "${UNINST_KEY}" "UninstallString"`)
	require.Contains(t, installer, `${GetParent} "$1" $3`)
	require.Contains(t, installer, `IfFileExists "$3\uninstall.exe" 0 legacyMachineNone`)
	require.Contains(t, installer, `ExecShell "open" "ms-settings:appsfeatures"`)
	require.Contains(t, installer, "SetErrorLevel 66")
	require.Less(t, strings.Index(installer, "ReadRegStr $0 HKLM"), strings.Index(installer, "!insertmacro wails.files"))
}

func TestWindowsReleasePublishesAndDrillsBothInstallerScopes(t *testing.T) {
	workflow := readTestFile(t, repositoryPath(".github", "workflows", "release.yml"))
	drill := readTestFile(t, repositoryPath("build", "windows", "package-drill.ps1"))

	require.Contains(t, workflow, "build/windows/package-drill.ps1")
	require.Contains(t, workflow, "wails3 task test:windows")
	require.Contains(t, workflow, "*-windows-${{ matrix.arch }}-user-installer.exe")
	require.Contains(t, workflow, "*-windows-${{ matrix.arch }}-system-installer.exe")
	require.Contains(t, workflow, "-UserInstaller $userInstaller.FullName -SystemInstaller $systemInstaller.FullName")
	for _, contract := range []string{
		"luxury-yacht.install.json",
		"UninstallRegistryPath",
		"scope-preservation-probe",
		"$machineMarker.scope -eq 'machine'",
		"$marker.scope -eq 'user'",
		"ExitCode -ne 66",
		"Remove-Item -LiteralPath $userKey -Recurse -Force",
		"Remove-Item -LiteralPath $installRoot -Recurse -Force",
	} {
		require.Contains(t, drill, contract)
	}
	require.NotContains(t, drill, "Luxury YachtLuxury Yacht")
	require.Contains(t, workflow, "-UninstallRegistryPath $config.windowsUninstallRegistryPath")
}

// The runner only checks pwsh's last exit code, so an earlier failing test or
// validator would otherwise let an invalid build reach the release. The job
// only reads the repository.
func TestWindowsReleaseStopsOnFailingCommandsWithReadOnlyAccess(t *testing.T) {
	job := readReleaseWorkflow(t).Jobs["build-windows"]
	require.Equal(t, map[string]string{"contents": "read"}, job.Permissions)
	for _, name := range []string{"Build executable", "Package installers and updater"} {
		require.Containsf(t, job.step(name).Run, "$PSNativeCommandUseErrorActionPreference = $true", "%q must stop on failing commands", name)
	}
}

// Dry runs may skip tests and pick platforms for faster feedback, but a
// published release must test and build everything, and only a complete build
// set may reach release preparation, which needs every updater target.
func TestReleaseDispatchCanNarrowDryRunsButNeverAPublishedRelease(t *testing.T) {
	workflow := readReleaseWorkflow(t)
	inputs := workflow.On.WorkflowDispatch.Inputs
	inputNames := make([]string, 0, len(inputs))
	for name := range inputs {
		inputNames = append(inputNames, name)
	}
	require.ElementsMatch(t, []string{"release", "skip_tests", "build_macos", "build_windows", "build_linux"}, inputNames)
	buildInputs := map[string]string{}
	for _, build := range releaseBuildJobs {
		require.Equal(t, "boolean", inputs[build.input].Type, build.input)
		require.Equal(t, true, inputs[build.input].Default, build.input)
		require.Equal(t, []string{"plan", "test"}, workflow.Jobs[build.job].Needs, build.job)
		require.Equal(t, "${{ !cancelled() && !failure() && github.event.inputs."+build.input+" != 'false' }}", workflow.Jobs[build.job].If, build.job)
		buildInputs[build.input] = "true"
	}
	require.Equal(t, []string{"plan"}, workflow.Jobs["test"].Needs)
	require.Equal(t, "${{ github.event.inputs.skip_tests != 'true' }}", workflow.Jobs["test"].If)
	require.Equal(t, "${{ !cancelled() && needs.build-macos.result == 'success' && needs.build-windows.result == 'success' && needs.build-linux.result == 'success' }}", workflow.Jobs["prepare-release"].If)

	dispatch := func(release string, overrides map[string]string) map[string]string {
		values := map[string]string{"release": release, "skip_tests": "false"}
		for input, value := range buildInputs {
			values[input] = value
		}
		for input, value := range overrides {
			values[input] = value
		}
		return values
	}

	tagPush := runReleasePlan(t, nil, true, false)
	require.NoError(t, tagPush.err)
	require.Equal(t, map[string]string{"publish": "true"}, tagPush.outputs)
	narrowed := runReleasePlan(t, dispatch("false", map[string]string{"build_macos": "false", "build_linux": "false"}), false, true)
	require.NoError(t, narrowed.err)
	require.Equal(t, map[string]string{"publish": "false"}, narrowed.outputs)

	require.Error(t, runReleasePlan(t, dispatch("false", map[string]string{"build_macos": "false", "build_windows": "false", "build_linux": "false"}), false, false).err, "a run must select a platform")
	require.Error(t, runReleasePlan(t, dispatch("true", map[string]string{"build_windows": "false"}), true, false).err, "a release must build every platform")
	require.Error(t, runReleasePlan(t, nil, true, true).err, "a release must run the tests")

	plan := workflow.Jobs["plan"].step("Check run options")
	require.Equal(t, "${{ github.event_name == 'push' || github.event.inputs.release == 'true' }}", plan.Env["PUBLISH"])
	require.Equal(t, "${{ github.event.inputs.skip_tests == 'true' }}", plan.Env["SKIP_TESTS"])
	require.Equal(t, "${{ toJSON(github.event.inputs) }}", plan.Env["INPUTS"])
}

// releaseBuildJobs lists each platform build job with the GOOS it builds and
// the dispatch checkbox that selects it.
var releaseBuildJobs = []struct{ job, goos, input string }{
	{"build-macos", "darwin", "build_macos"},
	{"build-windows", "windows", "build_windows"},
	{"build-linux", "linux", "build_linux"},
}

type releaseWorkflowDefinition struct {
	Env      map[string]string            `yaml:"env"`
	Defaults map[string]map[string]string `yaml:"defaults"`
	On       struct {
		Events           map[string]any `yaml:",inline"`
		WorkflowDispatch struct {
			Inputs map[string]struct {
				Type    string `yaml:"type"`
				Default any    `yaml:"default"`
			} `yaml:"inputs"`
		} `yaml:"workflow_dispatch"`
	} `yaml:"on"`
	Jobs map[string]releaseWorkflowJob `yaml:"jobs"`
}

type releaseWorkflowJob struct {
	Env             map[string]string            `yaml:"env"`
	Defaults        map[string]map[string]string `yaml:"defaults"`
	ContinueOnError string                       `yaml:"continue-on-error"`
	Needs           []string                     `yaml:"needs"`
	If              string                       `yaml:"if"`
	RunsOn          string                       `yaml:"runs-on"`
	Permissions     map[string]string            `yaml:"permissions"`
	Strategy        struct {
		Matrix struct {
			Include []map[string]string `yaml:"include"`
		} `yaml:"matrix"`
	} `yaml:"strategy"`
	Steps []releaseWorkflowStep `yaml:"steps"`
}

type releaseWorkflowStep struct {
	WorkingDirectory string            `yaml:"working-directory"`
	Shell            string            `yaml:"shell"`
	Uses             string            `yaml:"uses"`
	If               string            `yaml:"if"`
	ContinueOnError  string            `yaml:"continue-on-error"`
	Name             string            `yaml:"name"`
	ID               string            `yaml:"id"`
	With             map[string]string `yaml:"with"`
	Env              map[string]string `yaml:"env"`
	Run              string            `yaml:"run"`
}

func (job releaseWorkflowJob) stepIndex(name string) int {
	return slices.IndexFunc(job.Steps, func(step releaseWorkflowStep) bool { return step.Name == name })
}

func (job releaseWorkflowJob) step(name string) releaseWorkflowStep {
	if index := job.stepIndex(name); index >= 0 {
		return job.Steps[index]
	}
	return releaseWorkflowStep{}
}

func readReleaseWorkflow(t *testing.T) releaseWorkflowDefinition {
	t.Helper()
	return readWorkflow(t, "release.yml")
}

func readWorkflow(t *testing.T, name string) releaseWorkflowDefinition {
	t.Helper()
	var workflow releaseWorkflowDefinition
	require.NoError(t, yaml.Unmarshal([]byte(readTestFile(t, repositoryPath(".github", "workflows", name))), &workflow))
	return workflow
}

type releasePlan struct {
	err     error
	outputs map[string]string
}

// runReleasePlan executes the workflow's real plan step the way the runner
// does, with its GitHub expressions resolved from the given dispatch inputs.
// Nil inputs model a tag push, which has none.
func runReleasePlan(t *testing.T, inputs map[string]string, publish, skipTests bool) releasePlan {
	t.Helper()
	planJob, found := readReleaseWorkflow(t).Jobs["plan"]
	require.True(t, found, "missing plan job")
	index := slices.IndexFunc(planJob.Steps, func(step releaseWorkflowStep) bool { return step.ID == "plan" })
	require.GreaterOrEqual(t, index, 0, "missing plan step")
	step := planJob.Steps[index]

	inputsJSON, err := json.Marshal(inputs)
	require.NoError(t, err)
	outputPath := filepath.Join(t.TempDir(), "github-output")
	command := exec.Command("bash", "--noprofile", "--norc", "-eo", "pipefail", "-c", step.Run)
	command.Env = append(os.Environ(),
		"INPUTS="+string(inputsJSON),
		fmt.Sprintf("PUBLISH=%t", publish),
		fmt.Sprintf("SKIP_TESTS=%t", skipTests),
		"GITHUB_OUTPUT="+outputPath,
	)
	plan := releasePlan{outputs: map[string]string{}}
	if output, err := command.CombinedOutput(); err != nil {
		plan.err = fmt.Errorf("%w: %s", err, output)
		return plan
	}
	for _, line := range strings.Split(strings.TrimSpace(readTestFile(t, outputPath)), "\n") {
		key, value, found := strings.Cut(line, "=")
		require.True(t, found, line)
		plan.outputs[key] = value
	}
	return plan
}

func TestConfiguredUpdaterTargetsPublishOnlyReplaceablePayloads(t *testing.T) {
	workflow := readTestFile(t, repositoryPath(".github", "workflows", "release.yml"))
	require.NotContains(t, workflow, "UPDATER_TARGETS:")
	config, err := readProjectMetadata(repositoryPath("build", "config.yml"))
	require.NoError(t, err)
	require.Equal(t, []string{
		"darwin/arm64",
		"darwin/amd64",
		"windows/amd64",
		"windows/arm64",
		"linux/amd64",
		"linux/arm64",
	}, config.LuxuryYacht.UpdaterTargets)
	windowsPackage := "wails3 task windows:package:from-built ARCH=${{ matrix.arch }}"
	windowsValidation := "wails3 task release:validate-windows-updater"
	require.Contains(t, workflow, windowsPackage)
	require.Contains(t, workflow, windowsValidation)
	require.Less(t, strings.Index(workflow, windowsPackage), strings.Index(workflow, windowsValidation))
	createPayload := "wails3 task linux:generate:portable ARCH=${{ matrix.arch }}"
	validatePayload := "wails3 task release:validate-linux-updater"
	require.Contains(t, workflow, validatePayload)
	require.Less(t, strings.Index(workflow, createPayload), strings.Index(workflow, validatePayload))

	linuxTaskfile := readTestFile(t, repositoryPath("build", "linux", "Taskfile.yml"))
	require.Contains(t, linuxTaskfile, "create:portable:")
	require.Contains(t, linuxTaskfile, "generate:portable:")
	require.Contains(t, linuxTaskfile, "go run ./cmd/project create-linux-portable-artifacts")

	nfpm := readTestFile(t, repositoryPath("build", "linux", "nfpm", "nfpm.yaml"))
	require.Contains(t, nfpm, `dst: "/usr/share/luxury-yacht/install.json"`)
	require.Contains(t, nfpm, "packager: deb")
	require.Contains(t, nfpm, "packager: rpm")

	rootTaskfile := readTestFile(t, repositoryPath("Taskfile.yml"))
	require.Contains(t, rootTaskfile, "release:validate-linux-updater:")
	require.Contains(t, rootTaskfile, "go run ./cmd/project validate-linux-updater")
}

func TestMainHasNoCustomApplicationUpdateProcessDispatcher(t *testing.T) {
	mainSource := readDesktopStartupSource(t)
	updateConfigSource := readTestFile(t, repositoryPath("backend", "update_coordinator_config.go"))
	tempSetup := "updatetemp.ConfigureProcess()"
	execWrapper := "backend.MaybeRunExecWrapper()"
	composition := "newApplicationComposition("
	require.NotContains(t, mainSource, "backend.DispatchProcessMode")
	require.NotContains(t, mainSource, "backend.RunApplicationUpdateHelper")
	require.NotContains(t, updateConfigSource, "windowsupdate")
	require.NotContains(t, updateConfigSource, "machineScopeWindowsRestart")
	require.Contains(t, mainSource, execWrapper)
	require.Less(t, strings.Index(mainSource, execWrapper), strings.Index(mainSource, tempSetup))
	require.Less(t, strings.Index(mainSource, execWrapper), strings.LastIndex(mainSource, composition))
}

func TestLinuxPackageManagerDrillInstallsAndRemovesOwnedMarkers(t *testing.T) {
	linuxTaskfile := readTestFile(t, repositoryPath("build", "linux", "Taskfile.yml"))
	drill := readTestFile(t, repositoryPath("build", "linux", "package-manager-drill.sh"))

	require.Contains(t, linuxTaskfile, "drill:packages:")
	for _, command := range []string{
		"dpkg --force-architecture --unpack",
		"dpkg --remove",
		"rpm --ignorearch --nodeps -i",
		"rpm -e",
	} {
		require.Contains(t, drill, command)
	}
	require.Contains(t, drill, "/usr/share/luxury-yacht/install.json")
	require.Contains(t, drill, `cmp -s "$marker" /packages/install-deb.json`)
	require.Contains(t, drill, `cmp -s "$marker" /packages/install-rpm.json`)
}

func TestMacOSReleasePublishesAndValidatesTheWailsUpdaterPayload(t *testing.T) {
	job := readReleaseWorkflow(t).Jobs["build-macos"]
	require.Contains(t, job.step("Upload release artifacts").With["path"], "bin/*-darwin-*.zip")
	packaging := job.step("Package, sign, and notarize").Run
	previous := -1
	for _, stage := range []string{
		"wails3 task darwin:package ARCH=${{ matrix.arch }}",
		`codesign --verify --deep --strict "$APP_BUNDLE"`,
		"wails3 task darwin:create:updater-archive ARCH=${{ matrix.arch }}",
		"GOARCH=${{ matrix.arch }} wails3 task release:validate-macos-updater",
	} {
		index := strings.Index(packaging, stage)
		require.Greaterf(t, index, previous, "%q must follow the previous macOS release stage", stage)
		previous = index
	}
	require.Contains(t, packaging, `spctl --assess --type execute "$APP_BUNDLE"`)
	require.Contains(t, packaging, `xcrun stapler validate "$APP_BUNDLE"`)

	darwinTaskfile := readTestFile(t, repositoryPath("build", "darwin", "Taskfile.yml"))
	require.Contains(t, darwinTaskfile, "create:updater-archive:")
	require.Contains(t, darwinTaskfile, "ditto -c -k --keepParent")
	require.NotContains(t, darwinTaskfile, "--sequesterRsrc")

	rootTaskfile := readTestFile(t, repositoryPath("Taskfile.yml"))
	require.Contains(t, rootTaskfile, "release:validate-macos-updater:")
	require.Contains(t, rootTaskfile, "go run ./cmd/project validate-macos-updater")
}

func TestMacOSBundlesUseTheConfiguredProductName(t *testing.T) {
	rootTaskfile := readTestFile(t, repositoryPath("Taskfile.yml"))
	require.Contains(t, rootTaskfile, "sh: go run ./cmd/project product-name")

	darwinTaskfile := readTestFile(t, repositoryPath("build", "darwin", "Taskfile.yml"))
	require.Contains(t, darwinTaskfile, `{{.APP_PRODUCT_NAME}}.app`)
	require.NotContains(t, darwinTaskfile, `{{.APP_NAME}}.app`)
	require.Contains(
		t,
		darwinTaskfile,
		`cp "{{.BIN_DIR}}/{{.APP_NAME}}" "{{.BIN_DIR}}/{{.APP_PRODUCT_NAME}}.app/Contents/MacOS"`,
	)
	require.Contains(t, darwinTaskfile, `--name "{{.APP_PRODUCT_NAME}}"`)

	workflow := readTestFile(t, repositoryPath(".github", "workflows", "release.yml"))
	require.Contains(t, workflow, `APP_PRODUCT_NAME="$(go run ./cmd/project product-name)"`)
	require.Contains(t, workflow, `APP_BUNDLE="bin/${APP_PRODUCT_NAME}.app"`)
	require.Contains(t, workflow, `APP_DMG="bin/${APP_PRODUCT_NAME}.dmg"`)
	require.NotContains(t, workflow, "bin/luxury-yacht.app")
}

func TestReleasePublishesSignedUpdaterManifestInsideTheGitHubRelease(t *testing.T) {
	workflow := readTestFile(t, repositoryPath(".github", "workflows", "release.yml"))
	prepareStart := strings.Index(workflow, "\n  prepare-release:\n")
	releaseStart := strings.Index(workflow, "\n  release:\n")
	updateSiteStart := strings.Index(workflow, "\n  update-site:\n")
	require.GreaterOrEqual(t, prepareStart, 0)
	require.Greater(t, releaseStart, prepareStart)
	require.Greater(t, updateSiteStart, releaseStart)
	prepareJob := workflow[prepareStart:releaseStart]
	releaseJob := workflow[releaseStart:updateSiteStart]
	materialize := strings.Index(prepareJob, "Materialize updater signing key")
	prepare := strings.Index(prepareJob, "wails3 task release:prepare-updater-manifest")
	cleanup := strings.Index(prepareJob, "Remove updater signing key")
	dryRun := strings.Index(prepareJob, "wails3 task release:app")
	require.GreaterOrEqual(t, materialize, 0)
	require.Greater(t, prepare, materialize)
	require.Greater(t, cleanup, prepare)
	require.Greater(t, dryRun, cleanup)
	require.Contains(t, releaseJob, "wails3 task release:app")
	require.Contains(t, workflow, "UPDATER_PRIVATE_KEY_PEM: ${{ secrets.UPDATER_PRIVATE_KEY_PEM }}")
	require.Contains(t, workflow, `if: ${{ always() }}`)
	require.NotContains(t, workflow, "UPDATER_TARGETS:")
	require.Contains(t, workflow, "UPDATER_ARTIFACTS_DIR: ./artifacts")
	require.NotContains(t, workflow, "updater-manifests")
	require.NotContains(t, workflow, "release:publish-updater-channels")
	require.NotContains(t, workflow, "update-publication")

	rootTaskfile := readTestFile(t, repositoryPath("Taskfile.yml"))
	require.Contains(t, rootTaskfile, "release:prepare-updater-manifest:")
	require.NotContains(t, rootTaskfile, "release:publish-updater-channels:")
}

func TestRefreshTransportUsesOnlyWailsServiceAndNamedStreams(t *testing.T) {
	mainSource := readDesktopStartupSource(t)
	require.Contains(t, mainSource, `application.ServiceOptions{Route: "/api/v2", MarshalError: backend.MarshalBindingError}`)
	require.Contains(t, mainSource, `wailsApp.HandleStream(backend.RefreshResourceStreamName`)
	require.Contains(t, mainSource, `wailsApp.HandleStream(backend.RefreshContainerLogsStreamName`)

	appSource := readTestFile(t, repositoryPath("backend", "app.go"))
	require.NotContains(t, appSource, `HandleStream(`)
	require.NotContains(t, appSource, "net.Listen")
	require.NotContains(t, appSource, "refreshHTTPServer")
	require.NotContains(t, appSource, "refreshListener")

	clientSource := readTestFile(t, repositoryPath("frontend", "src", "core", "refresh", "client.ts"))
	require.NotContains(t, clientSource, "GetRefreshBaseURL")
	require.NotContains(t, clientSource, "refreshBaseURL")

	resourceStreamSource := readTestFile(t, repositoryPath("frontend", "src", "core", "refresh", "streaming", "resourceStreamConnection.ts"))
	require.Contains(t, resourceStreamSource, "JSONStream")
	require.NotContains(t, resourceStreamSource, "new WebSocket")

	containerLogsSource := readTestFile(t, repositoryPath("frontend", "src", "core", "refresh", "streaming", "containerLogsStreamManager.ts"))
	require.Contains(t, containerLogsSource, "JSONStream")
	require.NotContains(t, containerLogsSource, "EventSource")

	apiSource := readTestFile(t, repositoryPath("backend", "refresh", "api", "server.go"))
	require.NotContains(t, apiSource, `"/api/v2/`)
	require.NotContains(t, apiSource, "Access-Control-Allow")

	for _, path := range []string{
		"backend/app_refresh.go",
		"backend/refresh_stream_cors.go",
		"frontend/src/core/refresh/streaming/sseStreamTransport.ts",
	} {
		_, err := os.Stat(repositoryPath(strings.Split(path, "/")...))
		require.ErrorIsf(t, err, os.ErrNotExist, "%s must remain absent", path)
	}
}

func TestProjectCommandOwnsItsImplementation(t *testing.T) {
	for _, path := range []string{
		"app_state.go",
		"build_metadata.go",
		"clean.go",
		"command.go",
		"go_modules.go",
		"install_unsigned.go",
		"platform_manifests.go",
		"project_config.go",
		"quality.go",
		"release.go",
		"updater_release.go",
		"wails_bindings.go",
		"windows_version.go",
	} {
		_, err := os.Stat(repositoryPath("cmd", "project", path))
		require.NoError(t, err)
	}

	for _, path := range []string{
		"internal/projecttools",
		"cmd/windowsversion",
		"cmd/project/build_config.go",
		"cmd/project/dotenv.go",
		"cmd/project/github.go",
		"cmd/project/gomod.go",
		"cmd/project/utils.go",
	} {
		_, err := os.Stat(repositoryPath(path))
		require.ErrorIs(t, err, os.ErrNotExist)
	}

	manifestRenderer := readTestFile(t, repositoryPath("cmd", "project", "platform_manifests.go"))
	require.Contains(t, manifestRenderer, "windowsNumericVersion(metadata.Info.Version)")
}

func TestProjectCommandHasNoExportedGoDeclarations(t *testing.T) {
	projectDir := repositoryPath("cmd", "project")
	files, err := filepath.Glob(filepath.Join(projectDir, "*.go"))
	require.NoError(t, err)

	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		require.NoError(t, err)
		for _, declaration := range parsed.Decls {
			switch declaration := declaration.(type) {
			case *ast.FuncDecl:
				if declaration.Name.Name != "main" {
					require.Falsef(t, declaration.Name.IsExported(), "%s exports %s", path, declaration.Name.Name)
				}
			case *ast.GenDecl:
				for _, spec := range declaration.Specs {
					if typeSpec, ok := spec.(*ast.TypeSpec); ok {
						require.Falsef(t, typeSpec.Name.IsExported(), "%s exports %s", path, typeSpec.Name.Name)
					}
				}
			}
		}
	}
}
