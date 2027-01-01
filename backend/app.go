//go:build !headless

package backend

import (
	"context"

	"github.com/luxury-yacht/app/internal/panelwindow"
	"github.com/luxury-yacht/app/internal/sentry"
	"github.com/wailsapp/wails/v3/pkg/application"
)

const (
	RefreshResourceStreamName      = "refresh-resources"
	RefreshContainerLogsStreamName = "refresh-container-logs"
)

// ApplicationRuntime is the reference-only composition result. Behavior and
// mutable domain state belong to the referenced owners.
type ApplicationRuntime struct {
	*engineComponents
	Lifecycle      *ApplicationLifecycle
	DesktopShell   *DesktopShell
	AppLogs        *AppLogService
	Favorites      *FavoritesService
	UIState        *UIStateStore
	ErrorReporting *ErrorReportingService
	PanelMetrics   *PanelMetricsService
	DataManagement *DataManagementCoordinator
	Updates        *UpdateCoordinator
}

// ApplicationRuntimeOptions contains composition-time dependencies that are
// known only by the process entry point. Owners receive them before their
// constructors return; the runtime is never configured afterward.
type ApplicationRuntimeOptions struct {
	Reporter                   sentryreporting.Reporter
	ApplicationUpdates         ApplicationUpdateOptions
	CreateWorkspaceWindow      func() error
	IsWorkspaceWindow          func(string) bool
	NativeWindowDescriptor     func(string) (panelwindow.NativeDescriptor, error)
	PanelWorkspace             panelwindow.SharedWorkspaceCommands
	BeginPanelWindowOpen       func(panelwindow.GroupSnapshot) (panelwindow.WindowDescriptor, error)
	AcknowledgePanelReady      func(string, string) (panelwindow.WindowDescriptor, error)
	BeginPanelWindowDock       func(string, string, panelwindow.GroupSnapshot) error
	AcknowledgePanelTransfer   func(string, string, bool) error
	FailPanelTransfer          func(string, string, string) error
	AcknowledgePanelClose      func(string) error
	AcknowledgeWorkspaceClose  func(string) error
	RoutePanelCommand          func(string, panelwindow.WorkspaceCommand) error
	PublishPanelGroup          func(string, panelwindow.WorkspaceGroup) error
	RequestPanelTabClose       func(string, string) error
	RequestPanelTabTransfer    func(string, panelwindow.TabTransferRequest) error
	AcceptPanelTabTransfer     func(string, string) error
	FailPanelTabTransfer       func(string, string) error
	AcknowledgeApplicationQuit func(string, string, bool) error
}

// NewApplicationRuntime composes focused backend owners around the concrete
// Wails application without retaining behavior on the composition result.
func NewApplicationRuntime(wailsApplication *application.App, configured ...ApplicationRuntimeOptions) *ApplicationRuntime {
	if len(configured) > 1 {
		panic("application runtime accepts at most one options value")
	}
	var options ApplicationRuntimeOptions
	if len(configured) == 1 {
		options = configured[0]
	}
	isWorkspaceWindow := options.IsWorkspaceWindow
	if isWorkspaceWindow == nil {
		isWorkspaceWindow = func(string) bool { return true }
	}
	var reporters []sentryreporting.Reporter
	if options.Reporter != nil {
		reporters = append(reporters, options.Reporter)
	}
	appLogs := NewApplicationLogs(reporters...)
	signals := newApplicationRuntimeSignals(
		func(_ context.Context, name string, data ...interface{}) {
			if wailsApplication != nil {
				wailsApplication.Event.Emit(name, data...)
			}
		},
	)
	updateCheck := &updateCheckPort{}
	kubeconfigSearchPaths := &kubeconfigSearchPathPort{}
	desktopShell := NewDesktopShell(
		wailsApplication, signals.runtimeAvailable, signals.emitEvent, appLogs.Logger(),
		DesktopShellBindings{
			UpdateCheck: updateCheck.check, KubeconfigSearchPaths: kubeconfigSearchPaths.read,
			CreateWorkspaceWindow:      options.CreateWorkspaceWindow,
			NativeWindowDescriptor:     options.NativeWindowDescriptor,
			PanelWorkspace:             options.PanelWorkspace,
			BeginPanelWindowOpen:       options.BeginPanelWindowOpen,
			AcknowledgePanelReady:      options.AcknowledgePanelReady,
			BeginPanelWindowDock:       options.BeginPanelWindowDock,
			AcknowledgePanelTransfer:   options.AcknowledgePanelTransfer,
			FailPanelTransfer:          options.FailPanelTransfer,
			AcknowledgePanelClose:      options.AcknowledgePanelClose,
			AcknowledgeWorkspaceClose:  options.AcknowledgeWorkspaceClose,
			RoutePanelCommand:          options.RoutePanelCommand,
			PublishPanelGroup:          options.PublishPanelGroup,
			RequestPanelTabClose:       options.RequestPanelTabClose,
			RequestPanelTabTransfer:    options.RequestPanelTabTransfer,
			AcceptPanelTabTransfer:     options.AcceptPanelTabTransfer,
			FailPanelTabTransfer:       options.FailPanelTabTransfer,
			AcknowledgeApplicationQuit: options.AcknowledgeApplicationQuit,
		},
	)
	updates := NewUpdateCoordinator(
		desktopShell, signals.CtxOrBackground, signals.emitEvent, appLogs.Logger(),
		options.ApplicationUpdates, updateCheck,
	)
	installationTelemetry := &installationTelemetryPort{}
	errorReporting := NewErrorReportingService(
		options.Reporter, signals.CtxOrBackground, appLogs.Logger(), Version, installationTelemetry,
	)
	policies := newEnginePolicies()
	preferences := NewPreferencesService(
		desktopShell,
		policies.effects(errorReporting, appLogs.Logger()),
		appLogs.Logger(),
		kubeconfigSearchPaths,
		installationTelemetry,
	)
	favorites := NewFavoritesService()
	// MIGRATION: delete savedData, MigrateFoundClusters, MigrateFavorites and
	// MigrateSavedData here.
	var savedData *savedDataMigration
	engine := newEngine(engineHost{
		signals: signals, logger: appLogs.Logger(), isWorkspace: isWorkspaceWindow,
		execDiagnostics:      &execDiagnosticStore{},
		migrateFoundClusters: func() { savedData.convertFoundClusters() },
	}, preferences, policies)
	uiState := NewUIStateStore(engine.Workspace.PanelWorkspaceDirectory(), func(revision uint64) {
		signals.emitEvent(viewsResetEventName, revision)
	})
	savedData = &savedDataMigration{
		logger: appLogs.Logger(), clusterRuntime: engine.ClusterRuntime,
		preferences: preferences, favorites: favorites, uiState: uiState,
	}
	workspace := engine.Workspace
	staticState := newStaticAppStateCleaner("luxury-yacht")
	dataManagement := NewDataManagementCoordinator(DataManagementDependencies{
		Preferences: preferences, Favorites: favorites, UIState: uiState,
		Updates: updates, StaticState: staticState,
		Attention: engine.Attention, ErrorReporting: errorReporting,
		AppLogs: appLogs, DesktopShell: desktopShell,
		RuntimeAvailable: signals.runtimeAvailable, Context: signals.CtxOrBackground,
		FinishReset: workspace.finishFactoryReset,
		WorkspaceMutation: func(name string, action func() error) error {
			return workspace.runPreemptingSelectionMutation(name, func(_ *selectionMutation) error { return action() })
		},
		ClearSelection:    workspace.clearKubeconfigSelection,
		ResetRuntime:      engine.Refresh.ResetRuntimeState,
		ChangeSearchPaths: workspace.changeKubeconfigSearchPaths,
		MigrateFavorites:  savedData.convertImportedFavorites,
	})
	lifecycle := newApplicationLifecycle(signals, ApplicationLifecycleDependencies{
		DesktopShell: desktopShell, Logger: appLogs.Logger(), StartupState: staticState, Preferences: preferences,
		ErrorReporting: errorReporting, ClusterRuntime: engine.ClusterRuntime, Refresh: engine.Refresh,
		Workspace: workspace, Operations: engine.Operations, Updates: updates,
		MigrateSavedData: savedData.run,
	})

	return &ApplicationRuntime{
		engineComponents: engine,
		Lifecycle:        lifecycle, DesktopShell: desktopShell, AppLogs: appLogs,
		Favorites: favorites, UIState: uiState, ErrorReporting: errorReporting,
		PanelMetrics:   NewPanelMetricsService(workspace.PanelWorkspaceDirectory()),
		DataManagement: dataManagement, Updates: updates,
	}
}
