package backend

import (
	"fmt"
	"sync"

	"github.com/luxury-yacht/app/backend/internal/logsources"
)

type ErrorReportingEnabledSetter interface {
	SetErrorReportingEnabled(bool) error
}

type KubernetesClientRateLimitsSetter interface {
	SetKubernetesClientRateLimits(qps, burst int)
}

type PermissionFetchConcurrencySetter interface {
	SetPermissionFetchConcurrency(int)
}

type ContainerLogsPerScopeLimitSetter interface {
	SetContainerLogsPerScopeLimit(int)
}

type RefreshSettingSink interface {
	SetContainerLogsGlobalLimit(int)
	SetMetricsRefreshInterval(int)
	SetBackgroundClusterLimits(keepLive, memoryPercent int)
}

type clusterRateLimitBridge struct {
	mu     sync.Mutex
	target KubernetesClientRateLimitsSetter
	qps    int
	burst  int
}

func newClusterRateLimitBridge(qps, burst int) *clusterRateLimitBridge {
	return &clusterRateLimitBridge{qps: qps, burst: burst}
}

func (b *clusterRateLimitBridge) SetKubernetesClientRateLimits(qps, burst int) {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.qps = qps
	b.burst = burst
	target := b.target
	b.mu.Unlock()
	if target != nil {
		target.SetKubernetesClientRateLimits(qps, burst)
	}
}

func (b *clusterRateLimitBridge) bind(target KubernetesClientRateLimitsSetter) {
	if b == nil || target == nil {
		panic("cluster rate-limit bridge requires a target")
	}
	b.mu.Lock()
	if b.target != nil {
		b.mu.Unlock()
		panic("cluster rate-limit bridge already bound")
	}
	b.target = target
	qps, burst := b.qps, b.burst
	b.mu.Unlock()
	target.SetKubernetesClientRateLimits(qps, burst)
}

// refreshSettingBridge breaks the composition cycle between Preferences and
// Refresh without exposing a partially configured owner. Values are retained
// until the refresh target is constructed, then pushed before composition
// returns. Calls into the target happen outside the bridge lock.
type refreshSettingBridge struct {
	mu          sync.Mutex
	target      RefreshSettingSink
	globalLimit int
	metricsMs   int
	keepLive    int
	memoryPct   int
}

func newRefreshSettingBridge(globalLimit, metricsMs, keepLive, memoryPercent int) *refreshSettingBridge {
	return &refreshSettingBridge{
		globalLimit: globalLimit, metricsMs: metricsMs, keepLive: keepLive, memoryPct: memoryPercent,
	}
}

func (b *refreshSettingBridge) SetContainerLogsGlobalLimit(limit int) {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.globalLimit = limit
	target := b.target
	b.mu.Unlock()
	if target != nil {
		target.SetContainerLogsGlobalLimit(limit)
	}
}

func (b *refreshSettingBridge) SetMetricsRefreshInterval(intervalMs int) {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.metricsMs = intervalMs
	target := b.target
	b.mu.Unlock()
	if target != nil {
		target.SetMetricsRefreshInterval(intervalMs)
	}
}

func (b *refreshSettingBridge) SetBackgroundClusterLimits(keepLive, memoryPercent int) {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.keepLive, b.memoryPct = keepLive, memoryPercent
	target := b.target
	b.mu.Unlock()
	if target != nil {
		target.SetBackgroundClusterLimits(keepLive, memoryPercent)
	}
}

func (b *refreshSettingBridge) bind(target RefreshSettingSink) {
	if b == nil || target == nil {
		panic("refresh setting bridge requires a target")
	}
	b.mu.Lock()
	if b.target != nil {
		b.mu.Unlock()
		panic("refresh setting bridge already bound")
	}
	b.target = target
	globalLimit := b.globalLimit
	metricsMs := b.metricsMs
	keepLive, memoryPercent := b.keepLive, b.memoryPct
	b.mu.Unlock()
	target.SetContainerLogsGlobalLimit(globalLimit)
	target.SetMetricsRefreshInterval(metricsMs)
	target.SetBackgroundClusterLimits(keepLive, memoryPercent)
}

// SettingsEffectDispatcher is the complete write-only bridge from persisted
// preference commits to runtime owners.
type SettingsEffectDispatcher struct {
	errorReporting ErrorReportingEnabledSetter
	cluster        KubernetesClientRateLimitsSetter
	permission     PermissionFetchConcurrencySetter
	containerLogs  ContainerLogsPerScopeLimitSetter
	refresh        RefreshSettingSink
	logger         *Logger
}

func NewSettingsEffectDispatcher(
	errorReporting ErrorReportingEnabledSetter,
	cluster KubernetesClientRateLimitsSetter,
	permission PermissionFetchConcurrencySetter,
	containerLogs ContainerLogsPerScopeLimitSetter,
	refresh RefreshSettingSink,
	logger *Logger,
) *SettingsEffectDispatcher {
	return &SettingsEffectDispatcher{
		errorReporting: errorReporting,
		cluster:        cluster,
		permission:     permission,
		containerLogs:  containerLogs,
		refresh:        refresh,
		logger:         logger,
	}
}

func (d *SettingsEffectDispatcher) Dispatch(settings *AppSettings, effects settingsSideEffects) {
	if d == nil || settings == nil {
		return
	}
	d.dispatchErrorReporting(settings, effects)
	d.dispatchKubernetesClientRateLimits(settings, effects)
	d.dispatchPermissionFetchConcurrency(settings, effects)
	d.dispatchContainerLogsPerScopeLimit(settings, effects)
	d.dispatchContainerLogsGlobalLimit(settings, effects)
	d.dispatchMetricsInterval(settings, effects)
	d.dispatchBackgroundClusterLimits(settings, effects)
}

func (d *SettingsEffectDispatcher) dispatchErrorReporting(settings *AppSettings, effects settingsSideEffects) {
	if effects.errorReporting && d.errorReporting != nil {
		if err := d.errorReporting.SetErrorReportingEnabled(settings.ErrorReportingEnabled); err != nil && d.logger != nil {
			d.logger.Warn(fmt.Sprintf("Could not update error reporting: %v", err), logsources.Settings)
		}
	}
}

func (d *SettingsEffectDispatcher) dispatchKubernetesClientRateLimits(settings *AppSettings, effects settingsSideEffects) {
	if effects.kubernetesClientRateLimits && d.cluster != nil {
		d.cluster.SetKubernetesClientRateLimits(settings.KubernetesClientQPS, settings.KubernetesClientBurst)
	}
}

func (d *SettingsEffectDispatcher) dispatchPermissionFetchConcurrency(settings *AppSettings, effects settingsSideEffects) {
	if effects.permissionFetchConcurrency && d.permission != nil {
		d.permission.SetPermissionFetchConcurrency(settings.PermissionSSRRFetchConcurrency)
	}
}

func (d *SettingsEffectDispatcher) dispatchContainerLogsPerScopeLimit(settings *AppSettings, effects settingsSideEffects) {
	if effects.containerLogsPerScopeLimit && d.containerLogs != nil {
		d.containerLogs.SetContainerLogsPerScopeLimit(settings.ObjPanelLogsTargetPerScopeLimit)
	}
}

func (d *SettingsEffectDispatcher) dispatchContainerLogsGlobalLimit(settings *AppSettings, effects settingsSideEffects) {
	if effects.containerLogsGlobalLimit && d.refresh != nil {
		d.refresh.SetContainerLogsGlobalLimit(settings.ObjPanelLogsTargetGlobalLimit)
	}
}

func (d *SettingsEffectDispatcher) dispatchMetricsInterval(settings *AppSettings, effects settingsSideEffects) {
	if effects.metricsInterval && d.refresh != nil {
		d.refresh.SetMetricsRefreshInterval(settings.MetricsRefreshIntervalMs)
	}
}

func (d *SettingsEffectDispatcher) dispatchBackgroundClusterLimits(settings *AppSettings, effects settingsSideEffects) {
	if effects.backgroundClusterLimits && d.refresh != nil {
		d.refresh.SetBackgroundClusterLimits(settings.BackgroundClusterLimit, settings.BackgroundClusterMemoryPercent)
	}
}

func allSettingsSideEffects() settingsSideEffects {
	return settingsSideEffects{
		errorReporting:             true,
		kubernetesClientRateLimits: true,
		permissionFetchConcurrency: true,
		containerLogsPerScopeLimit: true,
		containerLogsGlobalLimit:   true,
		metricsInterval:            true,
		backgroundClusterLimits:    true,
	}
}

// loadSettingsSideEffects lists the effects pushed when settings load. An effect
// missing here is not applied after a restart. Error reporting is left out because
// InitializeErrorReporting applies it at startup.
func loadSettingsSideEffects() settingsSideEffects {
	return settingsSideEffects{
		kubernetesClientRateLimits: true,
		permissionFetchConcurrency: true,
		containerLogsPerScopeLimit: true,
		containerLogsGlobalLimit:   true,
		metricsInterval:            true,
		backgroundClusterLimits:    true,
	}
}
