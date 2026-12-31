package backend

import (
	"context"
	"errors"
	"sync"

	"github.com/luxury-yacht/app/backend/internal/config"
)

// clusterOperationCoordinator enforces one in-flight operation per cluster ID.
// Foreground operations cancel older work; queued callbacks preserve their producer.
type clusterOperationCoordinator struct {
	mu    sync.Mutex
	slots map[string]*clusterOperationSlot
}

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

func newClusterOperationCoordinator() *clusterOperationCoordinator {
	return &clusterOperationCoordinator{
		slots: make(map[string]*clusterOperationSlot),
	}
}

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
	if clusterID == "" {
		return fn(parent)
	}
	if parent == nil {
		parent = context.Background()
	}

	slot, token, opCtx, cancel := c.begin(parent, clusterID, admission)
	if slot == nil {
		return parent.Err()
	}
	defer c.end(clusterID, slot, token, cancel)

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

func (c *clusterOperationCoordinator) begin(
	parent context.Context,
	clusterID string,
	admission clusterOperationAdmission,
) (*clusterOperationSlot, uint64, context.Context, context.CancelFunc) {
	c.mu.Lock()
	defer c.mu.Unlock()

	// Work that is cancelled already must not end the work that replaced it.
	if parent.Err() != nil {
		return nil, 0, nil, nil
	}
	slot := c.slots[clusterID]
	if slot == nil {
		slot = &clusterOperationSlot{running: make(chan struct{}, 1), cancels: make(map[uint64]clusterOperationCancellation)}
		c.slots[clusterID] = slot
	}

	if len(slot.cancels) > 0 && admission == clusterOperationSkipBusy {
		return nil, 0, nil, nil
	}
	if admission == clusterOperationSupersede {
		for _, operation := range slot.cancels {
			if operation.admission != clusterOperationQueue {
				operation.cancel()
			}
		}
	}

	slot.token++
	token := slot.token
	opCtx, cancel := context.WithCancel(parent)
	slot.cancels[token] = clusterOperationCancellation{cancel: cancel, admission: admission}
	return slot, token, opCtx, cancel
}

// endAll cancels everything that runs or waits for the cluster, queued work too.
func (c *clusterOperationCoordinator) endAll(clusterID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if slot := c.slots[clusterID]; slot != nil {
		for _, operation := range slot.cancels {
			operation.cancel()
		}
	}
}

func (c *clusterOperationCoordinator) end(
	clusterID string,
	slot *clusterOperationSlot,
	token uint64,
	cancel context.CancelFunc,
) {
	cancel()

	c.mu.Lock()
	defer c.mu.Unlock()

	if c.slots[clusterID] != slot {
		return
	}
	delete(slot.cancels, token)
}

// endClusterOperations ends the work for a closed tab. Reopening it would otherwise
// wait for work that no longer has a use.
func (m *ClusterRuntimeManager) endClusterOperations(clusterID string) {
	if m != nil && m.clusterOps != nil {
		m.clusterOps.endAll(clusterID)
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

type untimedOperationKey struct{}

// clusterOperationCancelled reports whether closing the tab, or newer work for the
// cluster, has ended the operation. A context keeps its first error, so once the time
// of the operation is up its own no longer tells.
func clusterOperationCancelled(ctx context.Context) bool {
	if untimed, ok := ctx.Value(untimedOperationKey{}).(context.Context); ok {
		ctx = untimed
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
		opCtx, cancel := context.WithTimeout(context.WithValue(opCtx, untimedOperationKey{}, opCtx), config.ClusterOperationTimeout)
		defer cancel()
		return fn(opCtx)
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
