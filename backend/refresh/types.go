package refresh

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/luxury-yacht/app/backend/internal/applog"
	"github.com/luxury-yacht/app/backend/internal/config"
	"github.com/luxury-yacht/app/backend/internal/errorstatus"
)

// Manager coordinates the refresh subsystem once initialized.
type Manager struct {
	registry        Registry
	feedHub         FeedHub
	snapshotService SnapshotBuilder
	metricsPoller   MetricsPoller
	manualQueue     ManualQueue
	mu              sync.Mutex
	stopped         bool
	// runCancel stops reflectors/metrics/manual queue without requiring callers to hold the parent cancel.
	runCancel context.CancelFunc
}

// Registry abstracts domain registration for snapshots.
type Registry interface {
	Register(config DomainConfig) error
	Get(name string) (DomainConfig, bool)
	List() []DomainConfig
	ManualRefresh(ctx context.Context, domain, scope string) (*ManualRefreshResult, error)
}

// DomainConfig describes how to build and manually refresh a snapshot domain.
type DomainConfig struct {
	Name             string
	BuildSnapshot    func(ctx context.Context, scope string) (*Snapshot, error)
	ManualRefresh    func(ctx context.Context, scope string) (*ManualRefreshResult, error)
	PermissionDenied bool // Set when domain is registered as a permission-denied placeholder.
	RuntimePolicy    RuntimePolicy
}

// RuntimePolicy selects the permission checks that match the registered source.
type RuntimePolicy uint8

const (
	RuntimePolicyDefault    RuntimePolicy = iota
	RuntimePolicyDirectList               // API reads need LIST even when there is no WATCH.
	RuntimePolicyExempt                   // Configured namespace names need neither.
)

// FeedHub exposes the feed's lifecycle hooks used by the refresh manager.
type FeedHub interface {
	Start(ctx context.Context) error
	HasSynced(ctx context.Context) bool
	// ResourcesSettled reports whether the reflectors backing the supplied
	// canonical resource keys (permissions.ResourceKey format) have synced or
	// terminally failed. Keys with no reflector are settled.
	ResourcesSettled(keys []string) bool
	Shutdown() error
}

// ResourceReadiness describes whether one declared Kubernetes resource can
// currently provide authoritative data to a snapshot builder. It is separate
// from FeedHub.ResourcesSettled: a source may stop blocking subsystem
// liveness after the sync deadline while its initial LIST is still retrying.
type ResourceReadiness uint8

const (
	// ResourceReadinessUnknown means the hub has no readiness detail for the key.
	// Snapshot builders preserve their existing availability behavior in this
	// state so test/list-only hubs do not invent degradation.
	ResourceReadinessUnknown ResourceReadiness = iota
	ResourceReadinessPending
	ResourceReadinessReady
	ResourceReadinessDegraded
	ResourceReadinessUnavailable
)

func (state ResourceReadiness) String() string {
	switch state {
	case ResourceReadinessPending:
		return "pending"
	case ResourceReadinessReady:
		return "ready"
	case ResourceReadinessDegraded:
		return "degraded"
	case ResourceReadinessUnavailable:
		return "unavailable"
	default:
		return "unknown"
	}
}

// ResourceReadinessReporter is the optional data-availability side of an
// FeedHub. The base lifecycle interface remains small for retained/Cold and
// test hubs; live hubs implement this reporter so snapshot builds can remain
// honest after a liveness deadline degrades an unsynced source.
//
// A resource fed one namespace at a time also reports each namespace, under
// NamespaceReadinessKey, because it is ready as a whole while a namespace the
// identity cannot read is skipped.
type ResourceReadinessReporter interface {
	ResourceReadiness(keys []string) map[string]ResourceReadiness
}

// NamespaceReadinessKey is the readiness key of one namespace of a resource.
func NamespaceReadinessKey(resourceKey, namespace string) string {
	return resourceKey + "@" + namespace
}

// SnapshotBuilder builds and caches snapshots per domain.
type SnapshotBuilder interface {
	Build(ctx context.Context, domain, scope string) (*Snapshot, error)
}

// ReadAcrossClusterChange retries once if the cluster stopped a read while its
// caller still waits. Finite reads resolve the current route on each attempt.
// A watch stays on its own generation, which can still serve after cooling.
func ReadAcrossClusterChange(ctx context.Context, read func() (*Snapshot, error)) (*Snapshot, error) {
	for range 2 {
		page, err := read()
		if !errors.Is(err, context.Canceled) || ctx.Err() != nil {
			return page, err
		}
	}
	return nil, errorstatus.ClusterNotReady(errors.New("the cluster is changing"))
}

// MetricsPoller represents the periodic metrics polling component.
type MetricsPoller interface {
	Start(ctx context.Context) error
	Stop(ctx context.Context) error
}

// ClusterMetricsDemandController applies frontend metrics demand to explicit clusters.
type ClusterMetricsDemandController interface {
	SetMetricsActiveForClusters(clusterIDs []string)
}

// ManualQueue manages manual refresh jobs.
type ManualQueue interface {
	Enqueue(ctx context.Context, domain, scope, reason string) (*ManualRefreshJob, error)
	Status(jobID string) (*ManualRefreshJob, bool)
	Update(job *ManualRefreshJob)
	Next(ctx context.Context) (*ManualRefreshJob, error)
}

// ManualRefreshJob captures state for a manual refresh request.
type ManualRefreshJob struct {
	ID          string   `json:"jobId"`
	Domain      string   `json:"domain"`
	Scope       string   `json:"scope,omitempty"`
	Reason      string   `json:"reason,omitempty"`
	OperationID string   `json:"-"`
	State       JobState `json:"state"`
	QueuedAt    int64    `json:"queuedAt"`
	StartedAt   int64    `json:"startedAt,omitempty"`
	FinishedAt  int64    `json:"finishedAt,omitempty"`
	// Error is the failure's status; set only on a failed job.
	Error         *errorstatus.Status `json:"error,omitempty"`
	LatestVersion uint64              `json:"latestVersion,omitempty"`
}

// ManualRefreshResult summarises a manual refresh execution.
type ManualRefreshResult struct {
	Job *ManualRefreshJob
}

// JobState enumerates manual refresh job lifecycle states.
type JobState string

const (
	JobStateQueued    JobState = "queued"
	JobStateRunning   JobState = "running"
	JobStateSucceeded JobState = "succeeded"
	JobStateFailed    JobState = "failed"
	JobStateCancelled JobState = "cancelled"
)

// Snapshot represents the payload returned to clients.
type Snapshot struct {
	Domain         string            `json:"domain"`
	Scope          string            `json:"scope,omitempty"`
	Version        uint64            `json:"version"`
	SourceVersion  string            `json:"sourceVersion,omitempty"`
	SourceVersions map[string]string `json:"sourceVersions,omitempty"`
	Checksum       string            `json:"checksum"`
	GeneratedAt    int64             `json:"generatedAt"` // unix millis
	Sequence       uint64            `json:"sequence"`
	Payload        interface{}       `json:"payload"`
	Stats          SnapshotStats     `json:"stats"`
}

// SnapshotStats captures simple metrics for a snapshot build.
type SnapshotStats struct {
	ItemCount          int      `json:"itemCount"`
	BuildDurationMs    int64    `json:"buildDurationMs"`
	TotalItems         int      `json:"totalItems,omitempty"`
	Truncated          bool     `json:"truncated,omitempty"`
	Warnings           []string `json:"warnings,omitempty"`
	BatchIndex         int      `json:"batchIndex,omitempty"`
	BatchSize          int      `json:"batchSize,omitempty"`
	TotalBatches       int      `json:"totalBatches,omitempty"`
	IsFinalBatch       bool     `json:"isFinalBatch,omitempty"`
	TimeToFirstRowMs   int64    `json:"timeToFirstRowMs,omitempty"`
	BuildStartedAtUnix int64    `json:"buildStartedAtUnix,omitempty"`
}

// NewManager constructs a Manager with the supplied collaborators.
func NewManager(reg Registry, hub FeedHub, svc SnapshotBuilder, poller MetricsPoller, queue ManualQueue) *Manager {
	return &Manager{
		registry:        reg,
		feedHub:         hub,
		snapshotService: svc,
		metricsPoller:   poller,
		manualQueue:     queue,
	}
}

// Start boots the feed hub and captures the metrics poller context once.
func (m *Manager) Start(ctx context.Context) error {
	runCtx, admitted := m.startContext(ctx)
	if !admitted {
		return nil
	}
	if m.feedHub != nil {
		if err := m.feedHub.Start(runCtx); err != nil {
			return err
		}
	}
	m.startMetricsPoller(runCtx)
	m.startManualQueue(runCtx)
	return nil
}

func (m *Manager) startContext(ctx context.Context) (context.Context, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stopped || m.runCancel != nil {
		return nil, false
	}
	if ctx == nil {
		ctx = context.Background()
	}
	runCtx, cancel := context.WithCancel(ctx)
	m.runCancel = cancel
	return runCtx, true
}

func (m *Manager) startMetricsPoller(runCtx context.Context) {
	if m.metricsPoller == nil {
		return
	}
	go func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				log.Printf("[refresh] panic in metrics poller: %v", recovered)
			}
		}()
		if err := m.metricsPoller.Start(runCtx); err != nil && !errors.Is(err, context.Canceled) {
			log.Printf("[refresh] metrics poller stopped with error: %v", err)
		}
	}()
}

func (m *Manager) startManualQueue(runCtx context.Context) {
	if m.manualQueue == nil {
		return
	}
	go func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				log.Printf("[refresh] panic in manual queue: %v", recovered)
			}
		}()
		m.runManualQueue(runCtx)
	}()
}

// SetMetricsActive toggles demand-driven metrics polling when supported.
func (m *Manager) SetMetricsActive(active bool) {
	if m == nil || m.metricsPoller == nil {
		return
	}
	if controller, ok := m.metricsPoller.(interface{ SetActive(bool) }); ok {
		controller.SetActive(active)
	}
}

// SetMetricsInterval retimes the metrics poll cadence when supported. The
// cadence is server-owned (the metric doorbell rides collections), so the
// user's metrics-interval preference must reach running pollers live.
func (m *Manager) SetMetricsInterval(interval time.Duration) {
	if m == nil || m.metricsPoller == nil {
		return
	}
	if controller, ok := m.metricsPoller.(interface{ SetInterval(time.Duration) }); ok {
		controller.SetInterval(interval)
	}
}

// Shutdown retires this generation even if its asynchronous Start has not
// run yet. The feed already owns workers from registration at that point.
func (m *Manager) Shutdown(ctx context.Context) error {
	m.mu.Lock()
	if m.stopped {
		m.mu.Unlock()
		return nil
	}
	m.stopped = true
	cancel := m.runCancel
	m.runCancel = nil
	m.mu.Unlock()

	// Cancelling the run context stops reflectors and pollers that rely on it.
	if cancel != nil {
		cancel()
	}

	var firstErr error
	if cancel != nil && m.metricsPoller != nil {
		if err := m.metricsPoller.Stop(ctx); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if m.feedHub != nil {
		if err := m.feedHub.Shutdown(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (m *Manager) runManualQueue(ctx context.Context) {
	for {
		job, err := m.manualQueue.Next(ctx)
		if err != nil {
			if errors.Is(err, context.Canceled) {
				return
			}
			continue
		}
		if job == nil {
			continue
		}
		m.processManualJob(ctx, job)
	}
}

func (m *Manager) processManualJob(parent context.Context, job *ManualRefreshJob) {
	if job == nil {
		return
	}

	job.State = JobStateRunning
	job.StartedAt = time.Now().UnixMilli()
	job.Error = nil
	m.manualQueue.Update(job)

	operationContext := applog.ContextWithOperationID(parent, job.OperationID)
	ctx, cancel := context.WithTimeout(operationContext, config.RefreshRequestTimeout)
	defer cancel()

	version, err := m.executeManualRefresh(ctx, job)
	if err != nil {
		job.State = JobStateFailed
		job.Error = statusOf(err)
	} else {
		job.State = JobStateSucceeded
		job.LatestVersion = version
	}

	if errors.Is(ctx.Err(), context.DeadlineExceeded) && job.State != JobStateSucceeded {
		job.State = JobStateFailed
		if job.Error == nil {
			job.Error = statusOf(ctx.Err())
		}
	}

	job.FinishedAt = time.Now().UnixMilli()
	m.manualQueue.Update(job)
}

func statusOf(err error) *errorstatus.Status {
	status := errorstatus.Classify(err)
	return &status
}

// Run the domain action before rebuilding its snapshot. Publishing job state stays
// in processManualJob so retries never expose a partially completed result.
func (m *Manager) executeManualRefresh(ctx context.Context, job *ManualRefreshJob) (uint64, error) {
	result, err := retryManualOperation(ctx, config.ManualJobMaxAttempts, config.ManualJobRetryDelay, func(callCtx context.Context) (*ManualRefreshResult, error) {
		return m.registry.ManualRefresh(callCtx, job.Domain, job.Scope)
	})
	if err != nil {
		return 0, err
	}
	if m.snapshotService == nil {
		return job.LatestVersion, nil
	}
	snapshot, err := retryManualOperation(ctx, config.ManualJobMaxAttempts, config.ManualJobRetryDelay, func(callCtx context.Context) (*Snapshot, error) {
		return m.snapshotService.Build(WithCacheBypass(callCtx), job.Domain, job.Scope)
	})
	if err != nil {
		return 0, err
	}
	version := snapshot.Version
	if result != nil && result.Job != nil && result.Job.LatestVersion > 0 {
		version = result.Job.LatestVersion
	}
	return version, nil
}

func retryManualOperation[T any](ctx context.Context, attempts int, baseDelay time.Duration, fn func(context.Context) (T, error)) (T, error) {
	var zero T
	if fn == nil {
		return zero, errors.New("manual operation not provided")
	}
	if attempts < 1 {
		attempts = 1
	}
	delay := baseDelay
	if delay <= 0 {
		delay = config.ManualJobRetryDelay
	}
	for i := 0; i < attempts; i++ {
		if ctx.Err() != nil {
			return zero, ctx.Err()
		}
		result, err := fn(ctx)
		if err == nil {
			return result, nil
		}
		if i == attempts-1 {
			return zero, err
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return zero, ctx.Err()
		case <-timer.C:
		}
		timer.Stop()
		delay *= 2
		if delay > config.RefreshRequestTimeout {
			delay = config.RefreshRequestTimeout
		}
	}
	return zero, fmt.Errorf("manual operation retries exhausted")
}
