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

	topologyMu          sync.RWMutex
	sources             map[string]*system.Subsystem
	onNamespaceSnapshot namespaceSettlement
}

func (h *aggregateResourceStreamHandler) setTopology(subsystems map[string]*system.Subsystem) []string {
	sources := make(map[string]*system.Subsystem)
	for id, subsystem := range subsystems {
		if subsystem == nil || subsystem.ResourceStream == nil {
			continue
		}
		sources[id] = subsystem
	}
	h.topologyMu.Lock()
	previous := h.sources
	h.sources = sources
	h.topologyMu.Unlock()

	replacedClusterIDs := make([]string, 0)
	for clusterID, old := range previous {
		if sources[clusterID] != old {
			replacedClusterIDs = append(replacedClusterIDs, clusterID)
		}
	}
	return replacedClusterIDs
}

func (h *aggregateResourceStreamHandler) managerFor(clusterID string) *resourcestream.Manager {
	h.topologyMu.RLock()
	defer h.topologyMu.RUnlock()
	if source := h.sources[clusterID]; source != nil {
		return source.ResourceStream
	}
	return nil
}

func (h *aggregateResourceStreamHandler) clusterNameFor(clusterID string) string {
	h.topologyMu.RLock()
	defer h.topologyMu.RUnlock()
	if source := h.sources[clusterID]; source != nil {
		return source.ClusterMeta.ClusterName
	}
	return ""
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
	source := h.sources[id]
	if source == nil {
		return nil, errorstatus.ClusterNotReady(errors.New("resource stream unavailable for cluster"))
	}
	if source.SnapshotService == nil {
		return nil, errorstatus.ClusterNotReady(errors.New("query service unavailable"))
	}
	builder := generationSnapshotBuilder{id, source, h.onNamespaceSnapshot}
	return source.ResourceStream.WatchQuery(ctx, builder, name, scope)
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
