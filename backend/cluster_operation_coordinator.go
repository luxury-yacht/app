package backend

import (
	"context"
	"errors"
	"strings"

	"github.com/luxury-yacht/app/backend/internal/config"
)

// clusterOperationCoordinator enforces one in-flight operation per cluster ID.
// Foreground operations cancel older work; queued callbacks preserve their producer.
type clusterOperationCoordinator struct {
	sessions *clusterSessions
}

var errOperationRequiresCluster = errors.New("cluster work requires a cluster ID")

type clusterOperationSlot struct {
	// running holds a value while an operation runs. It is a channel and not a mutex, so that
	// an operation that is cancelled stops waiting for it.
	running chan struct{}
	cancels map[uint64]clusterOperationCancellation
	token   uint64
}

type clusterOperationCancellation struct {
	cancel    context.CancelFunc
	admission clusterOperationAdmission
}

type clusterOperationAdmission uint8

const (
	// clusterOperationSupersede ends older work, except queued callbacks.
	clusterOperationSupersede clusterOperationAdmission = iota
	// clusterOperationWait waits for older work. Newer foreground work ends it.
	clusterOperationWait
	// clusterOperationSkipBusy does nothing while the cluster has other work.
	clusterOperationSkipBusy
	// clusterOperationQueue waits for older work. Only closing the tab ends it.
	clusterOperationQueue
)

// run gives foreground operations priority over older work for the same cluster.
func (c *clusterOperationCoordinator) run(parent context.Context, clusterID string, fn func(context.Context) error) error {
	return c.runWithAdmission(parent, clusterID, fn, clusterOperationSupersede)
}

// runWhenIdle skips a busy cluster. The periodic caller retains retry ownership.
func (c *clusterOperationCoordinator) runWhenIdle(parent context.Context, clusterID string, fn func(context.Context) error) error {
	return c.runWithAdmission(parent, clusterID, fn, clusterOperationSkipBusy)
}

func (c *clusterOperationCoordinator) runWithAdmission(parent context.Context, clusterID string, fn func(context.Context) error, admission clusterOperationAdmission) error {
	if fn == nil {
		return nil
	}
	if strings.TrimSpace(clusterID) == "" {
		return errOperationRequiresCluster
	}
	if parent == nil {
		parent = context.Background()
	}

	slot, token, opCtx, cancel := c.sessions.acquireOperation(parent, clusterID, admission)
	if slot == nil {
		return parent.Err()
	}
	defer c.sessions.releaseOperation(clusterID, slot, token, cancel)

	select {
	case slot.running <- struct{}{}:
	case <-opCtx.Done():
		return opCtx.Err()
	}
	defer func() { <-slot.running }()

	// Both can be ready at once.
	if opCtx.Err() != nil {
		return opCtx.Err()
	}
	return fn(opCtx)
}

// endClusterOperations ends the work for a closed tab. Reopening it would otherwise
// wait for work that no longer has a use.
func (m *ClusterRuntimeManager) endClusterOperations(clusterID string) {
	if m != nil && m.clusterOps != nil {
		m.sessions.cancelOperations(clusterID)
	}
}

func (m *ClusterRuntimeManager) runClusterOperation(ctx context.Context, clusterID string, fn func(context.Context) error) error {
	return m.runClusterOperationWithAdmission(ctx, clusterID, fn, clusterOperationSupersede)
}

// The step after a client build is not newer than work that began in between, such
// as a kubeconfig edit. It waits, and then finds out whether it is still needed.
func (m *ClusterRuntimeManager) runWaitingClusterOperation(ctx context.Context, clusterID string, fn func(context.Context) error) error {
	return m.runClusterOperationWithAdmission(ctx, clusterID, fn, clusterOperationWait)
}

func (m *ClusterRuntimeManager) runBackgroundClusterOperation(ctx context.Context, clusterID string, fn func(context.Context) error) error {
	return m.runClusterOperationWithAdmission(ctx, clusterID, fn, clusterOperationSkipBusy)
}

// Auth callbacks originate inside client construction. Queue their dependent
// work until that client is installed instead of cancelling its producer.
func (m *ClusterRuntimeManager) runQueuedClusterOperation(ctx context.Context, clusterID string, fn func(context.Context) error) error {
	return m.runClusterOperationWithAdmission(ctx, clusterID, fn, clusterOperationQueue)
}

type operationCancellationKey struct{}

// clusterOperationCancelled reports whether closing the tab, or newer work for the
// cluster, has ended the operation. A context keeps its first error, so once the time
// of the operation is up its own no longer tells.
func clusterOperationCancelled(ctx context.Context) bool {
	if cancelled, ok := ctx.Value(operationCancellationKey{}).(func() bool); ok {
		return cancelled()
	}
	return errors.Is(ctx.Err(), context.Canceled)
}

func (m *ClusterRuntimeManager) runClusterOperationWithAdmission(ctx context.Context, clusterID string, fn func(context.Context) error, admission clusterOperationAdmission) error {
	if fn == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	// The limit covers the work, not the wait for another operation on the
	// cluster: queued work that expired while waiting would never run.
	limited := func(opCtx context.Context) error {
		// A selection's cancellation signal closes synchronously, but Go can
		// relay it to opCtx later. Check both owners when committing work.
		cancelled := func() bool {
			return errors.Is(ctx.Err(), context.Canceled) || errors.Is(opCtx.Err(), context.Canceled)
		}
		timed, cancel := context.WithTimeout(context.WithValue(opCtx, operationCancellationKey{}, cancelled), config.ClusterOperationTimeout)
		defer cancel()
		return fn(timed)
	}

	var err error
	if m == nil || m.clusterOps == nil {
		err = limited(ctx)
	} else {
		err = m.clusterOps.runWithAdmission(ctx, clusterID, limited, admission)
	}
	if errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}
