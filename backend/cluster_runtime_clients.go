package backend

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/luxury-yacht/app/backend/internal/authstate"
	appconfig "github.com/luxury-yacht/app/backend/internal/config"
	"github.com/luxury-yacht/app/backend/internal/logsources"
	"github.com/luxury-yacht/app/backend/internal/preferenceschema"
	"github.com/luxury-yacht/app/backend/resources/gatewayapi"
	apiextensionsclientset "k8s.io/apiextensions-apiserver/pkg/client/clientset/clientset"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/transport"
	metricsclient "k8s.io/metrics/pkg/client/clientset/versioned"
	gatewayversioned "sigs.k8s.io/gateway-api/pkg/client/clientset/versioned"
)

// setClusterClientLocked commits one client-map entry and its workspace
// revision together. The caller must hold clusterClientsMu.
func (a *ClusterRuntimeManager) setClusterClientLocked(clusterID string, clients *clusterClients) {
	if a.clusterClients == nil {
		a.clusterClients = make(map[string]*clusterClients)
	}
	a.clusterClients[clusterID] = clients
	a.projection.markClusterWorkspaceChanged()
}

// removeClusterClientLocked removes one client-map entry. The caller must hold
// clusterClientsMu.
func (a *ClusterRuntimeManager) removeClusterClientLocked(clusterID string) (*clusterClients, bool) {
	clients, ok := a.clusterClients[clusterID]
	if !ok {
		return nil, false
	}
	delete(a.clusterClients, clusterID)
	a.projection.markClusterWorkspaceChanged()
	return clients, true
}

// clearClusterClientsLocked removes every client-map entry. The caller must
// hold clusterClientsMu.
func (a *ClusterRuntimeManager) clearClusterClientsLocked() {
	if len(a.clusterClients) == 0 {
		return
	}
	a.clusterClients = make(map[string]*clusterClients)
	a.projection.markClusterWorkspaceChanged()
}

func (m *ClusterRuntimeManager) clusterClientsForID(clusterID string) *clusterClients {
	if m == nil || clusterID == "" {
		return nil
	}
	m.clusterClientsMu.Lock()
	defer m.clusterClientsMu.Unlock()
	return m.clusterClients[clusterID]
}

// belongToOpenTab reports whether the clients that some work started from still
// belong to the open tab, whose clients are current. Rebuilt clients keep the
// auth manager; a tab that was closed and opened again has another one.
func (c *clusterClients) belongToOpenTab(current *clusterClients) bool {
	return c != nil && current != nil && c.authManager == current.authManager
}

// replaceClusterClient installs the clients that work built from previous. It
// reports false when the tab of previous has closed meanwhile.
func (m *ClusterRuntimeManager) replaceClusterClient(clusterID string, previous, clients *clusterClients) bool {
	if m == nil || clients == nil {
		return false
	}
	m.clusterClientsMu.Lock()
	defer m.clusterClientsMu.Unlock()
	if !previous.belongToOpenTab(m.clusterClients[clusterID]) {
		return false
	}
	m.setClusterClientLocked(clusterID, clients)
	return true
}

func (m *ClusterRuntimeManager) snapshotClusterIDs() []string {
	if m == nil {
		return nil
	}
	m.clusterClientsMu.Lock()
	defer m.clusterClientsMu.Unlock()
	ids := make([]string, 0, len(m.clusterClients))
	for clusterID := range m.clusterClients {
		ids = append(ids, clusterID)
	}
	return ids
}

func (m *ClusterRuntimeManager) removeClusterLifecycleState(clusterID string) {
	if m == nil {
		return
	}
	m.forgetKubeconfigEntries(clusterID)
	m.clusterClientsMu.Lock()
	delete(m.actionEntries, clusterID)
	m.clusterClientsMu.Unlock()
	if m.clusterLifecycle != nil {
		m.clusterLifecycle.Remove(clusterID)
	}
}

func (m *ClusterRuntimeManager) clusterLifecycleStates() map[string]ClusterLifecycleState {
	if m == nil || m.clusterLifecycle == nil {
		return nil
	}
	return m.clusterLifecycle.GetAllStates()
}

func (m *ClusterRuntimeManager) replayClusterLifecycle(clusterID string) {
	if m != nil && m.clusterLifecycle != nil {
		m.clusterLifecycle.Replay(clusterID)
	}
}

func (m *ClusterRuntimeManager) clusterLifecycleState(clusterID string) ClusterLifecycleState {
	if m == nil || m.clusterLifecycle == nil {
		return ""
	}
	return m.clusterLifecycle.GetState(clusterID)
}

func (m *ClusterRuntimeManager) setClusterLifecycleState(clusterID string, state ClusterLifecycleState) {
	if m != nil && m.clusterLifecycle != nil {
		m.clusterLifecycle.SetState(clusterID, state)
	}
}

func (m *ClusterRuntimeManager) buildNamespacesReadiness(service *aggregateSnapshotService, clusterID string) {
	if m == nil {
		return
	}
	runNamespacesReadinessSelfBuild(m.clusterLifecycle, service, clusterID)
}

func (a *ClusterRuntimeManager) desiredClusterClientSelections(selections []kubeconfigSelection) map[string]kubeconfigSelection {
	desired := make(map[string]kubeconfigSelection, len(selections))
	for _, selection := range selections {
		meta := clusterMetaForSelection(selection)
		if meta.ID != "" {
			desired[meta.ID] = selection
		}
	}
	return desired
}

// createClusterClient builds and installs the clients of one cluster. A failure
// that is not a cancellation leaves its tab disconnected.
func (a *ClusterRuntimeManager) createClusterClient(ctx context.Context, task clusterClientCreateTask, build clusterClientBuilder) error {
	if ctx.Err() == nil {
		a.setClusterLifecycleState(task.meta.ID, ClusterStateConnecting)
	}
	err := a.runClusterOperation(ctx, task.meta.ID, func(opCtx context.Context) error {
		buildErr := a.buildAndInstallClusterClient(opCtx, task, build)
		if buildErr != nil && !clusterOperationCancelled(opCtx) {
			a.forgetKubeconfigEntries(task.meta.ID)
			a.setClusterLifecycleState(task.meta.ID, ClusterStateDisconnected)
		}
		return buildErr
	})
	if err != nil {
		return fmt.Errorf("cluster %s: %w", task.meta.Name, err)
	}
	return nil
}

func (a *ClusterRuntimeManager) buildAndInstallClusterClient(ctx context.Context, task clusterClientCreateTask, build clusterClientBuilder) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if a.clusterClientAlreadyInstalled(task) {
		return nil
	}
	reading := a.readKubeconfigForClients(task.selection)
	clients, err := build(ctx, reading, task.meta)
	if err != nil {
		return err
	}
	if clients == nil {
		return fmt.Errorf("cluster client builder returned nil clients for %s", task.meta.Name)
	}
	clients.kubeconfigEntries = reading.entries
	clients.timedOutOnInit = errors.Is(ctx.Err(), context.DeadlineExceeded)
	if !a.installClusterClient(ctx, task, clients) {
		shutdownClusterClientAuthManager(clients)
		if clusterOperationCancelled(ctx) {
			return context.Canceled
		}
		return nil
	}
	if a.clusterLifecycle != nil {
		a.clusterLifecycle.SetState(task.meta.ID, ClusterStateConnected)
	}
	return nil
}

func (a *ClusterRuntimeManager) clusterClientAlreadyInstalled(task clusterClientCreateTask) bool {
	return a.clusterClientsForID(task.meta.ID) != nil
}

// installClusterClient installs nothing for cancelled work. It looks under the lock:
// closing a tab cancels first and then takes the lock to remove its clients.
func (a *ClusterRuntimeManager) installClusterClient(ctx context.Context, task clusterClientCreateTask, clients *clusterClients) bool {
	a.clusterClientsMu.Lock()
	defer a.clusterClientsMu.Unlock()
	if clusterOperationCancelled(ctx) || a.clusterClients[task.meta.ID] != nil {
		return false
	}
	a.setClusterClientLocked(task.meta.ID, clients)
	return true
}

func (a *ClusterRuntimeManager) removeUndesiredClusterClients(desired map[string]kubeconfigSelection) []removedClusterClient {
	a.clusterClientsMu.Lock()
	defer a.clusterClientsMu.Unlock()
	var removed []removedClusterClient
	for id, clients := range a.clusterClients {
		if _, keep := desired[id]; keep {
			continue
		}
		removed = append(removed, removedClusterClient{clusterID: id, authManager: clusterClientAuthManager(clients)})
		a.removeClusterClientLocked(id)
	}
	return removed
}

func (a *ClusterRuntimeManager) clearClusterClientPool() []removedClusterClient {
	if a == nil {
		return nil
	}
	a.clusterClientsMu.Lock()
	defer a.clusterClientsMu.Unlock()
	removed := make([]removedClusterClient, 0, len(a.clusterClients))
	for clusterID, clients := range a.clusterClients {
		removed = append(removed, removedClusterClient{
			clusterID:   clusterID,
			authManager: clusterClientAuthManager(clients),
		})
	}
	a.clearClusterClientsLocked()
	return removed
}

func (m *ClusterRuntimeManager) applyKubernetesClientRateLimits(qps, burst int) {
	if m == nil {
		return
	}
	qps = repairIntPreference(preferenceschema.KeyKubernetesClientQPS, qps)
	burst = repairIntPreference(preferenceschema.KeyKubernetesClientBurst, burst)
	m.rateLimitMu.Lock()
	m.kubernetesQPS = qps
	m.kubernetesBurst = burst
	m.rateLimitMu.Unlock()

	clients := m.snapshotClusterClients()
	registry := m.ensureKubernetesAPIMetricsRegistry()
	for _, item := range clients {
		if item == nil {
			continue
		}
		if item.rateLimiter != nil {
			item.rateLimiter.Set(qps, burst)
		}
		registry.getOrCreate(item.meta, qps, burst)
		if item.restConfig != nil {
			item.restConfig.QPS = float32(qps)
			item.restConfig.Burst = burst
		}
	}
}

func (m *ClusterRuntimeManager) kubernetesClientRateLimits() (int, int) {
	if m == nil {
		return preferenceschema.DefaultKubernetesClientQPS, preferenceschema.DefaultKubernetesClientBurst
	}
	m.rateLimitMu.RLock()
	defer m.rateLimitMu.RUnlock()
	return m.kubernetesQPS, m.kubernetesBurst
}

// buildClusterClientsWithContext initializes client-go dependencies from a reading of a kubeconfig.
// The preflight check is context-bound so superseding selection generations can preempt stale work.
func (a *ClusterRuntimeManager) buildClusterClientsWithContext(
	ctx context.Context,
	reading kubeconfigReading,
	meta ClusterMeta,
) (*clusterClients, error) {
	return a.buildClusterClientsWithManager(ctx, reading, meta, nil)
}

// buildClusterClientsWithManager initializes client-go dependencies from a reading of a
// kubeconfig. When existingMgr is non-nil (subsystem rebuilds), the new
// clients' transports are wired to it so auth failures keep reaching the manager
// the app tracks; otherwise a fresh per-cluster manager is created. A reused
// manager is never shut down here — the previous clients still reference it.
func (a *ClusterRuntimeManager) buildClusterClientsWithManager(
	ctx context.Context,
	reading kubeconfigReading,
	meta ClusterMeta,
	existingMgr *authstate.Manager,
) (*clusterClients, error) {
	// Per-cluster auth manager: auth failures in one cluster don't affect others.
	clusterAuthMgr := existingMgr
	ownsManager := clusterAuthMgr == nil
	if ownsManager {
		clusterAuthMgr = a.createClusterAuthManager(meta)
	}

	config, err := a.buildRestConfig(reading, meta, clusterAuthMgr)
	if err != nil {
		shutdownClusterAuthManagerIfOwned(clusterAuthMgr, ownsManager)
		return nil, err
	}

	// Built-in kinds negotiate Protobuf (with a JSON fallback the SERVER picks per
	// endpoint), cutting the initial-sync transfer and decode cost. The dynamic and
	// gateway clients below keep the base config: custom resources are JSON-only.
	typedConfig := protobufRestConfig(config)
	dependencies, err := a.buildClusterClientDependencies(ctx, config, typedConfig, meta)
	if err != nil {
		shutdownClusterAuthManagerIfOwned(clusterAuthMgr, ownsManager)
		return nil, err
	}

	configureClusterRecoveryTest(clusterAuthMgr, reading.kubeconfigSelection)
	authFailedOnInit := a.clusterAuthFailedOnPreflight(ctx, dependencies.client, config, clusterAuthMgr, meta)

	return &clusterClients{
		meta:                meta,
		kubeconfigPath:      reading.Path,
		kubeconfigContext:   reading.Context,
		client:              dependencies.client,
		gatewayClient:       dependencies.gatewayClient,
		gatewayAPIPresence:  dependencies.gatewayAPIPresence,
		apiextensionsClient: dependencies.apiextensionsClient,
		dynamicClient:       dependencies.dynamicClient,
		metricsClient:       dependencies.metricsClient,
		restConfig:          config,
		rateLimiter:         config.RateLimiter.(*mutableKubernetesRateLimiter),
		authManager:         clusterAuthMgr,
		authFailedOnInit:    authFailedOnInit,
	}, nil
}

func (a *ClusterRuntimeManager) buildClusterClientDependencies(
	ctx context.Context,
	config *rest.Config,
	typedConfig *rest.Config,
	meta ClusterMeta,
) (builtClusterClientDependencies, error) {
	clientset, err := kubernetes.NewForConfig(typedConfig)
	if err != nil {
		return builtClusterClientDependencies{}, fmt.Errorf("failed to create clientset: %w", err)
	}

	apiextensionsClient, err := apiextensionsclientset.NewForConfig(typedConfig)
	if err != nil {
		return builtClusterClientDependencies{}, fmt.Errorf("failed to create apiextensions clientset: %w", err)
	}

	dynamicClient, err := dynamic.NewForConfig(config)
	if err != nil {
		return builtClusterClientDependencies{}, fmt.Errorf("failed to create dynamic client: %w", err)
	}

	metrics := a.buildMetricsClient(typedConfig, meta)
	gatewayPresence, gatewayClient, err := a.buildGatewayClients(ctx, config, clientset, meta)
	if err != nil {
		return builtClusterClientDependencies{}, err
	}

	return builtClusterClientDependencies{
		client:              clientset,
		gatewayClient:       gatewayClient,
		gatewayAPIPresence:  gatewayPresence,
		apiextensionsClient: apiextensionsClient,
		dynamicClient:       dynamicClient,
		metricsClient:       metrics,
	}, nil
}

func (a *ClusterRuntimeManager) buildMetricsClient(config *rest.Config, meta ClusterMeta) *metricsclient.Clientset {
	client, err := metricsclient.NewForConfig(config)
	if err != nil {
		a.logger.Info(fmt.Sprintf("Metrics client not available for cluster %s: %v", meta.Name, err), logsources.KubernetesClient, meta.ID, meta.Name)
		return nil
	}
	return client
}

func (a *ClusterRuntimeManager) buildGatewayClients(
	ctx context.Context,
	config *rest.Config,
	clientset kubernetes.Interface,
	meta ClusterMeta,
) (*gatewayapi.Presence, gatewayversioned.Interface, error) {
	presence, discoverErr := gatewayapi.DiscoverViaDiscovery(ctx, clientset.Discovery())
	if discoverErr != nil {
		a.logger.Warn(fmt.Sprintf("Gateway API discovery failed for cluster %s: %v", meta.Name, discoverErr), logsources.KubernetesClient, meta.ID, meta.Name)
	}
	client, err := gatewayversioned.NewForConfig(config)
	if err != nil {
		return gatewayapi.EmptyPresence(), nil, fmt.Errorf("failed to create gateway api clientset: %w", err)
	}
	return presence, client, nil
}

func (a *ClusterRuntimeManager) clusterAuthFailedOnPreflight(
	ctx context.Context,
	client kubernetes.Interface,
	config *rest.Config,
	manager *authstate.Manager,
	meta ClusterMeta,
) bool {
	err := a.preflightClusterClientWithContext(ctx, client)
	if err == nil {
		a.logger.Info(fmt.Sprintf("Pre-flight check passed for cluster %s", meta.Name), logsources.Auth, meta.ID, meta.Name)
		return false
	}

	a.logger.Warn(fmt.Sprintf("Pre-flight check failed for cluster %s: %v", meta.Name, err), logsources.Auth, meta.ID, meta.Name)
	diagnostic := classifyClusterCredentialError(err, config)
	if !diagnostic.IsAuth() {
		return false
	}

	a.logger.Warn(fmt.Sprintf("Detected credential error for cluster %s, reporting auth failure", meta.Name), logsources.Auth, meta.ID, meta.Name)
	manager.ReportFailureDiagnostic(authstate.NewFailureDiagnostic(err, diagnostic))
	return true
}

func (a *ClusterRuntimeManager) preflightClusterClientWithContext(ctx context.Context, client kubernetes.Interface) error {
	if client == nil || client.Discovery() == nil {
		return fmt.Errorf("discovery client unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	preflightCtx, cancel := context.WithTimeout(ctx, appconfig.KubernetesClientPreflightTimeout)
	defer cancel()

	restClient := client.Discovery().RESTClient()
	if restClient == nil {
		// Fallback for fake/test discovery implementations.
		_, err := client.Discovery().ServerVersion()
		return err
	}

	_, err := restClient.Get().AbsPath("/version").DoRaw(preflightCtx)
	return err
}

// createClusterAuthManager creates a new auth state manager for a specific cluster.
func (m *ClusterRuntimeManager) createClusterAuthManager(meta ClusterMeta) *authstate.Manager {
	return authstate.New(authstate.Config{
		MaxAttempts:               authstate.DefaultMaxAttempts,
		BackoffSchedule:           authstate.DefaultBackoffSchedule,
		ClassifyError:             classifyRecoveryError,
		ConnectivityRetryInterval: appconfig.ClusterAuthConnectivityRetryInterval,
		SteadyRetryInterval:       appconfig.ClusterAuthSteadyRetryInterval,
		OnStateChange: func(state authstate.State, diag authstate.FailureDiagnostic) {
			m.handleClusterAuthStateChange(meta.ID, state, diag)
		},
		OnRecoveryProgress: func(progress authstate.RecoveryProgress) {
			m.handleClusterAuthRecoveryProgress(meta.ID, progress)
		},
		OnSnapshotChange: m.projection.markClusterWorkspaceChanged,
		// RecoveryTest is set later once we have the clientset
	})
}

// buildRestConfig attaches the cluster's rate limiter, diagnostics, and auth-aware
// transport to the connection settings of its kubeconfig.
func (a *ClusterRuntimeManager) buildRestConfig(reading kubeconfigReading, meta ClusterMeta, clusterAuthMgr *authstate.Manager) (*rest.Config, error) {
	config, err := reading.restConfig()
	if err != nil {
		return nil, fmt.Errorf("failed to build config from %s: %w", reading.Path, err)
	}

	if err := a.execDiagnostics.prepare(meta.ID, config); err != nil {
		a.logger.Warn(fmt.Sprintf("Credential diagnostic capture unavailable: %v", err), logsources.Auth, meta.ID, meta.Name)
	}

	qps, burst := a.kubernetesClientRateLimits()
	config.QPS = float32(qps)
	config.Burst = burst
	config.RateLimiter = newMutableKubernetesRateLimiter(qps, burst)

	// Wrap transport once so diagnostics see real outbound Kubernetes requests,
	// then preserve the auth-aware layer for per-cluster auth state management.
	apiMetrics := a.ensureKubernetesAPIMetricsRegistry().getOrCreate(meta, qps, burst)
	// The kubeconfig's login stays outside them, where client-go puts its own.
	login := config.WrapTransport
	config.WrapTransport = transport.Wrappers(func(rt http.RoundTripper) http.RoundTripper {
		rt = &kubernetesAPIMetricsTransport{base: rt, metrics: apiMetrics}
		if clusterAuthMgr != nil {
			rt = clusterAuthMgr.WrapTransport(rt)
		}
		return rt
	}, login)

	return config, nil
}
