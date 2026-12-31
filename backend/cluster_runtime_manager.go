package backend

import (
	"context"
	"fmt"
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

	sessions *clusterSessions
	// kubeconfigReadMu keeps an earlier read of a kubeconfig from replacing a later one.
	// It is taken before a session transition.
	kubeconfigReadMu sync.Mutex
	clusterOps       *clusterOperationCoordinator
	clusterLifecycle *clusterLifecycle
	execDiagnostics  *execDiagnosticStore
	rateLimitMu      sync.RWMutex
	kubernetesQPS    int
	kubernetesBurst  int

	intents          *clusterRuntimeIntentQueue
	intentGeneration atomic.Uint64
}

type clusterWorkspaceProjectionSink interface {
	markClusterWorkspaceChanged()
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
	sessions            *clusterSessions
	execDiagnostics     *execDiagnosticStore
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
	sessions := dependencies.sessions
	if sessions == nil {
		panic("newClusterRuntimeManager: session directory is required")
	}
	projection := dependencies.Projection
	if projection == nil {
		projection = newClusterWorkspaceProjection(sessions)
	}
	contextProvider := dependencies.Context
	if contextProvider == nil {
		contextProvider = context.Background
	}
	manager := &ClusterRuntimeManager{
		sessions:            sessions,
		execDiagnostics:     dependencies.execDiagnostics,
		discoveryRepository: repository,
		logger:              logger,
		containerLogsPolicy: containerLogsPolicy,
		projection:          projection,
		emitEvent:           dependencies.EmitEvent,
		context:             contextProvider,
		clusterOps:          &clusterOperationCoordinator{sessions: sessions},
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
// session lock before reading auth state, stopping recovery, or doing I/O.
func (m *ClusterRuntimeManager) snapshotClusterClients() map[string]*clusterClients {
	if m == nil {
		return nil
	}
	return m.sessions.clients()
}

func (m *ClusterRuntimeManager) releaseSessions() {
	m.sessions.close()
}
