package backend

import (
	"context"
	"errors"
	"sync"

	"github.com/luxury-yacht/app/backend/internal/applog"
	"github.com/luxury-yacht/app/backend/internal/errorstatus"
	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/containerlogsstream"
	"github.com/luxury-yacht/app/backend/refresh/resourcestream"
	"github.com/luxury-yacht/app/backend/refresh/streammux"
	"github.com/luxury-yacht/app/backend/refresh/system"
	"github.com/luxury-yacht/app/backend/refresh/telemetry"
)

// aggregateResourceStreamHandler multiplexes resource stream subscriptions across clusters.
//
// Each WATCH resolves the current topology. A running query keeps the
// generation it opened against until Update retires it.
type aggregateResourceStreamHandler struct {
	mux *streammux.Handler

	topologyMu   sync.RWMutex
	builders     map[string]refresh.SnapshotBuilder
	managers     map[string]*resourcestream.Manager
	clusterNames map[string]string
}

func (h *aggregateResourceStreamHandler) setTopology(subsystems map[string]*system.Subsystem) []string {
	builders := make(map[string]refresh.SnapshotBuilder)
	managers := make(map[string]*resourcestream.Manager)
	clusterNames := make(map[string]string)
	for id, subsystem := range subsystems {
		if subsystem == nil || subsystem.ResourceStream == nil {
			continue
		}
		managers[id] = subsystem.ResourceStream
		builders[id] = subsystem.SnapshotService
		if subsystem.ClusterMeta.ClusterName != "" {
			clusterNames[id] = subsystem.ClusterMeta.ClusterName
		}
	}
	h.topologyMu.Lock()
	previousManagers := h.managers
	h.builders = builders
	h.managers = managers
	h.clusterNames = clusterNames
	h.topologyMu.Unlock()

	replacedClusterIDs := make([]string, 0)
	for clusterID, previousManager := range previousManagers {
		if previousManager != nil && managers[clusterID] != previousManager {
			replacedClusterIDs = append(replacedClusterIDs, clusterID)
		}
	}
	return replacedClusterIDs
}

func (h *aggregateResourceStreamHandler) managerFor(clusterID string) *resourcestream.Manager {
	h.topologyMu.RLock()
	defer h.topologyMu.RUnlock()
	return h.managers[clusterID]
}

func (h *aggregateResourceStreamHandler) clusterNameFor(clusterID string) string {
	h.topologyMu.RLock()
	defer h.topologyMu.RUnlock()
	return h.clusterNames[clusterID]
}

// newAggregateResourceStreamHandler builds a multiplexed resource stream handler for all clusters.
func newAggregateResourceStreamHandler(
	subsystems map[string]*system.Subsystem,
	logger containerlogsstream.Logger,
	recorder *telemetry.Recorder,
) (*aggregateResourceStreamHandler, error) {
	if logger == nil {
		logger = applog.Noop
	}

	handler := &aggregateResourceStreamHandler{}
	handler.setTopology(subsystems)

	mux, err := streammux.NewHandler(streammux.Config{
		WatchQuery:  handler.watchQuery,
		WatchInputs: handler.watchInputs,
		Logger:      logger,
		Telemetry:   recorder,
		StreamName:  telemetry.StreamResources,

		ResolveClusterName: handler.clusterNameFor,
	})
	if err != nil {
		return nil, err
	}
	handler.mux = mux
	return handler, nil
}

// Handle multiplexes resource subscriptions over one Wails named stream.
func (h *aggregateResourceStreamHandler) Handle(ctx context.Context, conn streammux.Conn) {
	h.mux.Handle(conn, ctx)
}

// Stop closes all native stream sessions owned by this aggregate generation.
func (h *aggregateResourceStreamHandler) Stop() {
	if h == nil || h.mux == nil {
		return
	}
	h.mux.Stop()
}

// Update swaps the live cluster topology after selection changes. Existing
// sessions stay connected; subscriptions for replaced managers receive
// COMPLETE and re-subscribe through the new topology.
func (h *aggregateResourceStreamHandler) Update(subsystems map[string]*system.Subsystem) error {
	if h == nil {
		return nil
	}
	replacedClusterIDs := h.setTopology(subsystems)
	for _, clusterID := range replacedClusterIDs {
		h.mux.InvalidateClusterSubscriptions(clusterID)
	}
	return nil
}

// Pin both ends of a query to the same published generation. A topology
// swap retires the subscription; a read can never follow a different manager.
func (h *aggregateResourceStreamHandler) watchQuery(ctx context.Context, name, scope string) (*streammux.Subscription, error) {
	id, _ := refresh.SplitClusterScope(scope)
	h.topologyMu.RLock()
	defer h.topologyMu.RUnlock()
	manager := h.managers[id]
	if manager == nil {
		return nil, errorstatus.ClusterNotReady(errors.New("resource stream unavailable for cluster"))
	}
	return manager.WatchQuery(ctx, h.builders[id], name, scope)
}

// Only cost reports need a change notification without the input rows.
func (h *aggregateResourceStreamHandler) watchInputs(_ context.Context, name, scope string) (*streammux.Subscription, error) {
	id, tail := refresh.SplitClusterScope(scope)
	if name != "nodes" || tail != "" {
		return nil, errorstatus.BadRequest(errors.New("unsupported input watch"))
	}
	selector, err := resourcestream.ParseStreamSelector(id, name, tail)
	if err != nil {
		return nil, errorstatus.BadRequest(err)
	}
	manager := h.managerFor(id)
	if manager == nil {
		return nil, errorstatus.ClusterNotReady(errors.New("resource stream unavailable for cluster"))
	}
	sub, err := manager.SubscribeSelector(selector)
	if err != nil {
		return nil, err
	}
	sub.Scope = scope
	return sub, nil
}
