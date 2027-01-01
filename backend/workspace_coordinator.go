package backend

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/luxury-yacht/app/backend/internal/authstate"
	"github.com/luxury-yacht/app/backend/refresh/telemetry"
	"github.com/luxury-yacht/app/backend/resources/common"
	"github.com/luxury-yacht/app/internal/panelwindow"
)

type workspaceClusterRuntime interface {
	availableKubeconfigCount() int
	buildClusterClientsWithContext(context.Context, kubeconfigReading, ClusterMeta) (*clusterClients, error)
	buildClusterClientsWithManager(context.Context, kubeconfigReading, ClusterMeta, *authstate.Manager) (*clusterClients, error)
	buildNamespacesReadiness(*aggregateSnapshotService, string)
	clearClusterClientPool() []removedClusterClient
	clusterAuthDisplayName(string) string
	clusterClientsForID(string) *clusterClients
	clusterLifecycleState(string) ClusterLifecycleState
	clusterLifecycleStates() map[string]ClusterLifecycleState
	clusterNameForID(string) string
	clusterLabelForID(string) string
	clusterSelectionForID(string) (kubeconfigSelection, bool)
	clusterWorkspaceAuthStates() map[string]ClusterWorkspaceClusterState
	createClusterClient(context.Context, clusterClientCreateTask, clusterClientBuilder) error
	desiredClusterClientSelections([]kubeconfigSelection) map[string]kubeconfigSelection
	discoverableKubeconfigSelections() map[kubeconfigSelectionKey]struct{}
	endClusterOperations(string)
	holdActions(kubeconfigSelection)
	compareKubeconfig(kubeconfigSelection) kubeconfigChange
	ownsTransportRebuild(ClusterRuntimeIntent) bool
	startTransportRebuild(ClusterRuntimeIntent) bool
	finishTransportRebuild(ClusterRuntimeIntent, bool)
	resolveKubeconfigSelection(string) (kubeconfigSelection, error)
	refreshKubeconfigDiscoveryAndWatch() error
	retireClusterSession(string)
	removeUndesiredClusterClients(map[string]kubeconfigSelection) []removedClusterClient
	replaceClusterClient(clusterID string, previous, clients *clusterClients) bool
	replayClusterLifecycle(string)
	resourceDependenciesForSelection(kubeconfigSelection, *clusterClients, string) common.Dependencies
	runBackgroundClusterOperation(context.Context, string, func(context.Context) error) error
	runClusterOperation(context.Context, string, func(context.Context) error) error
	runQueuedClusterOperation(context.Context, string, func(context.Context) error) error
	setClusterLifecycleState(string, ClusterLifecycleState)
	snapshotClusterIDs() []string
	startHeartbeatLoop(context.Context)
}

type workspaceClusterProjection interface {
	clusterWorkspaceRuntimeState() (map[string]ClusterHealthState, map[string]uint64, map[string]int64)
	incrementClusterScopeRevision(string)
	markClusterWorkspaceChanged()
	revision() uint64
}

type workspaceRefresh interface {
	askPermissionsAgain(string)
	recordClusterVisibility(windowID, clusterID string, compared []string)
	reconcileClusterVisibility(clusterID string)
	currentTelemetryRecorder() *telemetry.Recorder
	ensureObjectCatalogForCluster(string) error
	rebuildClusterSubsystem(context.Context, string) (rebuilt bool)
	releaseWorkspaceWindowForeground(string)
	retainWindowDemand(string, []string)
	retireClusterDemand(string)
	retireClustersExcept(map[string]struct{}) (stop func())
	stopWithoutClusters() (stopped bool)
	startClusterSubsystem(context.Context, kubeconfigSelection) error
	teardownClusterSubsystem(string)
	teardownRefreshSubsystem()
	visibleClusterForWindow(string) string
}

type workspacePreferences interface {
	EnsureLoadedForStartup() (PreferencesSnapshot, error)
	KubeconfigSearchPaths() ([]string, error)
	SaveKubeconfigSearchPaths([]string) error
	SaveSelectedKubeconfigs([]string) error
	SelectedKubeconfigs() []string
	SetSelectedKubeconfigsSnapshot([]string)
	cacheDirPath() (string, error)
	clusterAllowedNamespaces(string) ([]string, error)
	saveClusterAllowedNamespaces(string, []string) ([]string, error)
}

type clusterStopper interface {
	StopCluster(string)
}

// WorkspaceCoordinator is the sole state owner for peer-window selections,
// serialized selection mutations, supersession generations, selection
// diagnostics, and namespace-scope rebuild coalescing.
type WorkspaceCoordinator struct {
	clusterRuntime   workspaceClusterRuntime
	clusterWorkspace workspaceClusterProjection
	refresh          workspaceRefresh

	preferences           workspacePreferences
	operations            clusterStopper
	logger                *Logger
	context               func() context.Context
	runtimeAvailableFn    func() bool
	isWorkspaceWindowFn   func(string) bool
	migrateFoundClusters  func() // MIGRATION: delete with saved_data_migration.go.
	emitEventFn           func(string, ...interface{})
	kubeClientInitializer func(context.Context) error

	selectedKubeconfigs []string
	// closedClusters lost their tab and may have state left. Their connection does
	// not tell: a tab can close before it has begun.
	closedClusters map[string]struct{}
	kubeconfigsMu  sync.RWMutex

	selectionMutationMu   sync.Mutex
	workspaceSelectionsMu sync.RWMutex
	// restartSelectionHeld is set while a workspace switch replaces the
	// windows: selection changes are then not written as the next launch's.
	restartSelectionHeld atomic.Bool
	// Nil until the first peer inherits the startup selection. Once a window
	// has registered, only current owners can pass a tab to a new peer.
	workspaceSelections map[string][]string
	panelSelections     map[string]string
	panelWorkspaceOnce  sync.Once
	panelWorkspace      *panelwindow.WorkspaceDirectory

	selectionMutationDrainMu   sync.Mutex
	selectionMutationDrainCond *sync.Cond
	selectionMutationPending   int

	kubeconfigChangeMu  sync.Mutex
	selectionGeneration atomic.Uint64
	// selectionWaiting counts the mutations waiting for selectionMutationMu.
	selectionWaiting atomic.Int32
	// connectionDue is set while open clusters may lack a connection that
	// nothing else is about to make; see queueOpenClusterConnections.
	connectionDue    atomic.Bool
	connectionQueued atomic.Bool
	// connectionWork counts the connection work that ran in the queue. The latest
	// one connects every open cluster.
	connectionWork atomic.Uint64
	// kubeconfigChanges holds when a change of each path may be applied again.
	kubeconfigChangesMu sync.Mutex
	kubeconfigChanges   map[kubeconfigChangeKey]kubeconfigChangeLimit
	// kubeconfigRechecks holds when to look again at each file that cannot be read.
	kubeconfigRechecks map[string]*time.Timer
	// selectionReplacements counts tab-set replacement requests, so a queued one
	// can tell that a newer one makes it obsolete.
	selectionReplacements atomic.Uint64
	selectionGenCtxMu     sync.Mutex
	selectionGenDone      <-chan struct{}
	selectionGenCancel    context.CancelFunc
	// selectionLeaveQueue makes the connection in the queue go on outside it.
	selectionLeaveQueue context.CancelFunc
	selectionDiag       selectionDiagnosticsState
	clusterIntentMu     sync.Mutex
	clusterIntentLatest map[clusterRuntimeIntentKey]uint64

	requestClusterScopeRebuildFn func(clusterID string)
	scopeRebuildQueued           sync.Map
}

// kubeconfigChangeKey keeps the credentials that a login helper renews from holding up
// a user who names another server or account in the same file.
type kubeconfigChangeKey struct {
	path     string
	replaced bool
}

type kubeconfigChangeLimit struct {
	next      time.Time
	interval  time.Duration
	scheduled bool // a change is waiting for next
}

type WorkspaceCoordinatorDependencies struct {
	ClusterRuntime    workspaceClusterRuntime
	ClusterWorkspace  workspaceClusterProjection
	Refresh           workspaceRefresh
	Preferences       workspacePreferences
	Operations        clusterStopper
	Logger            *Logger
	Context           func() context.Context
	RuntimeAvailable  func() bool
	IsWorkspaceWindow func(string) bool
	EmitEvent         func(string, ...interface{})
	// MIGRATION: delete with saved_data_migration.go. Nil has nothing to convert.
	MigrateFoundClusters func()
}

func newWorkspaceCoordinator(dependencies WorkspaceCoordinatorDependencies) *WorkspaceCoordinator {
	requireWorkspaceCoordinatorDependencies(dependencies)
	workspace := &WorkspaceCoordinator{
		clusterRuntime:      dependencies.ClusterRuntime,
		clusterWorkspace:    dependencies.ClusterWorkspace,
		refresh:             dependencies.Refresh,
		preferences:         dependencies.Preferences,
		operations:          dependencies.Operations,
		logger:              dependencies.Logger,
		context:             dependencies.Context,
		runtimeAvailableFn:  dependencies.RuntimeAvailable,
		isWorkspaceWindowFn: dependencies.IsWorkspaceWindow,
		emitEventFn:         dependencies.EmitEvent,
		clusterIntentLatest: make(map[clusterRuntimeIntentKey]uint64),
		// MIGRATION: delete with saved_data_migration.go.
		migrateFoundClusters: dependencies.MigrateFoundClusters,
	}
	// MIGRATION: delete with saved_data_migration.go.
	if workspace.migrateFoundClusters == nil {
		workspace.migrateFoundClusters = func() {
			// Nothing to convert without saved data.
		}
	}
	return workspace
}

func requireWorkspaceCoordinatorDependencies(dependencies WorkspaceCoordinatorDependencies) {
	switch {
	case dependencies.ClusterRuntime == nil:
		panic("newWorkspaceCoordinator: ClusterRuntime is required")
	case dependencies.ClusterWorkspace == nil:
		panic("newWorkspaceCoordinator: ClusterWorkspace is required")
	case dependencies.Refresh == nil:
		panic("newWorkspaceCoordinator: Refresh is required")
	case dependencies.Preferences == nil:
		panic("newWorkspaceCoordinator: Preferences is required")
	case dependencies.Operations == nil:
		panic("newWorkspaceCoordinator: Operations is required")
	case dependencies.Logger == nil:
		panic("newWorkspaceCoordinator: Logger is required")
	case dependencies.Context == nil:
		panic("newWorkspaceCoordinator: Context is required")
	case dependencies.RuntimeAvailable == nil:
		panic("newWorkspaceCoordinator: RuntimeAvailable is required")
	case dependencies.IsWorkspaceWindow == nil:
		panic("newWorkspaceCoordinator: IsWorkspaceWindow is required")
	case dependencies.EmitEvent == nil:
		panic("newWorkspaceCoordinator: EmitEvent is required")
	}
}

func (w *WorkspaceCoordinator) CtxOrBackground() context.Context {
	if w == nil || w.context == nil {
		return context.Background()
	}
	if ctx := w.context(); ctx != nil {
		return ctx
	}
	return context.Background()
}

func (w *WorkspaceCoordinator) runtimeAvailable() bool {
	return w != nil && w.runtimeAvailableFn != nil && w.runtimeAvailableFn()
}

func (w *WorkspaceCoordinator) emitEvent(name string, args ...interface{}) {
	if w != nil && w.emitEventFn != nil {
		w.emitEventFn(name, args...)
	}
}
