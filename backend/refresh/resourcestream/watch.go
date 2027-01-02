package resourcestream

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/luxury-yacht/app/backend/internal/errorstatus"
	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/domain"
	"github.com/luxury-yacht/app/backend/refresh/livequery"
	"github.com/luxury-yacht/app/backend/refresh/snapshot"
	"github.com/luxury-yacht/app/backend/refresh/streammux"
)

// WatchQuery binds the exact page and its invalidations to the same generation.
// The manager observes the base selector before the first build starts. Readers
// share the service's access-checked builds but each keeps its own delivery slot.
func (m *Manager) WatchQuery(ctx context.Context, builder refresh.SnapshotBuilder, name, scope string) (*Subscription, error) {
	parsed, err := domain.ParseDomainScope(name, scope)
	if err != nil {
		return nil, errorstatus.BadRequest(err)
	}
	if parsed.ClusterID != m.clusterMeta.ClusterID || parsed.String() != scope {
		return nil, errorstatus.BadRequest(errors.New("invalid query scope"))
	}
	if builder == nil {
		return nil, errorstatus.ClusterNotReady(errors.New("query service unavailable"))
	}
	key := (livequery.Request{Domain: name, Scope: scope}).SelectorKey()
	selector, err := ParseStreamSelector(parsed.ClusterID, name, key.Scope)
	if err != nil {
		return nil, errorstatus.BadRequest(err)
	}
	changes, err := m.SubscribeSelector(selector)
	if err != nil {
		return nil, err
	}
	run, cancel := context.WithCancel(livequery.WithReadTimeout(ctx, name))
	q := &queryWatch{builder: builder, changes: changes,
		target: Update{Type: streammux.MessageTypeResult, Domain: name, ClusterID: parsed.ClusterID, Scope: scope},
		out:    make(chan Update, 1)}
	drops := make(chan DropReason, 1)
	sub := &Subscription{Domain: name, Scope: scope, Updates: q.out, Drops: drops, Cancel: cancel}
	releaseQuery := m.telemetry.TrackResourceQuery(name)
	go func() {
		defer releaseQuery()
		defer cancel()
		defer changes.Cancel()
		defer close(q.out)
		defer close(drops)
		q.run(run, sub)
		drops <- DropReasonClosed
	}()
	return sub, nil
}

type queryWatch struct {
	builder  refresh.SnapshotBuilder
	changes  *Subscription
	target   Update
	out      chan Update
	sequence uint64
	delay    time.Duration
	failed   bool
	denied   bool
}

type pageAnswer struct {
	result *refresh.Snapshot
	err    error
}

func (q *queryWatch) read(ctx context.Context) <-chan pageAnswer {
	if q.failed {
		msg := q.target
		msg.Type = streammux.MessageTypePending
		select {
		case q.out <- msg:
		default:
		}
	}
	ch := make(chan pageAnswer, 1)
	go func() {
		result, err := refresh.ReadAcrossClusterChange(ctx, func() (*refresh.Snapshot, error) {
			return q.builder.Build(ctx, q.target.Domain, q.target.Scope)
		})
		ch <- pageAnswer{result, err}
	}()
	return ch
}

func (q *queryWatch) nextPage(ctx context.Context) (pageAnswer, bool) {
	select {
	case <-ctx.Done():
		return pageAnswer{}, false
	case <-q.changes.Drops:
		return pageAnswer{}, false
	case result := <-q.read(ctx):
		return result, ctx.Err() == nil
	}
}

func (q *queryWatch) run(ctx context.Context, sub *Subscription) {
	for {
		result, ok := q.nextPage(ctx)
		if !ok {
			return
		}
		// A failed build has not supplied the requested fresh page.
		if result.err == nil && refresh.HasCacheBypass(ctx) {
			ctx = refresh.WithCachePolicy(ctx, false)
		}
		if !q.waitForRead(ctx, q.publish(result)) {
			return
		}
		// Drain before starting the read. Changes during it remain queued
		// and trigger a trailing read even when the source then goes quiet.
		q.drain()
		if sub.NeedsFiniteRead() {
			q.signalChanges(ctx)
			return
		}
	}
}

// Keep batching changes on the same observed selector. The renderer now
// reads the page through the snapshot handler, including permission checks.
func (q *queryWatch) signalChanges(ctx context.Context) {
	msg := q.target
	msg.ReadSnapshot = true
	for {
		q.send(msg)
		if !q.waitForRead(ctx, nil) {
			return
		}
		q.drain()
	}
}

// A fixed window from the first change limits rebuilds without starving a
// busy page. Initial reads, periodic ticks and scheduled retries need no delay.
const queryBatchWindow = 150 * time.Millisecond

func (q *queryWatch) waitForRead(ctx context.Context, retry <-chan time.Time) bool {
	var batch <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			return false
		case <-q.changes.Drops:
			return false
		case <-retry:
			return true
		case <-batch:
			return true
		case change, ok := <-q.changes.Updates:
			switch {
			case !ok:
				return false
			case q.denied:
				// Only an explicit refresh or a new access generation can
				// admit this reader again.
				continue
			case change.Type == streammux.MessageTypePoll:
				return true
			case batch == nil:
				batch = time.After(queryBatchWindow)
			}
		}
	}
}

func (q *queryWatch) drain() {
	for range len(q.changes.Updates) {
		select {
		case <-q.changes.Updates:
		default:
			return
		}
	}
}

func (q *queryWatch) publish(answer pageAnswer) <-chan time.Time {
	msg := q.target
	if answer.result != nil {
		// Builders may describe the selector rather than a particular page. Never
		// mutate a shared snapshot when attaching its wire address.
		page := *answer.result
		page.Scope = msg.Scope
		msg.Result = &page
	}
	q.failed = answer.err != nil
	q.denied = false
	if answer.err != nil {
		status := errorstatus.Classify(answer.err)
		q.denied = status.Reason == errorstatus.ReasonForbidden
		msg.ErrorDetails = &status
		msg.Error = status.Message
		msg.Result = nil
	}
	q.send(msg)
	if msg.Result != nil {
		if catalog, ok := msg.Result.Payload.(snapshot.CatalogSnapshot); ok && catalog.Loading {
			return time.After(time.Second)
		}
	}
	if answer.err == nil || !livequery.Recoverable(answer.err) || livequery.RetryScheduled(answer.err) {
		q.delay = 0
		return nil
	}
	// A request can fail the readiness gate before reaching the shared engine.
	q.delay = min(time.Minute, max(time.Second, q.delay*2))
	return time.After(q.delay)
}

func (q *queryWatch) send(msg Update) {
	q.sequence++
	msg.Sequence = strconv.FormatUint(q.sequence, 10)
	// A slow window needs only the newest complete answer or notification.
	select {
	case <-q.out:
	default:
	}
	q.out <- msg
}
