package backend

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/luxury-yacht/app/backend/internal/preferenceschema"
	"github.com/luxury-yacht/app/backend/nodemaintenance"
	"github.com/luxury-yacht/app/backend/resources/common"
	"github.com/luxury-yacht/app/internal/appstate"
	"k8s.io/utils/clock"
)

// engineComponents is the private Kubernetes composition. Hosts choose when to start it,
// how to deliver events and whether to restore a saved selection.
type engineComponents struct {
	ClusterRuntime        *ClusterRuntimeManager
	ClusterWorkspace      *ClusterWorkspaceProjection
	Refresh               *RefreshCoordinator
	Workspace             *WorkspaceCoordinator
	Preferences           *PreferencesService
	ContainerLogsPolicy   *ContainerLogsSelectionPolicy
	PermissionFetchPolicy *PermissionFetchPolicy
	NodeMaintenance       *nodemaintenance.Store
	Attention             *ClusterAttentionService
	Resources             *ResourceGateway
	NodeCosts             *NodeCostService
	Operations            *OperationsCoordinator
}

// EngineOptions binds an engine to a private profile and explicit discovery
// roots. Paths must be absolute. An empty search list discovers nothing.
// EmitEvent runs on engine workers and can be called concurrently. To stop
// the engine from a callback, cancel the OpenEngine context. Calling Close
// there can wait for the worker delivering the event.
// Clock drives session time and defaults
// to wall time. Kubernetes request deadlines remain tied to their contexts.
type EngineOptions struct {
	ProfileDir      string
	KubeconfigPaths []string
	Clock           clock.WithTickerAndDelayedExecution
	Logger          *Logger
	EmitEvent       func(context.Context, string, ...interface{})
}

// HeadlessEngine runs without a native app, windows or a transport listener.
type HeadlessEngine struct {
	core  *engineComponents
	close func()
}

type engineProfile struct {
	appstate.Manifest
	searchPaths []string
}

func (o EngineOptions) profile() (*engineProfile, error) {
	if !filepath.IsAbs(o.ProfileDir) {
		return nil, fmt.Errorf("%w: an absolute engine profile path is required", os.ErrInvalid)
	}
	for _, path := range o.KubeconfigPaths {
		if !filepath.IsAbs(path) {
			return nil, fmt.Errorf("%w: engine discovery paths must be absolute", os.ErrInvalid)
		}
	}
	return &engineProfile{
		Manifest:    appstate.Manifest{ConfigRoot: o.ProfileDir, CacheRoot: filepath.Join(o.ProfileDir, "cache")},
		searchPaths: slices.Clone(o.KubeconfigPaths),
	}, nil
}

// OpenEngine loads the caller's profile and discovers kubeconfigs. Connecting
// requires SelectCluster or an explicit workspace command, even when the
// profile contains selected clusters from a previous run.
func OpenEngine(ctx context.Context, options EngineOptions) (*HeadlessEngine, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	profile, err := options.profile()
	if err != nil {
		return nil, err
	}
	logger := options.Logger
	if logger == nil {
		logger = NewLogger(1000)
	}
	signals := newApplicationRuntimeSignals(options.EmitEvent)
	policies := newEnginePolicies()
	preferences := NewPreferencesService(nil, policies.effects(nil, logger), logger)
	preferences.profile = profile
	engine := newEngine(engineHost{
		clock: options.Clock,
		// Only native windows inherit the open tabs on first observation.
		signals: signals, logger: logger, isWorkspace: func(string) bool { return false },
	}, preferences, policies)

	run, cancel := context.WithCancel(ctx)
	closeEngine := engine.shutdown(signals, cancel)
	startEngine(run, signals, engine.ClusterRuntime, engine.Workspace.consumeClusterRuntimeIntent)
	signals.markRuntimeReady()
	if err := discoverEngineClusters(engine); err != nil {
		closeEngine()
		return nil, err
	}
	if err := run.Err(); err != nil {
		closeEngine()
		return nil, err
	}
	context.AfterFunc(run, closeEngine)
	return &HeadlessEngine{core: engine, close: closeEngine}, nil
}

func (engine *engineComponents) shutdown(signals *applicationRuntimeSignals, cancel context.CancelFunc) func() {
	return sync.OnceFunc(func() {
		signals.markRuntimeStopped()
		cancel()
		// Cancellation fences queued selections. A command that already
		// published membership still owns its profile until persistence ends.
		engine.Workspace.waitForSelectionMutationIdle(0)
		stopEngine(engine.ClusterRuntime, engine.Operations, engine.Refresh)
	})
}

func discoverEngineClusters(engine *engineComponents) error {
	if _, err := engine.Preferences.EnsureLoaded(); err != nil {
		return err
	}
	if err := engine.ClusterRuntime.discoverKubeconfigs(); err != nil {
		return err
	}
	return engine.ClusterRuntime.startKubeconfigWatcher()
}

// Close cancels workers and waits for teardown. Cancellation of the context
// passed to OpenEngine also starts teardown.
func (e *HeadlessEngine) Close() {
	e.close()
}

type engineHost struct {
	clock                clock.WithTickerAndDelayedExecution
	signals              *applicationRuntimeSignals
	logger               *Logger
	execDiagnostics      *execDiagnosticStore
	isWorkspace          func(string) bool
	migrateFoundClusters func()
}

type enginePolicies struct {
	containerLogs *ContainerLogsSelectionPolicy
	permissions   *PermissionFetchPolicy
	refresh       *refreshSettingBridge
	rateLimits    *clusterRateLimitBridge
}

func newEnginePolicies() enginePolicies {
	return enginePolicies{
		containerLogs: NewContainerLogsSelectionPolicy(preferenceschema.DefaultObjPanelLogsTargetPerScopeLimit),
		permissions:   NewPermissionFetchPolicy(preferenceschema.DefaultPermissionSSRRFetchConcurrency),
		refresh: newRefreshSettingBridge(
			preferenceschema.DefaultObjPanelLogsTargetGlobalLimit,
			preferenceschema.DefaultMetricsRefreshIntervalMs,
			preferenceschema.DefaultLiveClusterLimit,
			preferenceschema.DefaultBackgroundClusterMemoryPercent,
		),
		rateLimits: newClusterRateLimitBridge(preferenceschema.DefaultKubernetesClientQPS, preferenceschema.DefaultKubernetesClientBurst),
	}
}

func (p enginePolicies) effects(reporter ErrorReportingEnabledSetter, logger *Logger) *SettingsEffectDispatcher {
	return NewSettingsEffectDispatcher(reporter, p.rateLimits, p.permissions, p.containerLogs, p.refresh, logger)
}

func newEngine(host engineHost, preferences *PreferencesService, policies enginePolicies) *engineComponents {
	signals := host.signals
	sessions := &clusterSessions{clock: host.clock}
	clusterWorkspace := newClusterWorkspaceProjection(sessions)
	containerLogsPolicy, permissionFetchPolicy := policies.containerLogs, policies.permissions
	clusterRuntime := newClusterRuntimeManager(ClusterRuntimeManagerDependencies{
		sessions:            sessions,
		execDiagnostics:     host.execDiagnostics,
		DiscoveryRepository: preferences, Logger: host.logger, ContainerLogsPolicy: containerLogsPolicy,
		Projection: clusterWorkspace, EmitEvent: signals.emitEvent, Context: signals.CtxOrBackground,
		RateLimitsBridge: policies.rateLimits,
	})
	attention := NewClusterAttentionService(preferences, host.logger, clusterRuntime.clusterNameForID)
	resourceProjection := newRefreshResourceProjection(sessions)
	nodeMaintenanceStore := nodemaintenance.NewStore(5)
	operations := newApplicationOperationsCoordinator(
		clusterRuntime, resourceProjection, nodeMaintenanceStore,
		signals.CtxOrBackground, signals.emitEvent, host.logger,
	)
	resources := newResourceGateway(resourceGatewayDependencies{
		resolveClusterDependencies:       clusterRuntime.resolveClusterDependencies,
		resourceDependenciesForClusterID: clusterRuntime.resourceDependenciesForClusterID,
		context:                          signals.CtxOrBackground,
		logger:                           host.logger,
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
	}, host.logger)
	refresh := newRefreshCoordinator(RefreshCoordinatorDependencies{
		ClusterRuntime: clusterRuntime, ClusterWorkspace: clusterWorkspace,
		Attention: attention, Logger: host.logger,
		AllowedNamespaces: preferences.clusterAllowedNamespaces, Preferences: preferences,
		ContainerLogsPolicy:   containerLogsPolicy,
		PermissionFetchPolicy: permissionFetchPolicy, Resources: resources,
		Context:          signals.CtxOrBackground,
		RuntimeAvailable: signals.runtimeAvailable, EmitEvent: signals.emitEvent,
		ResourceProjection:   resourceProjection,
		NodeMaintenanceStore: nodeMaintenanceStore,
		SettingsBridge:       policies.refresh,
	})
	workspace := newWorkspaceCoordinator(WorkspaceCoordinatorDependencies{
		ClusterRuntime: clusterRuntime, ClusterWorkspace: clusterWorkspace, Refresh: refresh,
		Preferences: preferences, Operations: operations, Logger: host.logger,
		Context: signals.CtxOrBackground, RuntimeAvailable: signals.runtimeAvailable, EmitEvent: signals.emitEvent,
		IsWorkspaceWindow: host.isWorkspace, MigrateFoundClusters: host.migrateFoundClusters,
	})
	refresh.initGovernor()
	return &engineComponents{
		ClusterRuntime: clusterRuntime, ClusterWorkspace: clusterWorkspace,
		Refresh: refresh, Workspace: workspace, Preferences: preferences,
		ContainerLogsPolicy: containerLogsPolicy, PermissionFetchPolicy: permissionFetchPolicy,
		NodeMaintenance: nodeMaintenanceStore, Attention: attention,
		Resources: resources, NodeCosts: nodeCosts, Operations: operations,
	}
}

// SelectCluster selects exactly one discovered kubeconfig context. The
// returned cluster ID scopes reads and subscriptions while it connects.
func (e *HeadlessEngine) SelectCluster(path, contextName string) (string, error) {
	discovery, err := e.GetKubeconfigs()
	if err != nil {
		return "", err
	}
	for _, config := range discovery.Kubeconfigs {
		if config.Path != path || config.Context != contextName || config.Invalid || config.ClusterID == "" {
			continue
		}
		selection := kubeconfigSelection{Path: path, Context: contextName}
		result := e.ApplyClusterWorkspace(ClusterWorkspaceCommand{
			WindowID: "headless", VisibleClusterID: config.ClusterID,
			UpdateSelectedKubeconfigs: true, SelectedKubeconfigs: []string{selection.String()},
		})
		if result.Error != nil {
			if err := e.core.ClusterRuntime.context().Err(); err != nil {
				return "", err
			}
			return "", errors.New(result.Error.Message)
		}
		return config.ClusterID, nil
	}
	return "", errors.New("no usable context matches the requested kubeconfig path and name")
}
