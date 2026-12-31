/*
 * backend/refresh/resourcestream/stream_hub.go
 *
 * Owns resource-stream subscription lifecycle and fan-out
 * delivery for Manager without mixing that behavior into object-specific update
 * translation.
 */

package resourcestream

import (
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/luxury-yacht/app/backend/internal/config"
	"github.com/luxury-yacht/app/backend/refresh/livequery"
	"github.com/luxury-yacht/app/backend/refresh/streammux"
	"github.com/luxury-yacht/app/backend/refresh/telemetry"
)

// SubscribeSelector registers a new subscriber for the supplied typed selector.
func (m *Manager) SubscribeSelector(selector StreamSelector) (*Subscription, error) {
	if err := validateStreamSelector(m, selector); err != nil {
		return nil, err
	}
	domain := selector.Domain
	normalized := selector.CanonicalScope()
	// Avoid pre-checking permissions so partial streams can still deliver updates.
	id, sub, err := m.addSubscriber(domain, normalized)
	if err != nil {
		if _, logged := m.loggedRejections.LoadOrStore(err.Error(), struct{}{}); !logged {
			m.logWarn(err.Error())
		}
		if m.telemetry != nil {
			// The failure belongs to the requesting domain, not the shared socket.
			m.telemetry.RecordStreamErrorForLeaf(telemetry.StreamResources, telemetry.DomainLeaf(domain), err)
		}
		return nil, err
	}

	return &Subscription{
		Domain:  domain,
		Scope:   normalized,
		Updates: sub.ch,
		Drops:   sub.drops,
		Cancel:  func() { m.dropSubscriber(domain, normalized, id, sub, DropReasonClosed) },
	}, nil
}

func validateStreamSelector(m *Manager, selector StreamSelector) error {
	if m == nil {
		return errors.New("resource stream not initialised")
	}
	if strings.TrimSpace(selector.ClusterID) == "" {
		return errors.New("cluster id is required")
	}
	if selector.ClusterID != m.clusterMeta.ClusterID {
		return errors.New("cluster mismatch")
	}
	return nil
}

func (m *Manager) addSubscriber(domain, scope string) (uint64, *subscription, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stopped.Load() {
		return 0, nil, errors.New("resource stream stopped")
	}
	domainSubscribers := m.subscribers[domain]
	if domainSubscribers == nil {
		domainSubscribers = make(map[string]map[uint64]*subscription)
		m.subscribers[domain] = domainSubscribers
	}
	subscribers := domainSubscribers[scope]
	if subscribers == nil {
		subscribers = make(map[uint64]*subscription)
		domainSubscribers[scope] = subscribers
		if m.queries == nil {
			m.initQueries()
		}
		key := livequery.Key{Domain: domain, Scope: scope}
		m.observations[key] = m.queries.Observe(key, livequery.Delivery{After: m.AfterFunc, Publish: m.poll})
	}
	if len(subscribers) >= config.ResourceStreamMaxSubscribersPerScope {
		return 0, nil, fmt.Errorf("resource stream subscriber limit reached for %s/%s", domain, scope)
	}
	id := atomic.AddUint64(&m.nextID, 1)
	sub := &subscription{
		ch:      make(chan Update, config.ResourceStreamSubscriberBufferSize),
		drops:   make(chan DropReason, 1),
		created: time.Now(),
	}
	subscribers[id] = sub
	return id, sub, nil
}

// deliverScopes sends the update to every subscriber of the scopes, triggering
// a RESET when subscribers fall behind. Ring has invalidated the domain first.
func (m *Manager) deliverScopes(domain string, scopes []string, update Update) {
	for _, scope := range uniqueScopes(scopes) {
		result := m.broadcastScope(domain, scope, update, nil)
		m.recordBroadcastResult(domain, scope, result)
	}
}

type broadcastResult struct {
	delivered          int
	backpressureResets int
	backpressureDrops  int
	closed             int
}

func (m *Manager) broadcastScope(domain, scope string, update Update, observation *livequery.Observation) broadcastResult {
	var result broadcastResult
	scopedUpdate, items := m.prepareBroadcast(domain, scope, update, observation)
	for _, item := range items {
		sent, closed, reset := m.trySend(item.sub, scopedUpdate)
		switch {
		case closed:
			result.closed++
			go m.dropSubscriber(domain, scope, item.id, item.sub, DropReasonClosed)
		case reset:
			result.backpressureResets++
		case sent:
			result.delivered++
		default:
			result.backpressureDrops++
			go m.dropSubscriber(domain, scope, item.id, item.sub, DropReasonBackpressure)
		}
	}
	return result
}

func (m *Manager) recordBroadcastResult(domain, scope string, result broadcastResult) {
	backpressureEvents := result.backpressureResets + result.backpressureDrops
	if m.telemetry != nil {
		// Attribute deliveries/drops to the resource domain so diagnostics can
		// show one Streams row per domain (sessions/connect stay stream-level).
		m.telemetry.RecordStreamDeliveryForLeaf(telemetry.StreamResources, telemetry.DomainLeaf(domain), result.delivered, backpressureEvents)
		if backpressureEvents > 0 {
			m.telemetry.RecordStreamErrorForLeaf(
				telemetry.StreamResources,
				telemetry.DomainLeaf(domain),
				fmt.Errorf(
					"resource stream backlog reset %d subscriber(s) and dropped %d subscriber(s) for %s/%s",
					result.backpressureResets,
					result.backpressureDrops,
					domain,
					scope,
				),
			)
		}
	}
	if result.closed > 0 {
		m.logInfo(fmt.Sprintf("resource stream: cleaned up %d closed subscribers for %s/%s", result.closed, domain, scope))
	}
}

func (m *Manager) initQueries() {
	m.observations = make(map[livequery.Key]*livequery.Observation)
	if m.queries == nil {
		m.queries = livequery.New()
	}
}

// A retry can be the last notification for a quiet source. Backpressure
// must reset the reader just as it would for a change.
func (m *Manager) poll(obs *livequery.Observation) {
	key := obs.Key
	update := Update{Type: streammux.MessageTypePoll, Domain: key.Domain, ClusterID: m.clusterMeta.ClusterID, ClusterName: m.clusterMeta.ClusterName}
	result := m.broadcastScope(key.Domain, key.Scope, update, obs)
	m.recordBroadcastResult(key.Domain, key.Scope, result)
}
