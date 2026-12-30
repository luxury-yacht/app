package backend

import (
	"context"

	"github.com/luxury-yacht/app/backend/internal/preferenceschema"
	"github.com/luxury-yacht/app/backend/nodemaintenance"
	"github.com/luxury-yacht/app/backend/resources/common"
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
	Lifecycle             *ApplicationLifecycle
	ClusterRuntime        *ClusterRuntimeManager
	ClusterWorkspace      *ClusterWorkspaceProjection
	Refresh               *RefreshCoordinator
	Workspace             *WorkspaceCoordinator
	DesktopShell          *DesktopShell
	AppLogs               *AppLogService
	Favorites             *FavoritesService
	UIState               *UIStateStore
	Preferences           *PreferencesService
	ErrorReporting        *ErrorReportingService
	ContainerLogsPolicy   *ContainerLogsSelectionPolicy
	PermissionFetchPolicy *PermissionFetchPolicy
	NodeMaintenance       *nodemaintenance.Store
	PanelMetrics          *PanelMetricsService
	DataManagement        *DataManagementCoordinator
	Attention             *ClusterAttentionService
	Resources             *ResourceGateway
	NodeCosts             *NodeCostService
	Operations            *OperationsCoordinator
	Updates               *UpdateCoordinator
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
	clusterWorkspace := newClusterWorkspaceProjection()
	containerLogsPolicy := NewContainerLogsSelectionPolicy(preferenceschema.DefaultObjPanelLogsTargetPerScopeLimit)
	permissionFetchPolicy := NewPermissionFetchPolicy(preferenceschema.DefaultPermissionSSRRFetchConcurrency)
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
	refreshSettings := newRefreshSettingBridge(
		preferenceschema.DefaultObjPanelLogsTargetGlobalLimit,
		preferenceschema.DefaultMetricsRefreshIntervalMs,
		preferenceschema.DefaultBackgroundClusterLimit,
		preferenceschema.DefaultBackgroundClusterMemoryPercent,
	)
	clusterRateLimits := newClusterRateLimitBridge(preferenceschema.DefaultKubernetesClientQPS, preferenceschema.DefaultKubernetesClientBurst)
	preferences := NewPreferencesService(
		desktopShell,
		NewSettingsEffectDispatcher(errorReporting, clusterRateLimits, permissionFetchPolicy, containerLogsPolicy, refreshSettings, appLogs.Logger()),
		appLogs.Logger(),
		kubeconfigSearchPaths,
		installationTelemetry,
	)
	clusterRuntime := newClusterRuntimeManager(ClusterRuntimeManagerDependencies{
		DiscoveryRepository: preferences, Logger: appLogs.Logger(), ContainerLogsPolicy: containerLogsPolicy,
		Projection: clusterWorkspace, EmitEvent: signals.emitEvent, Context: signals.CtxOrBackground,
		RateLimitsBridge: clusterRateLimits,
	})
	attention := NewClusterAttentionService(preferences, appLogs.Logger(), clusterRuntime.clusterNameForID)
	resourceProjection := newRefreshResourceProjection()
	nodeMaintenanceStore := nodemaintenance.NewStore(5)
	operations := newApplicationOperationsCoordinator(
		clusterRuntime, resourceProjection, nodeMaintenanceStore,
		signals.CtxOrBackground, signals.emitEvent, appLogs.Logger(),
	)
	resources := newResourceGateway(resourceGatewayDependencies{
		resolveClusterDependencies:       clusterRuntime.resolveClusterDependencies,
		resourceDependenciesForClusterID: clusterRuntime.resourceDependenciesForClusterID,
		context:                          signals.CtxOrBackground,
		logger:                           appLogs.Logger(),
		clusterName:                      clusterRuntime.clusterNameForID,
		resourceResolverForCluster: func(clusterID string) common.ResourceResolver {
			return clusterRuntimeResourceResolver{
				runtime: clusterRuntime, clusterID: clusterID,
				catalogService: resourceProjection.objectCatalogServiceForCluster,
			}
		},
		refreshProjection:            resourceProjection,
		permissionFetchPolicy:        permissionFetchPolicy,
		containerLogsSelectionPolicy: containerLogsPolicy,
		nodeMaintenanceStore:         nodeMaintenanceStore,
		operations:                   operations,
	})
	nodeCosts := newNodeCostService(nodeCostSources{
		resolveProvider: preferences.resolveCostProvider, readNode: resources.nodeForPricing,
		readCostScope: preferences.clusterAllowedNamespaces,
		readCostNodes: resources.readClusterCostNodes, readCostPods: resources.readClusterCostPods,
	}, appLogs.Logger())
	refresh := newRefreshCoordinator(RefreshCoordinatorDependencies{
		ClusterRuntime: clusterRuntime, ClusterWorkspace: clusterWorkspace,
		Attention: attention, Logger: appLogs.Logger(),
		AllowedNamespaces: preferences.clusterAllowedNamespaces, Preferences: preferences,
		ContainerLogsPolicy:   containerLogsPolicy,
		PermissionFetchPolicy: permissionFetchPolicy, Resources: resources,
		Context:          signals.CtxOrBackground,
		RuntimeAvailable: signals.runtimeAvailable, EmitEvent: signals.emitEvent,
		ResourceProjection:   resourceProjection,
		NodeMaintenanceStore: nodeMaintenanceStore,
		SettingsBridge:       refreshSettings,
	})
	favorites := NewFavoritesService()
	uiState := NewUIStateStore()
	// MIGRATION: delete savedData, MigrateFoundClusters, MigrateFavorites and
	// MigrateSavedData here.
	savedData := &savedDataMigration{
		logger: appLogs.Logger(), clusterRuntime: clusterRuntime,
		preferences: preferences, favorites: favorites, uiState: uiState,
	}
	workspace := newWorkspaceCoordinator(WorkspaceCoordinatorDependencies{
		ClusterRuntime: clusterRuntime, ClusterWorkspace: clusterWorkspace, Refresh: refresh,
		Preferences: preferences, Operations: operations, Logger: appLogs.Logger(),
		Context: signals.CtxOrBackground, RuntimeAvailable: signals.runtimeAvailable, EmitEvent: signals.emitEvent,
		IsWorkspaceWindow: isWorkspaceWindow, MigrateFoundClusters: savedData.convertFoundClusters,
	})
	staticState := newStaticAppStateCleaner("luxury-yacht")
	dataManagement := NewDataManagementCoordinator(DataManagementDependencies{
		Preferences: preferences, Favorites: favorites, UIState: uiState,
		Updates: updates, StaticState: staticState,
		Attention: attention, ErrorReporting: errorReporting,
		AppLogs: appLogs, DesktopShell: desktopShell,
		RuntimeAvailable: signals.runtimeAvailable, Context: signals.CtxOrBackground,
		WorkspaceMutation: func(name string, action func() error) error {
			return workspace.runPreemptingSelectionMutation(name, func(_ *selectionMutation) error { return action() })
		},
		ResetRuntime: func() error {
			if err := workspace.clearKubeconfigSelection(true); err != nil {
				return err
			}
			return refresh.ResetRuntimeState()
		},
		SearchPathsChanged: workspace.refreshKubeconfigDiscoveryAfterSearchPathChange,
		MigrateFavorites:   savedData.convertImportedFavorites,
	})
	lifecycle := newApplicationLifecycle(signals, ApplicationLifecycleDependencies{
		DesktopShell: desktopShell, Logger: appLogs.Logger(), StartupState: staticState, Preferences: preferences,
		ErrorReporting: errorReporting, ClusterRuntime: clusterRuntime, Refresh: refresh,
		Workspace: workspace, Operations: operations, Updates: updates,
		MigrateSavedData: savedData.run,
	})
	refresh.initGovernor()

	return &ApplicationRuntime{
		Lifecycle: lifecycle, ClusterRuntime: clusterRuntime, ClusterWorkspace: clusterWorkspace,
		Refresh: refresh, Workspace: workspace, DesktopShell: desktopShell, AppLogs: appLogs,
		Favorites: favorites, UIState: uiState, Preferences: preferences,
		ErrorReporting: errorReporting, ContainerLogsPolicy: containerLogsPolicy,
		PermissionFetchPolicy: permissionFetchPolicy, NodeMaintenance: nodeMaintenanceStore,
		PanelMetrics:   NewPanelMetricsService(workspace.PanelWorkspaceDirectory()),
		DataManagement: dataManagement,
		Attention:      attention, Resources: resources, NodeCosts: nodeCosts, Operations: operations, Updates: updates,
	}
}
