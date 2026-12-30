package backend

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/luxury-yacht/app/backend/internal/authstate"
	"github.com/luxury-yacht/app/backend/internal/logsources"
	"github.com/luxury-yacht/app/backend/internal/preferenceschema"
	"github.com/luxury-yacht/app/backend/nodemaintenance"
	"github.com/luxury-yacht/app/backend/refresh/containerlogsstream"
	"github.com/luxury-yacht/app/backend/refresh/snapshot"
	"github.com/luxury-yacht/app/backend/refresh/system"
	"github.com/luxury-yacht/app/backend/refresh/telemetry"
	"github.com/luxury-yacht/app/backend/resourcemodel"
	"github.com/luxury-yacht/app/backend/resources/common"
)

type refreshClusterRuntime interface {
	buildClusterClientsWithManager(context.Context, kubeconfigReading, ClusterMeta, *authstate.Manager) (*clusterClients, error)
	buildNamespacesReadiness(*aggregateSnapshotService, string)
	clientsAreOutdated(string, *clusterClients) bool
	clusterClientsForID(string) *clusterClients
	clusterLifecycleState(string) ClusterLifecycleState
	clusterNameForID(string) string
	clusterLabelForID(string) string
	readKubeconfigForClients(kubeconfigSelection) kubeconfigReading
	forgetKubeconfigEntries(string)
	replaceClusterClient(clusterID string, previous, clients *clusterClients) bool
	replayClusterLifecycle(string)
	resourceDependenciesForSelection(kubeconfigSelection, *clusterClients, string) common.Dependencies
	runBackgroundClusterOperation(context.Context, string, func(context.Context) error) error
	runWaitingClusterOperation(context.Context, string, func(context.Context) error) error
	setClusterLifecycleState(string, ClusterLifecycleState)
	snapshotClusterIDs() []string
	startHeartbeatLoop(context.Context)
}

type refreshClusterWorkspace interface {
	markClusterWorkspaceChanged()
	setClusterHealth(string, ClusterHealthState)
	setClusterPausedAt(string, int64) bool
}

type refreshAttention interface {
	RegisterTarget(string, attentionIgnoreRulesSetter)
	UnregisterTarget(string, attentionIgnoreRulesSetter)
	attentionIgnoreRulesForCluster(string) snapshot.AttentionIgnoreRules
	pruneClusterAttentionIgnoredObject(string, resourcemodel.ResourceRef) error
}

type cacheDirPathProvider interface {
	cacheDirPath() (string, error)
}

// RefreshCoordinator is the sole state owner for refresh publication,
// per-cluster subsystems, streams, governor state, spill state, catalog
// runtimes, telemetry, and the process-wide container-log target limiter.
type RefreshCoordinator struct {
	clusterRuntime        refreshClusterRuntime
	clusterWorkspace      refreshClusterWorkspace
	attention             refreshAttention
	logger                *Logger
	allowedNamespaces     func(string) ([]string, error)
	preferences           cacheDirPathProvider
	containerLogsPolicy   *ContainerLogsSelectionPolicy
	permissionFetchPolicy *PermissionFetchPolicy
	resources             refreshResourceGateway
	context               func() context.Context
	runtimeAvailableFn    func() bool
	emitEventFn           func(string, ...interface{})
	refreshService        atomic.Pointer[refreshServiceHandler]

	refreshRuntimeMu      sync.Mutex
	refreshDone           <-chan struct{}
	refreshCancel         context.CancelFunc
	refreshRuntimeStopped bool
	telemetryMu           sync.RWMutex
	telemetryRecorder     *telemetry.Recorder
	resourceProjection    *refreshResourceProjection
	nodeMaintenanceStore  *nodemaintenance.Store
	metricsIntervalMu     sync.RWMutex
	metricsInterval       time.Duration

	containerLogsTargetLimiterMu sync.Mutex
	containerLogsTargetLimiter   *containerlogsstream.GlobalTargetLimiter

	// refreshTopologyMu makes each change of the served clusters one step: the
	// subsystem map, the routes built from it, and the clients that belong to it.
	// Clusters connect, reconnect and close side by side, and a route update from
	// an older map would drop a cluster that was added meanwhile. Nothing may wait
	// for a cluster, or for its services to stop, while it holds this lock.
	refreshTopologyMu   sync.Mutex
	refreshSubsystemsMu sync.RWMutex
	refreshSubsystems   map[string]*system.Subsystem
	refreshAggregates   atomic.Pointer[refreshAggregateHandlers]

	refreshGenerationMu       sync.Mutex
	refreshGenerationRuntimes map[*system.Subsystem]refreshGenerationRuntime

	// reconnectNow wakes the reconnect loop before its next turn.
	reconnectNow chan struct{}

	governorReconcileMu sync.Mutex
	governorMu          sync.Mutex
	governorPolicy      system.GovernorPolicy
	governorMRU         []string
	governorVisible     string
	governorWindows     map[string]string
	governorCompared    map[string][]string
	governorPlanned     map[string]system.ResourceTier
	governorApplied     map[string]system.ResourceTier
	governorPressure    bool
	governorHeapInuse   uint64
	governorBudget      uint64
	// governorPausedForMemory holds the clusters paused to free memory
	// (releasePausedForMemoryLocked).
	governorPausedForMemory map[string]bool
	// governorRecheck makes the memory loop assign the tiers again, so that saving a
	// setting or closing a tab does not wait for clusters to pause.
	governorRecheck chan struct{}
	governorNow     func() time.Time
	spillRoot       string
	// spillMu keeps a factory reset apart from the saving of table data, and
	// spillEpoch counts the resets.
	spillMu     sync.RWMutex
	spillEpoch  atomic.Uint64
	spillFormat string

	cooledMu          sync.Mutex
	cooledMmapClosers map[*system.Subsystem][]func() error

	objectCatalogMu      sync.Mutex
	objectCatalogEntries map[string]*objectCatalogEntry
}

type refreshResourceGateway interface {
	responseCacheInvalidator
	clearCaches()
	forgetClusterResponses(clusterID string)
	objectDetailProvider() snapshot.ObjectDetailProvider
}

type RefreshCoordinatorDependencies struct {
	ClusterRuntime        refreshClusterRuntime
	ClusterWorkspace      refreshClusterWorkspace
	Attention             refreshAttention
	Logger                *Logger
	AllowedNamespaces     func(string) ([]string, error)
	Preferences           cacheDirPathProvider
	ContainerLogsPolicy   *ContainerLogsSelectionPolicy
	PermissionFetchPolicy *PermissionFetchPolicy
	Resources             refreshResourceGateway
	Context               func() context.Context
	RuntimeAvailable      func() bool
	EmitEvent             func(string, ...interface{})
	ResourceProjection    *refreshResourceProjection
	NodeMaintenanceStore  *nodemaintenance.Store
	SettingsBridge        *refreshSettingBridge
}

func newRefreshCoordinator(dependencies RefreshCoordinatorDependencies) *RefreshCoordinator {
	requireRefreshCoordinatorDependencies(dependencies)
	coordinator := &RefreshCoordinator{
		reconnectNow:              make(chan struct{}, 1),
		governorRecheck:           make(chan struct{}, 1),
		clusterRuntime:            dependencies.ClusterRuntime,
		clusterWorkspace:          dependencies.ClusterWorkspace,
		attention:                 dependencies.Attention,
		logger:                    dependencies.Logger,
		allowedNamespaces:         dependencies.AllowedNamespaces,
		preferences:               dependencies.Preferences,
		containerLogsPolicy:       dependencies.ContainerLogsPolicy,
		permissionFetchPolicy:     dependencies.PermissionFetchPolicy,
		resources:                 dependencies.Resources,
		context:                   dependencies.Context,
		runtimeAvailableFn:        dependencies.RuntimeAvailable,
		emitEventFn:               dependencies.EmitEvent,
		refreshSubsystems:         make(map[string]*system.Subsystem),
		refreshGenerationRuntimes: make(map[*system.Subsystem]refreshGenerationRuntime),
		objectCatalogEntries:      make(map[string]*objectCatalogEntry),
		resourceProjection:        dependencies.ResourceProjection,
		nodeMaintenanceStore:      dependencies.NodeMaintenanceStore,
		metricsInterval:           time.Duration(preferenceschema.DefaultMetricsRefreshIntervalMs) * time.Millisecond,
	}
	dependencies.SettingsBridge.bind(coordinator)
	return coordinator
}

func requireRefreshCoordinatorDependencies(dependencies RefreshCoordinatorDependencies) {
	switch {
	case dependencies.ClusterRuntime == nil:
		panic("newRefreshCoordinator: ClusterRuntime is required")
	case dependencies.ClusterWorkspace == nil:
		panic("newRefreshCoordinator: ClusterWorkspace is required")
	case dependencies.Attention == nil:
		panic("newRefreshCoordinator: Attention is required")
	case dependencies.Logger == nil:
		panic("newRefreshCoordinator: Logger is required")
	case dependencies.AllowedNamespaces == nil:
		panic("newRefreshCoordinator: AllowedNamespaces is required")
	case dependencies.Preferences == nil:
		panic("newRefreshCoordinator: Preferences is required")
	case dependencies.ContainerLogsPolicy == nil:
		panic("newRefreshCoordinator: ContainerLogsPolicy is required")
	case dependencies.PermissionFetchPolicy == nil:
		panic("newRefreshCoordinator: PermissionFetchPolicy is required")
	case dependencies.Resources == nil:
		panic("newRefreshCoordinator: Resources is required")
	case dependencies.Context == nil:
		panic("newRefreshCoordinator: Context is required")
	case dependencies.RuntimeAvailable == nil:
		panic("newRefreshCoordinator: RuntimeAvailable is required")
	case dependencies.EmitEvent == nil:
		panic("newRefreshCoordinator: EmitEvent is required")
	case dependencies.ResourceProjection == nil:
		panic("newRefreshCoordinator: ResourceProjection is required")
	case dependencies.NodeMaintenanceStore == nil:
		panic("newRefreshCoordinator: NodeMaintenanceStore is required")
	case dependencies.SettingsBridge == nil:
		panic("newRefreshCoordinator: SettingsBridge is required")
	}
}

func (r *RefreshCoordinator) currentTelemetryRecorder() *telemetry.Recorder {
	if r == nil {
		return nil
	}
	r.telemetryMu.RLock()
	defer r.telemetryMu.RUnlock()
	return r.telemetryRecorder
}

func (r *RefreshCoordinator) setTelemetryRecorder(recorder *telemetry.Recorder) {
	if r == nil {
		return
	}
	r.telemetryMu.Lock()
	r.telemetryRecorder = recorder
	r.telemetryMu.Unlock()
	r.resourceProjection.publishTelemetry(recorder)
}

func (r *RefreshCoordinator) CtxOrBackground() context.Context {
	if r == nil || r.context == nil {
		return context.Background()
	}
	if ctx := r.context(); ctx != nil {
		return ctx
	}
	return context.Background()
}

func (r *RefreshCoordinator) runtimeAvailable() bool {
	return r != nil && r.runtimeAvailableFn != nil && r.runtimeAvailableFn()
}

// refreshAllowedNamespaces is the subsystem-construction read of the persisted
// namespace scope. A settings read failure degrades to cluster-wide (empty)
// with a warning — the same degradation every settings consumer applies when
// settings.json is unreadable — rather than failing the whole cluster build.
func (r *RefreshCoordinator) refreshAllowedNamespaces(clusterID string) []string {
	if r == nil || r.allowedNamespaces == nil {
		return nil
	}
	namespaces, err := r.allowedNamespaces(clusterID)
	if err != nil {
		r.logger.Warn(
			fmt.Sprintf("Could not read allowed namespaces for cluster %s (running cluster-wide): %v", r.clusterRuntime.clusterLabelForID(clusterID), err),
			logsources.Settings, clusterID, r.clusterRuntime.clusterNameForID(clusterID),
		)
		return nil
	}
	return namespaces
}
