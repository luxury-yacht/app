package backend

import (
	"fmt"
	"time"

	"github.com/luxury-yacht/app/backend/internal/config"
	"github.com/luxury-yacht/app/backend/internal/logsources"
	"github.com/luxury-yacht/app/backend/internal/systemmemory"
)

func (r *RefreshCoordinator) SetContainerLogsGlobalLimit(limit int) {
	if r == nil {
		return
	}
	if limiter := r.sharedContainerLogsTargetLimiter(); limiter != nil {
		limiter.SetLimit(limit)
	}
}

func (r *RefreshCoordinator) SetMetricsRefreshInterval(intervalMs int) {
	if r == nil {
		return
	}
	interval := time.Duration(intervalMs) * time.Millisecond
	r.metricsIntervalMu.Lock()
	r.metricsInterval = interval
	r.metricsIntervalMu.Unlock()
	for _, subsystem := range r.snapshotRefreshSubsystems() {
		setSubsystemMetricsInterval(subsystem, interval)
	}
}

// SetBackgroundClusterLimits sets how many clusters stay live, those in view included, and
// the share of the computer's memory above which they are paused. A changed limit gives
// the clusters that were paused to free memory another chance.
func (r *RefreshCoordinator) SetBackgroundClusterLimits(keepLive, memoryPercent int) {
	if r == nil {
		return
	}
	memory, err := systemmemory.Total()
	if err != nil {
		memory = config.GovernorFallbackSystemMemoryBytes
		if r.logger != nil {
			r.logger.Warn(fmt.Sprintf("Could not read the computer's memory: %v", err), logsources.Refresh)
		}
	}
	budget := memory / 100 * uint64(memoryPercent)

	r.governorMu.Lock()
	changed := keepLive != r.governorPolicy.KeepLive || budget != r.governorBudget
	if changed {
		r.governorPolicy.KeepLive = keepLive
		r.governorBudget = budget
		clear(r.governorPausedForMemory)
	}
	r.governorMu.Unlock()
	if changed {
		r.reconcileGovernorSoon()
	}
}
