package streammux

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/luxury-yacht/app/backend/internal/applog"
	"github.com/luxury-yacht/app/backend/internal/errorstatus"
	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/stretchr/testify/require"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

type stubConn struct{}

func (stubConn) ReceiveJSON(interface{}) error { return nil }
func (stubConn) SendJSON(interface{}) error    { return nil }
func (stubConn) Close() error                  { return nil }

type blockingConn struct {
	started   chan struct{}
	closed    chan struct{}
	startOnce sync.Once
	closeOnce sync.Once
}

func newBlockingConn() *blockingConn {
	return &blockingConn{started: make(chan struct{}), closed: make(chan struct{})}
}

func (c *blockingConn) ReceiveJSON(interface{}) error {
	c.startOnce.Do(func() { close(c.started) })
	<-c.closed
	return errors.New("stream closed")
}

func (c *blockingConn) SendJSON(interface{}) error { return nil }

func (c *blockingConn) Close() error {
	c.closeOnce.Do(func() { close(c.closed) })
	return nil
}

func TestSessionBackpressureDisconnectsBeforeSilentlyLosingSignals(t *testing.T) {
	s := newSession(stubConn{}, Config{Logger: applog.Noop, StreamName: "resources"})
	s.outgoing = make(chan *ServerMessage, 2)
	s.enqueue(ServerMessage{Type: MessageTypeModified, Domain: "pods", Scope: "namespace:quiet", ClusterID: "cluster-a"})
	s.enqueue(ServerMessage{Type: MessageTypeModified, Domain: "nodes", Scope: "", ClusterID: "cluster-b"})
	s.enqueue(ServerMessage{Type: MessageTypeModified, Domain: "nodes", Scope: "", ClusterID: "cluster-b"})
	select {
	case <-s.done:
	default:
		t.Fatal("overflow must disconnect so every scope reconciles on reconnect")
	}
}

func TestHandlerStopClosesActiveAndFutureSessions(t *testing.T) {
	handler, err := NewHandler(Config{
		WatchQuery: func(context.Context, string, string) (*Subscription, error) { return nil, errors.New("unavailable") }, Logger: applog.Noop, StreamName: "resources",
	})
	if err != nil {
		t.Fatalf("NewHandler returned error: %v", err)
	}
	active := newBlockingConn()
	done := make(chan struct{})
	go func() {
		defer close(done)
		handler.Handle(active, context.Background())
	}()

	select {
	case <-active.started:
	case <-time.After(time.Second):
		t.Fatal("active session did not start")
	}
	handler.Stop()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("active session survived handler teardown")
	}

	future := newBlockingConn()
	handler.Handle(future, context.Background())
	select {
	case <-future.closed:
	default:
		t.Fatal("session started after handler teardown")
	}
}

// A Kubernetes denial from the stream names the subscribed domain, so the
// client blocks streaming for that scope instead of resync-looping.
func TestErrorMessageNamesTheDomainOfAKubernetesDenial(t *testing.T) {
	denied := apierrors.NewForbidden(schema.GroupResource{Resource: "pods"}, "", errors.New("rbac"))

	msg := ErrorMessage("pods", denied)

	if msg.ErrorDetails == nil || msg.ErrorDetails.Reason != errorstatus.ReasonForbidden {
		t.Fatalf("expected a Forbidden status, got %+v", msg.ErrorDetails)
	}
	if msg.ErrorDetails.Details == nil || msg.ErrorDetails.Details.Domain != "pods" {
		t.Fatalf("expected the denial to name domain pods, got %+v", msg.ErrorDetails.Details)
	}
	if msg.Error != denied.Error() {
		t.Fatalf("expected the API message, got %q", msg.Error)
	}
}

type channelConn struct {
	requests  chan ClientMessage
	responses chan ServerMessage
	closed    chan struct{}
	closeOnce sync.Once
}

func (c *channelConn) ReceiveJSON(value interface{}) error {
	select {
	case msg := <-c.requests:
		*value.(*ClientMessage) = msg
		return nil
	case <-c.closed:
		return errors.New("connection closed")
	}
}

func (c *channelConn) SendJSON(value interface{}) error {
	select {
	case c.responses <- value.(ServerMessage):
		return nil
	case <-c.closed:
		return errors.New("connection closed")
	}
}

func (c *channelConn) Close() error {
	c.closeOnce.Do(func() { close(c.closed) })
	return nil
}

func TestSlowWriterSendsOnlyTheLatestUnsentPagePerWatch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		conn := &channelConn{requests: make(chan ClientMessage), responses: make(chan ServerMessage), closed: make(chan struct{})}
		updates := make(map[string]chan ServerMessage)
		watch := func(_ context.Context, domain, scope string) (*Subscription, error) {
			ch := make(chan ServerMessage)
			updates[scope] = ch
			return &Subscription{Domain: domain, Scope: scope, Updates: ch, Cancel: func() { close(ch) }}, nil
		}
		s := newSession(conn, Config{Logger: applog.Noop, WatchQuery: watch})
		defer s.shutdown()
		go s.run(t.Context())
		open := func(id string) {
			conn.requests <- ClientMessage{Type: MessageTypeWatch, Domain: "nodes", ClusterID: id, Scope: id + "|", QueryID: id, CorrelationID: "open-" + id}
			synctest.Wait()
		}
		send := func(id, seq string) {
			updates[id+"|"] <- ServerMessage{Type: MessageTypeResult, Sequence: seq, Result: &refresh.Snapshot{Payload: seq}}
			synctest.Wait()
		}
		// Leave the writer blocked on the first ACK until all deliveries have arrived.
		open("a")
		open("b")
		send("a", "1")
		send("b", "1")
		failed := errorstatus.Classify(context.DeadlineExceeded)
		updates["a|"] <- ServerMessage{Type: MessageTypeResult, Sequence: "2", ErrorDetails: &failed}
		updates["a|"] <- ServerMessage{Type: MessageTypePending}
		send("a", "3")
		for _, id := range []string{"a", "b"} {
			ack := <-conn.responses
			require.Equal(t, MessageTypeAck, ack.Type)
			require.Equal(t, id, ack.QueryID)
		}
		for _, id := range []string{"a", "b"} {
			msg := <-conn.responses
			require.Equal(t, MessageTypeResult, msg.Type)
			require.Equal(t, id, msg.QueryID)
			require.Equal(t, "open-"+id, msg.CorrelationID)
			require.Nil(t, msg.ErrorDetails)
			require.Equal(t, map[string]string{"a": "3", "b": "1"}[id], msg.Result.Payload)
		}
		send("a", "4")
		next := <-conn.responses
		require.Equal(t, "4", next.Sequence)
		require.Empty(t, next.CorrelationID)
	})
}

func TestRetiringAClusterDiscardsItsPageAlreadyWaitingAtTheWriter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		conn := &channelConn{responses: make(chan ServerMessage), closed: make(chan struct{})}
		s := newSession(conn, Config{Logger: applog.Noop})
		defer s.shutdown()
		entry := s.storeSubscription("old", &Subscription{Domain: "nodes", Scope: "a|", Cancel: func() {}}, "a", "")
		require.True(t, s.deliverSubscriptionMessage("old", entry, ServerMessage{Type: MessageTypeResult, Result: &refresh.Snapshot{Payload: "retired"}}, false))
		s.invalidateClusterSubscriptions("a")
		go s.writeLoop()
		msg := <-conn.responses
		require.Equal(t, MessageTypeComplete, msg.Type)
		require.Equal(t, "old", msg.QueryID)
	})
}

// A host can cancel its session while the peer is idle. In particular an
// input watch has no page reader of its own to observe the cancellation.
func TestHostCancellationClosesIdleQuerySessionAndReleasesInputWatch(t *testing.T) {
	released := make(chan struct{})
	watch := func(_ context.Context, domain, scope string) (*Subscription, error) {
		return &Subscription{Domain: domain, Scope: scope, Updates: make(chan ServerMessage), Cancel: sync.OnceFunc(func() { close(released) })}, nil
	}
	handler, err := NewHandler(Config{WatchQuery: watch, WatchInputs: watch, StreamName: "resources"})
	require.NoError(t, err)
	t.Cleanup(handler.Stop)
	conn := &channelConn{requests: make(chan ClientMessage, 1), responses: make(chan ServerMessage, 1), closed: make(chan struct{})}
	conn.requests <- ClientMessage{Type: MessageTypeWatch, QueryID: "cost", Domain: "nodes", Scope: "alpha|", ClusterID: "alpha", ChangesOnly: true}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	returned := make(chan struct{})
	go func() { defer close(returned); handler.Handle(conn, ctx) }()
	select {
	case reply := <-conn.responses:
		require.Equal(t, MessageTypeAck, reply.Type)
	case <-time.After(time.Second):
		t.Fatal("missing input watch acknowledgement")
	}
	cancel()
	select {
	case <-returned:
		select {
		case <-conn.closed:
		default:
			t.Fatal("host returned without closing the connection")
		}
	case <-time.After(time.Second):
		t.Fatal("session still waiting for a peer message after host cancellation")
	}
	select {
	case <-released:
	default:
		t.Fatal("input lease survived the host session")
	}
}

func TestClosedSubscriptionAlwaysNotifiesClient(t *testing.T) {
	missing := 0
	for i := 0; i < 100; i++ {
		s := newSession(stubConn{}, Config{Logger: applog.Noop, StreamName: "resources"})
		updates := make(chan ServerMessage)
		drops := make(chan DropReason, 1)
		drops <- DropReasonClosed
		close(drops)
		close(updates)
		s.subs["test"] = &sessionSubscription{sub: &Subscription{Domain: "pods", Scope: "namespace:default", Updates: updates, Drops: drops, Cancel: func() {}}, clusterID: "cluster-a"}
		s.forwardSubscription("test", s.subs["test"])
		if len(s.outgoing) == 0 {
			missing++
		}
	}
	if missing != 0 {
		t.Fatalf("%d/100 closed subscriptions emitted no COMPLETE frame", missing)
	}
}

func TestForwardSubscriptionPreservesCompletionReason(t *testing.T) {
	closed := make(chan DropReason)
	close(closed)
	queued := make(chan DropReason, 1)
	queued <- DropReasonBackpressure
	close(queued)
	for _, test := range []struct {
		name  string
		drops <-chan DropReason
		want  DropReason
	}{
		{name: "absent", want: DropReasonClosed},
		{name: "open without reason", drops: make(chan DropReason), want: DropReasonClosed},
		{name: "closed without reason", drops: closed, want: DropReasonClosed},
		{name: "queued reason", drops: queued, want: DropReasonBackpressure},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := newSession(stubConn{}, Config{Logger: applog.Noop})
			updates := make(chan ServerMessage)
			close(updates)
			entry := s.storeSubscription("key", &Subscription{
				Domain: "pods", Updates: updates, Drops: test.drops, Cancel: func() {},
			}, "cluster-a", "")
			s.forwardSubscription("key", entry)
			if len(s.outgoing) != 1 {
				t.Fatalf("expected one completion, got %d messages", len(s.outgoing))
			}
			msg := <-s.outgoing
			if msg.Type != MessageTypeComplete || msg.Error != "subscription ended: "+string(test.want) {
				t.Fatalf("completion lost the drop reason: %+v", msg)
			}
		})
	}
}

func TestOldSubscriptionCannotDeliverIntoReplacement(t *testing.T) {
	s := newSession(stubConn{}, Config{Logger: applog.Noop, StreamName: "resources"})
	updates := make(chan ServerMessage)
	drops := make(chan DropReason, 1)
	drops <- DropReasonClosed
	close(drops)
	close(updates)
	old := s.storeSubscription("key", &Subscription{Domain: "pods", Updates: updates, Drops: drops, Cancel: func() {}}, "cluster-a", "")
	next := s.storeSubscription("key", &Subscription{Domain: "pods", Cancel: func() {}}, "cluster-a", "")
	s.forwardSubscription("key", old)
	if len(s.outgoing) != 0 {
		t.Fatal("old completion reached the replacement")
	}
	if s.subs["key"] != next {
		t.Fatal("old completion removed the replacement")
	}
	if s.deliverSubscriptionMessage("key", old, ServerMessage{Type: MessageTypeModified}, false) {
		t.Fatal("old data reached the replacement")
	}
}

func TestLateSubscriptionCannotOutliveSessionShutdown(t *testing.T) {
	s := newSession(stubConn{}, Config{Logger: applog.Noop})
	s.shutdown()
	canceled := false
	entry := s.storeSubscription("late", &Subscription{Cancel: func() { canceled = true }}, "cluster-a", "Alpha")
	if entry != nil || !canceled || len(s.subs) != 0 {
		t.Fatal("late subscription survived a closed session")
	}
}

func TestInvalidCommandPreservesCorrelationAndCannotCreateAQuery(t *testing.T) {
	s := newSession(stubConn{}, Config{Logger: applog.Noop, WatchQuery: func(context.Context, string, string) (*Subscription, error) {
		t.Fatal("invalid command acquired query demand")
		return nil, nil
	}})
	for _, msg := range []ClientMessage{
		{Type: MessageTypeWatch, Domain: "pods", ClusterID: "alpha", Scope: "alpha|namespace:dev"},
		{Type: MessageTypeCancel, Domain: "pods", ClusterID: "alpha", Scope: "alpha|namespace:dev"},
		{Type: MessageTypeCancel, Domain: "pods", QueryID: "q", ClusterID: "alpha", Scope: "beta|namespace:dev"},
		{Type: "REFRESH", Domain: "pods", QueryID: "q", ClusterID: "alpha", Scope: "alpha|namespace:dev"},
		{Type: "REQUEST", Domain: "pods", QueryID: "q", ClusterID: "alpha", Scope: "alpha|namespace:dev"},
	} {
		msg.CorrelationID = "operation"
		s.queryCommand(t.Context(), msg)
		select {
		case failed := <-s.outgoing:
			if failed.CorrelationID != "operation" || failed.QueryID != msg.QueryID || failed.Scope != msg.Scope || failed.ClusterID != msg.ClusterID || failed.ErrorDetails == nil || failed.ErrorDetails.Reason != errorstatus.ReasonBadRequest {
				t.Errorf("invalid command %q lost its identity or rejection: %+v", msg.Type, failed)
			}
		default:
			t.Errorf("invalid command %q went unanswered", msg.Type)
		}
	}
}

func TestWatchRequiresExactIdentityForOpeningAndCancelling(t *testing.T) {
	const cluster = "prod,eu.yaml:ctx"
	stopped := make(chan struct{})
	updates := make(chan ServerMessage, 1)
	watch := func(ctx context.Context, domain, scope string) (*Subscription, error) {
		if domain != "nodes" {
			return nil, errorstatus.NewPermissionDenied(domain, "core/pods")
		}
		updates <- ServerMessage{Type: MessageTypeResult, Sequence: "1", Result: &refresh.Snapshot{Domain: domain, Scope: scope}}
		return &Subscription{Domain: domain, Scope: scope, Updates: updates, Cancel: sync.OnceFunc(func() { close(stopped); close(updates) })}, nil
	}
	handler, err := NewHandler(Config{WatchQuery: watch, StreamName: "resources"})
	require.NoError(t, err)
	conn := &channelConn{requests: make(chan ClientMessage, 8), responses: make(chan ServerMessage, 8), closed: make(chan struct{})}
	done := make(chan struct{})
	go func() { defer close(done); handler.Handle(conn, t.Context()) }()
	t.Cleanup(func() {
		handler.Stop()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Error("session survived close")
		}
	})
	read := func() ServerMessage {
		t.Helper()
		select {
		case msg := <-conn.responses:
			return msg
		case <-time.After(time.Second):
			t.Fatal("stalled response")
		}
		return ServerMessage{}
	}
	request := ClientMessage{Type: MessageTypeWatch, ClusterID: cluster, Scope: cluster + "|", Domain: "nodes", QueryID: "one", CorrelationID: "first"}
	conn.requests <- request
	for _, kind := range []MessageType{MessageTypeAck, MessageTypeResult, MessageTypeResult} {
		msg := read()
		require.Equal(t, kind, msg.Type)
		require.Equal(t, request.QueryID, msg.QueryID)
		require.Equal(t, cluster, msg.ClusterID)
		require.Equal(t, request.Scope, msg.Scope)
		if msg.Sequence == "1" {
			require.Equal(t, "first", msg.CorrelationID)
			updates <- ServerMessage{Type: MessageTypeResult, Sequence: "2", Result: &refresh.Snapshot{Domain: request.Domain, Scope: request.Scope}}
		} else {
			require.Empty(t, msg.CorrelationID)
		}
	}
	for _, kind := range []MessageType{MessageTypeWatch, MessageTypeCancel} {
		peer := request
		peer.Type, peer.ClusterID, peer.Scope = kind, "other", "other|"
		conn.requests <- peer
		response := read()
		require.NotNil(t, response.ErrorDetails)
		require.Equal(t, errorstatus.ReasonBadRequest, response.ErrorDetails.Reason)
	}
	select {
	case <-stopped:
		t.Fatal("foreign cancel retired a live page")
	default:
	}
	request.Type = MessageTypeCancel
	conn.requests <- request
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("cancel did not release the watch")
	}
	request.Type, request.QueryID, request.Domain, request.Scope = MessageTypeWatch, "two", "pods", cluster+"|namespace:dev"
	conn.requests <- request
	denial := read()
	require.Equal(t, "two", denial.QueryID)
	require.Equal(t, "core/pods", denial.ErrorDetails.Details.Resource)
	require.Equal(t, "pods", denial.ErrorDetails.Details.Domain)
}

func TestRetirementFencesBufferedPagesBeforeTheProducerFinishes(t *testing.T) {
	s := newSession(stubConn{}, Config{Logger: applog.Noop})
	t.Cleanup(s.shutdown)
	updates := make(chan ServerMessage, 1)
	updates <- ServerMessage{Type: MessageTypeResult, Sequence: "1"}
	old := s.storeSubscription("old", &Subscription{Domain: "nodes", Scope: "alpha|", Updates: updates, Cancel: func() { close(updates) }}, "alpha", "")
	peer := s.storeSubscription("peer", &Subscription{Domain: "nodes", Scope: "beta|", Cancel: func() {}}, "beta", "")
	s.invalidateClusterSubscriptions("alpha")
	// The old producer still had a page queued at the time of cancellation.
	s.forwardSubscription("old", old)
	require.True(t, s.deliverSubscriptionMessage("peer", peer, ServerMessage{Type: MessageTypeResult}, false))
	require.Len(t, s.outgoing, 2)
	retired := <-s.outgoing
	require.Equal(t, MessageTypeComplete, retired.Type)
	require.Equal(t, "old", retired.QueryID)
	require.Equal(t, "alpha|", retired.Scope)
	require.Equal(t, "peer", (<-s.outgoing).QueryID)
}

func TestClusterRetirementCannotMissAWatchOpeningOnTheOldGeneration(t *testing.T) {
	entered := make(chan struct{})
	ready := make(chan struct{})
	updates := make(chan ServerMessage)
	s := newSession(stubConn{}, Config{Logger: applog.Noop, WatchQuery: func(ctx context.Context, name, scope string) (*Subscription, error) {
		close(entered)
		<-ready
		return &Subscription{Domain: name, Scope: scope, Updates: updates, Cancel: sync.OnceFunc(func() { close(updates) })}, nil
	}})
	t.Cleanup(s.shutdown)
	go s.queryCommand(t.Context(), ClientMessage{Type: MessageTypeWatch, ClusterID: "alpha", Scope: "alpha|", Domain: "nodes", QueryID: "old"})
	<-entered
	go s.invalidateClusterSubscriptions("alpha")
	close(ready)
	for _, kind := range []MessageType{MessageTypeAck, MessageTypeComplete} {
		select {
		case msg := <-s.outgoing:
			require.Equal(t, kind, msg.Type)
			require.Equal(t, "old", msg.QueryID)
		case <-time.After(time.Second):
			t.Fatal("retired generation retained a watch")
		}
	}
}
