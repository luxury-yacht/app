/*
 * backend/refresh/snapshot/service.go
 *
 * Coordinates refresh-domain snapshot builds, permission checks, caching, and
 * cluster metadata injection for the snapshot subsystem.
 */

package snapshot

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/luxury-yacht/app/backend/internal/applog"
	"github.com/luxury-yacht/app/backend/internal/config"
	"github.com/luxury-yacht/app/backend/internal/errorstatus"
	"github.com/luxury-yacht/app/backend/internal/logsources"
	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/domain"
	"github.com/luxury-yacht/app/backend/refresh/domainpermissions"
	"github.com/luxury-yacht/app/backend/refresh/permissions"
	"github.com/luxury-yacht/app/backend/refresh/telemetry"
)

// Service builds snapshots through registered domain builders and applies
// short-lived caching with shared-build deduplication.
type Service struct {
	registry            *domain.Registry
	telemetry           *telemetry.Recorder
	flights             snapshotBuildFlights
	sequence            uint64
	cluster             ClusterMeta
	feedHubMu           sync.RWMutex
	feedHub             refresh.FeedHub
	domainReadiness     map[string][]string
	syncTimeout         time.Duration
	cacheMu             sync.RWMutex
	cache               map[string]cacheEntry
	cacheTTL            time.Duration
	invalidations       map[string]uint64
	epoch               string
	permissionChecker   *permissions.Checker
	runtimeAccess       domainpermissions.RuntimeAccess
	requestSerial       uint64
	servingMu           sync.RWMutex
	retired             atomic.Bool
	generationMu        sync.Mutex
	generationRequests  map[uint64]context.CancelFunc
	generationRequestID uint64
}

// errFeedSyncTimeout marks snapshot builds rejected because the refresh feed
// never reported synced within the configured deadline — for example when one
// reflector's watch is RBAC-forbidden and can never complete.
var errFeedSyncTimeout = errors.New("refresh feed not synced")

// errServiceRetired answers a read that reached a replaced or closed cluster's service.
var errServiceRetired = errorstatus.ClusterNotReady(errors.New("snapshot service retired"))

type cacheEntry struct {
	snapshot  *refresh.Snapshot
	expiresAt time.Time
}

var sourceVersionEpochSerial uint64

// NewServiceWithPermissions returns a Service that validates runtime permissions per snapshot request.
func NewServiceWithPermissions(
	reg *domain.Registry,
	recorder *telemetry.Recorder,
	meta ClusterMeta,
	checker *permissions.Checker,
) *Service {
	return newService(reg, recorder, meta, checker, domainpermissions.RuntimeAccess{})
}

func newService(
	reg *domain.Registry,
	recorder *telemetry.Recorder,
	meta ClusterMeta,
	checker *permissions.Checker,
	access domainpermissions.RuntimeAccess,
) *Service {
	if checker != nil && access.IsEmpty() {
		access = domainpermissions.NewRuntimeAccess()
	}
	return &Service{
		registry:           reg,
		telemetry:          recorder,
		cluster:            meta,
		cache:              make(map[string]cacheEntry),
		cacheTTL:           config.SnapshotCacheTTL,
		epoch:              newSourceVersionEpoch(meta),
		syncTimeout:        config.RefreshSyncTimeout,
		permissionChecker:  checker,
		runtimeAccess:      access,
		generationRequests: make(map[uint64]context.CancelFunc),
	}
}

// WithLogger reports recovered build panics, with their stacks, through logger.
func (s *Service) WithLogger(logger applog.Logger) *Service {
	if s == nil || logger == nil {
		return s
	}
	s.flights.reportPanic = func(recovered any) {
		applog.ReportPanic(logger, recovered, "snapshot build panic", logsources.Refresh)
	}
	return s
}

// WithFeedHub makes snapshot builds wait until the refresh feed's stores are
// synced. Without this guard, early table requests can cache empty store
// results before the first authoritative Kubernetes list has completed.
func (s *Service) WithFeedHub(hub refresh.FeedHub) *Service {
	if s == nil {
		return s
	}
	s.SetFeedHub(hub)
	return s
}

// SetFeedHub swaps the sync-gate hub at runtime. The governor's Cold-tier serving
// transition uses it: after a cooled cluster's manager and reflectors are stopped, its data is
// frozen and resident in its mmap-backed stores, so its readiness gate must report settled
// immediately rather than follow the stopped feed — the cool path installs an always-synced
// hub here. Guarded so it never races an in-flight Build's hub read.
func (s *Service) SetFeedHub(hub refresh.FeedHub) {
	if s == nil {
		return
	}
	s.feedHubMu.Lock()
	s.feedHub = hub
	s.feedHubMu.Unlock()
}

// currentFeedHub reads the live hub under the lock, so a runtime swap (SetFeedHub)
// is visible to an in-flight Build's poll loop without racing.
func (s *Service) currentFeedHub() refresh.FeedHub {
	s.feedHubMu.RLock()
	defer s.feedHubMu.RUnlock()
	return s.feedHub
}

// WithDomainReadiness narrows the feed sync gate per domain: a declared
// domain waits only on its own resources' reflectors (canonical
// permissions.ResourceKey format), so one slow watch no longer delays every
// other domain's first snapshot. Domains absent from the map keep the
// conservative whole-feed gate.
func (s *Service) WithDomainReadiness(readiness map[string][]string) *Service {
	if s == nil {
		return s
	}
	s.domainReadiness = readiness
	return s
}

// Build returns a snapshot for the requested domain/scope.
func (s *Service) Build(ctx context.Context, domainName, scope string) (*refresh.Snapshot, error) {
	if s.retired.Load() {
		return nil, errServiceRetired
	}
	ctx, cancel := s.withGenerationContext(ctx)
	defer cancel()
	ctx, plan, err := s.prepareBuildRequest(ctx, domainName, scope)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if cached := s.loadBuildRequestCache(plan); cached != nil {
		return cached, nil
	}
	flight := s.flights.join(plan.groupKey, ctx, func(buildCtx context.Context) (*refresh.Snapshot, error) {
		return s.buildRequestSnapshot(buildCtx, plan)
	})
	defer s.flights.leave(plan.groupKey, flight)
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-flight.done:
		return flight.snapshot, flight.err
	}
}

// Retire rejects future reads and waits for builders to release their stores.
// CancelInFlight alone allows later reads, which cooling requires.
func (s *Service) Retire() {
	if s == nil {
		return
	}
	s.retired.Store(true)
	s.CancelInFlight()
	s.servingMu.Lock()
	defer s.servingMu.Unlock()
	// No builder can repopulate the cache after this drain.
	s.cacheMu.Lock()
	clear(s.cache)
	s.cacheMu.Unlock()
}

// CancelInFlight aborts and detaches the builds owned by the current subsystem
// generation. Later builds remain allowed so a governor-cooled service can keep
// serving its retained stores after its live producers stop.
func (s *Service) CancelInFlight() {
	if s == nil {
		return
	}
	s.generationMu.Lock()
	requests := s.generationRequests
	s.generationRequests = make(map[uint64]context.CancelFunc)
	for _, cancel := range requests {
		cancel()
	}
	s.flights.cancelAll()
	s.generationMu.Unlock()
}

func (s *Service) withGenerationContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	requestCtx, cancel := context.WithCancel(ctx)
	s.generationMu.Lock()
	s.generationRequestID++
	requestID := s.generationRequestID
	s.generationRequests[requestID] = cancel
	s.generationMu.Unlock()
	return requestCtx, func() {
		s.generationMu.Lock()
		delete(s.generationRequests, requestID)
		s.generationMu.Unlock()
		cancel()
	}
}

type snapshotBuildRequestPlan struct {
	domain              string
	scope               string
	cacheKey            string
	invalidation        uint64
	groupKey            string
	bypassSnapshotCache bool
	skipCacheLoad       bool
	syncWait            time.Duration
}

func (s *Service) prepareBuildRequest(ctx context.Context, domainName, scope string) (context.Context, snapshotBuildRequestPlan, error) {
	if err := s.cluster.Validate(); err != nil {
		return nil, snapshotBuildRequestPlan{}, err
	}
	ctx = WithClusterMeta(ctx, s.cluster)
	ctx, permissionCacheKey, err := s.ensurePermissions(ctx, domainName, scope)
	if err != nil {
		return nil, snapshotBuildRequestPlan{}, err
	}
	syncWait, err := s.waitForFeedSync(ctx, domainName)
	if err != nil {
		s.recordFeedSyncFailure(domainName, scope, syncWait, err)
		return nil, snapshotBuildRequestPlan{}, err
	}
	readiness := s.resourceReadiness(domainName)
	ctx = withResourceReadiness(ctx, readiness)
	cacheKey := fmt.Sprintf("%s:%s", domainName, scope)
	if permissionCacheKey != "" {
		cacheKey += ":permissions:" + permissionCacheKey
	}
	if readinessKey := resourceReadinessFingerprint(readiness); readinessKey != "" {
		cacheKey += ":readiness:" + readinessKey
	}
	s.cacheMu.RLock()
	invalidation := s.invalidations[domainName]
	s.cacheMu.RUnlock()
	bypassSnapshotCache := domain.BypassesSnapshotCache(domainName)
	return ctx, snapshotBuildRequestPlan{
		domain:              domainName,
		scope:               scope,
		cacheKey:            cacheKey,
		groupKey:            fmt.Sprintf("%s:invalidation:%d", s.snapshotBuildGroupKey(ctx, domainName, cacheKey), invalidation),
		invalidation:        invalidation,
		bypassSnapshotCache: bypassSnapshotCache,
		skipCacheLoad:       refresh.HasCacheBypass(ctx) || bypassSnapshotCache,
		syncWait:            syncWait,
	}, nil
}

func (s *Service) resourceReadiness(domainName string) map[string]refresh.ResourceReadiness {
	keys, scoped := s.domainReadiness[domainName]
	if !scoped || len(keys) == 0 {
		return nil
	}
	reporter, ok := s.currentFeedHub().(refresh.ResourceReadinessReporter)
	if !ok {
		return nil
	}
	return reporter.ResourceReadiness(keys)
}

func (s *Service) recordFeedSyncFailure(domainName, scope string, syncWait time.Duration, err error) {
	if errors.Is(err, errFeedSyncTimeout) {
		s.recordTelemetry(telemetry.SnapshotRecord{Domain: domainName, Scope: scope, Duration: 0, Err: err, Truncated: false, TotalItems: 0, Warnings: nil, BatchIndex: 0, TotalBatches: 0, BatchSize: 0, IsFinal: true, TimeToFirstBatchMs: 0, SyncWaitMs: syncWait.Milliseconds()})
	}
}

func (s *Service) snapshotBuildGroupKey(ctx context.Context, domainName, cacheKey string) string {
	if domain.BypassesSingleflight(domainName) {
		return fmt.Sprintf("%s:live:%d", cacheKey, atomic.AddUint64(&s.requestSerial, 1))
	}
	if refresh.HasCacheBypass(ctx) {
		return cacheKey + ":bypass"
	}
	return cacheKey
}

func (s *Service) loadBuildRequestCache(plan snapshotBuildRequestPlan) *refresh.Snapshot {
	if plan.skipCacheLoad {
		return nil
	}
	return s.loadCache(plan.cacheKey)
}

func (s *Service) buildRequestSnapshot(ctx context.Context, plan snapshotBuildRequestPlan) (*refresh.Snapshot, error) {
	s.servingMu.RLock()
	defer s.servingMu.RUnlock()
	if s.retired.Load() {
		return nil, errServiceRetired
	}
	if cached := s.loadBuildRequestCache(plan); cached != nil {
		return cached, nil
	}
	start := time.Now()
	snapshot, err := s.registry.Build(ctx, plan.domain, plan.scope)
	duration := time.Since(start)
	if err != nil {
		s.recordBuildFailure(plan, duration, err)
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		s.recordBuildFailure(plan, duration, err)
		return nil, err
	}
	s.finalizeBuiltSnapshot(snapshot, start, duration)
	s.recordBuildSuccess(plan, snapshot, duration)
	if !plan.bypassSnapshotCache {
		s.storeCache(plan, snapshot)
	}
	return snapshot, nil
}

func (s *Service) finalizeBuiltSnapshot(snapshot *refresh.Snapshot, start time.Time, duration time.Duration) {
	snapshot.GeneratedAt = time.Now().UnixMilli()
	snapshot.Sequence = atomic.AddUint64(&s.sequence, 1)
	snapshot.Stats.BuildDurationMs = duration.Milliseconds()
	snapshot.Stats.BuildStartedAtUnix = start.UnixMilli()
	if snapshot.Stats.BatchIndex == 0 && snapshot.Stats.TimeToFirstRowMs == 0 {
		snapshot.Stats.TimeToFirstRowMs = duration.Milliseconds()
	}
	if snapshot.Payload != nil {
		if data, err := json.Marshal(snapshot.Payload); err == nil {
			snapshot.Checksum = checksumBytes(data)
		}
	}
	s.finalizeSourceVersion(snapshot)
}

func (s *Service) recordBuildFailure(plan snapshotBuildRequestPlan, duration time.Duration, err error) {
	s.recordTelemetry(telemetry.SnapshotRecord{Domain: plan.domain, Scope: plan.scope, Duration: duration, Err: err, Truncated: false, TotalItems: 0, Warnings: nil, BatchIndex: 0, TotalBatches: 0, BatchSize: 0, IsFinal: true, TimeToFirstBatchMs: duration.Milliseconds(), SyncWaitMs: plan.syncWait.Milliseconds()})

}

func (s *Service) recordBuildSuccess(
	plan snapshotBuildRequestPlan,
	snapshot *refresh.Snapshot,
	duration time.Duration,
) {
	s.recordTelemetry(telemetry.SnapshotRecord{Domain: plan.domain, Scope: plan.scope, Duration: duration, Err: nil, Truncated: snapshot.Stats.Truncated, TotalItems: snapshot.Stats.TotalItems, Warnings: snapshot.Stats.Warnings, BatchIndex: snapshot.Stats.BatchIndex, TotalBatches: snapshot.Stats.TotalBatches, BatchSize: snapshot.Stats.BatchSize, IsFinal: snapshot.Stats.IsFinalBatch, TimeToFirstBatchMs: snapshot.Stats.TimeToFirstRowMs, SyncWaitMs: plan.syncWait.Milliseconds()})

}

// waitForFeedSync blocks until the domain's reflectors have settled, returning the
// elapsed wait so the caller can record it as telemetry. The wait is the initial-LIST
// gating cost a cold-start Build pays before any rows can be served; once the reflectors
// have synced it returns ~0 immediately. The returned duration is reported even on the
// error paths so a timeout's full wait is still attributed to the domain.
func (s *Service) waitForFeedSync(ctx context.Context, domainName string) (time.Duration, error) {
	if s == nil {
		return 0, nil
	}
	if s.currentFeedHub() == nil {
		return 0, nil
	}
	start := time.Now()
	// A domain with declared readiness resources waits only on those reflectors;
	// undeclared domains keep the conservative whole-feed gate. The hub is re-read
	// on every poll, not captured once, so a runtime swap (the Cold-tier cooled-hub
	// install) is observed by an already-blocked Build.
	keys, scoped := s.domainReadiness[domainName]
	settled := func() bool {
		hub := s.currentFeedHub()
		if hub == nil {
			return true
		}
		if scoped {
			return hub.ResourcesSettled(keys)
		}
		return hub.HasSynced(ctx)
	}
	if settled() {
		return time.Since(start), nil
	}
	timeout := s.syncTimeout
	if timeout <= 0 {
		timeout = config.RefreshSyncTimeout
	}
	// Bound the wait: a single reflector whose watch can never complete (for
	// example an RBAC-forbidden resource) keeps the sync gate closed forever,
	// and the caller's context may carry no deadline.
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	ticker := time.NewTicker(config.RefreshSyncPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return time.Since(start), fmt.Errorf("refresh feed not synced: %w", ctx.Err())
		case <-deadline.C:
			return time.Since(start), fmt.Errorf("%w after %s; the cluster API may be unreachable or a watch may be unauthorized", errFeedSyncTimeout, timeout)
		case <-ticker.C:
			if settled() {
				return time.Since(start), nil
			}
		}
	}
}

// ensurePermissions blocks snapshot builds when the current identity no longer has list access.
// Permission-denied placeholder domains are skipped — their BuildSnapshot stub already
// returns the correct PermissionDeniedError, so firing SSAR calls is redundant.
func (s *Service) ensurePermissions(ctx context.Context, domainName, scope string) (context.Context, string, error) {
	if s == nil || s.permissionChecker == nil {
		return ctx, "", nil
	}
	// Skip SSAR checks for domains already registered as permission-denied placeholders.
	// The domain's BuildSnapshot will return a PermissionDeniedError on its own.
	if s.registry != nil && s.registry.IsPermissionDenied(domainName) {
		return ctx, "", nil
	}
	// A runtime-policy-exempt domain's data source needs no cluster
	// permission in this configuration (the scoped namespaces domain serves
	// synthesized names) — the serve-time gate must match the source exactly
	// as the registration-time gate does (docs/architecture/namespace-scope.md).
	if s.registry != nil && s.registry.IsRuntimePolicyExempt(domainName) {
		return ctx, "", nil
	}
	start := time.Now()
	decision, err := s.runtimeAccess.Check(ctx, domainName, s.permissionChecker)
	permissionCacheKey := domainpermissions.AllowedResourcesFingerprint(decision.AllowedResources)
	if len(decision.AllowedResources) > 0 {
		ctx = domainpermissions.WithAllowedResources(ctx, domainName, decision.AllowedResources)
	}
	if err == nil && !decision.Allowed {
		err = errorstatus.NewPermissionDenied(domainName, decision.DeniedReason)
	}
	if err != nil {
		duration := time.Since(start)
		s.recordTelemetry(telemetry.SnapshotRecord{
			Domain: domainName, Scope: scope, Duration: duration, Err: err,
			IsFinal: true, TimeToFirstBatchMs: duration.Milliseconds(),
		})
	}
	return ctx, permissionCacheKey, err
}

func (s *Service) recordTelemetry(record telemetry.SnapshotRecord) {
	if s.telemetry == nil {
		return
	}
	record.ClusterID = s.cluster.ClusterID
	record.ClusterName = s.cluster.ClusterName
	s.telemetry.RecordSnapshot(record)
}

func (s *Service) loadCache(key string) *refresh.Snapshot {
	if s.cacheTTL <= 0 {
		return nil
	}
	s.cacheMu.RLock()
	entry, ok := s.cache[key]
	s.cacheMu.RUnlock()
	if !ok {
		return nil
	}
	if time.Now().After(entry.expiresAt) {
		s.cacheMu.Lock()
		delete(s.cache, key)
		s.cacheMu.Unlock()
		return nil
	}
	return entry.snapshot
}

func (s *Service) storeCache(plan snapshotBuildRequestPlan, snap *refresh.Snapshot) {
	if s.cacheTTL <= 0 || snap == nil {
		return
	}
	if !s.shouldCacheSnapshot(snap) {
		return
	}
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	if s.invalidations[plan.domain] != plan.invalidation {
		return
	}
	s.cache[plan.cacheKey] = cacheEntry{
		snapshot:  snap,
		expiresAt: time.Now().Add(s.cacheTTL),
	}
}

// InvalidateDomainCache drops every cached snapshot for the domain. The
// resource-stream manager calls this before signal delivery: the triggered
// refetch can arrive inside the cache TTL, and without invalidation it would
// be served the pre-change snapshot.
// Matching on the cached snapshot's Domain keeps this independent of the
// cache-key format.
func (s *Service) InvalidateDomainCache(domain string) {
	if s == nil {
		return
	}
	s.cacheMu.Lock()
	if s.invalidations == nil {
		s.invalidations = make(map[string]uint64)
	}
	s.invalidations[domain]++
	for key, entry := range s.cache {
		if entry.snapshot != nil && entry.snapshot.Domain == domain {
			delete(s.cache, key)
		}
	}
	s.cacheMu.Unlock()
}

func (s *Service) shouldCacheSnapshot(snap *refresh.Snapshot) bool {
	if snap == nil {
		return false
	}
	// Avoid caching partial snapshots so follow-up requests can rehydrate cleanly.
	if snap.Stats.Truncated {
		return false
	}
	if snap.Stats.TotalBatches > 0 && !snap.Stats.IsFinalBatch {
		return false
	}
	// A namespaces snapshot built before its workload ingest stores are genuinely ready reports
	// workload absence as not-yet-known and keeps the cluster readiness gate closed.
	// Serving it from cache would pin that pre-sync state for the TTL; rebuilding on
	// the next poll lets the corrected flags and the Ready flip land immediately
	// after the stores actually sync or are permission-skipped.
	if payload, ok := snap.Payload.(NamespaceSnapshot); ok && payload.WorkloadReadiness != NamespaceWorkloadReady {
		return false
	}
	// API Resources anchors can depend on the object catalog's LIST publication,
	// which advances independently of discovery's cache invalidation signal.
	if payload, ok := snap.Payload.(ClusterAPIResourcesSnapshot); ok && payload.Anchor != nil {
		return false
	}
	return true
}

func newSourceVersionEpoch(meta ClusterMeta) string {
	serial := atomic.AddUint64(&sourceVersionEpochSerial, 1)
	return fmt.Sprintf("%s:%d:%d", meta.ClusterID, time.Now().UnixNano(), serial)
}

func (s *Service) finalizeSourceVersion(snap *refresh.Snapshot) {
	if snap == nil {
		return
	}
	if snap.SourceVersions == nil {
		snap.SourceVersions = make(map[string]string)
	}
	if strings.TrimSpace(snap.SourceVersions["object"]) == "" {
		snap.SourceVersions["object"] = strconv.FormatUint(snap.Version, 10)
	}
	// Source clocks describe producer progress, while the checksum guarantees the
	// HTTP validator also changes for versionless domains when their payload does.
	snap.SourceVersion = s.sourceVersionToken(
		snap.Domain,
		snap.Scope,
		snap.SourceVersions,
		snap.Checksum,
	)
}

func (s *Service) sourceVersionToken(
	domainName,
	scope string,
	sourceVersions map[string]string,
	checksum string,
) string {
	type sourceClock struct {
		Source  string `json:"source"`
		Version string `json:"version"`
	}
	payload := struct {
		Epoch    string        `json:"epoch"`
		Cluster  string        `json:"cluster"`
		Domain   string        `json:"domain"`
		Scope    string        `json:"scope"`
		Checksum string        `json:"checksum"`
		Sources  []sourceClock `json:"sources"`
	}{
		Epoch:    s.epoch,
		Cluster:  s.cluster.ClusterID,
		Domain:   domainName,
		Scope:    scope,
		Checksum: checksum,
	}
	keys := make([]string, 0, len(sourceVersions))
	for key, version := range sourceVersions {
		if strings.TrimSpace(key) == "" || strings.TrimSpace(version) == "" {
			continue
		}
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		payload.Sources = append(payload.Sources, sourceClock{Source: key, Version: sourceVersions[key]})
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return "sv:" + hex.EncodeToString(sum[:])
}

func checksumBytes(data []byte) string {
	checksum := fnv.New32a()
	_, _ = checksum.Write(data)
	return fmt.Sprintf("%08x", checksum.Sum32())
}
