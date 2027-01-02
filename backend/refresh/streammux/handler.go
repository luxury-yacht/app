package streammux

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/luxury-yacht/app/backend/internal/applog"
	"github.com/luxury-yacht/app/backend/internal/config"
	"github.com/luxury-yacht/app/backend/internal/errorstatus"
	"github.com/luxury-yacht/app/backend/internal/logsources"
	"github.com/luxury-yacht/app/backend/refresh/containerlogsstream"
	"github.com/luxury-yacht/app/backend/refresh/telemetry"
)

// Conn is the transport-neutral JSON stream used by the multiplexer. A bounded
// transport can report ErrFrameTooLarge before enqueueing. Close must interrupt a
// concurrent ReceiveJSON or SendJSON when the host cancels the session.
type Conn interface {
	ReceiveJSON(v interface{}) error
	SendJSON(v interface{}) error
	Close() error
}

// Config captures the dependencies for a named stream multiplexer.
type Config struct {
	WatchQuery         func(context.Context, string, string) (*Subscription, error)
	WatchInputs        func(context.Context, string, string) (*Subscription, error)
	Logger             containerlogsstream.Logger
	Telemetry          *telemetry.Recorder
	ClusterID          string
	ClusterName        string
	StreamName         string
	ResolveClusterName func(clusterID string) string
}

// Handler multiplexes subscriptions over a named Wails stream.
type Handler struct {
	config     Config
	sessionsMu sync.Mutex
	sessions   map[*session]struct{}
	stopped    bool
}

// NewHandler constructs a named-stream multiplexer handler.
func NewHandler(cfg Config) (*Handler, error) {
	if cfg.WatchQuery == nil {
		return nil, errors.New("query watcher is required")
	}
	if cfg.Logger == nil {
		cfg.Logger = applog.Noop
	}
	cfg.Logger = applog.ClusterScoped(cfg.Logger, cfg.ClusterID, cfg.ClusterName)
	if cfg.StreamName == "" {
		return nil, errors.New("stream name is required")
	}
	return &Handler{
		config:   cfg,
		sessions: make(map[*session]struct{}),
	}, nil
}

// Handle serves one Wails named-stream connection until the peer closes it.
func (h *Handler) Handle(conn Conn, ctx context.Context) {
	h.sessionsMu.Lock()
	if h.stopped {
		h.sessionsMu.Unlock()
		_ = conn.Close()
		return
	}

	session := newSession(conn, h.config)
	h.sessions[session] = struct{}{}
	h.sessionsMu.Unlock()

	if h.config.Telemetry != nil {
		h.config.Telemetry.RecordStreamConnect(h.config.StreamName)
		defer h.config.Telemetry.RecordStreamDisconnect(h.config.StreamName)
	}
	defer func() {
		h.sessionsMu.Lock()
		delete(h.sessions, session)
		h.sessionsMu.Unlock()
	}()
	session.run(ctx)
}

// Stop closes every active session and makes this handler generation terminal.
func (h *Handler) Stop() {
	if h == nil {
		return
	}
	h.sessionsMu.Lock()
	h.stopped = true
	sessions := make([]*session, 0, len(h.sessions))
	for active := range h.sessions {
		sessions = append(sessions, active)
	}
	h.sessionsMu.Unlock()
	for _, active := range sessions {
		active.shutdown()
	}
}

// InvalidateClusterSubscriptions ends every active subscription for one
// cluster. Each session emits COMPLETE for the ended scopes, causing clients to
// subscribe again through the current topology.
func (h *Handler) InvalidateClusterSubscriptions(clusterID string) {
	if h == nil || strings.TrimSpace(clusterID) == "" {
		return
	}
	h.sessionsMu.Lock()
	sessions := make([]*session, 0, len(h.sessions))
	for active := range h.sessions {
		sessions = append(sessions, active)
	}
	h.sessionsMu.Unlock()

	for _, active := range sessions {
		active.invalidateClusterSubscriptions(clusterID)
	}
}

type session struct {
	conn   Conn
	config Config

	deliveryMu sync.Mutex // Orders replacement ACKs after the old subscription's final delivery.
	mu         sync.Mutex
	subs       map[string]*sessionSubscription
	outgoing   chan *ServerMessage
	done       chan struct{}
	closeOnce  sync.Once

	signalVersionCounter uint64
}

type sessionSubscription struct {
	correlationID string
	inputsOnly    bool
	sub           *Subscription
	clusterID     string
	clusterName   string
	pending       *ServerMessage // Unsent page in the writer queue, protected by session.mu.
}

func newSession(conn Conn, cfg Config) *session {
	return &session{
		conn:     conn,
		config:   cfg,
		subs:     make(map[string]*sessionSubscription),
		outgoing: make(chan *ServerMessage, config.StreamMuxOutgoingBufferSize),
		done:     make(chan struct{}),
	}
}

func (s *session) run(ctx context.Context) {
	// ReceiveJSON and SendJSON can both be waiting on an idle peer.
	// Closing the transport wakes them even for a changes-only watch.
	stop := context.AfterFunc(ctx, s.shutdown)
	defer stop()
	defer s.shutdown()
	go s.writeLoop()
	s.readLoop(ctx)
}

func (s *session) shutdown() {
	s.closeOnce.Do(func() {
		close(s.done)
		s.mu.Lock()
		for _, sub := range s.subs {
			sub.sub.Cancel()
		}
		s.subs = make(map[string]*sessionSubscription)
		s.mu.Unlock()
		_ = s.conn.Close()
	})
}

func (s *session) invalidateClusterSubscriptions(clusterID string) {
	// A watch that resolved the previous topology must be visible here
	// before we take the list of leases to retire.
	s.deliveryMu.Lock()
	defer s.deliveryMu.Unlock()
	s.mu.Lock()
	retired := make(map[string]*sessionSubscription)
	for key, entry := range s.subs {
		if entry.clusterID == clusterID {
			s.detachLocked(key)
			retired[key] = entry
		}
	}
	s.mu.Unlock()

	// Removing the lease before cancellation fences pages still buffered
	// by its producer. Its forwarder can no longer emit a second COMPLETE.
	for key, entry := range retired {
		entry.sub.Cancel()
		s.enqueue(entry.completion(key, DropReasonClosed))
	}
}

func (s *session) readLoop(ctx context.Context) {
	for {
		var msg ClientMessage
		if err := s.conn.ReceiveJSON(&msg); err != nil {
			if s.doneError() == nil {
				s.config.Logger.Debug(fmt.Sprintf("stream mux connection closed: %v", err), logsources.StreamMux)
			}
			return
		}
		if ctx.Err() != nil || s.doneError() != nil {
			return
		}
		s.queryCommand(ctx, msg)
	}
}

func (s *session) doneError() error {
	select {
	case <-s.done:
		return context.Canceled
	default:
		return nil
	}
}

func (s *session) storeSubscription(key string, sub *Subscription, clusterID, clusterName string) *sessionSubscription {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.doneError() != nil {
		sub.Cancel()
		return nil
	}
	if existing := s.detachLocked(key); existing != nil {
		existing.sub.Cancel()
	}
	entry := &sessionSubscription{
		sub:         sub,
		clusterID:   clusterID,
		clusterName: clusterName,
	}
	s.subs[key] = entry
	return entry
}

func (s *session) detachLocked(key string) *sessionSubscription {
	entry := s.subs[key]
	delete(s.subs, key)
	if entry != nil && entry.pending != nil {
		// Release a queued snapshot even when the writer is blocked on a peer.
		entry.pending.Result = nil
		entry.pending = nil
	}
	return entry
}

func (s *session) forwardSubscription(key string, entry *sessionSubscription) {
	if entry == nil {
		return
	}
	reason := s.forwardSubscriptionUpdates(key, entry)
	s.deliverSubscriptionMessage(key, entry, entry.completion(key, reason), true)
}

func (entry *sessionSubscription) completion(key string, reason DropReason) ServerMessage {
	return ServerMessage{
		Type: MessageTypeComplete, QueryID: key, Domain: entry.sub.Domain, Scope: entry.sub.Scope,
		ClusterID: entry.clusterID, ClusterName: entry.clusterName,
		Error: fmt.Sprintf("subscription ended: %s", reason),
	}
}

func (s *session) forwardSubscriptionUpdates(key string, entry *sessionSubscription) DropReason {
	for {
		select {
		case update, ok := <-entry.sub.Updates:
			if !ok {
				return pendingSubscriptionDropReason(entry.sub.Drops)
			}
			if !s.deliverSubscriptionMessage(key, entry, update, false) {
				return DropReasonClosed
			}
		case dropped, ok := <-entry.sub.Drops:
			if ok {
				return dropped
			}
			return DropReasonClosed
		case <-s.done:
			return DropReasonClosed
		}
	}
}

func pendingSubscriptionDropReason(drops <-chan DropReason) DropReason {
	select {
	case reason, ok := <-drops:
		if ok {
			return reason
		}
	default:
	}
	return DropReasonClosed
}

// A replaced or explicitly cancelled subscription cannot deliver into its successor.
func (s *session) deliverSubscriptionMessage(key string, entry *sessionSubscription, msg ServerMessage, terminal bool) bool {
	s.deliveryMu.Lock()
	defer s.deliveryMu.Unlock()
	s.mu.Lock()
	current := s.subs[key] == entry
	if current && terminal {
		s.detachLocked(key)
	}
	s.mu.Unlock()
	if !current {
		return false
	}
	select {
	case <-s.done:
		return false
	default:
	}
	msg.QueryID = key
	if entry.inputsOnly {
		msg.Result = nil
		msg.Ref = nil
		msg.ResourceVersion = ""
	}
	msg.Domain, msg.Scope = entry.sub.Domain, entry.sub.Scope
	msg.ClusterID, msg.ClusterName = entry.clusterID, entry.clusterName
	if msg.Type == MessageTypeResult || msg.Type == MessageTypeError {
		msg.CorrelationID = entry.correlationID
		entry.correlationID = ""
	}
	s.enqueue(msg)
	return true
}

func (s *session) enqueue(msg ServerMessage) {
	msg = s.prepareOutgoingMessage(msg)
	if isPageUpdate(msg.Type) && s.replacePending(&msg) {
		return
	}
	select {
	case s.outgoing <- &msg:
	default:
		s.handleBackpressure(msg)
	}
}

func isPageUpdate(kind MessageType) bool {
	return kind == MessageTypeResult || kind == MessageTypePending
}

// Reserve one queue position per watch. A complete page supersedes an unsent
// page or recovery notice, keeping the opening request's correlation ID.
func (s *session) replacePending(msg *ServerMessage) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.subs[msg.QueryID]
	if entry == nil {
		return true
	}
	if entry.pending == nil {
		entry.pending = msg
		return false
	}
	if msg.Type == MessageTypeResult {
		if msg.CorrelationID == "" {
			msg.CorrelationID = entry.pending.CorrelationID
		}
		*entry.pending = *msg
	}
	return true
}

// Copy the page under the lock before entering a potentially blocking send.
// A reused query ID must never take a retired subscription's queue position.
func (s *session) takeMessage(queued *ServerMessage) (ServerMessage, *Subscription, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if isPageUpdate(queued.Type) {
		entry := s.subs[queued.QueryID]
		if entry == nil || entry.pending != queued {
			return ServerMessage{}, nil, false
		}
		entry.pending = nil
		return *queued, entry.sub, true
	}
	return *queued, nil, true
}

func (s *session) prepareOutgoingMessage(msg ServerMessage) ServerMessage {
	msg = withSignalEnvelope(msg)
	if strings.TrimSpace(msg.Version) == "" && msg.Source != "" && msg.Signal != "" {
		msg.Version = s.nextSignalVersion(msg.Source)
	}
	return msg
}

func (s *session) nextSignalVersion(source Source) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.signalVersionCounter++
	return fmt.Sprintf("%s:%d", source, s.signalVersionCounter)
}

func (s *session) handleBackpressure(msg ServerMessage) {
	if msg.Type == MessageTypeHeartbeat {
		return
	}
	if s.config.Telemetry != nil {
		s.config.Telemetry.RecordStreamDelivery(s.config.StreamName, 0, 1)
	}
	// A shared queue may contain another cluster's last signal. Disconnecting
	// forces the renderer to rebuild every current page on a fresh connection.
	s.config.Logger.Warn("stream mux: outgoing buffer full, reconnect required", logsources.StreamMux, s.config.ClusterID, s.config.ClusterName)
	s.shutdown()
}

func (s *session) writeLoop() {
	heartbeat := time.NewTicker(config.StreamHeartbeatInterval)
	defer heartbeat.Stop()

	for {
		select {
		case <-s.done:
			return
		case queued := <-s.outgoing:
			msg, sub, ok := s.takeMessage(queued)
			if !ok {
				continue
			}
			if err := s.writeMessage(msg, sub); err != nil {
				return
			}
		case <-heartbeat.C:
			if err := s.writeMessage(ServerMessage{
				Type:        MessageTypeHeartbeat,
				ClusterID:   s.config.ClusterID,
				ClusterName: s.config.ClusterName,
			}, nil); err != nil {
				return
			}
		}
	}
}

func (s *session) writeMessage(msg ServerMessage, sub *Subscription) error {
	if err := s.send(msg, sub); err != nil {
		s.config.Logger.Debug(fmt.Sprintf("stream mux connection closed while sending: %v", err), logsources.StreamMux)
		s.shutdown()
		return err
	}
	return nil
}

// SendJSON already owns encoding and checks the real transport limit. A page
// queued while that send was running must also use the finite path. Keep the
// exact subscription here, since a replacement can already own its query ID.
func (s *session) send(msg ServerMessage, sub *Subscription) error {
	if msg.Result == nil || sub == nil {
		return s.conn.SendJSON(msg)
	}
	if !sub.NeedsFiniteRead() {
		err := s.conn.SendJSON(msg)
		if !errors.Is(err, ErrFrameTooLarge) {
			return err
		}
		sub.finite.Store(true)
	}
	msg.Result = nil
	msg.ReadSnapshot = true
	return s.conn.SendJSON(msg)
}

// clusterNameFor resolves a display name for the given cluster ID.
func (s *session) clusterNameFor(clusterID string) string {
	if clusterID == "" {
		return s.config.ClusterName
	}
	if s.config.ResolveClusterName != nil {
		if resolved := s.config.ResolveClusterName(clusterID); resolved != "" {
			return resolved
		}
	}
	if clusterID == s.config.ClusterID {
		return s.config.ClusterName
	}
	return ""
}

// ErrorMessage is the ERROR frame for err, carrying its status. A Kubernetes
// denial names domain.
func ErrorMessage(domain string, err error) ServerMessage {
	if apierrors.IsForbidden(err) && !errorstatus.IsPermissionDenied(err) {
		err = errorstatus.WrapPermissionDenied(err, domain, "")
	}
	status := errorstatus.Classify(err)
	return ServerMessage{Type: MessageTypeError, Domain: domain, Error: status.Message, ErrorDetails: &status}
}
