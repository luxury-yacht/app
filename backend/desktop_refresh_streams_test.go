//go:build !headless

package backend

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/doorbell"
	"github.com/luxury-yacht/app/backend/refresh/resourcestream"
	"github.com/luxury-yacht/app/backend/refresh/snapshot"
	"github.com/luxury-yacht/app/backend/refresh/streammux"
	"github.com/luxury-yacht/app/backend/refresh/system"
	"github.com/stretchr/testify/require"
	"github.com/wailsapp/wails/v3/pkg/application"
)

type limitedResourceStream struct {
	*resourceStreamTestConn
	rejected int
}

func (c *limitedResourceStream) SendJSON(value any) error {
	message := value.(streammux.ServerMessage)
	if message.Result != nil && message.Result.Payload == "oversized" {
		c.rejected++
		return application.ErrStreamTooLarge
	}
	return c.resourceStreamTestConn.SendJSON(value)
}

func TestOversizedDesktopPageKeepsItsSelectorLiveWithoutRebuildingOrDisconnectingPeers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		meta := snapshot.ClusterMeta{ClusterID: "c"}
		manager := resourcestream.NewManager(nil, nil, meta, nil)
		defer manager.Stop()
		const large = "c|?limit=500"
		const small = "c|?limit=10"
		largeBuilds := 0
		builder := stubSnapshotService{build: func(_ context.Context, d, s string) (*refresh.Snapshot, error) {
			page := &refresh.Snapshot{Domain: d, Scope: s, Payload: "small"}
			if s == large {
				largeBuilds++
				if largeBuilds == 1 {
					page.Payload = "oversized"
				}
			}
			return page, nil
		}}
		handler, err := newAggregateResourceStreamHandler(map[string]*system.Subsystem{
			"c": {ResourceStream: manager, SnapshotService: builder, ClusterMeta: meta},
		}, nil, nil)
		require.NoError(t, err)
		defer handler.Stop()
		conn := &limitedResourceStream{resourceStreamTestConn: newResourceStreamTestConn(ctx)}
		go handler.Handle(ctx, desktopResourceStream{conn})
		watch := func(scope, id string) streammux.ServerMessage {
			conn.incoming <- streammux.ClientMessage{Type: streammux.MessageTypeWatch, Domain: "nodes", Scope: scope, ClusterID: "c", QueryID: id, CorrelationID: "open"}
			require.Equal(t, streammux.MessageTypeAck, conn.read(t).Type)
			return conn.read(t)
		}
		require.Equal(t, "small", watch(small, "peer").Result.Payload)
		first := watch(large, "large")
		require.Equal(t, streammux.MessageTypeResult, first.Type)
		require.True(t, first.ReadSnapshot)
		require.Nil(t, first.Result)
		require.Equal(t, "open", first.CorrelationID)
		require.Equal(t, "1", first.Sequence)

		manager.Ring(doorbell.Change{Domain: "nodes", Target: doorbell.Subscribed(), Source: doorbell.SourceObject})
		time.Sleep(150 * time.Millisecond)
		synctest.Wait()
		updates := make(map[string]streammux.ServerMessage)
		for range 2 {
			msg := conn.read(t)
			updates[msg.QueryID] = msg
		}
		require.Equal(t, "small", updates["peer"].Result.Payload)
		next := updates["large"]
		require.True(t, next.ReadSnapshot)
		require.Nil(t, next.Result)
		require.Equal(t, "2", next.Sequence)
		require.Equal(t, large, next.Scope)
		require.Equal(t, "c", next.ClusterID)
		require.Empty(t, next.CorrelationID)
		require.Equal(t, 1, largeBuilds)
		require.Equal(t, 1, conn.rejected)

		conn.incoming <- streammux.ClientMessage{Type: streammux.MessageTypeCancel, ClusterID: "c", Domain: "nodes", Scope: large, QueryID: "large"}
		reattached := watch(large, "large")
		require.False(t, reattached.ReadSnapshot)
		require.Equal(t, "small", reattached.Result.Payload)
	})
}
