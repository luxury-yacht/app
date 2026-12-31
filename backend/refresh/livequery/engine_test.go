package livequery

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/doorbell"
	"github.com/stretchr/testify/require"
)

func TestSharedRetrySurvivesAQuietSourceAndStopsOnRelease(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := New()
		var generation doorbell.Generation
		defer generation.Stop()
		r := Request{Domain: "cluster-storage", Scope: "c1|?limit=2"}
		ticks := make(chan Key, 4)
		obs := e.Observe(Key{Domain: r.Domain}, Delivery{After: generation.AfterFunc, Publish: func(current *Observation) { ticks <- current.Key }})
		fail := func() {
			_, err := e.Read(t.Context(), r, time.Minute, func(context.Context) (*refresh.Snapshot, error) { return nil, errors.New("temporary read failure") }, func(*refresh.Snapshot) bool { return true })
			require.Error(t, err)
		}
		tick := func() { time.Sleep(time.Second); synctest.Wait() }
		fail()
		fail()
		tick()
		require.Len(t, ticks, 1)
		require.Equal(t, obs.Key, <-ticks)
		fail()
		tick()
		require.Empty(t, ticks)
		tick()
		require.Len(t, ticks, 1)
		<-ticks
		fail()
		e.Release(obs.Key)
		time.Sleep(time.Minute)
		synctest.Wait()
		require.Empty(t, ticks)
	})
}

// A watch signal and a replacement renderer each fence the preceding
// build. Its original caller may finish, but newer readers see their own
// generation even if the slow read completes last.
func TestObservationReplacementAndInvalidationFenceSlowReads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := New()
		r := Request{Domain: "cluster-storage", Scope: "c1|?limit=1"}
		key := r.SelectorKey()
		e.Observe(key, Delivery{})
		admit := func(s *refresh.Snapshot) bool { return s != nil }
		read := func(n uint64, hold <-chan struct{}) (*refresh.Snapshot, error) {
			return e.Read(t.Context(), r, time.Minute, func(context.Context) (*refresh.Snapshot, error) {
				if hold != nil {
					<-hold
				}
				return &refresh.Snapshot{Sequence: n}, nil
			}, admit)
		}
		first := make(chan struct{})
		second := make(chan struct{})
		start := func(n uint64, hold chan struct{}) {
			go func() {
				got, err := read(n, hold)
				if err != nil || got.Sequence != n {
					t.Errorf("old caller lost its own result: %v %v", got, err)
				}
			}()
			synctest.Wait()
		}
		start(1, first)
		e.Invalidate(r.Domain)
		start(2, second)
		e.Release(key)
		e.Observe(key, Delivery{})
		got, err := read(3, nil)
		require.NoError(t, err)
		require.Equal(t, uint64(3), got.Sequence)
		close(second)
		close(first)
		synctest.Wait()
		got, err = read(4, nil)
		require.NoError(t, err)
		require.Equal(t, uint64(3), got.Sequence)
	})
}

func TestSharedPageIsPartitionedByAccessAndReadinessAndBounded(t *testing.T) {
	e := New()
	r := Request{Domain: "cluster-storage", Scope: "c1|?limit=5", Access: "denied", Readiness: "partial"}
	e.Observe(r.SelectorKey(), Delivery{})
	var builds uint64
	read := func(q Request) uint64 {
		v, err := e.Read(t.Context(), q, time.Minute, func(context.Context) (*refresh.Snapshot, error) {
			builds++
			return &refresh.Snapshot{Sequence: builds}, nil
		}, func(*refresh.Snapshot) bool { return true })
		require.NoError(t, err)
		return v.Sequence
	}
	require.Equal(t, read(r), read(r))
	granted := r
	granted.Access = "granted"
	require.NotEqual(t, read(r), read(granted))
	ready := granted
	ready.Readiness = "ready"
	require.NotEqual(t, read(granted), read(ready))
	for page := 0; page < maxResults; page++ {
		q := ready
		q.Scope = fmt.Sprintf("c1|?limit=5&offset=%d", 5*page)
		read(q)
		require.Equal(t, uint64(3), read(ready))
	}
	require.Greater(t, read(r), uint64(maxResults))
}

func TestClosingOneWindowCannotCancelOtherWindowRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := New()
		r := Request{Domain: "cluster-storage", Scope: "c1|?limit=5"}
		hold := make(chan struct{})
		var calls atomic.Int32
		read := func(ctx context.Context, done chan<- error) {
			_, err := e.Read(ctx, r, time.Minute, func(work context.Context) (*refresh.Snapshot, error) {
				calls.Add(1)
				select {
				case <-work.Done():
					return nil, work.Err()
				case <-hold:
					return &refresh.Snapshot{}, nil
				}
			}, func(*refresh.Snapshot) bool { return true })
			done <- err
		}
		ctx, cancel := context.WithCancel(t.Context())
		first := make(chan error, 1)
		second := make(chan error, 1)
		go read(ctx, first)
		synctest.Wait()
		go read(t.Context(), second)
		synctest.Wait()
		cancel()
		require.ErrorIs(t, <-first, context.Canceled)
		close(hold)
		require.NoError(t, <-second)
		require.Equal(t, int32(1), calls.Load())
	})
}

func TestScheduledReadCannotReuseThePreviousPeriod(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := New()
		var g doorbell.Generation
		defer g.Stop()
		r := Request{Domain: "object-map", Scope: "c1|namespace:default?depth=2"}
		ticks := make(chan Key, 3)
		e.Observe(r.SelectorKey(), Delivery{After: g.AfterFunc, Publish: func(obs *Observation) { ticks <- obs.Key }})
		read := func(n uint64) uint64 {
			value, err := e.Read(t.Context(), r, 5*time.Second, func(context.Context) (*refresh.Snapshot, error) { return &refresh.Snapshot{Sequence: n}, nil }, func(*refresh.Snapshot) bool { return true })
			require.NoError(t, err)
			return value.Sequence
		}
		time.Sleep(time.Second)
		require.Equal(t, uint64(1), read(1))
		require.Equal(t, r.SelectorKey(), <-ticks)
		require.Equal(t, uint64(2), read(2))
	})
}

func TestRetirementDuringAdmissionCannotOverwriteReactivatedPage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := New()
		r := Request{Domain: "cluster-storage", Scope: "c1|?limit=2"}
		hold := make(chan struct{})
		read := func(n uint64) (*refresh.Snapshot, error) {
			return e.Read(t.Context(), r, time.Minute, func(context.Context) (*refresh.Snapshot, error) { return &refresh.Snapshot{Sequence: n}, nil }, func(*refresh.Snapshot) bool {
				if n == 1 {
					<-hold
				}
				return true
			})
		}
		done := make(chan error, 1)
		go func() { _, err := read(1); done <- err }()
		synctest.Wait()
		e.CancelInFlight()
		e.ClearResults()
		require.ErrorIs(t, <-done, context.Canceled)
		_, err := read(2)
		require.NoError(t, err)
		close(hold)
		synctest.Wait()
		got, err := read(3)
		require.NoError(t, err)
		require.Equal(t, uint64(2), got.Sequence)
	})
}

func TestCanceledPeerCannotWithdrawPromisedRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := New()
		var generation doorbell.Generation
		defer generation.Stop()
		r := Request{Domain: "cluster-storage", Scope: "c1|?limit=2"}
		ticks := make(chan Key, 2)
		e.Observe(r.SelectorKey(), Delivery{After: generation.AfterFunc, Publish: func(obs *Observation) { ticks <- obs.Key }})
		fail := func(failure error) error {
			_, err := e.Read(t.Context(), r, time.Minute, func(context.Context) (*refresh.Snapshot, error) { return nil, failure }, nil)
			return err
		}
		require.True(t, RetryScheduled(fail(errors.New("transient"))))
		require.ErrorIs(t, fail(context.Canceled), context.Canceled)
		time.Sleep(time.Second)
		synctest.Wait()
		require.Len(t, ticks, 1)
	})
}

func TestOneWindowsSuccessfulReadCannotSilenceAnotherWindowsRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := New()
		var generation doorbell.Generation
		defer generation.Stop()
		r := Request{Domain: "cluster-storage", Scope: "c1|?limit=2"}
		ticks := make(chan Key, 2)
		e.Observe(r.SelectorKey(), Delivery{After: generation.AfterFunc, Publish: func(obs *Observation) { ticks <- obs.Key }})
		_, err := e.Read(t.Context(), r, time.Minute, func(context.Context) (*refresh.Snapshot, error) {
			return nil, errors.New("temporary API failure")
		}, nil)
		require.True(t, RetryScheduled(err))
		_, err = e.Read(t.Context(), r, time.Minute, func(context.Context) (*refresh.Snapshot, error) {
			return &refresh.Snapshot{}, nil
		}, func(*refresh.Snapshot) bool { return true })
		require.NoError(t, err)
		time.Sleep(time.Minute)
		synctest.Wait()
		require.Len(t, ticks, 1)
	})
}

func TestLateAutomaticReadCannotReplaceManualRefresh(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := New()
		r := Request{Domain: "cluster-storage", Scope: "c1|?limit=1"}
		e.Observe(r.SelectorKey(), Delivery{})
		read := func(ctx context.Context, n uint64, hold <-chan struct{}) (*refresh.Snapshot, error) {
			return e.Read(ctx, r, time.Minute, func(context.Context) (*refresh.Snapshot, error) {
				if hold != nil {
					<-hold
				}
				return &refresh.Snapshot{Sequence: n}, nil
			}, func(s *refresh.Snapshot) bool { return s != nil })
		}
		hold := make(chan struct{})
		go func() {
			if got, err := read(t.Context(), 1, hold); err != nil || got.Sequence != 1 {
				t.Errorf("first reader lost its own response: %v %v", got, err)
			}
		}()
		synctest.Wait()
		got, err := read(refresh.WithCacheBypass(t.Context()), 2, nil)
		close(hold)
		synctest.Wait()
		require.NoError(t, err)
		require.Equal(t, uint64(2), got.Sequence)
		got, err = read(t.Context(), 3, nil)
		require.NoError(t, err)
		require.Equal(t, uint64(2), got.Sequence)
	})
}

func TestNewViewerSharesTheRebuildAlreadyInProgress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := New()
		r := Request{Domain: "cluster-storage", Scope: "c1|?limit=1"}
		hold := make(chan struct{})
		var builds atomic.Int32
		read := func(ctx context.Context) {
			_, err := e.Read(ctx, r, time.Minute, func(context.Context) (*refresh.Snapshot, error) {
				builds.Add(1)
				<-hold
				return &refresh.Snapshot{}, nil
			}, func(s *refresh.Snapshot) bool { return s != nil })
			if err != nil {
				t.Errorf("reader lost the shared rebuild: %v", err)
			}
		}
		go read(refresh.WithCacheBypass(t.Context()))
		synctest.Wait()
		go read(t.Context())
		synctest.Wait()
		close(hold)
		synctest.Wait()
		require.EqualValues(t, 1, builds.Load())
	})
}
