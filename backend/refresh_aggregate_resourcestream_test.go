/*
 * backend/refresh_aggregate_resourcestream_test.go
 *
 * Tests for the aggregate resource-stream handler's cluster topology updates.
 */

package backend

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/doorbell"
	"github.com/luxury-yacht/app/backend/refresh/resourcestream"
	"github.com/luxury-yacht/app/backend/refresh/snapshot"
	"github.com/luxury-yacht/app/backend/refresh/streammux"
	"github.com/luxury-yacht/app/backend/refresh/system"
)

type resourceStreamTestConn struct {
	ctx      context.Context
	incoming chan resourcestream.ClientMessage
	outgoing chan resourcestream.ServerMessage
}

func newResourceStreamTestConn(ctx context.Context) *resourceStreamTestConn {
	return &resourceStreamTestConn{
		ctx: ctx, incoming: make(chan resourcestream.ClientMessage, 8),
		outgoing: make(chan resourcestream.ServerMessage, 16),
	}
}

func (c *resourceStreamTestConn) ReceiveJSON(value interface{}) error {
	select {
	case <-c.ctx.Done():
		return c.ctx.Err()
	case message := <-c.incoming:
		*(value.(*resourcestream.ClientMessage)) = message
		return nil
	}
}

func (c *resourceStreamTestConn) SendJSON(value interface{}) error {
	message, ok := value.(resourcestream.ServerMessage)
	if !ok {
		return errors.New("unexpected resource stream payload")
	}
	select {
	case <-c.ctx.Done():
		return c.ctx.Err()
	case c.outgoing <- message:
		return nil
	}
}

func (*resourceStreamTestConn) Close() error { return nil }

func (c *resourceStreamTestConn) read(t *testing.T) resourcestream.ServerMessage {
	t.Helper()
	select {
	case message := <-c.outgoing:
		return message
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for resource stream message")
		return resourcestream.ServerMessage{}
	}
}

func TestAggregateResourceStreamSessionsSeeClustersAddedAfterConnect(t *testing.T) {
	handler, err := newAggregateResourceStreamHandler(nil, nil, nil)
	require.NoError(t, err)
	defer handler.Stop()
	conn := newResourceStreamTestConn(t.Context())
	go handler.Handle(t.Context(), conn)
	const cluster = "cluster-late"
	request := resourcestream.ClientMessage{Type: resourcestream.MessageTypeWatch, ClusterID: cluster, Scope: cluster + "|", Domain: "nodes", QueryID: "early", ChangesOnly: true}
	conn.incoming <- request
	require.Equal(t, resourcestream.MessageTypeError, conn.read(t).Type)
	meta := snapshot.ClusterMeta{ClusterID: cluster, ClusterName: "late"}
	manager := resourcestream.NewManager(nil, nil, meta, nil)
	defer manager.Stop()
	require.NoError(t, handler.Update(map[string]*system.Subsystem{cluster: {ResourceStream: manager, ClusterMeta: meta}}))
	request.QueryID = "inputs"
	conn.incoming <- request
	require.Equal(t, resourcestream.MessageTypeAck, conn.read(t).Type)
	manager.Ring(doorbell.Change{Domain: "nodes", Source: doorbell.SourceObject, Target: doorbell.Subscribed(), Version: "nodes-1", ResourceVersion: "12"})
	msg := conn.read(t)
	require.Equal(t, request.QueryID, msg.QueryID)
	require.Equal(t, request.Scope, msg.Scope)
	require.Equal(t, request.ClusterID, msg.ClusterID)
	require.Equal(t, "nodes-1", msg.Version)
	require.Equal(t, resourcestream.SignalChanged, msg.Signal)
	require.Nil(t, msg.Result)
	require.Empty(t, msg.ResourceVersion)
	request.Domain, request.QueryID = "secrets", "forbidden"
	conn.incoming <- request
	require.Equal(t, resourcestream.MessageTypeError, conn.read(t).Type)
}

func TestAggregateResourceStreamExistingSubscriptionFollowsManagerReplacement(t *testing.T) {
	const clusterID = "cluster-rewarmed"
	meta := snapshot.ClusterMeta{ClusterID: clusterID, ClusterName: "rewarmed"}
	generation := func(name string) map[string]*system.Subsystem {
		manager := resourcestream.NewManager(nil, nil, meta, nil)
		t.Cleanup(manager.Stop)
		builder := stubSnapshotService{build: func(ctx context.Context, domain, scope string) (*refresh.Snapshot, error) {
			return &refresh.Snapshot{Domain: domain, Scope: scope, Payload: name}, nil
		}}
		return map[string]*system.Subsystem{clusterID: {ResourceStream: manager, SnapshotService: builder, ClusterMeta: meta}}
	}
	handler, err := newAggregateResourceStreamHandler(generation("first"), nil, nil)
	require.NoError(t, err)
	defer handler.Stop()
	conn := newResourceStreamTestConn(t.Context())
	go handler.Handle(t.Context(), conn)
	subscribe := func(queryID string) {
		conn.incoming <- resourcestream.ClientMessage{Type: resourcestream.MessageTypeWatch, ClusterID: clusterID, Domain: "namespaces", Scope: clusterID + "|", QueryID: queryID}
		require.Equal(t, resourcestream.MessageTypeAck, conn.read(t).Type)
		page := conn.read(t)
		require.Equal(t, resourcestream.MessageTypeResult, page.Type)
		require.Equal(t, queryID, page.QueryID)
		require.Equal(t, "1", page.Sequence)
		require.Equal(t, queryID, page.Result.Payload)
	}
	subscribe("first")
	require.NoError(t, handler.Update(generation("second")))
	retired := conn.read(t)
	require.Equal(t, resourcestream.MessageTypeComplete, retired.Type)
	require.Equal(t, "first", retired.QueryID)
	subscribe("second")
}

func TestWatchedPageNeverRoutesAcrossGenerationsOrClusters(t *testing.T) {
	meta := snapshot.ClusterMeta{ClusterID: "a"}
	manager := resourcestream.NewManager(nil, nil, meta, nil)
	defer manager.Stop()
	builder := stubSnapshotService{build: func(ctx context.Context, d, s string) (*refresh.Snapshot, error) {
		return &refresh.Snapshot{Domain: d, Scope: s, Payload: refresh.HasCacheBypass(ctx)}, nil
	}}
	handler, err := newAggregateResourceStreamHandler(map[string]*system.Subsystem{"a": {ResourceStream: manager, SnapshotService: builder, ClusterMeta: meta}}, nil, nil)
	require.NoError(t, err)
	defer handler.Stop()
	conn := newResourceStreamTestConn(t.Context())
	go handler.Handle(t.Context(), conn)
	request := resourcestream.ClientMessage{Type: streammux.MessageTypeWatch, QueryID: "page", Domain: "nodes", Scope: "b|?limit=50", ClusterID: "a"}
	conn.incoming <- request
	rejected := conn.read(t)
	require.Equal(t, "page", rejected.QueryID)
	require.NotNil(t, rejected.ErrorDetails)
	request.Scope = "a|?limit=50"
	conn.incoming <- request
	require.Equal(t, streammux.MessageTypeAck, conn.read(t).Type)
	first := conn.read(t)
	require.Equal(t, "page", first.QueryID)
	require.Equal(t, request.Scope, first.Result.Scope)
	require.Equal(t, false, first.Result.Payload)
	request.Type = streammux.MessageTypeCancel
	conn.incoming <- request
	request.Type, request.QueryID, request.Fresh = streammux.MessageTypeWatch, "renewed", true
	conn.incoming <- request
	require.Equal(t, streammux.MessageTypeAck, conn.read(t).Type)
	renewed := conn.read(t)
	require.Equal(t, streammux.MessageTypeResult, renewed.Type)
	require.Equal(t, request.QueryID, renewed.QueryID)
	require.Equal(t, true, renewed.Result.Payload)
	require.NoError(t, handler.Update(nil))
	terminal := conn.read(t)
	require.Equal(t, "renewed", terminal.QueryID)
	require.Equal(t, streammux.MessageTypeComplete, terminal.Type)
}
