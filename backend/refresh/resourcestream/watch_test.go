package resourcestream

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/luxury-yacht/app/backend/internal/errorstatus"
	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/domain"
	"github.com/luxury-yacht/app/backend/refresh/doorbell"
	"github.com/luxury-yacht/app/backend/refresh/snapshot"
	"github.com/luxury-yacht/app/backend/refresh/streammux"
	"github.com/luxury-yacht/app/backend/refresh/telemetry"
	"github.com/stretchr/testify/require"
)

type watchBuilder func(context.Context, string, string) (*refresh.Snapshot, error)

func (f watchBuilder) Build(ctx context.Context, d, s string) (*refresh.Snapshot, error) {
	return f(ctx, d, s)
}

func TestQueryBatchesBusyTableChangesWithoutStarvingTheLastPage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := NewManager(nil, nil, snapshot.ClusterMeta{ClusterID: "c"}, nil)
		defer m.Stop()
		var calls, version atomic.Int32
		builder := watchBuilder(func(_ context.Context, d, s string) (*refresh.Snapshot, error) {
			calls.Add(1)
			return &refresh.Snapshot{Domain: d, Scope: s, Payload: version.Load()}, nil
		})
		sub, err := m.WatchQuery(t.Context(), builder, "nodes", "c|?limit=20")
		require.NoError(t, err)
		synctest.Wait()
		require.Equal(t, int32(0), (<-sub.Updates).Result.Payload)
		change := func() {
			version.Add(1)
			m.Ring(doorbell.Change{Domain: "nodes", Target: doorbell.Subscribed(), Source: doorbell.SourceObject})
			synctest.Wait()
		}
		for range 2 {
			before := calls.Load()
			for range 15 {
				change()
				require.Equal(t, before, calls.Load(), "each event rebuilt the full page")
				time.Sleep(10 * time.Millisecond)
			}
			synctest.Wait()
			require.Equal(t, before+1, calls.Load())
			require.Equal(t, version.Load(), (<-sub.Updates).Result.Payload)
		}
		change()
		sub.Cancel()
		time.Sleep(time.Second)
		synctest.Wait()
		require.Equal(t, int32(3), calls.Load(), "released table rebuilt a pending batch")
	})
}

type settlingFeed struct {
	refresh.FeedHub
	readyAt time.Time
}

func (f settlingFeed) HasSynced(context.Context) bool { return !time.Now().Before(f.readyAt) }

func TestQueryWaitsForInitialSyncBeforeChargingTheReadDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		registry := domain.New()
		var calls atomic.Int32
		require.NoError(t, registry.Register(refresh.DomainConfig{
			Name: "nodes",
			BuildSnapshot: func(ctx context.Context, scope string) (*refresh.Snapshot, error) {
				if calls.Add(1) == 1 {
					return &refresh.Snapshot{Domain: "nodes", Scope: scope, Payload: "ready"}, nil
				}
				<-ctx.Done()
				return nil, ctx.Err()
			},
		}))
		meta := snapshot.ClusterMeta{ClusterID: "c"}
		service := snapshot.NewServiceWithPermissions(registry, nil, meta, nil).
			WithFeedHub(settlingFeed{readyAt: time.Now().Add(16 * time.Second)})
		m := NewManager(nil, nil, meta, service.Queries)
		defer m.Stop()
		sub, err := m.WatchQuery(t.Context(), service, "nodes", "c|")
		require.NoError(t, err)
		time.Sleep(10 * time.Second)
		synctest.Wait()
		require.Empty(t, sub.Updates, "timed out before the feed's sync gate settled")
		require.Zero(t, calls.Load())
		time.Sleep(6 * time.Second)
		synctest.Wait()
		require.Equal(t, "ready", (<-sub.Updates).Result.Payload)
		m.Ring(doorbell.Change{Domain: "nodes", Target: doorbell.Subscribed(), Source: doorbell.SourceObject})
		time.Sleep(10*time.Second + 150*time.Millisecond)
		synctest.Wait()
		require.Len(t, sub.Updates, 1, "a blocked build must still time out")
		require.Equal(t, errorstatus.ReasonDeadlineExceeded, (<-sub.Updates).ErrorDetails.Reason)
	})
}

func TestCoolingDuringAReadDeliversTheRetainedPageWithoutACancellationFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		registry := domain.New()
		calls := 0
		require.NoError(t, registry.Register(refresh.DomainConfig{
			Name: "nodes",
			BuildSnapshot: func(ctx context.Context, scope string) (*refresh.Snapshot, error) {
				calls++
				if calls == 1 {
					<-ctx.Done()
					return nil, ctx.Err()
				}
				return &refresh.Snapshot{Domain: "nodes", Scope: scope, Payload: "retained"}, nil
			},
		}))
		meta := snapshot.ClusterMeta{ClusterID: "c"}
		service := snapshot.NewServiceWithPermissions(registry, nil, meta, nil)
		m := NewManager(nil, nil, meta, service.Queries)
		defer m.Stop()
		sub, err := m.WatchQuery(t.Context(), service, "nodes", "c|")
		require.NoError(t, err)
		synctest.Wait()
		require.Equal(t, 1, calls)
		service.CancelInFlight()
		m.StopProducers()
		synctest.Wait()
		msg := <-sub.Updates
		require.Nil(t, msg.ErrorDetails)
		require.Equal(t, "1", msg.Sequence)
		require.Equal(t, "retained", msg.Result.Payload)
	})
}

func TestDiagnosticsCountExactPagesAcrossSharedSelectorsUntilEachLeaseEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		recorder := telemetry.NewRecorder()
		manager := NewManager(nil, recorder, snapshot.ClusterMeta{ClusterID: "c"}, nil)
		defer manager.Stop()
		watch := func(name, scope string) *Subscription {
			sub, err := manager.WatchQuery(t.Context(), watchBuilder(func(ctx context.Context, d, s string) (*refresh.Snapshot, error) {
				return &refresh.Snapshot{Domain: d, Scope: s}, nil
			}), name, scope)
			require.NoError(t, err)
			return sub
		}
		active := func() map[string]int {
			synctest.Wait()
			counts := make(map[string]int)
			for _, status := range recorder.SnapshotSummary().Streams {
				if status.ActiveSessions > 0 && status.LeafKind == telemetry.StreamLeafDomain {
					counts[status.Leaf] = status.ActiveSessions
					require.Positive(t, status.LastConnect)
				}
			}
			return counts
		}
		first := watch("catalog", "c|limit=1")
		watch("catalog", "c|limit=50")
		watch("cluster-events", "c|")
		require.Equal(t, map[string]int{"catalog": 2, "cluster-events": 1}, active())
		first.Cancel()
		require.Equal(t, map[string]int{"catalog": 1, "cluster-events": 1}, active())
		manager.Stop()
		require.Empty(t, active())
	})
}

func TestQueryDeliversCurrentPageEvenWhenChangeRacesFirstRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := NewManager(nil, nil, snapshot.ClusterMeta{ClusterID: "c"}, nil)
		defer m.Stop()
		calls := 0
		const scope = "c|?limit=20"
		builder := watchBuilder(func(ctx context.Context, d, s string) (*refresh.Snapshot, error) {
			calls++
			if calls == 1 {
				m.Ring(doorbell.Change{Domain: d, Target: doorbell.Subscribed(), Source: doorbell.SourceObject})
			}
			return &refresh.Snapshot{Domain: d, Scope: s, Payload: calls}, nil
		})
		_, err := m.WatchQuery(t.Context(), builder, "nodes", "other|?limit=20")
		require.Error(t, err)
		sub, err := m.WatchQuery(t.Context(), builder, "nodes", scope)
		require.NoError(t, err)
		time.Sleep(queryBatchWindow)
		synctest.Wait()
		msg := <-sub.Updates
		require.Equal(t, streammux.MessageTypeResult, msg.Type)
		require.Equal(t, scope, msg.Result.Scope)
		require.Equal(t, 2, msg.Result.Payload)
		require.Empty(t, sub.Updates)
		m.Ring(doorbell.Change{Domain: "nodes", Target: doorbell.Subscribed(), Source: doorbell.SourceObject})
		time.Sleep(queryBatchWindow)
		synctest.Wait()
		next := <-sub.Updates
		require.NotEqual(t, msg.Sequence, next.Sequence)
		require.Equal(t, 3, next.Result.Payload)
		sub.Cancel()
		synctest.Wait()
		require.Equal(t, streammux.DropReasonClosed, <-sub.Drops)
		require.Empty(t, m.subscribedScopes("nodes"))
	})
}

func TestQueryRetriesBeforeReadinessAndCancelsBlockedPageOnRetirement(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := NewManager(nil, nil, snapshot.ClusterMeta{ClusterID: "c"}, nil)
		calls := 0
		var cancelled bool
		builder := watchBuilder(func(ctx context.Context, d, s string) (*refresh.Snapshot, error) {
			calls++
			if calls == 1 {
				return nil, errors.New("api unavailable")
			}
			if calls == 2 {
				return &refresh.Snapshot{Domain: d, Scope: s, Payload: "ready"}, nil
			}
			<-ctx.Done()
			cancelled = true
			return nil, ctx.Err()
		})
		sub, err := m.WatchQuery(t.Context(), builder, "namespaces", "c|")
		require.NoError(t, err)
		synctest.Wait()
		require.NotNil(t, (<-sub.Updates).ErrorDetails)
		time.Sleep(time.Second)
		synctest.Wait()
		require.Equal(t, "ready", (<-sub.Updates).Result.Payload)
		m.Ring(doorbell.Change{Domain: "namespaces", Target: doorbell.Subscribed(), Source: doorbell.SourceObject})
		time.Sleep(queryBatchWindow)
		synctest.Wait()
		m.Stop()
		synctest.Wait()
		require.True(t, cancelled)
		_, open := <-sub.Updates
		require.False(t, open)
	})
}

func TestQueryDenialStaysSettledUntilAnExplicitRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := NewManager(nil, nil, snapshot.ClusterMeta{ClusterID: "c"}, nil)
		defer m.Stop()
		count := 0
		builder := watchBuilder(func(ctx context.Context, d, s string) (*refresh.Snapshot, error) {
			count++
			if !refresh.HasCacheBypass(ctx) && count < 3 {
				return nil, errorstatus.NewPermissionDenied(d, "core/nodes")
			}
			return &refresh.Snapshot{Domain: d, Scope: s, Payload: count}, nil
		})
		sub, err := m.WatchQuery(t.Context(), builder, "nodes", "c|")
		require.NoError(t, err)
		defer sub.Cancel()
		synctest.Wait()
		require.Equal(t, errorstatus.ReasonForbidden, (<-sub.Updates).ErrorDetails.Reason)
		changed := func() {
			m.Ring(doorbell.Change{Domain: "nodes", Target: doorbell.Subscribed(), Source: doorbell.SourceObject})
			time.Sleep(queryBatchWindow)
			synctest.Wait()
		}
		changed()
		require.Equal(t, 1, count, "ordinary source activity retried a permission denial")
		require.Empty(t, sub.Updates)
		sub.Cancel()
		sub, err = m.WatchQuery(refresh.WithCacheBypass(t.Context()), builder, "nodes", "c|")
		require.NoError(t, err)
		defer sub.Cancel()
		synctest.Wait()
		require.Equal(t, 2, (<-sub.Updates).Result.Payload)
		changed()
		require.Equal(t, 3, (<-sub.Updates).Result.Payload)
	})
}
