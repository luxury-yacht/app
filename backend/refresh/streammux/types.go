package streammux

import (
	"errors"
	"sync/atomic"

	"github.com/luxury-yacht/app/backend/internal/errorstatus"
	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/resourcemodel"
)

// ErrFrameTooLarge means no bytes were queued and the connection remains usable.
var ErrFrameTooLarge = errors.New("stream frame too large")

// MessageType represents the message type used for stream requests and updates.
type MessageType string

const (
	MessageTypeWatch     MessageType = "WATCH"
	MessageTypePending   MessageType = "PENDING"
	MessageTypeResult    MessageType = "RESULT"
	MessageTypeCancel    MessageType = "CANCEL"
	MessageTypeAck       MessageType = "ACK"
	MessageTypeError     MessageType = "ERROR"
	MessageTypePoll      MessageType = "POLL"
	MessageTypeHeartbeat MessageType = "HEARTBEAT"
	MessageTypeReset     MessageType = "RESET"
	MessageTypeComplete  MessageType = "COMPLETE"
	MessageTypeAdded     MessageType = "ADDED"
	MessageTypeModified  MessageType = "MODIFIED"
	MessageTypeDeleted   MessageType = "DELETED"
)

// DropReason captures why a subscription was terminated.
type DropReason string

const (
	DropReasonBackpressure DropReason = "backpressure"
	DropReasonClosed       DropReason = "closed"
)

// Source names the clock whose advance produced a doorbell signal, and is the
// canonical taxonomy referenced by a refresh domain's authored sourceClocks
// (see resourcestream.ProjectionDescriptor.SourceClocks, which aliases this
// type). object/metric are used today; event/catalog join as the events and
// catalog streams fold onto this named stream.
type Source string

const (
	SourceObject    Source = "object"
	SourceMetric    Source = "metric"
	SourceEvent     Source = "event"
	SourceCatalog   Source = "catalog"
	SourceAttention Source = "attention"
)

// Signal is the public outcome a doorbell frame carries, formalizing the
// internal MessageType: "changed" means refetch if this source affects the
// query, "reset" means the subscriber missed a change, and "error"
// feeds the terminal-error/diagnostics path.
type Signal string

const (
	SignalChanged Signal = "changed"
	SignalReset   Signal = "reset"
	SignalError   Signal = "error"
)

// ClientMessage is the request envelope sent from named-stream clients.
type ClientMessage struct {
	Type          MessageType `json:"type"`
	QueryID       string      `json:"queryId"`
	ClusterID     string      `json:"clusterId"`
	Domain        string      `json:"domain"`
	Scope         string      `json:"scope"`
	CorrelationID string      `json:"correlationId,omitempty"`
	ChangesOnly   bool        `json:"changesOnly,omitempty"`
	Fresh         bool        `json:"fresh,omitempty"`
}

// ServerMessage is the envelope sent back to named-stream clients.
//
// A result replaces the entire subscribed page. Internal changes carry no data.
type ServerMessage struct {
	CorrelationID   string                     `json:"correlationId,omitempty"`
	QueryID         string                     `json:"queryId,omitempty"`
	Result          *refresh.Snapshot          `json:"result,omitempty"`
	ReadSnapshot    bool                       `json:"readSnapshot,omitempty"`
	Type            MessageType                `json:"type"`
	ClusterID       string                     `json:"clusterId,omitempty"`
	ClusterName     string                     `json:"clusterName,omitempty"`
	Domain          string                     `json:"domain,omitempty"`
	Scope           string                     `json:"scope,omitempty"`
	Source          Source                     `json:"source,omitempty"`
	Version         string                     `json:"version,omitempty"`
	Signal          Signal                     `json:"signal,omitempty"`
	ResourceVersion string                     `json:"resourceVersion,omitempty"`
	Sequence        string                     `json:"sequence,omitempty"`
	Ref             *resourcemodel.ResourceRef `json:"ref,omitempty"`
	Error           string                     `json:"error,omitempty"`
	ErrorDetails    *errorstatus.Status        `json:"errorDetails,omitempty"`
}

// Subscription captures an active stream subscription.
type Subscription struct {
	Domain  string
	Scope   string
	Updates <-chan ServerMessage
	Drops   <-chan DropReason
	Cancel  func()
	finite  atomic.Bool
}

// NeedsFiniteRead stays true for this watch after the transport refuses a page.
// The selector stays observed, but only the snapshot endpoint builds new pages.
func (s *Subscription) NeedsFiniteRead() bool { return s.finite.Load() }
