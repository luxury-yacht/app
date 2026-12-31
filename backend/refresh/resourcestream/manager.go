/*
 * backend/refresh/resourcestream/manager.go
 *
 * The cluster generation's doorbell and named-stream hub. Producers ring it
 * after their stores apply a change (docs/architecture/data-freshness.md,
 * "Signals and source clocks"); subscription fan-out lives in stream_hub.go.
 */

package resourcestream

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/luxury-yacht/app/backend/internal/applog"
	"github.com/luxury-yacht/app/backend/internal/logsources"
	"github.com/luxury-yacht/app/backend/refresh/containerlogsstream"
	"github.com/luxury-yacht/app/backend/refresh/doorbell"
	"github.com/luxury-yacht/app/backend/refresh/livequery"

	"github.com/luxury-yacht/app/backend/refresh/snapshot"
	"github.com/luxury-yacht/app/backend/refresh/telemetry"
)

const (
	domainPods                 = "pods"
	domainWorkloads            = "namespace-workloads"
	domainNamespaceConfig      = "namespace-config"
	domainNamespaceNetwork     = "namespace-network"
	domainNamespaceRBAC        = "namespace-rbac"
	domainNamespaceHelm        = "namespace-helm"
	domainNamespaceAutoscaling = "namespace-autoscaling"
	domainNamespaceQuotas      = "namespace-quotas"
	domainNamespaceStorage     = "namespace-storage"
	// Cluster-scoped domains stream resources without namespace scopes.
	domainClusterRBAC     = "cluster-rbac"
	domainClusterStorage  = "cluster-storage"
	domainClusterConfig   = "cluster-config"
	domainNodes           = "nodes"
	domainCatalog         = "catalog"
	domainClusterEvents   = "cluster-events"
	domainNamespaceEvents = "namespace-events"
	// domainNamespaces is the namespace-list doorbell domain: signal-only, no
	// projected rows — namespace object changes and workload-presence flips
	// tell the frontend to refetch the namespaces snapshot.
	domainNamespaces = "namespaces"
	// domainNamespaceMetrics is the namespace-list metric doorbell domain:
	// signal-only, no projected rows. A successful metrics collection tells a
	// visible namespace surface to refetch its metric-only snapshot.
	domainNamespaceMetrics = "namespace-metrics"
	// domainObjectEvents is the per-object events doorbell domain: signal-only,
	// no projected rows — an event for a panel's object tells the frontend to
	// refetch that object's events snapshot.
	domainObjectEvents = "object-events"
	// domainClusterOverview is the overview's metric doorbell domain:
	// signal-only, no projected rows — a successful metrics collection tells
	// the frontend to refetch the overview snapshot so live usage appears
	// within one collection instead of a full poll cycle. Unlike the other
	// doorbell domains its POLLS STAY ON: the doorbell only rings on
	// successful collections, so a metrics-less cluster would otherwise
	// freeze the overview's object-derived counts.
	domainClusterOverview   = "cluster-overview"
	domainClusterAttention  = "cluster-attention"
	domainClusterIdentities = "cluster-identities"
)

type subscription struct {
	ch         chan Update
	drops      chan DropReason
	created    time.Time
	deliveryMu sync.Mutex
	closed     bool
}

func (s *subscription) close(reason DropReason) {
	if s == nil {
		return
	}
	s.deliveryMu.Lock()
	defer s.deliveryMu.Unlock()
	if s.closed {
		return
	}
	s.closed = true
	if reason != "" {
		select {
		case s.drops <- reason:
		default:
		}
	}
	close(s.drops)
	close(s.ch)
}

// Manager fans out feed updates to named-stream subscribers.
type Manager struct {
	clusterMeta snapshot.ClusterMeta
	logger      containerlogsstream.Logger
	telemetry   *telemetry.Recorder
	// Stop is terminal for this generation and rejects new subscriptions.
	stopped atomic.Bool
	// loggedRejections holds the subscribe rejection reasons already logged.
	// Clients retry rejected scopes, so each reason is logged once.
	loggedRejections sync.Map
	// generation joins every ring and producer callback; StopProducers waits
	// for the running ones.
	generation   doorbell.Generation
	queries      livequery.Observations
	observations map[livequery.Key]*livequery.Observation
	mu           sync.RWMutex
	subscribers  map[string]map[string]map[uint64]*subscription
	nextID       uint64
	sequences    map[livequery.Key]uint64
}

// NewManager returns a cluster generation's resource stream: the doorbell every
// producer rings and the hub the named stream subscribes to. The query engine evicts
// a domain's cached snapshots. Every ring calls it first. It is complete when
// it returns, so producers can receive it at construction.
func NewManager(
	logger containerlogsstream.Logger,
	recorder *telemetry.Recorder,
	meta snapshot.ClusterMeta,
	queries livequery.Observations,
) *Manager {
	if logger == nil {
		logger = applog.Noop
	}
	m := &Manager{
		clusterMeta: meta,
		logger:      logger,
		telemetry:   recorder,
		queries:     queries,
		subscribers: make(map[string]map[string]map[uint64]*subscription),
		sequences:   make(map[livequery.Key]uint64),
	}
	m.initQueries()
	return m
}

// StopProducers ends the generation's doorbell: it rejects new rings and
// producer callbacks and waits for the running ones. Subscriptions stay open and new ones are still confirmed, because a
// cooled generation keeps serving its frozen snapshots, which no ring can
// change. It must not be called from a ring or producer callback.
func (m *Manager) StopProducers() {
	if m == nil {
		return
	}
	m.generation.Stop()
}

// Stop retires the generation: it stops producers, then closes subscriptions
// and rejects new ones. It is terminal and must not be called from a ring or
// producer callback.
func (m *Manager) Stop() {
	if m == nil {
		return
	}
	m.StopProducers()
	m.stopped.Store(true)
	m.mu.Lock()
	for domain, scopes := range m.subscribers {
		for scope, subscribers := range scopes {
			for _, sub := range subscribers {
				sub.close(DropReasonClosed)
			}
			m.clearScopeStateLocked(domain, scope)
		}
	}
	clear(m.subscribers)
	m.mu.Unlock()
}

func (m *Manager) logWarn(message string) {
	if m == nil {
		return
	}
	applog.Warn(m.logger, message, logsources.ResourceStream, m.clusterMeta.ClusterID, m.clusterMeta.ClusterName)
}

func (m *Manager) logInfo(message string) {
	if m == nil {
		return
	}
	applog.Info(m.logger, message, logsources.ResourceStream, m.clusterMeta.ClusterID, m.clusterMeta.ClusterName)
}

func (m *Manager) logDebug(message string) {
	if m == nil {
		return
	}
	applog.Debug(m.logger, message, logsources.ResourceStream, m.clusterMeta.ClusterID, m.clusterMeta.ClusterName)
}

func (m *Manager) invalidateSnapshotDomain(domain string) {
	if m != nil && m.queries != nil {
		m.queries.Invalidate(domain)
	}
}

// Ring publishes a committed change as this generation's doorbell: it
// invalidates the domain's cached snapshots, then delivers to the target
// scopes. After Stop it does nothing.
func (m *Manager) Ring(change doorbell.Change) {
	if m == nil {
		return
	}
	m.generation.Run(func() { m.deliver(change) })
}

// AfterFunc schedules a producer callback that Stop cancels or joins.
func (m *Manager) AfterFunc(d time.Duration, fn func()) doorbell.Timer {
	return m.generation.AfterFunc(d, fn)
}

var _ doorbell.Bell = (*Manager)(nil)

func (m *Manager) deliver(change doorbell.Change) {
	// The change happened whether or not anyone is subscribed, so a later read
	// must not serve the pre-change cached snapshot.
	m.invalidateSnapshotDomain(change.Domain)
	scopes, explicit := change.Target.ExplicitScopes()
	if !explicit {
		// Subscribed and matching targets ring only scopes someone subscribed to.
		scopes = m.targetSubscribedScopes(change)
	}
	if len(scopes) == 0 {
		return
	}
	if change.Reason != "" {
		m.logDebug(fmt.Sprintf("%s doorbell %s: %s — signaling %d scope(s) to refetch",
			change.Domain, change.Version, change.Reason, len(scopes)))
	}
	m.deliverScopes(change.Domain, scopes, m.changeUpdate(change))
}

func (m *Manager) targetSubscribedScopes(change doorbell.Change) []string {
	if change.Target.AllSubscribed() {
		return m.subscribedScopes(change.Domain)
	}
	matches, ok := change.Target.Matcher()
	if !ok {
		return nil
	}
	var targets []string
	for _, scope := range m.subscribedScopes(change.Domain) {
		if matches(scope) {
			targets = append(targets, scope)
		}
	}
	return targets
}

func (m *Manager) changeUpdate(change doorbell.Change) Update {
	updateType := change.Type
	if updateType == "" {
		updateType = MessageTypeModified
	}
	update := Update{
		Type:            updateType,
		ClusterID:       m.clusterMeta.ClusterID,
		ClusterName:     m.clusterMeta.ClusterName,
		Domain:          change.Domain,
		Source:          change.Source,
		Signal:          SignalChanged,
		Version:         strings.TrimSpace(change.Version),
		ResourceVersion: change.ResourceVersion,
	}
	if change.Ref != nil {
		ref := *change.Ref
		if strings.TrimSpace(ref.ClusterID) == "" {
			ref.ClusterID = m.clusterMeta.ClusterID
		}
		update.Ref = &ref
	}
	return update
}

// MetricDoorbellDomains lists the domains whose served rows join live metric
// samples: every projection-descriptor domain with a metric clock, the
// cluster overview, and the metric-only namespace utilization payload.
func MetricDoorbellDomains() []string {
	domains := make([]string, 0, len(projectionDescriptors)+2)
	for domain, descriptor := range projectionDescriptors {
		if descriptor.MetricsDependency() {
			domains = append(domains, domain)
		}
	}
	return append(domains, domainClusterOverview, domainNamespaceMetrics)
}

// NamespaceMetricsDomain is the metric-only namespace utilization payload,
// which also owns metric collection failures.
const NamespaceMetricsDomain = domainNamespaceMetrics

func (m *Manager) subscribedScopes(domain string) []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	domainSubs := m.subscribers[domain]
	if len(domainSubs) == 0 {
		return nil
	}
	scopes := make([]string, 0, len(domainSubs))
	for scope := range domainSubs {
		scopes = append(scopes, scope)
	}
	return scopes
}

type recipient struct {
	id  uint64
	sub *subscription
}

func (m *Manager) prepareBroadcast(domain, scope string, update Update, observation *livequery.Observation) (Update, []recipient) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if observation != nil && m.observations[observation.Key] != observation {
		return update, nil
	}
	update.Scope = scope
	readers := m.subscribers[domain][scope]
	// Only committed changes advance a source.
	if observation == nil && len(readers) > 0 {
		update = m.recordChangeLocked(update)
	}
	recipients := make([]recipient, 0, len(readers))
	for id, sub := range readers {
		recipients = append(recipients, recipient{id: id, sub: sub})
	}
	return update, recipients
}

func (m *Manager) recordChangeLocked(update Update) Update {
	sequence := m.nextSequenceLocked(update.Domain, update.Scope)
	update.Sequence = strconv.FormatUint(sequence, 10)
	if update.Source == "" {
		update.Source = SourceObject
	}
	if update.Signal == "" {
		update.Signal = SignalChanged
	}
	if strings.TrimSpace(update.Version) == "" {
		update.Version = update.Sequence
	}
	return update
}

func (m *Manager) nextSequenceLocked(domain, scope string) uint64 {
	key := livequery.Key{Domain: domain, Scope: scope}
	if m.sequences == nil {
		m.sequences = make(map[livequery.Key]uint64)
	}
	next := m.sequences[key] + 1
	m.sequences[key] = next
	return next
}

func (m *Manager) clearScopeStateLocked(domain, scope string) {
	if m.queries != nil {
		identity := livequery.Key{Domain: domain, Scope: scope}
		m.queries.Release(identity)
		delete(m.observations, identity)
	}
	key := livequery.Key{Domain: domain, Scope: scope}
	if m.sequences != nil {
		delete(m.sequences, key)
	}
}

func (m *Manager) dropSubscriber(domain, scope string, id uint64, sub *subscription, reason DropReason) {
	m.mu.Lock()
	defer m.mu.Unlock()

	domainSubs, ok := m.subscribers[domain]
	if !ok {
		return
	}
	scopeSubs, ok := domainSubs[scope]
	if !ok {
		return
	}
	current, exists := scopeSubs[id]
	if !exists || current != sub {
		return
	}
	delete(scopeSubs, id)
	if len(scopeSubs) == 0 {
		delete(domainSubs, scope)
		m.clearScopeStateLocked(domain, scope)
	}
	if len(domainSubs) == 0 {
		delete(m.subscribers, domain)
	}
	sub.close(reason)
}

func (m *Manager) trySend(sub *subscription, update Update) (sent bool, closed bool, reset bool) {
	sub.deliveryMu.Lock()
	defer sub.deliveryMu.Unlock()
	if sub.closed {
		return false, true, false
	}
	select {
	case sub.ch <- update:
		return true, false, false
	default:
		if m.triggerResync(sub, update) {
			return false, false, true
		}
		return false, false, false
	}
}

func (m *Manager) triggerResync(sub *subscription, update Update) bool {
	if sub == nil {
		return false
	}
	reset := Update{
		Type:        MessageTypeReset,
		ClusterID:   update.ClusterID,
		ClusterName: update.ClusterName,
		Domain:      update.Domain,
		Scope:       update.Scope,
	}
	// Drop the oldest update to make room for the RESET signal.
	select {
	case <-sub.ch:
	default:
	}
	select {
	case sub.ch <- reset:
		return true
	default:
		return false
	}
}

func uniqueScopes(scopes []string) []string {
	seen := make(map[string]struct{}, len(scopes))
	uniq := make([]string, 0, len(scopes))
	for _, scope := range scopes {
		key := strings.TrimSpace(scope)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		uniq = append(uniq, key)
	}
	return uniq
}
