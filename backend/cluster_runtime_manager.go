package backend

import (
	"context"
	"fmt"
	"maps"
	"sync"
	"sync/atomic"

	"github.com/luxury-yacht/app/backend/internal/preferenceschema"
)

// ClusterRuntimeManager is the sole state owner for Kubernetes cluster
// discovery, clients, authentication, lifecycle, transport health, and API
// metrics. Cross-owner work is published as typed intents rather than through
// an application back-pointer.
type ClusterRuntimeManager struct {
	discoveryMu              sync.RWMutex
	availableKubeconfigs     []KubeconfigInfo
	kubeconfigDiscoveryState KubeconfigDiscoveryState
	kubeconfigWatcherMu      sync.Mutex
	kubeconfigWatcher        *kubeconfigWatcher
	discoveryRepository      kubeconfigDiscoveryRepository
	logger                   *Logger
	containerLogsPolicy      *ContainerLogsSelectionPolicy
	projection               clusterWorkspaceProjectionSink
	emitEvent                func(string, ...interface{})
	context                  func() context.Context

	clusterClientsMu sync.Mutex
	clusterClients   map[string]*clusterClients
	// kubeconfigEntries holds what the latest clients of each cluster read.
	kubeconfigEntries map[string]kubeconfigEntries
	// actionEntries holds what the clients of each cluster must have read before an
	// action may use them: what the user has made of the kubeconfig since.
	actionEntries map[string]kubeconfigEntries
	// kubeconfigReadMu keeps an earlier read of a kubeconfig from replacing a later one.
	// It is taken before clusterClientsMu.
	kubeconfigReadMu sync.Mutex
	clusterOps       *clusterOperationCoordinator
	clusterLifecycle *clusterLifecycle
	kubeAPIMetrics   *kubernetesAPIMetricsRegistry
	execDiagnostics  execDiagnosticStore
	rateLimitMu      sync.RWMutex
	kubernetesQPS    int
	kubernetesBurst  int

	transportStatesMu sync.RWMutex
	transportStates   map[string]*transportFailureState

	intents          *clusterRuntimeIntentQueue
	intentGeneration atomic.Uint64
}

type clusterWorkspaceProjectionSink interface {
	markClusterWorkspaceChanged()
	setClusterHealth(string, ClusterHealthState)
}

type kubeconfigDiscoveryRepository interface {
	KubeconfigSearchPaths() ([]string, error)
	SetDiscoveredKubeconfigSearchPaths([]string)
	DiscoveredKubeconfigSearchPaths() []string
}

type unavailableKubeconfigDiscoveryRepository struct {
	discovered []string
}

func (r *unavailableKubeconfigDiscoveryRepository) KubeconfigSearchPaths() ([]string, error) {
	return nil, fmt.Errorf("kubeconfig discovery repository is not configured")
}

func (r *unavailableKubeconfigDiscoveryRepository) SetDiscoveredKubeconfigSearchPaths(paths []string) {
	r.discovered = append([]string(nil), paths...)
}

func (r *unavailableKubeconfigDiscoveryRepository) DiscoveredKubeconfigSearchPaths() []string {
	return append([]string(nil), r.discovered...)
}

type ClusterRuntimeManagerDependencies struct {
	DiscoveryRepository kubeconfigDiscoveryRepository
	Logger              *Logger
	ContainerLogsPolicy *ContainerLogsSelectionPolicy
	Projection          clusterWorkspaceProjectionSink
	EmitEvent           func(string, ...interface{})
	Context             func() context.Context
	RateLimitsBridge    *clusterRateLimitBridge
}

func newClusterRuntimeManager(dependencies ClusterRuntimeManagerDependencies) *ClusterRuntimeManager {
	repository := dependencies.DiscoveryRepository
	if repository == nil {
		repository = &unavailableKubeconfigDiscoveryRepository{}
	}
	logger := dependencies.Logger
	if logger == nil {
		logger = NewLogger(1000)
	}
	containerLogsPolicy := dependencies.ContainerLogsPolicy
	if containerLogsPolicy == nil {
		containerLogsPolicy = NewContainerLogsSelectionPolicy(preferenceschema.DefaultObjPanelLogsTargetPerScopeLimit)
	}
	projection := dependencies.Projection
	if projection == nil {
		projection = newClusterWorkspaceProjection()
	}
	contextProvider := dependencies.Context
	if contextProvider == nil {
		contextProvider = context.Background
	}
	manager := &ClusterRuntimeManager{
		discoveryRepository: repository,
		logger:              logger,
		containerLogsPolicy: containerLogsPolicy,
		projection:          projection,
		emitEvent:           dependencies.EmitEvent,
		context:             contextProvider,
		clusterClients:      make(map[string]*clusterClients),
		clusterOps:          newClusterOperationCoordinator(),
		kubeAPIMetrics:      newKubernetesAPIMetricsRegistry(),
		kubernetesQPS:       preferenceschema.DefaultKubernetesClientQPS,
		kubernetesBurst:     preferenceschema.DefaultKubernetesClientBurst,
		intents:             newClusterRuntimeIntentQueue(),
	}
	if dependencies.RateLimitsBridge != nil {
		dependencies.RateLimitsBridge.bind(manager)
	}
	return manager
}

func (m *ClusterRuntimeManager) stopIntentConsumption() {
	if m != nil && m.intents != nil {
		m.intents.Stop()
	}
}

func (m *ClusterRuntimeManager) consumeIntents(ctx context.Context, handler func(ClusterRuntimeIntent)) {
	if m != nil && m.intents != nil {
		m.intents.Consume(ctx, handler)
	}
}

func (m *ClusterRuntimeManager) stopAuthRecovery() {
	if m == nil {
		return
	}
	for _, item := range m.snapshotClusterClients() {
		if item != nil && item.authManager != nil {
			item.authManager.Shutdown()
		}
	}
	m.execDiagnostics.close()
}

// Snapshot membership before calling client services. Auth callbacks hold the
// auth-manager lock while looking up clients, so callers must release the
// client-map lock before reading auth state, stopping recovery, or doing I/O.
func (m *ClusterRuntimeManager) snapshotClusterClients() map[string]*clusterClients {
	if m == nil {
		return nil
	}
	m.clusterClientsMu.Lock()
	defer m.clusterClientsMu.Unlock()
	return maps.Clone(m.clusterClients)
}
