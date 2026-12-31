/*
 * backend/internal/config/config.go
 *
 * Configuration and timing settings used across the backend.
 */

package config

import "time"

// Kubernetes REST client settings.
const (
	// KubernetesClientQPS controls the per-cluster client-go REST request rate.
	KubernetesClientQPS = 200

	// KubernetesClientBurst controls the per-cluster client-go REST burst allowance.
	KubernetesClientBurst = 500

	// KubernetesClientPreflightTimeout bounds the credential preflight check during client construction.
	// Must accommodate interactive exec credential plugins (e.g. kubectl-oidc_login/kubelogin) whose
	// browser-based authcode flow can take well over a minute on first login or token expiry. kubelogin's
	// own default authentication timeout is 180s, so we allow the same headroom here; otherwise the app
	// would abort the login before the user can complete SSO in the browser.
	KubernetesClientPreflightTimeout = 3 * time.Minute
)

// Refresh subsystem settings.
const (
	// RefreshSyncPollInterval is the poll frequency used while waiting for reflector stores to sync.
	// This is purely local to our code. While we are waiting for a set of stores to report HasSynced() == true,
	// we poll them on that short interval so the refresh snapshot builder can unblock as soon as they
	// are ready. Once they are synced, the poller stops.
	RefreshSyncPollInterval = 50 * time.Millisecond

	// RefreshSyncTimeout bounds how long a snapshot build waits for reflector stores
	// to sync. A single reflector whose watch can never complete (for example an
	// RBAC-forbidden resource) would otherwise hang every snapshot for the cluster forever.
	RefreshSyncTimeout = 30 * time.Second

	// RefreshSyncDeadline bounds how long a single reflector may take to reach
	// its initial sync after Start before it is marked DEGRADED and excluded from the
	// "all settled" readiness gate. Without this deadline, an unavailable API or a hung
	// initial LIST for one GVR would block the whole cluster's readiness forever. A
	// degraded reflector is logged once and keeps retrying in the background; it stops
	// gating readiness so the rest of the cluster becomes usable.
	RefreshSyncDeadline = 15 * time.Second

	// RefreshMetricsInterval determines the cadence for the metrics poller (node/pod metrics).
	RefreshMetricsInterval = 5 * time.Second

	// RefreshRequestTimeout is the HTTP timeout used by refresh API clients.
	RefreshRequestTimeout = 30 * time.Second

	// ObjectDetailsOptionalReadsTimeout bounds the optional reads the object
	// panel's Details tab waits for: those that confirm an object's managers,
	// an Argo CD Application's settings and cluster registrations, and the
	// roles a service account's bindings name.
	ObjectDetailsOptionalReadsTimeout = 2 * time.Second
)

// Snapshot and response cache settings.
const (
	// SnapshotCacheTTL controls how long snapshot builds are cached to avoid redundant work.
	SnapshotCacheTTL = 5 * time.Second

	// ResponseCacheTTL controls how long resource GETs the refresh feed does not serve are cached.
	// Keep this short to reduce staleness while still cutting repeated requests.
	ResponseCacheTTL = 10 * time.Second

	// ResponseCacheMaxEntries caps the number of cached GET responses before eviction.
	ResponseCacheMaxEntries = 512

	// SnapshotClusterEventsLimit caps cluster event summaries in refresh snapshots.
	SnapshotClusterEventsLimit = 500

	// SnapshotNamespaceEventsLimit caps namespace event summaries in refresh snapshots.
	SnapshotNamespaceEventsLimit = 500

	// SnapshotObjectEventsLimit caps object event summaries in refresh snapshots.
	SnapshotObjectEventsLimit = 500

	// SnapshotClusterNodesEntryLimit caps cluster node snapshot rows before the table becomes partial.
	SnapshotClusterNodesEntryLimit = 1000

	// SnapshotClusterConfigEntryLimit caps cluster configuration snapshot rows.
	SnapshotClusterConfigEntryLimit = 1000

	// SnapshotClusterStorageEntryLimit caps cluster storage snapshot rows.
	SnapshotClusterStorageEntryLimit = 1000

	// SnapshotClusterRBACEntryLimit caps cluster RBAC snapshot rows.
	SnapshotClusterRBACEntryLimit = 1000

	// SnapshotClusterAPIResourcesEntryLimit caps API Resources snapshot rows.
	SnapshotClusterAPIResourcesEntryLimit = 1000

	// SnapshotAPIResourcesDiscoveryWait bounds how long an API Resources
	// request waits for the cluster's first API discovery before failing.
	SnapshotAPIResourcesDiscoveryWait = 10 * time.Second

	// SnapshotClusterAttentionEntryLimit caps cluster attention snapshot rows.
	SnapshotClusterAttentionEntryLimit = 1000

	// SnapshotClusterBestPracticesEntryLimit caps cluster best practices snapshot rows.
	SnapshotClusterBestPracticesEntryLimit = 1000

	// SnapshotClusterOverviewRecentEventsLimit caps recent warning events in cluster overview snapshots.
	SnapshotClusterOverviewRecentEventsLimit = 20

	// SnapshotClusterOverviewRecentEventsLookback is the lookback window for cluster overview warning events.
	SnapshotClusterOverviewRecentEventsLookback = 24 * time.Hour

	// SnapshotNamespaceWorkloadsEntryLimit caps namespace workload snapshot rows.
	SnapshotNamespaceWorkloadsEntryLimit = 1000

	// SnapshotNamespacePodsEntryLimit caps namespace pod snapshot rows before the
	// non-query window becomes partial.
	SnapshotNamespacePodsEntryLimit = 1000

	// SnapshotNamespaceConfigEntryLimit caps namespace config snapshot rows.
	SnapshotNamespaceConfigEntryLimit = 1000

	// SnapshotNamespaceAutoscalingEntryLimit caps namespace autoscaling snapshot rows.
	SnapshotNamespaceAutoscalingEntryLimit = 1000

	// SnapshotNamespaceNetworkEntryLimit caps namespace network snapshot rows.
	SnapshotNamespaceNetworkEntryLimit = 1000

	// SnapshotNamespaceStorageEntryLimit caps namespace storage snapshot rows.
	SnapshotNamespaceStorageEntryLimit = 1000

	// SnapshotNamespaceQuotasEntryLimit caps namespace quota snapshot rows.
	SnapshotNamespaceQuotasEntryLimit = 1000

	// SnapshotNamespaceHelmEntryLimit caps all-namespaces Helm snapshot rows.
	SnapshotNamespaceHelmEntryLimit = 1000

	// SnapshotNamespaceRBACEntryLimit caps all-namespaces namespace RBAC snapshot rows.
	SnapshotNamespaceRBACEntryLimit = 1000

	// SnapshotNamespaceHelmWorkerLimit caps namespace Helm snapshot fanout.
	SnapshotNamespaceHelmWorkerLimit = 8
)

// Permission and authorization review settings.
const (
	// PermissionCacheTTL controls how long SSAR permission decisions are cached.
	PermissionCacheTTL = 2 * time.Minute

	// GatewayKindsSettleDelay is how long the Gateway API kinds a cluster serves must
	// stay unchanged before its refresh subsystem is rebuilt for them.
	GatewayKindsSettleDelay = 3 * time.Second

	// PermissionCacheStaleGracePeriod is the extra window beyond TTL during which
	// a stale cached permission decision can be returned immediately while a
	// background refresh is triggered. Beyond TTL + grace, the caller blocks.
	PermissionCacheStaleGracePeriod = 30 * time.Second

	// PermissionCheckTimeout bounds SelfSubjectAccessReview calls.
	PermissionCheckTimeout = 5 * time.Second

	// SSRRFetchTimeout bounds SelfSubjectRulesReview calls.
	SSRRFetchTimeout = 5 * time.Second

	// PermissionReviewRetryMaxAttempts caps retries for Kubernetes authorization review calls.
	PermissionReviewRetryMaxAttempts = 3

	// PermissionReviewRetryInitialBackoff is the first delay before retrying a throttled/transient authorization review.
	PermissionReviewRetryInitialBackoff = 100 * time.Millisecond

	// PermissionReviewRetryMaxBackoff caps retry delays for authorization reviews.
	PermissionReviewRetryMaxBackoff = time.Second

	// PermissionPrimeTimeout bounds permission priming calls before reflector registration.
	PermissionPrimeTimeout = 10 * time.Second

	// PermissionPreflightTimeout bounds permission preflight calls during refresh setup.
	PermissionPreflightTimeout = 15 * time.Second

	// PermissionSSRRFetchConcurrency caps concurrent namespace SelfSubjectRulesReview fetches.
	PermissionSSRRFetchConcurrency = 32

	// AuthorizationReviewWorkerCount controls concurrent SelfSubjectAccessReview workers.
	AuthorizationReviewWorkerCount = 32

	// AuthorizationReviewRequestsPerSecond limits SSAR submission rate; zero means unlimited.
	AuthorizationReviewRequestsPerSecond = 0

	// AuthorizationReviewSlowThreshold controls when SSAR calls are logged as slow.
	AuthorizationReviewSlowThreshold = 750 * time.Millisecond
)

// Cluster metadata and health settings.
const (
	// ClusterVersionCacheTTL controls how long the cluster version lookup is cached.
	ClusterVersionCacheTTL = 10 * time.Minute

	// ClusterHealthHeartbeatInterval is how often we check each cluster's health via /readyz.
	ClusterHealthHeartbeatInterval = 5 * time.Second

	// ClusterHealthHeartbeatTimeout bounds a single /readyz heartbeat request.
	ClusterHealthHeartbeatTimeout = 5 * time.Second

	// ClusterTransportFailureThreshold is the number of failures before auth recovery can rebuild transport.
	ClusterTransportFailureThreshold = 3

	// ClusterTransportFailureWindow is the rolling window for transport failure counting.
	ClusterTransportFailureWindow = 30 * time.Second

	// ClusterTransportRebuildCooldown is the minimum gap between transport rebuild attempts.
	ClusterTransportRebuildCooldown = time.Minute

	// ClusterLifecycleSlowLoadingThreshold controls when cluster loading is reported as slow.
	ClusterLifecycleSlowLoadingThreshold = 10 * time.Second

	// ClusterOperationTimeout bounds coordinated per-cluster operations.
	ClusterOperationTimeout = 90 * time.Second

	// ClusterReconnectInterval is how often the clusters that could not start their
	// data services are asked whether they answer again.
	ClusterReconnectInterval = 10 * time.Second
)

// Resource governor settings. The governor bounds RAM when many clusters are
// open by keeping only the clusters in view and the last few viewed running fully.
// The rest are cooled: their producers stop and frozen stores keep serving. One that
// cannot be cooled under memory pressure is torn down.
const (
	// GovernorKeepLive is the default number of clusters that stay live, those in view
	// included. Beyond it, clusters that are not in view go Cold.
	GovernorKeepLive = 10

	// GovernorMemoryPercent is the default share of the computer's memory that HeapInuse
	// may reach before non-visible clusters are cooled, one at a time. The governor
	// compares sampled HeapInuse; it deliberately does not use GOMEMLIMIT.
	GovernorMemoryPercent = 25

	// GovernorFallbackSystemMemoryBytes stands in when the computer's memory cannot be
	// read. It is small, so that the limit still protects a small computer.
	GovernorFallbackSystemMemoryBytes = 4 << 30

	// GovernorPressureInterval is how often the governor samples heap usage to
	// update its memory-pressure signal.
	GovernorPressureInterval = 10 * time.Second
)

// Metrics collection settings.
const (
	// MetricsInitialBackoff defines the first retry delay when talking to the metrics API.
	MetricsInitialBackoff = 500 * time.Millisecond

	// MetricsMaxBackoff is the maximum backoff when polling metrics encounters repeated failures.
	MetricsMaxBackoff = 2 * time.Minute

	// MetricsStaleThreshold is the age after which cached metrics are considered stale.
	MetricsStaleThreshold = 45 * time.Second

	// MetricsStaleWindow is the window used to determine cluster overview metric freshness.
	MetricsStaleWindow = 45 * time.Second
)

// Container log stream settings.
const (
	// ContainerLogsStreamBackoffInitial is the initial backoff applied when container logs streaming reconnects.
	ContainerLogsStreamBackoffInitial = 1 * time.Second

	// StreamHeartbeatInterval defines how often we evaluate heartbeat state for native streams.
	StreamHeartbeatInterval = 15 * time.Second

	// ContainerLogsStreamBatchWindow controls the bundling window for container logs stream events before flushing.
	ContainerLogsStreamBatchWindow = 250 * time.Millisecond

	// ContainerLogsStreamGlobalTargetLimit caps resolved pod/container targets across all active log scopes.
	ContainerLogsStreamGlobalTargetLimit = 200

	// ContainerLogsStreamDefaultTailLines is the default starting tail for log streams.
	ContainerLogsStreamDefaultTailLines = 1000

	// ContainerLogsStreamMaxTailLines caps requested log stream tail lines.
	ContainerLogsStreamMaxTailLines = 10000

	// ContainerLogsStreamBatchMaxSize caps log entries emitted in one native-stream batch.
	ContainerLogsStreamBatchMaxSize = 64

	// ContainerLogsStreamCronCacheMaxSize caps cached cron job owner lookups.
	ContainerLogsStreamCronCacheMaxSize = 1000

	// ContainerLogsStreamSnapshotDeadline is the longest a session waits for its
	// containers' history before sending the first snapshot; later history
	// arrives as ordinary batches.
	ContainerLogsStreamSnapshotDeadline = 2 * time.Second

	// ContainerLogsStreamHistoryDecision is the longest a session waits for
	// every container's first history read before choosing which containers
	// read again. It is half the snapshot deadline, so a slow read cannot hold
	// back the others' history.
	ContainerLogsStreamHistoryDecision = ContainerLogsStreamSnapshotDeadline / 2

	// ContainerLogsStreamHistoryGather is how long a session gathers the
	// containers that start during it before reading their history together.
	ContainerLogsStreamHistoryGather = 250 * time.Millisecond

	// ContainerLogsStreamRemovedPodGrace is how long a session waits after a
	// pod is deleted before telling the client to drop its lines; a pod
	// recreated with the same name in that time (a StatefulSet pod) keeps them.
	ContainerLogsStreamRemovedPodGrace = 10 * time.Second

	// ContainerLogsStreamCaughtUpIdle is how long an opened log stream may go
	// without a line before its history counts as delivered. Kubelet sends
	// history back-to-back, so a gap this long ends it.
	ContainerLogsStreamCaughtUpIdle = 250 * time.Millisecond

	// ContainerLogsStreamResponseTimeout is how long a log request may wait for
	// response headers before it is abandoned and retried. An established
	// stream that is merely quiet never times out.
	ContainerLogsStreamResponseTimeout = 20 * time.Second

	// ContainerLogsStreamPendingMaxEntries and ContainerLogsStreamPendingMaxBytes
	// bound the entries a session holds before sending them; beyond them new
	// entries are dropped and reported.
	ContainerLogsStreamPendingMaxEntries = 100_000
	ContainerLogsStreamPendingMaxBytes   = 64 * 1024 * 1024

	// ContainerLogsStreamMaxBytes caps the line bytes a client log buffer
	// holds; the first snapshot is trimmed to it.
	ContainerLogsStreamMaxBytes = 64 * 1024 * 1024

	// ContainerLogsFetchParallelism caps how many containers a one-shot log
	// fetch (previous logs) reads at once.
	ContainerLogsFetchParallelism = 5

	// ContainerLogsFetchTargetTimeout bounds reading one container's logs in a
	// one-shot fetch, so one unresponsive container cannot hold back the rest.
	ContainerLogsFetchTargetTimeout = 20 * time.Second
)

// Resource stream settings.
const (
	// ResourceStreamMaxSubscribersPerScope limits concurrent resource stream subscribers per scope.
	ResourceStreamMaxSubscribersPerScope = 100

	// ResourceStreamSubscriberBufferSize buffers per-subscriber resource stream deliveries.
	ResourceStreamSubscriberBufferSize = 256

	// ResourceStreamResumeBufferSize caps buffered resource updates per scope for resume tokens.
	ResourceStreamResumeBufferSize = 1000
)

// Stream mux settings.
const (
	// StreamMuxOutgoingBufferSize caps queued outbound messages per multiplexed stream.
	StreamMuxOutgoingBufferSize = 512
)

// Node maintenance settings.
const (
	// NodeDrainRetryDelay is the sleep interval between checks while draining a node.
	NodeDrainRetryDelay = 2 * time.Second
)

// Namespace operation settings.
const (
	// NamespaceOperationTimeout is used when querying namespaces through the API.
	NamespaceOperationTimeout = 2 * time.Second
)

// Resource fetch settings.
const (
	// ResourceFetchMaxAttempts caps retry attempts for direct resource fetches.
	ResourceFetchMaxAttempts = 3

	// ResourceFetchRetryBaseDelay is the first retry delay for direct resource fetches.
	ResourceFetchRetryBaseDelay = 250 * time.Millisecond

	// ResourceFetchRetryMaxDelay caps retry delays for direct resource fetches.
	ResourceFetchRetryMaxDelay = 2 * time.Second

	// ResourceFetchCallTimeout is the end-to-end budget passed to a direct fetch
	// operation and shared by its retry attempts when no earlier deadline exists.
	ResourceFetchCallTimeout = 30 * time.Second
)

// Object catalog settings.
const (
	// ObjectCatalogResyncInterval controls periodic full catalog syncs.
	ObjectCatalogResyncInterval = 1 * time.Minute

	// ObjectCatalogFailedSyncRetryInterval is the short interval the catalog retries
	// on after a failed/incomplete sync (typically the startup race where ingest
	// stores are not yet synced), backing off toward the normal resync interval so a
	// transient failure self-heals promptly instead of leaving the catalog degraded
	// until the next full resync (up to 5 min with reactive updates enabled).
	ObjectCatalogFailedSyncRetryInterval = 3 * time.Second

	// ObjectCatalogPageSize controls page size for Kubernetes list calls.
	ObjectCatalogPageSize = 50

	// ObjectCatalogListWorkers controls baseline concurrent resource listing workers.
	ObjectCatalogListWorkers = 32

	// ObjectCatalogNamespaceWorkers controls concurrent namespace-scoped catalog work.
	ObjectCatalogNamespaceWorkers = 16

	// ObjectCatalogEvictionTTL controls how long missing catalog entries are retained.
	ObjectCatalogEvictionTTL = 10 * time.Minute

	// ObjectCatalogReflectorPromotionThreshold controls when listed dynamic resources are promoted to an owned reflector.
	ObjectCatalogReflectorPromotionThreshold = 5000

	// ObjectCatalogStreamingBatchSize controls catalog streaming batch size.
	ObjectCatalogStreamingBatchSize = 100

	// ObjectCatalogStreamingFlushInterval controls catalog streaming flush cadence.
	ObjectCatalogStreamingFlushInterval = 500 * time.Millisecond

	// ObjectCatalogQueryLimit is the default maximum rows returned by catalog queries.
	ObjectCatalogQueryLimit = 1000

	// ObjectCatalogMaxQueryLimit caps caller-supplied catalog query limits.
	ObjectCatalogMaxQueryLimit = 10000

	// ObjectCatalogListRetryMaxAttempts caps retries for catalog list calls.
	ObjectCatalogListRetryMaxAttempts = 3

	// ObjectCatalogListRetryInitialBackoff is the first retry delay for catalog list calls.
	ObjectCatalogListRetryInitialBackoff = 200 * time.Millisecond

	// ObjectCatalogListRetryMaxBackoff caps retry delays for catalog list calls.
	ObjectCatalogListRetryMaxBackoff = 2 * time.Second

	// ObjectCatalogDiscoveryRequestTimeout bounds catalog discovery requests.
	ObjectCatalogDiscoveryRequestTimeout = 15 * time.Second

	// ObjectCatalogDiscoveryCacheTTL bounds reuse of a complete aggregate discovery
	// result. CRD changes and failed discovery trigger earlier revalidation.
	ObjectCatalogDiscoveryCacheTTL = 10 * time.Minute

	// ObjectCatalogWatchDebounceInterval coalesces the catalog's full-resync
	// requests into one sync.
	ObjectCatalogWatchDebounceInterval = 200 * time.Millisecond

	// ObjectCatalogReactiveMinResyncInterval is the minimum full resync interval when reactive updates are enabled.
	ObjectCatalogReactiveMinResyncInterval = 5 * time.Minute
)

// Kubeconfig settings.
const (
	// KubeconfigWatcherDebounceInterval coalesces kubeconfig filesystem events.
	KubeconfigWatcherDebounceInterval = 500 * time.Millisecond

	// KubeconfigChangeInterval is how often a change of one kubeconfig may start the
	// connections and data services of its clusters again.
	KubeconfigChangeInterval = 10 * time.Second

	// KubeconfigChangeMaxInterval is the longest wait, which doubles for as long as the
	// changes keep coming. A slow cluster then gets the time to load between them.
	KubeconfigChangeMaxInterval = 2 * time.Minute
)

// Port forward settings.
const (
	// PortForwardMaxReconnectAttempts caps automatic reconnect attempts.
	PortForwardMaxReconnectAttempts = 5

	// PortForwardInitialBackoff is the first delay before reconnecting a port forward.
	PortForwardInitialBackoff = time.Second

	// PortForwardMaxBackoff caps port forward reconnect delays.
	PortForwardMaxBackoff = 30 * time.Second

	// PortForwardResolveTimeout bounds target-to-pod resolution.
	PortForwardResolveTimeout = 30 * time.Second

	// PortForwardConnectTimeout bounds the initial port forward connection wait.
	PortForwardConnectTimeout = 30 * time.Second

	// PortForwardTargetPortsTimeout bounds target port lookup.
	PortForwardTargetPortsTimeout = 10 * time.Second
)

// Kubernetes resource operation settings.
const (
	// ObjectYAMLMutationRequestTimeout bounds YAML edit/delete operations.
	ObjectYAMLMutationRequestTimeout = 15 * time.Second

	// ObjectActionRequestTimeout bounds one object action's requests to the
	// cluster, so a call the cluster never answers fails instead of holding its
	// caller. It is longer than the API server's default 60-second request limit,
	// so a write the server gives up on normally gets the server's answer first.
	// The requests before the write (permission check, reads) share it.
	ObjectActionRequestTimeout = 70 * time.Second

	// KindOnlyDiscoveryTimeout bounds kind-only discovery walks.
	KindOnlyDiscoveryTimeout = 10 * time.Second

	// GVKResolveTimeout bounds discovery used to resolve a GroupVersionKind.
	GVKResolveTimeout = 15 * time.Second

	// EndpointSliceLookupTimeout bounds EndpointSlice lookups while building Service details.
	EndpointSliceLookupTimeout = 10 * time.Second

	// DebugContainerPollInterval controls how often debug container status is polled.
	DebugContainerPollInterval = 500 * time.Millisecond

	// DebugContainerPollTimeout controls how long to wait for a debug container to start.
	DebugContainerPollTimeout = 30 * time.Second

	// NodeDebugPodPollInterval controls how often a node shell's debug pod status is polled.
	NodeDebugPodPollInterval = 500 * time.Millisecond

	// NodeDebugPodStartTimeout bounds how long a node shell waits for its debug
	// pod to run, including the image pull on that node.
	NodeDebugPodStartTimeout = 2 * time.Minute

	// NodeDebugPodDeleteTimeout bounds deleting a node shell's debug pod when
	// the session ends, including during app shutdown.
	NodeDebugPodDeleteTimeout = 10 * time.Second

	// ShellStartDrainTimeout bounds how long cluster removal and app shutdown
	// wait for cancelled node shell starts to delete their debug pods.
	ShellStartDrainTimeout = NodeDebugPodDeleteTimeout + 5*time.Second
)

// Application update settings.
const (
	// AppUpdateRequestTimeout bounds update metadata checks.
	AppUpdateRequestTimeout = 6 * time.Second
)

// Application menu settings.
const (
	// AppMenuTriggerMaxRetries caps retries while waiting for Wails context before emitting menu events.
	AppMenuTriggerMaxRetries = 3

	// AppMenuTriggerRetryDelay is the delay between menu event retry attempts.
	AppMenuTriggerRetryDelay = 100 * time.Millisecond
)

// Authentication environment settings.
const (
	// AuthEnvironmentSetupTimeout bounds login shell PATH discovery.
	AuthEnvironmentSetupTimeout = 500 * time.Millisecond

	// ClusterAuthRecoveryMaxAttempts is the default number of auth recovery attempts.
	ClusterAuthRecoveryMaxAttempts = 4

	// AuthRecoveryProgressInterval controls countdown progress emission during auth recovery backoff.
	AuthRecoveryProgressInterval = time.Second

	// ClusterAuthConnectivityRetryInterval is the delay between recovery probes
	// while a cluster is unreachable. Connectivity failures do not consume
	// recovery attempts, so this paces the open-ended reconnect loop.
	ClusterAuthConnectivityRetryInterval = 15 * time.Second

	// ClusterAuthRecoveryProbeTimeout bounds a single auth recovery probe request.
	// Sized to match the preflight timeout so an interactive exec credential plugin
	// (e.g. kubectl-oidc_login/kubelogin) has time to complete its browser-based login
	// during recovery instead of being killed mid-flow.
	ClusterAuthRecoveryProbeTimeout = 3 * time.Minute

	// ClusterAuthSteadyRetryInterval is the delay between recovery probes after
	// the auth verdict has settled to invalid. The recovery loop never stops,
	// so externally fixed credentials (e.g. a fresh SSO login) are noticed
	// without user action.
	ClusterAuthSteadyRetryInterval = time.Minute
)

// ClusterAuthRecoveryBackoffSchedule is the default delay schedule between auth recovery attempts.
var ClusterAuthRecoveryBackoffSchedule = []time.Duration{0, 5 * time.Second, 10 * time.Second, 15 * time.Second}

// Shell session settings.
const (
	// ShellSessionIdleTimeout is the inactivity window before a shell session is terminated.
	ShellSessionIdleTimeout = 30 * time.Minute

	// ShellSessionMaxDuration is the maximum lifetime of a shell session.
	ShellSessionMaxDuration = 8 * time.Hour

	// ShellSessionShutdownTimeout bounds shell process shutdown.
	ShellSessionShutdownTimeout = 30 * time.Second

	// ShellSessionCleanupInterval controls how often shell sessions are checked for expiry.
	ShellSessionCleanupInterval = time.Minute
)

// Container file copy settings.
const (
	// FileTransferRequestTimeout bounds one container directory listing and the
	// checks that run before a copy starts.
	FileTransferRequestTimeout = 30 * time.Second

	// FileTransferCancelMemory is how long a cancel is remembered for a copy
	// that has not been asked for yet: the two requests travel separately, so
	// the cancel can be handled first. The copy's request follows at once.
	FileTransferCancelMemory = time.Minute

	// FileTransferStopTimeout bounds how long cluster removal and app shutdown
	// wait for a cancelled copy to end and write nothing more. What it had
	// written stays.
	FileTransferStopTimeout = 5 * time.Second

	// FileTransferProgressInterval is how often a running copy reports progress.
	FileTransferProgressInterval = 250 * time.Millisecond

	// ContainerDirectoryMaxEntries caps the entries one listing returns.
	ContainerDirectoryMaxEntries = 2000

	// ContainerDirectoryStatBatch is how many entries one stat command
	// describes, which keeps its argument list well under exec limits.
	ContainerDirectoryStatBatch = 500

	// FileTransferDownloadBatch is how many entries one download tar command
	// archives. Exec passes a command's arguments in the request, so a long
	// selection is split over several commands of one copy.
	FileTransferDownloadBatch = 500

	// ContainerCommandOutputLimit caps the captured output of a listing command.
	ContainerCommandOutputLimit = 4 << 20
)

// Shutdown settings.
const (
	// RefreshShutdownTimeout bounds refresh manager and refresh HTTP server shutdown.
	RefreshShutdownTimeout = time.Second
)

// Manual refresh job settings.
const (
	// ManualJobMaxAttempts limits how many times we retry manual refresh operations.
	ManualJobMaxAttempts = 3

	// ManualJobRetryDelay is the base delay between manual refresh retries.
	ManualJobRetryDelay = 1 * time.Second
)
