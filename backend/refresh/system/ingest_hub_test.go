package system

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/ingest"
)

// Starting the hub launches the owned reflectors and returns without waiting
// for them: domains wait on the resources they declare.
func TestIngestHubStartLaunchesTheReflectorsWithoutWaiting(t *testing.T) {
	manager := &recordingHubManager{started: make(chan struct{})}
	hub := newIngestHub(manager)

	require.NoError(t, hub.Start(context.Background()))
	select {
	case <-manager.started:
	case <-time.After(time.Second):
		t.Fatal("hub Start did not launch the reflectors")
	}
	require.NoError(t, hub.Shutdown())
}

// Registration starts controller and CRD workers before the generation's
// asynchronous Start. Retirement can win that race or follow normal startup.
func TestRetiredGenerationReleasesPreparedFeedsAndRejectsLateStart(t *testing.T) {
	for _, phase := range []string{"prepared", "running"} {
		t.Run(phase, func(t *testing.T) {
			feeds := &recordingHubManager{started: make(chan struct{})}
			manager := refresh.NewManager(nil, newIngestHub(feeds), nil, nil, nil)
			if phase == "running" {
				require.NoError(t, manager.Start(t.Context()))
				<-feeds.started
			}
			require.NoError(t, manager.Shutdown(t.Context()))
			require.NoError(t, manager.Shutdown(t.Context()))
			require.Equal(t, 1, feeds.stops)
			feeds.started = make(chan struct{})
			require.NoError(t, manager.Start(t.Context()))
			select {
			case <-feeds.started:
				t.Fatal("retired generation restarted its feed")
			default:
			}
		})
	}
}

// The health endpoint reports the owned reflectors: not synced until every
// tracked store has settled.
func TestIngestHubHealthTracksTheOwnedReflectors(t *testing.T) {
	manager := &recordingHubManager{started: make(chan struct{})}
	hub := newIngestHub(manager)
	require.False(t, hub.HasSynced(context.Background()))

	manager.hasSynced = true
	require.True(t, hub.HasSynced(context.Background()))
	require.False(t, newIngestHub(nil).HasSynced(context.Background()), "no reflectors means no data")
}

func TestIngestHubRoutesPerResourceDataReadiness(t *testing.T) {
	const configMapsKey = "core/configmaps"
	manager := &recordingHubManager{
		started:   make(chan struct{}),
		readiness: refresh.ResourceReadinessDegraded,
	}
	hub := newIngestHub(manager)

	require.Equal(t, refresh.ResourceReadinessDegraded, hub.ResourceReadiness([]string{configMapsKey})[configMapsKey])
	require.Equal(t, refresh.ResourceReadinessUnavailable, newIngestHub(nil).ResourceReadiness([]string{configMapsKey})[configMapsKey])
	require.Equal(t, refresh.ResourceReadinessUnknown, hub.ResourceReadiness([]string{"unknown.example.com/unknowns"})["unknown.example.com/unknowns"],
		"no owned reflector feeds the key, so the hub has no readiness detail")
}

func TestIngestHubRoutesSettlementAndReadinessByResourceIdentity(t *testing.T) {
	configMaps := schema.GroupVersionResource{Version: "v1", Resource: "configmaps"}
	deployments := schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"}
	manager := &recordingHubManager{
		stores: map[schema.GroupVersionResource]*ingest.ProjectingStore{
			configMaps: {}, deployments: {},
		},
		synced: map[schema.GroupVersionResource]bool{configMaps: true},
		readinessByGVR: map[schema.GroupVersionResource]refresh.ResourceReadiness{
			configMaps:  refresh.ResourceReadinessReady,
			deployments: refresh.ResourceReadinessPending,
		},
	}
	hub := newIngestHub(manager)
	for _, tc := range []struct {
		name    string
		keys    []string
		settled bool
	}{
		{name: "empty request", settled: true},
		{name: "synced owned resource", keys: []string{"core/configmaps"}, settled: true},
		{name: "warming owned resource", keys: []string{"core/configmaps", "apps/deployments"}},
		{name: "skipped owned resource", keys: []string{"core/secrets"}, settled: true},
		{name: "unknown resource", keys: []string{"example.com/widgets"}, settled: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.settled, hub.ResourcesSettled(tc.keys))
		})
	}
	require.Equal(t, map[string]refresh.ResourceReadiness{
		"core/configmaps":  refresh.ResourceReadinessReady,
		"apps/deployments": refresh.ResourceReadinessPending,
	}, hub.ResourceReadiness([]string{"core/configmaps", "apps/deployments"}))
}

// A namespace the identity cannot read stays visible beside the resource's own
// readiness, which is ready once every other namespace has synced.
func TestIngestHubReportsTheReadinessOfEachNamespace(t *testing.T) {
	pods := schema.GroupVersionResource{Version: "v1", Resource: "pods"}
	nodes := schema.GroupVersionResource{Version: "v1", Resource: "nodes"}
	hub := newIngestHub(&recordingHubManager{
		readiness: refresh.ResourceReadinessReady,
		partitions: map[schema.GroupVersionResource][]ingest.PartitionReadiness{
			pods: {
				{Namespace: "team-a", State: refresh.ResourceReadinessReady},
				{Namespace: "team-c", State: refresh.ResourceReadinessUnavailable},
			},
			nodes: {{State: refresh.ResourceReadinessReady}},
		},
	})

	require.Equal(t, map[string]refresh.ResourceReadiness{
		"core/pods":        refresh.ResourceReadinessReady,
		"core/pods@team-a": refresh.ResourceReadinessReady,
		"core/pods@team-c": refresh.ResourceReadinessUnavailable,
		"core/nodes":       refresh.ResourceReadinessReady,
	}, hub.ResourceReadiness([]string{"core/pods", "core/nodes"}))
}

type recordingHubManager struct {
	started        chan struct{}
	stops          int
	hasSynced      bool
	readiness      refresh.ResourceReadiness
	stores         map[schema.GroupVersionResource]*ingest.ProjectingStore
	synced         map[schema.GroupVersionResource]bool
	readinessByGVR map[schema.GroupVersionResource]refresh.ResourceReadiness
	partitions     map[schema.GroupVersionResource][]ingest.PartitionReadiness
}

func (m *recordingHubManager) Start(context.Context) { close(m.started) }

func (m *recordingHubManager) Stop() { m.stops++ }

func (m *recordingHubManager) HasSynced() bool { return m.hasSynced }

func (m *recordingHubManager) StoreFor(gvr schema.GroupVersionResource) *ingest.ProjectingStore {
	return m.stores[gvr]
}

func (m *recordingHubManager) HasSyncedFor(gvr schema.GroupVersionResource) bool {
	return m.synced[gvr]
}

func (m *recordingHubManager) ResourceReadinessFor(gvr schema.GroupVersionResource) refresh.ResourceReadiness {
	if readiness, ok := m.readinessByGVR[gvr]; ok {
		return readiness
	}
	return m.readiness
}

func (m *recordingHubManager) PartitionReadinessFor(gvr schema.GroupVersionResource) []ingest.PartitionReadiness {
	return m.partitions[gvr]
}
