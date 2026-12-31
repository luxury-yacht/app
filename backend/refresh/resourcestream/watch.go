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
	policy, _ := domain.LookupPolicy(name)
	run, cancel := context.WithCancel(ctx)
	q := &queryWatch{builder: builder, changes: changes, timeout: time.Duration(max(1, policy.Timing.Timeout)) * time.Second,
		target: Update{Type: streammux.MessageTypeResult, Domain: name, ClusterID: parsed.ClusterID, Scope: scope},
		out:    make(chan Update, 1), manual: make(chan struct{}, 1)}
	drops := make(chan DropReason, 1)
	go func() {
		defer cancel()
		defer changes.Cancel()
		defer close(q.out)
		defer close(drops)
		q.run(run)
		drops <- DropReasonClosed
	}()
	return &Subscription{Domain: name, Scope: scope, Updates: q.out, Drops: drops, Cancel: cancel, Refresh: q.refresh}, nil
}

type queryWatch struct {
	builder  refresh.SnapshotBuilder
	changes  *Subscription
	timeout  time.Duration
	target   Update
	out      chan Update
	manual   chan struct{}
	sequence uint64
	delay    time.Duration
	failed   bool
	denied   bool
}

func (q *queryWatch) refresh() {
	select {
	case q.manual <- struct{}{}:
	default:
	}
}

type pageAnswer struct {
	result *refresh.Snapshot
	err    error
}

func (q *queryWatch) read(ctx context.Context, manual bool) <-chan pageAnswer {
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
		request, cancel := context.WithTimeout(ctx, q.timeout)
		defer cancel()
		if manual {
			request = refresh.WithCacheBypass(request)
		}
		result, err := q.builder.Build(request, q.target.Domain, q.target.Scope)
		ch <- pageAnswer{result, err}
	}()
	return ch
}

func (q *queryWatch) run(ctx context.Context) {
	var retry <-chan time.Time
	answer := q.read(ctx, refresh.HasCacheBypass(ctx))
	ctx = refresh.WithCachePolicy(ctx, false)
	for {
		select {
		case <-ctx.Done():
			return
		case <-q.changes.Drops:
			return
		case result := <-answer:
			answer = nil
			retry = q.publish(result)
		case <-retry:
			retry = nil
			answer = q.read(ctx, false)
		case <-whenIdle(q.manual, answer):
			retry = nil
			answer = q.read(ctx, true)
		case _, ok := <-whenIdle(q.changes.Updates, answer):
			if !ok {
				return
			}
			retry = nil
			// Each result replaces the entire page, so a burst costs one read.
			q.drain()
			// Source changes cannot restore access. A deliberate refresh or a
			// new permission generation must admit this reader again.
			if !q.denied {
				answer = q.read(ctx, false)
			}
		}
	}
}

// Leave signals queued during the read so one that overtakes the build
// always triggers a follow-up. The manager turns overflow into a reset.
func whenIdle[T any](input <-chan T, reading <-chan pageAnswer) <-chan T {
	if reading != nil {
		return nil
	}
	return input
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
	q.sequence++
	msg.Sequence = strconv.FormatUint(q.sequence, 10)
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
	// A slow window needs the latest complete answer, never a partial delta.
	select {
	case <-q.out:
	default:
	}
	q.out <- msg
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
