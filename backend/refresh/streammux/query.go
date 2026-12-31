package streammux

import (
	"context"
	"errors"
	"strings"

	"github.com/luxury-yacht/app/backend/internal/applog"
	"github.com/luxury-yacht/app/backend/internal/errorstatus"
	"github.com/luxury-yacht/app/backend/refresh"
)

// IDs belong to one connection. Even a queued result carries its old ID,
// so a remount with the same parameters cannot accept a late answer.
func (s *session) queryCommand(ctx context.Context, msg ClientMessage) {
	if err := s.applyQueryCommand(ctx, msg); err != nil {
		failed := ErrorMessage(msg.Domain, err)
		failed.CorrelationID = msg.CorrelationID
		failed.ClusterName = s.clusterNameFor(msg.ClusterID)
		failed.QueryID, failed.Scope, failed.ClusterID = msg.QueryID, msg.Scope, msg.ClusterID
		s.enqueue(failed)
	}
}

func (s *session) applyQueryCommand(ctx context.Context, msg ClientMessage) error {
	id, _ := refresh.SplitClusterScope(msg.Scope)
	if strings.TrimSpace(msg.QueryID) == "" || len(msg.QueryID) > 80 || id == "" || id != msg.ClusterID || msg.Domain == "" {
		return errorstatus.BadRequest(errors.New("invalid query identity"))
	}
	if s.config.ClusterID != "" && s.config.ClusterID != id {
		return errorstatus.BadRequest(errors.New("cluster mismatch"))
	}
	s.deliveryMu.Lock()
	defer s.deliveryMu.Unlock()
	if !s.matchesQuery(msg) {
		return errorstatus.BadRequest(errors.New("query target mismatch"))
	}
	switch msg.Type {
	case MessageTypeCancel, MessageTypeRefresh:
		return s.controlQuery(msg.QueryID, msg)
	case MessageTypeWatch:
		return s.startQuery(ctx, msg)
	default:
		return errorstatus.BadRequest(errors.New("unknown query operation"))
	}
}

// A query ID cannot be rebound to a different cluster or page by a second
// WATCH. A detached reader may still send CANCEL after its lease has ended.
func (s *session) matchesQuery(msg ClientMessage) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.subs[msg.QueryID]
	if entry == nil {
		return true
	}
	return entry.clusterID == msg.ClusterID && entry.sub.Scope == msg.Scope && entry.sub.Domain == msg.Domain &&
		(msg.Type != MessageTypeWatch || entry.inputsOnly == msg.ChangesOnly)
}

func (s *session) startQuery(ctx context.Context, msg ClientMessage) error {
	id := msg.ClusterID
	key := msg.QueryID
	watch := s.config.WatchQuery
	if msg.ChangesOnly {
		watch = s.config.WatchInputs
	}
	if watch == nil {
		return errorstatus.BadRequest(errors.New("unsupported watch"))
	}
	ctx = applog.ContextWithOperationID(ctx, msg.CorrelationID)
	if msg.Fresh {
		ctx = refresh.WithCacheBypass(ctx)
	}
	sub, err := watch(ctx, msg.Domain, msg.Scope)
	if err != nil {
		return err
	}
	name := s.clusterNameFor(id)
	entry := s.storeSubscription(key, sub, id, name)
	if entry != nil {
		entry.inputsOnly = msg.ChangesOnly
		entry.correlationID = msg.CorrelationID
		s.enqueue(ServerMessage{Type: MessageTypeAck, QueryID: msg.QueryID, Domain: msg.Domain, Scope: msg.Scope, ClusterID: id, ClusterName: name})
		go s.forwardSubscription(key, entry)
	}
	return nil
}

func (s *session) controlQuery(key string, msg ClientMessage) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.subs[key]
	if entry == nil {
		return nil
	}
	switch msg.Type {
	case MessageTypeCancel:
		delete(s.subs, key)
		entry.sub.Cancel()
	case MessageTypeRefresh:
		if entry.sub.Refresh != nil {
			entry.sub.Refresh()
		}
	}
	return nil
}
