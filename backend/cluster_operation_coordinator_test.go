package backend

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestClusterOperationCoordinatorSameClusterSupersedes(t *testing.T) {
	coord := &clusterOperationCoordinator{sessions: &clusterSessions{}}

	firstStarted := make(chan struct{})
	firstCanceled := make(chan struct{})
	secondStarted := make(chan struct{})

	var wg sync.WaitGroup
	var firstErr error
	var secondErr error

	wg.Add(1)
	go func() {
		defer wg.Done()
		firstErr = coord.run(context.Background(), "cluster-a", func(ctx context.Context) error {
			close(firstStarted)
			<-ctx.Done()
			close(firstCanceled)
			return ctx.Err()
		})
	}()

	<-firstStarted

	wg.Add(1)
	go func() {
		defer wg.Done()
		secondErr = coord.run(context.Background(), "cluster-a", func(context.Context) error {
			close(secondStarted)
			return nil
		})
	}()

	require.Eventually(t, func() bool {
		select {
		case <-firstCanceled:
			return true
		default:
			return false
		}
	}, time.Second, 10*time.Millisecond)

	require.Eventually(t, func() bool {
		select {
		case <-secondStarted:
			return true
		default:
			return false
		}
	}, time.Second, 10*time.Millisecond)

	wg.Wait()
	require.ErrorIs(t, firstErr, context.Canceled)
	require.NoError(t, secondErr)
}

func TestClusterOperationCoordinatorDifferentClustersRunConcurrently(t *testing.T) {
	coord := &clusterOperationCoordinator{sessions: &clusterSessions{}}

	release := make(chan struct{})
	startA := make(chan struct{})
	startB := make(chan struct{})
	doneA := make(chan struct{})
	doneB := make(chan struct{})

	go func() {
		_ = coord.run(context.Background(), "cluster-a", func(context.Context) error {
			close(startA)
			<-release
			close(doneA)
			return nil
		})
	}()

	go func() {
		_ = coord.run(context.Background(), "cluster-b", func(context.Context) error {
			close(startB)
			<-release
			close(doneB)
			return nil
		})
	}()

	require.Eventually(t, func() bool {
		select {
		case <-startA:
			return true
		default:
			return false
		}
	}, time.Second, 10*time.Millisecond)
	require.Eventually(t, func() bool {
		select {
		case <-startB:
			return true
		default:
			return false
		}
	}, time.Second, 10*time.Millisecond)

	close(release)

	require.Eventually(t, func() bool {
		select {
		case <-doneA:
			return true
		default:
			return false
		}
	}, time.Second, 10*time.Millisecond)
	require.Eventually(t, func() bool {
		select {
		case <-doneB:
			return true
		default:
			return false
		}
	}, time.Second, 10*time.Millisecond)
}

func TestAppRunClusterOperationSuppressesCancellation(t *testing.T) {
	app := newClusterRuntimeTestFixture(t)

	firstStarted := make(chan struct{})

	var wg sync.WaitGroup
	var firstErr error
	var secondErr error

	wg.Add(1)
	go func() {
		defer wg.Done()
		firstErr = app.ClusterRuntime.runClusterOperation(context.Background(), "cluster-a", func(ctx context.Context) error {
			close(firstStarted)
			<-ctx.Done()
			return ctx.Err()
		})
	}()
	<-firstStarted

	wg.Add(1)
	go func() {
		defer wg.Done()
		secondErr = app.ClusterRuntime.runClusterOperation(context.Background(), "cluster-a", func(context.Context) error {
			return nil
		})
	}()

	wg.Wait()
	require.NoError(t, firstErr)
	require.NoError(t, secondErr)
}

func TestBackgroundClusterOperationYieldsToForegroundWork(t *testing.T) {
	coord := &clusterOperationCoordinator{sessions: &clusterSessions{}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started, done := make(chan struct{}), make(chan struct{})
	var active context.Context
	go func() {
		defer close(done)
		_ = coord.run(ctx, "cluster-a", func(opCtx context.Context) error { active = opCtx; close(started); <-opCtx.Done(); return opCtx.Err() })
	}()
	<-started
	ran := false
	require.NoError(t, coord.runWhenIdle(context.Background(), "cluster-a", func(context.Context) error { ran = true; return nil }))
	require.False(t, ran, "background work must leave a busy cluster alone")
	require.NoError(t, active.Err(), "background revalidation must not cancel foreground work")
	require.NoError(t, coord.runWhenIdle(context.Background(), "cluster-b", func(context.Context) error { ran = true; return nil }))
	require.True(t, ran, "another cluster must remain available")
	cancel()
	<-done
	ran = false
	require.NoError(t, coord.runWhenIdle(context.Background(), "cluster-a", func(context.Context) error { ran = true; return nil }))
	require.True(t, ran, "deferred background work must be admitted after foreground completion")
}

func TestQueuedClusterCallbackSurvivesForegroundSupersession(t *testing.T) {
	coord := &clusterOperationCoordinator{sessions: &clusterSessions{}}
	slot, first, _, cancelFirst := coord.sessions.acquireOperation(context.Background(), "cluster-a", clusterOperationSupersede)
	defer coord.sessions.releaseOperation("cluster-a", slot, first, cancelFirst)
	_, queued, queuedCtx, cancelQueued := coord.sessions.acquireOperation(context.Background(), "cluster-a", clusterOperationQueue)
	defer coord.sessions.releaseOperation("cluster-a", slot, queued, cancelQueued)
	_, foreground, _, cancelForeground := coord.sessions.acquireOperation(context.Background(), "cluster-a", clusterOperationSupersede)
	defer coord.sessions.releaseOperation("cluster-a", slot, foreground, cancelForeground)
	require.NoError(t, queuedCtx.Err(), "admitted callback must retain its opportunity to check current intent and reconcile")
}

func TestQueuedClusterCallbackRunsAfterSupersessionAndHonorsParentCancellation(t *testing.T) {
	for _, cancelParent := range []bool{false, true} {
		t.Run(fmt.Sprint(cancelParent), func(t *testing.T) {
			coord := &clusterOperationCoordinator{sessions: &clusterSessions{}}
			parent, cancel := context.WithCancel(t.Context())
			defer cancel()
			slot, producer, _, endProducer := coord.sessions.acquireOperation(t.Context(), "cluster-a", clusterOperationSupersede)
			slot.running <- struct{}{}
			ran := false
			finished := make(chan error, 1)
			go func() {
				finished <- coord.runWithAdmission(parent, "cluster-a", func(context.Context) error { ran = true; return nil }, clusterOperationQueue)
			}()
			require.Eventually(t, func() bool { return coord.sessions.activeOperations("cluster-a") == 2 }, time.Second, time.Millisecond)
			_, next, _, endNext := coord.sessions.acquireOperation(t.Context(), "cluster-a", clusterOperationSupersede)
			if cancelParent {
				cancel()
			}
			<-slot.running
			err := <-finished
			coord.sessions.releaseOperation("cluster-a", slot, producer, endProducer)
			coord.sessions.releaseOperation("cluster-a", slot, next, endNext)
			if cancelParent {
				require.ErrorIs(t, err, context.Canceled)
				require.False(t, ran)
			} else {
				require.NoError(t, err)
				require.True(t, ran)
			}
		})
	}
}

// A login helper can go on after it was cancelled. Work that waits for it, and is no longer
// wanted, must not go on waiting too.
func TestCancelledClusterOperationStopsWaitingForTheRunningOne(t *testing.T) {
	coord := &clusterOperationCoordinator{sessions: &clusterSessions{}}
	started, login, loggedIn := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(loggedIn)
		_ = coord.run(context.Background(), "cluster-a", func(context.Context) error { close(started); <-login; return nil })
	}()
	<-started
	defer func() { close(login); <-loggedIn }()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	finished := make(chan error, 1)
	go func() {
		finished <- coord.runWithAdmission(ctx, "cluster-a", func(context.Context) error { return errors.New("ran beside the login") }, clusterOperationWait)
	}()
	require.Eventually(t, func() bool {
		return coord.sessions.activeOperations("cluster-a") == 2
	}, time.Second, time.Millisecond)
	cancel()

	select {
	case err := <-finished:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(2 * time.Second):
		t.Fatal("cancelled work still waits for the login")
	}
}

func TestClusterWorkRequiresAnExplicitIdentity(t *testing.T) {
	coord := &clusterOperationCoordinator{sessions: &clusterSessions{}}
	ran := false
	err := coord.run(t.Context(), "", func(context.Context) error { ran = true; return nil })
	require.ErrorIs(t, err, errOperationRequiresCluster)
	require.False(t, ran)
}
