package backend

import (
	"context"
	"testing"
	"time"

	"github.com/luxury-yacht/app/backend/internal/authstate"
	"github.com/luxury-yacht/app/backend/internal/config"
	"github.com/luxury-yacht/app/backend/refresh/system"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/kubernetes"
	metricsclient "k8s.io/metrics/pkg/client/clientset/versioned"
	"k8s.io/utils/clock"
	clocktesting "k8s.io/utils/clock/testing"
)

func TestReopeningClusterStartsWithFreshTransportHealth(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	runtime := app.ClusterRuntime
	runtime.testTransportFailure("cluster-a")
	runtime.testTransportFailure("cluster-b")
	app.Workspace.removeClusterWorkspaceState("cluster-a")
	runtime.testTransportFailure("cluster-a")
	require.Equal(t, 1, runtime.transportSnapshot("cluster-a").failureCount)
	require.Equal(t, 1, runtime.transportSnapshot("cluster-b").failureCount)
}

// Seed client membership without starting connection workers.
func (s *clusterSessions) seedClient(id string, clients *clusterClients) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.setClientLocked(id, clients)
}

func (s *clusterSessions) seedClients(next map[string]*clusterClients) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id := range s.byID {
		s.setClientLocked(id, nil)
	}
	for id, clients := range next {
		s.setClientLocked(id, clients)
	}
}

func (s *clusterSessions) seedCatalogs(next map[string]*objectCatalogEntry) {
	s.catalogs(true)
	for id, entry := range next {
		s.replaceCatalog(id, nil, entry)
	}
}

func (s *clusterSessions) testCatalogs() map[string]*objectCatalogEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	entries := make(map[string]*objectCatalogEntry)
	for id, session := range s.byID {
		if session.catalog != nil {
			entries[id] = session.catalog
		}
	}
	return entries
}

func (s *clusterSessions) seedRules(next map[string]clusterRules) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, rules := range next {
		session := s.byID[id]
		session.rules = &rules
		s.putLocked(id, session)
	}
}

func TestLateMetricsDiscoveryCannotReplaceTheNewConnectionsClient(t *testing.T) {
	runtime := newWorkspaceCoordinatorTestFixture(t).ClusterRuntime
	previous := &clusterClients{}
	runtime.sessions.seedClient("first", previous)
	deps, ok := runtime.resourceDependenciesForClusterID("first")
	require.True(t, ok)
	current := &metricsclient.Clientset{}
	runtime.sessions.seedClient("first", &clusterClients{metricsClient: current})
	deps.SetMetricsClient(&metricsclient.Clientset{})
	refreshed, ok := runtime.resourceDependenciesForClusterID("first")
	require.True(t, ok)
	require.Same(t, current, refreshed.MetricsClient)
	next := &metricsclient.Clientset{}
	refreshed.SetMetricsClient(next)
	reloaded, ok := runtime.resourceDependenciesForClusterID("first")
	require.True(t, ok)
	require.Same(t, next, reloaded.MetricsClient)
}

func TestRetiredClientGenerationCannotPublishASecondRebuild(t *testing.T) {
	runtime := newWorkspaceCoordinatorTestFixture(t).ClusterRuntime
	auth := authstate.New(authstate.Config{})
	t.Cleanup(auth.Shutdown)
	previous := &clusterClients{authManager: auth}
	current := &clusterClients{authManager: auth}
	runtime.sessions.seedClient("a", previous)
	require.True(t, runtime.replaceClusterClient("a", previous, current))
	require.False(t, runtime.replaceClusterClient("a", previous, &clusterClients{authManager: auth}))
	require.Same(t, current, runtime.clusterClientsForID("a"))
}

type pendingSessionClock struct {
	clock.RealClock
	callbacks []func()
}

func (c *pendingSessionClock) AfterFunc(_ time.Duration, fn func()) clock.Timer {
	c.callbacks = append(c.callbacks, fn)
	return c.RealClock.NewTimer(time.Hour)
}

func TestEarlierLoadingTimerCannotDemoteReplacementWithSameClusterID(t *testing.T) {
	source := &pendingSessionClock{}
	sessions := &clusterSessions{clock: source}
	t.Cleanup(sessions.close)
	lifecycle := newSessionLifecycle(sessions, nil)
	lifecycle.SetState("a", ClusterStateLoading)
	lifecycle.SetState("a", ClusterStateLoading)
	require.Len(t, source.callbacks, 2)
	// A timer already dequeued for execution can still arrive after Stop.
	source.callbacks[0]()
	require.Equal(t, ClusterStateLoading, lifecycle.GetState("a"))
	source.callbacks[1]()
	require.Equal(t, ClusterStateLoadingSlow, lifecycle.GetState("a"))
}

// idle reports whether no cluster has any work.
func (c *clusterOperationCoordinator) idle() bool {
	c.sessions.mu.RLock()
	defer c.sessions.mu.RUnlock()
	for _, session := range c.sessions.byID {
		if slot := session.work; slot != nil && len(slot.cancels) > 0 {
			return false
		}
	}
	return true
}

func (s *clusterSessions) activeOperations(id string) int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if slot := s.byID[id].work; slot != nil {
		return len(slot.cancels)
	}
	return 0
}

func (p *ClusterWorkspaceProjection) setClusterHealth(id string, health ClusterHealthState) {
	p.sessions.acceptHealth(id, p.sessions.client(id), health)
}

func TestDelayedTransportRebuildCannotResetReopenedClusterFailures(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	m := app.ClusterRuntime
	const id = "cluster-a"
	for range 3 {
		m.testTransportFailure(id)
	}
	pending := m.intents.Drain()
	require.Len(t, pending, 1)
	app.Workspace.removeClusterWorkspaceState(id)
	m.testTransportFailure(id)
	app.Workspace.consumeClusterRuntimeIntent(pending[0])
	require.True(t, app.Workspace.waitForSelectionMutationIdle(3*time.Second))
	require.Equal(t, 1, m.transportSnapshot(id).failureCount)
}

type successfulTransportRefresh struct {
	workspaceRefresh
	runtime *ClusterRuntimeManager
}

func (r successfulTransportRefresh) rebuildClusterSubsystem(_ context.Context, id string) bool {
	return r.runtime.replaceClusterClient(id, r.runtime.sessions.client(id), &clusterClients{client: &kubernetes.Clientset{}})
}

func TestSuccessfulClientReplacementKeepsTransportRebuildCooldown(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	m := app.ClusterRuntime
	app.Workspace.refresh = successfulTransportRefresh{app.Refresh, m}
	clock := clocktesting.NewFakeClock(time.Now())
	m.sessions.clock = clock
	const id = "cluster-a"
	for range config.ClusterTransportFailureThreshold {
		m.testTransportFailure(id)
	}
	pending := m.intents.Drain()
	require.Len(t, pending, 1)
	previous := m.sessions.client(id)
	require.NoError(t, app.Workspace.rebuildClusterTransport(pending[0]))
	require.NotSame(t, previous, m.sessions.client(id))
	for range config.ClusterTransportFailureThreshold {
		m.testTransportFailure(id)
	}
	require.Empty(t, m.intents.Drain(), "an outage must not immediately rebuild the replacement")
	clock.Step(config.ClusterTransportRebuildCooldown)
	for range config.ClusterTransportFailureThreshold {
		m.testTransportFailure(id)
	}
	require.Len(t, m.intents.Drain(), 1)
}

func TestDelayedAuthFailureCannotTearDownReopenedCluster(t *testing.T) {
	app := newWorkspaceCoordinatorTestFixture(t)
	m := app.ClusterRuntime
	m.initializeClusterLifecycle()
	const id = "cluster-a"
	// Auth callbacks can run during preflight before installing the client.
	loginFailure := func() (*clusterClients, ClusterRuntimeIntent) {
		m.setClusterLifecycleState(id, ClusterStateConnecting)
		auth := m.createClusterAuthManager(ClusterMeta{ID: id})
		t.Cleanup(auth.Shutdown)
		auth.SetRecoveryTest(func() error { return context.DeadlineExceeded })
		reportTestAuthFailure(auth, "expired")
		pending := m.intents.Drain()
		require.Len(t, pending, 1)
		return &clusterClients{authManager: auth}, pending[0]
	}
	old, stale := loginFailure()
	m.sessions.seedClient(id, old)
	app.Workspace.cleanupRemovedClusterClients(m.removeUndesiredClusterClients(nil))
	current, valid := loginFailure()
	m.sessions.seedClient(id, current)
	routed := &system.Subsystem{}
	app.Refresh.setRefreshSubsystem(id, routed)
	app.Workspace.consumeClusterRuntimeIntent(stale)
	require.True(t, app.Workspace.waitForSelectionMutationIdle(time.Second))
	require.Same(t, routed, app.Refresh.getRefreshSubsystem(id))
	app.Workspace.consumeClusterRuntimeIntent(valid)
	require.True(t, app.Workspace.waitForSelectionMutationIdle(time.Second))
	require.Nil(t, app.Refresh.getRefreshSubsystem(id))
}

func (m *ClusterRuntimeManager) testTransportFailure(id string) {
	cc := m.sessions.client(id)
	if cc == nil {
		cc = &clusterClients{client: &kubernetes.Clientset{}}
		m.sessions.seedClient(id, cc)
	}
	m.recordClusterTransportFailure(id, cc.client, "timeout", nil)
}

func (m *ClusterRuntimeManager) transportSnapshot(id string) transportFailureState {
	m.sessions.mu.RLock()
	defer m.sessions.mu.RUnlock()
	return m.sessions.byID[id].transport
}

func (m *ClusterRuntimeManager) seedTransportIntent(id string) ClusterRuntimeIntent {
	intent := ClusterRuntimeIntent{Kind: ClusterRuntimeIntentTransportRebuild, ClusterID: id, Generation: m.intentGeneration.Add(1), Cause: "timeout"}
	m.sessions.mu.Lock()
	defer m.sessions.mu.Unlock()
	session := m.sessions.byID[id]
	session.transport = transportFailureState{pending: intent.Generation, lastRebuild: m.sessions.timeSource().Now()}
	m.sessions.putLocked(id, session)
	return intent
}

func TestOldPodRetryOutcomeCannotChangeReplacementHealth(t *testing.T) {
	m := newWorkspaceCoordinatorTestFixture(t).ClusterRuntime
	const id = "cluster-a"
	old := &kubernetes.Clientset{}
	m.sessions.seedClient(id, &clusterClients{client: old})
	m.testTransportFailure(id)
	m.sessions.seedClient(id, &clusterClients{client: &kubernetes.Clientset{}})
	m.testTransportFailure(id)
	m.recordClusterTransportFailure(id, old, "late", nil)
	require.Equal(t, 1, m.transportSnapshot(id).failureCount)
	m.sessions.transportSucceeded(id, old)
	require.Equal(t, 1, m.transportSnapshot(id).failureCount)
	m.sessions.transportSucceeded(id, m.sessions.client(id).client)
	require.Zero(t, m.transportSnapshot(id).failureCount)
}
