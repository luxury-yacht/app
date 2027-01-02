package backend

import (
	"context"
	"testing"

	"github.com/luxury-yacht/app/backend/internal/preferenceschema"
	"github.com/luxury-yacht/app/backend/nodemaintenance"
	"github.com/luxury-yacht/app/backend/resources/common"
	"github.com/luxury-yacht/app/internal/panelwindow"
	sentryreporting "github.com/luxury-yacht/app/internal/sentry"
)

// The engine fixtures exercise the same owners with or without the desktop host.
type engineOwnerFixture struct {
	AppLogs     *AppLogService
	signals     *applicationRuntimeSignals
	searchPaths *kubeconfigSearchPathPort
}

func newEngineOwnerFixture(reporters ...sentryreporting.Reporter) *engineOwnerFixture {
	return &engineOwnerFixture{
		AppLogs:     NewApplicationLogs(reporters...),
		signals:     newApplicationRuntimeSignals(func(context.Context, string, ...interface{}) {}),
		searchPaths: &kubeconfigSearchPathPort{},
	}
}

// clusterRuntimeTestFixture composes only cluster discovery/client state and
// its leaf workspace projection.
type clusterRuntimeTestFixture struct {
	*engineOwnerFixture
	Preferences           *PreferencesService
	ClusterRuntime        *ClusterRuntimeManager
	ClusterWorkspace      *ClusterWorkspaceProjection
	ContainerLogsPolicy   *ContainerLogsSelectionPolicy
	PermissionFetchPolicy *PermissionFetchPolicy
	ErrorReporting        *ErrorReportingService
	refreshSettings       *refreshSettingBridge
}

func newClusterRuntimeTestFixture(t testing.TB, reporters ...sentryreporting.Reporter) *clusterRuntimeTestFixture {
	t.Helper()
	return newEngineOwnerFixture(reporters...).cluster(nil, reporters...)
}

func (base *engineOwnerFixture) cluster(shell preferencesWindowShell, reporters ...sentryreporting.Reporter) *clusterRuntimeTestFixture {
	containerLogsPolicy := NewContainerLogsSelectionPolicy(preferenceschema.DefaultObjPanelLogsTargetPerScopeLimit)
	permissionPolicy := NewPermissionFetchPolicy(preferenceschema.DefaultPermissionSSRRFetchConcurrency)
	rateLimits := newClusterRateLimitBridge(preferenceschema.DefaultKubernetesClientQPS, preferenceschema.DefaultKubernetesClientBurst)
	refreshSettings := newRefreshSettingBridge(
		preferenceschema.DefaultObjPanelLogsTargetGlobalLimit, preferenceschema.DefaultMetricsRefreshIntervalMs,
		preferenceschema.DefaultLiveClusterLimit, preferenceschema.DefaultBackgroundClusterMemoryPercent,
	)
	installationTelemetry := &installationTelemetryPort{}
	errorReporting := NewErrorReportingService(
		firstReporter(reporters), base.signals.CtxOrBackground, base.AppLogs.Logger(), Version, installationTelemetry,
	)
	preferences := NewPreferencesService(
		shell,
		NewSettingsEffectDispatcher(
			errorReporting, rateLimits, permissionPolicy, containerLogsPolicy, refreshSettings, base.AppLogs.Logger(),
		),
		base.AppLogs.Logger(), base.searchPaths, installationTelemetry,
	)
	sessions := &clusterSessions{}
	projection := newClusterWorkspaceProjection(sessions)
	clusterRuntime := newClusterRuntimeManager(ClusterRuntimeManagerDependencies{
		sessions:            sessions,
		execDiagnostics:     &execDiagnosticStore{},
		DiscoveryRepository: preferences, Logger: base.AppLogs.Logger(),
		ContainerLogsPolicy: containerLogsPolicy, Projection: projection,
		EmitEvent: base.signals.emitEvent, Context: base.signals.CtxOrBackground,
		RateLimitsBridge: rateLimits,
	})
	return &clusterRuntimeTestFixture{
		engineOwnerFixture:    base,
		Preferences:           preferences,
		ClusterRuntime:        clusterRuntime,
		ClusterWorkspace:      projection,
		ContainerLogsPolicy:   containerLogsPolicy,
		PermissionFetchPolicy: permissionPolicy,
		ErrorReporting:        errorReporting,
		refreshSettings:       refreshSettings,
	}
}

// refreshCoordinatorTestFixture extends cluster ownership only with refresh
// state and the settings targets that refresh itself consumes.
type refreshCoordinatorTestFixture struct {
	*clusterRuntimeTestFixture
	Refresh              *RefreshCoordinator
	Attention            *ClusterAttentionService
	Operations           *OperationsCoordinator
	Resources            *ResourceGateway
	NodeMaintenanceStore *nodemaintenance.Store
}

func newRefreshCoordinatorTestFixture(t testing.TB, reporters ...sentryreporting.Reporter) *refreshCoordinatorTestFixture {
	t.Helper()
	return newClusterRuntimeTestFixture(t, reporters...).refresh()
}

func (cluster *clusterRuntimeTestFixture) refresh() *refreshCoordinatorTestFixture {
	attention := NewClusterAttentionService(cluster.Preferences, cluster.AppLogs.Logger(), cluster.ClusterRuntime.clusterNameForID)
	resourceProjection := newRefreshResourceProjection(cluster.ClusterRuntime.sessions)
	nodeMaintenanceStore := nodemaintenance.NewStore(5)
	operations := newApplicationOperationsCoordinator(
		cluster.ClusterRuntime,
		resourceProjection,
		nodeMaintenanceStore,
		cluster.signals.CtxOrBackground,
		cluster.signals.emitEvent,
		cluster.AppLogs.Logger(),
	)
	resources := newResourceGateway(resourceGatewayDependencies{
		resolveClusterDependencies:       cluster.ClusterRuntime.resolveClusterDependencies,
		resourceDependenciesForClusterID: cluster.ClusterRuntime.resourceDependenciesForClusterID,
		context:                          cluster.signals.CtxOrBackground,
		logger:                           cluster.AppLogs.Logger(),
		clusterName:                      cluster.ClusterRuntime.clusterNameForID,
		resourceResolverForCluster: func(clusterID string) common.ResourceResolver {
			return clusterRuntimeResourceResolver{
				runtime:        cluster.ClusterRuntime,
				clusterID:      clusterID,
				catalogService: resourceProjection.objectCatalogServiceForCluster,
			}
		},
		refreshProjection:            resourceProjection,
		permissionFetchPolicy:        cluster.PermissionFetchPolicy,
		containerLogsSelectionPolicy: cluster.ContainerLogsPolicy,
		nodeMaintenanceStore:         nodeMaintenanceStore,
		operations:                   operations,
	})
	refreshCoordinator := newRefreshCoordinator(RefreshCoordinatorDependencies{
		ClusterRuntime: cluster.ClusterRuntime, ClusterWorkspace: cluster.ClusterWorkspace,
		Attention: attention, Logger: cluster.AppLogs.Logger(), Preferences: cluster.Preferences,
		ContainerLogsPolicy: cluster.ContainerLogsPolicy, PermissionFetchPolicy: cluster.PermissionFetchPolicy,
		Resources: resources, Context: cluster.signals.CtxOrBackground,
		RuntimeAvailable:     cluster.signals.runtimeAvailable,
		EmitEvent:            cluster.signals.emitEvent,
		ResourceProjection:   resourceProjection,
		NodeMaintenanceStore: nodeMaintenanceStore,
		SettingsBridge:       cluster.refreshSettings,
		AllowedNamespaces:    cluster.Preferences.clusterAllowedNamespaces,
	})
	refreshCoordinator.initGovernor()
	return &refreshCoordinatorTestFixture{
		clusterRuntimeTestFixture: cluster,
		Refresh:                   refreshCoordinator,
		Attention:                 attention,
		Operations:                operations,
		Resources:                 resources,
		NodeMaintenanceStore:      nodeMaintenanceStore,
	}
}

// workspaceCoordinatorTestFixture adds the serialized selection owner and the
// resource/operation collaborators that selection workflows invalidate.
type workspaceCoordinatorTestFixture struct {
	*refreshCoordinatorTestFixture
	Workspace *WorkspaceCoordinator
}

func newWorkspaceCoordinatorTestFixture(t testing.TB, reporters ...sentryreporting.Reporter) *workspaceCoordinatorTestFixture {
	t.Helper()
	return newRefreshCoordinatorTestFixture(t, reporters...).workspace(t)
}

func (refreshFixture *refreshCoordinatorTestFixture) workspace(t testing.TB) *workspaceCoordinatorTestFixture {
	t.Helper()
	workspace := newWorkspaceCoordinator(WorkspaceCoordinatorDependencies{
		ClusterRuntime: refreshFixture.ClusterRuntime, ClusterWorkspace: refreshFixture.ClusterWorkspace,
		Refresh: refreshFixture.Refresh, Preferences: refreshFixture.Preferences,
		Operations: refreshFixture.Operations, Logger: refreshFixture.AppLogs.Logger(),
		Context:           refreshFixture.signals.CtxOrBackground,
		RuntimeAvailable:  refreshFixture.signals.runtimeAvailable,
		IsWorkspaceWindow: func(string) bool { return true },
		EmitEvent:         refreshFixture.signals.emitEvent,
	})
	// A recheck after the test would write to the settings of a later one.
	t.Cleanup(func() {
		workspace.kubeconfigChangesMu.Lock()
		defer workspace.kubeconfigChangesMu.Unlock()
		for _, recheck := range workspace.kubeconfigRechecks {
			recheck.Stop()
		}
	})
	return &workspaceCoordinatorTestFixture{
		refreshCoordinatorTestFixture: refreshFixture,
		Workspace:                     workspace,
	}
}

func newTestUIStateStore() *UIStateStore {
	return NewUIStateStore(panelwindow.NewWorkspaceDirectory(), func(uint64) {})
}

type persistenceTestFixture struct {
	Favorites *FavoritesService
	UIState   *UIStateStore
}

func newPersistenceTestFixture() *persistenceTestFixture {
	return &persistenceTestFixture{
		Favorites: NewFavoritesService(),
		UIState:   newTestUIStateStore(),
	}
}

func firstReporter(reporters []sentryreporting.Reporter) sentryreporting.Reporter {
	if len(reporters) == 0 {
		return nil
	}
	return reporters[0]
}
