package resourcestream

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/luxury-yacht/app/backend/refresh/doorbell"
	"github.com/luxury-yacht/app/backend/refresh/snapshot"
	"github.com/stretchr/testify/require"
)

func TestLiveQueryCadenceTracksSubscribersAndGeneration(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		manager := NewManager(nil, nil, snapshot.ClusterMeta{ClusterID: "c1"}, nil)
		defer manager.Stop()
		identity, err := ParseStreamSelector("c1", "object-yaml", "prod:apps/v1:Deployment:web")
		require.NoError(t, err)
		subscribe := func() *Subscription {
			sub, err := manager.SubscribeSelector(identity)
			require.NoError(t, err)
			return sub
		}
		first := subscribe()
		time.Sleep(3 * time.Second)
		second := subscribe()
		tick := func(d time.Duration) { time.Sleep(d); synctest.Wait() }
		check := func(sub *Subscription) {
			require.Len(t, sub.Updates, 1)
			frame := <-sub.Updates
			require.Equal(t, "POLL", string(frame.Type))
			require.Equal(t, "c1", frame.ClusterID)
			require.Equal(t, identity.CanonicalScope(), frame.Scope)
			require.Empty(t, frame.Sequence)
			require.Empty(t, frame.Signal)
		}
		tick(2 * time.Second)
		check(first)
		check(second)
		first.Cancel()
		tick(5 * time.Second)
		check(second)
		second.Cancel()
		tick(2 * time.Second)
		replacement := subscribe()
		tick(3 * time.Second)
		require.Empty(t, replacement.Updates)
		tick(2 * time.Second)
		check(replacement)
		manager.StopProducers()
		tick(10 * time.Second)
		require.Empty(t, replacement.Updates)
	})
}

func TestBlockedObserverResetsInsteadOfLosingScheduledRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		manager := NewManager(nil, nil, snapshot.ClusterMeta{ClusterID: "c1"}, nil)
		defer manager.Stop()
		selector, err := ParseStreamSelector("c1", "cluster-overview", "")
		require.NoError(t, err)
		sub, err := manager.SubscribeSelector(selector)
		require.NoError(t, err)
		change := doorbell.Change{Domain: selector.Domain, Target: doorbell.Subscribed(), Source: doorbell.SourceMetric}
		for range cap(sub.Updates) {
			manager.Ring(change)
		}
		time.Sleep(10 * time.Second)
		synctest.Wait()
		var last Update
		for len(sub.Updates) > 0 {
			last = <-sub.Updates
		}
		require.Equal(t, MessageTypeReset, last.Type)
	})
}
