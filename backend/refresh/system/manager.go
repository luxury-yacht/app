/*
 * backend/refresh/system/manager.go
 *
 * Refresh manager subsystem for Kubernetes clusters.
 * Coordinates the collection of resource summaries, permission checks, and event streaming.
 */

package system

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	apiextensionsclientset "k8s.io/apiextensions-apiserver/pkg/client/clientset/clientset"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/klog/v2"
	metricsclient "k8s.io/metrics/pkg/client/clientset/versioned"
	gatewayversioned "sigs.k8s.io/gateway-api/pkg/client/clientset/versioned"

	"github.com/luxury-yacht/app/backend/internal/applog"
	"github.com/luxury-yacht/app/backend/internal/config"
	"github.com/luxury-yacht/app/backend/internal/errorstatus"
	"github.com/luxury-yacht/app/backend/kind/kindregistry"
	"github.com/luxury-yacht/app/backend/kind/streamrows"
	"github.com/luxury-yacht/app/backend/nodemaintenance"
	"github.com/luxury-yacht/app/backend/objectcatalog"
	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/containerlogsstream"
	"github.com/luxury-yacht/app/backend/refresh/domain"
	"github.com/luxury-yacht/app/backend/refresh/domainpermissions"
	"github.com/luxury-yacht/app/backend/refresh/doorbell"
	"github.com/luxury-yacht/app/backend/refresh/ingest"
	"github.com/luxury-yacht/app/backend/refresh/metrics"
	"github.com/luxury-yacht/app/backend/refresh/permissions"
	"github.com/luxury-yacht/app/backend/refresh/resourcestream"
	"github.com/luxury-yacht/app/backend/refresh/snapshot"
	"github.com/luxury-yacht/app/backend/refresh/telemetry"
	"github.com/luxury-yacht/app/backend/resourcemodel"
	"github.com/luxury-yacht/app/backend/resources/apiextensions"
	"github.com/luxury-yacht/app/backend/resources/common"
)

const metricsAPIGroup = "metrics.k8s.io"

// PermissionIssue captures domains that could not be registered due to missing permissions or transient errors.
type PermissionIssue struct {
	Domain   string // The domain that encountered a permission issue.
	Resource string // The specific resource that caused the permission issue.
	Err      error  // The error encountered while accessing the resource.
}

// Config contains the dependencies required to initialise the refresh manager.
type Config struct {
	KubernetesClient             kubernetes.Interface                     // Kubernetes client for API interactions.
	MetricsClient                *metricsclient.Clientset                 // Metrics client for collecting cluster metrics.
	RestConfig                   *rest.Config                             // REST configuration for Kubernetes client.
	MetricsInterval              time.Duration                            // Interval for collecting metrics.
	APIExtensionsClient          apiextensionsclientset.Interface         // Client for API extensions.
	GatewayClient                gatewayversioned.Interface               // Gateway API client for direct Gateway API resource access.
	GatewayAPIPresence           common.GatewayAPIPresence                // Installed Gateway API kind set.
	DynamicClient                dynamic.Interface                        // Dynamic client for interacting with Kubernetes resources.
	ObjectDetailsProvider        snapshot.ObjectDetailProvider            // Provider for detailed object information.
	Logger                       containerlogsstream.Logger               // Logger for recording refresh operations.
	ObjectCatalogService         func() *objectcatalog.Service            // Function to get the object catalog service.
	ObjectCatalogNamespaces      func() []snapshot.CatalogNamespaceGroup  // Function to get the object catalog namespaces.
	ContainerLogsTargetLimiter   *containerlogsstream.GlobalTargetLimiter // Shared global limiter for container logs stream targets.
	ContainerLogsPerScopeLimit   containerlogsstream.ScopeLimit           // Shared limit of each container logs stream.
	NodeMaintenanceStore         *nodemaintenance.Store                   // Shared process-owned, cluster-keyed drain state.
	ClusterID                    string                                   // stable identifier for cluster-scoped keys
	ClusterName                  string                                   // display name for cluster in payloads
	AttentionIgnoreRules         snapshot.AttentionIgnoreRules
	AttentionIgnoredObjectPruner func(resourcemodel.ResourceRef)
	// AllowedNamespaces is the cluster's namespace scope
	// (docs/architecture/namespace-scope.md). Empty means cluster-wide. Enforced by
	// the permission checker's scope fan-out, the scoped namespaces domain,
	// and the ingest manager's per-namespace reflectors.
	AllowedNamespaces []string
}

// Subsystem bundles the refresh manager and supporting services.
type Subsystem struct {
	Manager          *refresh.Manager        // Refresh manager for coordinating resource updates.
	Telemetry        *telemetry.Recorder     // Telemetry recorder for capturing metrics and events.
	PermissionIssues []PermissionIssue       // List of permission issues encountered during refresh.
	PermissionGrants *permissions.Grants     // List/watch decisions this generation was built with.
	gatewayKinds     *gatewayKinds           // Gateway API kinds this generation was built with.
	IngestManager    *ingest.IngestManager   // Owned-reflector ingestion manager for cut kinds.
	RuntimePerms     *permissions.Checker    // Checker for runtime permissions.
	Registry         *domain.Registry        // Registry for managing domain information.
	SnapshotService  refresh.SnapshotBuilder // Service for managing snapshots.
	ManualQueue      refresh.ManualQueue     // Queue for manual refresh requests.
	ResourceStream   *resourcestream.Manager // Manager for resource streams.
	ContainerLogs    *containerlogsstream.Handler
	ClusterMeta      snapshot.ClusterMeta // Metadata about the cluster.
	// APIServer is the address and certificate authority of the server this
	// generation reads. Data saved from it is valid for that server alone.
	APIServer string
	// Every doorbell producer rings ResourceStream and schedules its timers
	// through it, so ResourceStream.StopProducers is the generation's one
	// shutdown barrier. NamespaceNotifier gates cooling on workload readiness,
	// Refresh's response-cache eviction handlers record into ObjectDetailsNotifier, and
	// the ignore service targets IgnoreTargets, which reaches the Attention
	// and Best Practices indexes.
	NamespaceNotifier     *snapshot.NamespaceChangeNotifier
	ObjectDetailsNotifier *snapshot.ObjectDetailsChangeNotifier
	AttentionIndex        *snapshot.ClusterAttentionIndex
	BestPracticesIndex    *snapshot.ClusterBestPracticesIndex
	IgnoreTargets         *snapshot.FindingIgnoreTargets
	// NamespacesDoorbell is the post-ring observer slot on the namespaces
	// doorbell; the app attaches the cluster-Ready self-build hook here (see
	// app_refresh_setup) once the aggregate service exists.
	NamespacesDoorbell *NamespacesDoorbellObserver

	// Cooled marks a subsystem in the governor's Cold-tier SERVING state: its reflectors,
	// metrics poller, and permission revalidation are stopped (heap reclaimed) and its
	// maintained stores have been swapped to off-heap mmap-backed columns, but it stays
	// registered and serves Build queries from those stores (its SnapshotService runs a
	// cooled, always-settled feed hub). A cooled subsystem is non-nil but NOT live:
	// the reconnect loop rebuilds a fresh, live subsystem once the governor wants one.
	Cooled atomic.Bool
	// StopMu keeps cooling and the final stop apart: the stop reads the tables that
	// cooling replaces, and then releases the files those are served from.
	StopMu sync.Mutex

	// coldPreparation is the server-owned gate in front of Cooled. Its context is
	// owned by this subsystem generation so replacement/teardown can stop both an
	// in-flight build and its retry loop.
	coldPreparationMu      sync.Mutex
	coldPreparationState   coldPreparationState
	coldPreparationStarted time.Time
	coldPreparationCancel  context.CancelFunc
}

type coldPreparationState uint8

const (
	coldPreparationNotStarted coldPreparationState = iota
	coldPreparationRunning
	coldPreparationReady
)

// BeginColdPreparation elects one goroutine to prepare the retained snapshots
// required before this subsystem may stop its live producers. The returned
// context is canceled when this subsystem generation stops.
func (s *Subsystem) BeginColdPreparation(parent context.Context, startedAt time.Time) (context.Context, bool) {
	if s == nil || parent == nil {
		return nil, false
	}
	s.coldPreparationMu.Lock()
	defer s.coldPreparationMu.Unlock()
	if s.coldPreparationState != coldPreparationNotStarted {
		return nil, false
	}
	ctx, cancel := context.WithCancel(parent)
	s.coldPreparationState = coldPreparationRunning
	s.coldPreparationStarted = startedAt
	s.coldPreparationCancel = cancel
	return ctx, true
}

// MarkColdServingReady records that the retained baseline has been built from
// settled sources and this subsystem is eligible for the Cold serving tier.
func (s *Subsystem) MarkColdServingReady() {
	if s == nil {
		return
	}
	s.coldPreparationMu.Lock()
	if s.coldPreparationState == coldPreparationRunning {
		s.coldPreparationState = coldPreparationReady
	}
	cancel := s.coldPreparationCancel
	s.coldPreparationCancel = nil
	s.coldPreparationMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// CancelColdPreparation stops work owned by this subsystem generation.
func (s *Subsystem) CancelColdPreparation() {
	if s == nil {
		return
	}
	s.coldPreparationMu.Lock()
	cancel := s.coldPreparationCancel
	s.coldPreparationCancel = nil
	s.coldPreparationState = coldPreparationNotStarted
	s.coldPreparationStarted = time.Time{}
	s.coldPreparationMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// ColdServingReady reports whether the server-owned retained baseline exists.
func (s *Subsystem) ColdServingReady() bool {
	if s == nil {
		return false
	}
	s.coldPreparationMu.Lock()
	defer s.coldPreparationMu.Unlock()
	return s.coldPreparationState == coldPreparationReady
}

// ColdPreparationAge reports how long this generation has been preparing its
// retained baseline. Ready and not-started generations are not pending.
func (s *Subsystem) ColdPreparationAge(now time.Time) (time.Duration, bool) {
	if s == nil {
		return 0, false
	}
	s.coldPreparationMu.Lock()
	defer s.coldPreparationMu.Unlock()
	if s.coldPreparationState != coldPreparationRunning || s.coldPreparationStarted.IsZero() {
		return 0, false
	}
	age := now.Sub(s.coldPreparationStarted)
	if age < 0 {
		age = 0
	}
	return age, true
}

// scopedResourcePredicate reports which resources' permission checks fan out
// over a configured namespace scope (docs/architecture/namespace-scope.md): exactly
// the namespaced built-in kinds, because their owned reflectors partition per
// namespace. A check's scope must match its data source's scope — scoping
// the check for a cluster-wide source would register domains that then serve
// silently-empty data.
func scopedResourcePredicate() func(group, resource string) bool {
	scoped := make(map[string]struct{})
	for _, d := range kindregistry.All {
		if d.Identity.Namespaced {
			scoped[d.Identity.Group+"/"+d.Identity.Resource] = struct{}{}
		}
	}
	return func(group, resource string) bool {
		_, ok := scoped[group+"/"+resource]
		return ok
	}
}

func newPermissionInfrastructure(cfg Config) (*permissions.Checker, *permissions.Grants, error) {
	runtimePerms := permissions.NewChecker(cfg.KubernetesClient, cfg.ClusterID, 0)
	if len(cfg.AllowedNamespaces) > 0 {
		runtimePerms.SetScope(cfg.AllowedNamespaces, scopedResourcePredicate())
	}
	if err := ingest.DisableWatchList(); err != nil {
		return nil, nil, fmt.Errorf("configure reflector startup transport: %w", err)
	}
	return runtimePerms, permissions.NewGrants(runtimePerms), nil
}

func newIngestInfrastructure(cfg Config, runtimePerms *permissions.Checker, grants *permissions.Grants) (*ingest.IngestManager, error) {
	clusterMeta := snapshot.ClusterMeta{ClusterID: cfg.ClusterID, ClusterName: cfg.ClusterName}
	manager := ingest.NewIngestManager(
		streamrows.ClusterMeta{ClusterID: cfg.ClusterID, ClusterName: cfg.ClusterName},
		cfg.KubernetesClient,
		cfg.APIExtensionsClient,
		&ingest.GatewaySource{Client: cfg.GatewayClient, Presence: cfg.GatewayAPIPresence},
		cfg.AllowedNamespaces...,
	)
	manager.SetDynamicClient(cfg.DynamicClient)
	registerIngestProjectors(manager, cfg.ClusterID)
	registerPodReflector(manager, clusterMeta)
	if err := registerWorkloadReflectors(manager, clusterMeta); err != nil {
		return nil, err
	}
	if err := registerReplicaSetReflector(manager, clusterMeta); err != nil {
		return nil, err
	}
	registerNetworkReflectors(manager, clusterMeta)
	registerNodeReflector(manager, clusterMeta)
	if err := registerNamespaceReflector(manager, clusterMeta); err != nil {
		return nil, err
	}
	if err := registerEventReflector(manager, clusterMeta); err != nil {
		return nil, err
	}
	// Before registerCustomResourceIngest, which attaches to this reflector's store.
	registerCustomResourceDefinitionReflector(manager, clusterMeta)
	manager.SetPermissionFilter(ingestPermissionFilter(runtimePerms, grants))
	if err := snapshot.RegisterPodControllerView(manager); err != nil {
		return nil, err
	}
	registerCustomResourceIngest(manager, cfg.ClusterID)
	return manager, nil
}

type permissionIssueRecorder struct {
	issues []PermissionIssue
}

func (r *permissionIssueRecorder) append(domainName, resource string, errs ...error) {
	err := errors.Join(errs...)
	if err == nil {
		return
	}
	r.issues = append(r.issues, PermissionIssue{Domain: domainName, Resource: resource, Err: err})
}

func logPermissionSkip(domainName, group, resource string) {
	klog.V(2).Infof("Skipping registration for domain %s: insufficient permission to list %s/%s", domainName, group, resource)
}

func newMetricsServices(ctx context.Context, cfg Config, gate *permissionGate, recorder *telemetry.Recorder, issues *permissionIssueRecorder, bell doorbell.Bell) (refresh.MetricsPoller, metrics.Provider) {
	checks := []listCheck{
		{group: metricsAPIGroup, resource: "nodes"},
		{group: metricsAPIGroup, resource: "pods"},
	}
	results := gate.runListChecks(ctx, checks)
	metricErrors := gate.listErrors(results)
	issues.append("metrics-poller", metricsAPIGroup+"/nodes,pods", metricErrors...)
	if len(metricErrors) == 0 && gate.allListAllowed(results) {
		return newEnabledMetricsServices(cfg, recorder, bell)
	}
	logPermissionSkip("metrics-poller", metricsAPIGroup, "nodes/pods")
	return newDisabledMetricsServices(cfg, gate, results)
}

func newEnabledMetricsServices(cfg Config, recorder *telemetry.Recorder, bell doorbell.Bell) (refresh.MetricsPoller, metrics.Provider) {
	poller := metrics.NewPoller(cfg.MetricsClient, cfg.RestConfig, cfg.MetricsInterval, recorder)
	poller.SetLogger(applog.ClusterScoped(cfg.Logger, cfg.ClusterID, cfg.ClusterName))
	poller.SetAllowedNamespaces(cfg.AllowedNamespaces)
	poller.SetCollectionObserver(metricsSignalObserver(bell))
	demandPoller := metrics.NewDemandPoller(poller, poller, cfg.MetricsInterval*3)
	return demandPoller, demandPoller
}

func newDisabledMetricsServices(cfg Config, gate *permissionGate, results []listCheckResult) (refresh.MetricsPoller, metrics.Provider) {
	nodesErr := gate.listErrFor(results, metricsAPIGroup, "nodes")
	podsErr := gate.listErrFor(results, metricsAPIGroup, "pods")
	reason, detail := disabledMetricsReason(gate.listAllowedByKey(results), nodesErr, podsErr)
	applog.Warn(cfg.Logger, detail, "Metrics")
	disabled := metrics.NewDisabledPoller(reason)
	return disabled, disabled
}

func disabledMetricsReason(allowed map[string]bool, nodesErr, podsErr error) (string, string) {
	if nodesErr == nil && podsErr == nil {
		return "Insufficient permissions for Metrics API", fmt.Sprintf(
			"metrics polling disabled: access denied for %s (nodesAllowed=%t podsAllowed=%t)",
			metricsAPIGroup,
			allowed[metricsAPIGroup+"/nodes"],
			allowed[metricsAPIGroup+"/pods"],
		)
	}
	return "Metrics API not found (metrics-server)", fmt.Sprintf(
		"metrics polling disabled: metrics API discovery failed (nodesErr=%v podsErr=%v)",
		nodesErr,
		podsErr,
	)
}

func restServerHost(cfg *rest.Config) string {
	if cfg == nil {
		return ""
	}
	return cfg.Host
}

// subsystemPreflightRequests are the permission checks of the subsystem's own
// readers, which no domain declares: the metrics poller's, and the
// CustomResourceDefinition reflector's (it feeds the object catalog and the
// dynamic custom-resource sources; no table lists definitions). Priming runs
// them in parallel with the domains' checks, so the reflector's own admission
// check (ingestPermissionFilter, which records the decision that revalidation
// rechecks) is served from the cache instead of reviewing inline at start.
func subsystemPreflightRequests() []permissions.Request {
	definitions := apiextensions.Identity
	return []permissions.Request{
		{Group: metricsAPIGroup, Resource: "nodes", Verb: "list"},
		{Group: metricsAPIGroup, Resource: "pods", Verb: "list"},
		{Group: definitions.Group, Resource: definitions.Resource, Verb: "list"},
		{Group: definitions.Group, Resource: definitions.Resource, Verb: "watch"},
	}
}

// requireClusterAnswer fails when the cluster answers none of the subsystem's own
// permission checks. A subsystem built without an answer could only refuse every
// view, which reads as missing access, and would ask each check again in turn.
func requireClusterAnswer(ctx context.Context, grants *permissions.Grants) error {
	err := grants.Prime(ctx, subsystemPreflightRequests())
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if grants.Snapshot() != nil || errorstatus.ClusterAnswered(err) {
		return nil
	}
	return errorstatus.ClusterNotReady(fmt.Errorf("the cluster did not answer any permission check: %w", err))
}

func registerSubsystemDomains(ctx context.Context, grants *permissions.Grants, gate *permissionGate, runtimePerms *permissions.Checker, registrations []domainRegistration) error {
	preflight := preflightRequests(registrations, subsystemPreflightRequests())
	// The preflight budget bounds only priming. Reviews it leaves uncached are
	// retried by the gate checks, so only caller cancellation aborts the build.
	preflightCtx, cancel := context.WithTimeout(ctx, config.PermissionPreflightTimeout)
	_ = grants.Prime(preflightCtx, preflight)
	cancel()
	if err := ctx.Err(); err != nil {
		return err
	}
	return registerDomains(ctx, gate, runtimePerms, registrations)
}

// NewSubsystemWithServices returns a fully wired refresh subsystem. The
// snapshot service and the resource stream (the generation's doorbell) are
// built before any domain registers, so every producer receives its doorbell
// at construction.
func NewSubsystemWithServices(ctx context.Context, cfg Config) (*Subsystem, error) {
	registry := domain.New()
	runtimePerms, grants, err := newPermissionInfrastructure(cfg)
	if err != nil {
		return nil, err
	}
	if err := requireClusterAnswer(ctx, grants); err != nil {
		return nil, err
	}
	ingestManager, err := newIngestInfrastructure(cfg, runtimePerms, grants)
	if err != nil {
		return nil, err
	}
	built := false
	defer func() {
		if !built {
			ingestManager.Stop()
		}
	}()
	views, err := snapshot.RegisterRelationshipViews(ingestManager, cfg.ClusterID)
	if err != nil {
		return nil, err
	}
	hub := newIngestHub(ingestManager)
	issues := &permissionIssueRecorder{}
	gate := newPermissionGate(registry, grants, issues.append, logPermissionSkip)

	telemetryRecorder := telemetry.NewRecorder()
	telemetryRecorder.SetClusterMeta(cfg.ClusterID, cfg.ClusterName)

	clusterMeta := snapshot.ClusterMeta{ClusterID: cfg.ClusterID, ClusterName: cfg.ClusterName}
	snapshotService := snapshot.NewServiceWithPermissions(
		registry,
		telemetryRecorder,
		clusterMeta,
		runtimePerms,
	).WithLogger(applog.ClusterScoped(cfg.Logger, cfg.ClusterID, cfg.ClusterName)).
		WithFeedHub(hub)
	containerLogsHandler, resourceManager, err := registerStreamHandlers(streamDeps{
		cfg:         cfg,
		telemetry:   telemetryRecorder,
		clusterMeta: clusterMeta,
		queries:     snapshotService.Queries,
	})
	if err != nil {
		return nil, err
	}
	defer func() {
		if !built {
			resourceManager.Stop()
			containerLogsHandler.Stop()
		}
	}()
	metricsPoller, metricsProvider := newMetricsServices(ctx, cfg, gate, telemetryRecorder, issues, resourceManager)

	var namespaceNotifier *snapshot.NamespaceChangeNotifier
	var attentionIndex *snapshot.ClusterAttentionIndex
	var bestPracticesIndex *snapshot.ClusterBestPracticesIndex
	namespacesDoorbell := &NamespacesDoorbellObserver{}
	deps := registrationDeps{
		views:               views,
		registry:            registry,
		permissionGrants:    grants,
		runtimePerms:        runtimePerms,
		ingestManager:       ingestManager,
		metricsProvider:     metricsProvider,
		cfg:                 cfg,
		serverHost:          restServerHost(cfg.RestConfig),
		bell:                resourceManager,
		afterNamespacesRing: namespacesDoorbell.Invoke,
		noteNamespaceNotifier: func(notifier *snapshot.NamespaceChangeNotifier) {
			namespaceNotifier = notifier
		},
		noteAttentionIndex: func(index *snapshot.ClusterAttentionIndex) {
			attentionIndex = index
		},
		noteBestPracticesIndex: func(index *snapshot.ClusterBestPracticesIndex) {
			bestPracticesIndex = index
		},
		bestPracticesIndex: func() snapshot.ObjectBestPracticesJoiner {
			// A nil index must stay a nil interface, or Details would join
			// through it.
			if bestPracticesIndex == nil {
				return nil
			}
			return bestPracticesIndex
		},
	}

	registrations := domainRegistrations(ctx, deps)
	snapshotService.WithDomainReadiness(domainReadinessResources(registrations))
	if err := registerSubsystemDomains(ctx, grants, gate, runtimePerms, registrations); err != nil {
		return nil, err
	}
	queue := refresh.NewInMemoryQueue()

	manager := refresh.NewManager(registry, hub, snapshotService, metricsPoller, queue)

	built = true
	return &Subsystem{
		Manager:               manager,
		Telemetry:             telemetryRecorder,
		PermissionIssues:      issues.issues,
		PermissionGrants:      grants,
		gatewayKinds:          newGatewayKinds(cfg.GatewayAPIPresence),
		IngestManager:         ingestManager,
		RuntimePerms:          runtimePerms,
		Registry:              registry,
		SnapshotService:       snapshotService,
		ManualQueue:           queue,
		ResourceStream:        resourceManager,
		ContainerLogs:         containerLogsHandler,
		ClusterMeta:           clusterMeta,
		NamespaceNotifier:     namespaceNotifier,
		ObjectDetailsNotifier: snapshot.NewObjectDetailsChangeNotifier(resourceManager),
		AttentionIndex:        attentionIndex,
		BestPracticesIndex:    bestPracticesIndex,
		IgnoreTargets:         &snapshot.FindingIgnoreTargets{Attention: attentionIndex, BestPractices: bestPracticesIndex},
		NamespacesDoorbell:    namespacesDoorbell,
	}, nil
}

// CancelInFlightSnapshots stops work tied to the current live generation
// without permanently closing the snapshot service. A cooled subsystem keeps
// the same service and may accept new reads from its retained stores.
func (s *Subsystem) CancelInFlightSnapshots() {
	if s == nil || s.SnapshotService == nil {
		return
	}
	if canceler, ok := s.SnapshotService.(interface{ CancelInFlight() }); ok {
		canceler.CancelInFlight()
	}
}

// NamespacesDoorbellObserver lets the app attach a post-ring hook to the
// namespaces doorbell AFTER the subsystem is constructed — the aggregate
// snapshot service and cluster lifecycle (which the hook needs) exist only
// once every subsystem does. The doorbell path reads it lock-free; unset is
// a no-op.
type NamespacesDoorbellObserver struct {
	fn           atomic.Pointer[func(version, reason string)]
	retryPending atomic.Bool
}

// RetryNamespaceReadiness coalesces failures from concurrent startup reads.
// The generation's doorbell cancels the retry on cooling or retirement.
func (s *Subsystem) RetryNamespaceReadiness() {
	o := s.NamespacesDoorbell
	if o == nil || s.ResourceStream == nil || !o.retryPending.CompareAndSwap(false, true) {
		return
	}
	s.ResourceStream.AfterFunc(config.ClusterReconnectInterval, func() {
		o.retryPending.Store(false)
		o.Invoke("", "retry namespace readiness")
	})
}

// Set installs (or replaces) the hook.
func (o *NamespacesDoorbellObserver) Set(fn func(version, reason string)) {
	o.fn.Store(&fn)
}

// Invoke fires the hook if one is set; nil-safe. Exported so the doorbell
// closure and app-level tests share one entry point.
func (o *NamespacesDoorbellObserver) Invoke(version, reason string) {
	if o == nil {
		return
	}
	if fn := o.fn.Load(); fn != nil {
		(*fn)(version, reason)
	}
}

// metricsSignalObserver sends every completed attempt to the namespace health
// doorbell, while only successful samples ring every metric-clock domain.
// This preserves polling for poll-augmented domains while allowing a first
// failure to move Namespaces out of loading. An empty revision means no
// attempt has completed yet.
func metricsSignalObserver(bell doorbell.Bell) func(metrics.Metadata) {
	return func(metadata metrics.Metadata) {
		revision := metrics.Revision(metadata)
		if revision == "" {
			return
		}
		domains := resourcestream.MetricDoorbellDomains()
		if metadata.CollectedAt.IsZero() || metadata.ConsecutiveFailures > 0 || metadata.LastError != "" {
			domains = []string{resourcestream.NamespaceMetricsDomain}
		}
		for _, domainName := range domains {
			bell.Ring(doorbell.Change{
				Domain:  domainName,
				Source:  doorbell.SourceMetric,
				Target:  doorbell.Subscribed(),
				Version: revision,
			})
		}
	}
}

// ingestPermissionFilter builds the filter the ingest manager uses to decide each cut
// kind's parts. It skips a part ONLY on a confirmed denial (allowed==false with no
// error). On an SSAR error the part is unconfirmed: its reflector still runs — the
// per-kind sync-deadline degrade is the backstop, so a transient permission blip never
// wrongly excludes a kind with no retry — but nothing cached for it is restored, since
// a fresh LIST is the only proof the identity may still read it.
//
// The CRD reflector has no domain permission gate of its own. Use the same
// cluster-wide grants as preflight so revalidation can recover a skipped CRD
// reflector even if preflight timed out. Domains serving namespace-specific results
// also track the exact grants that launched or skipped each partition.
func ingestPermissionFilter(checker *permissions.Checker, grants *permissions.Grants) ingest.PermissionFilter {
	check := ingestVerbChecker(checker, grants)
	return func(ctx context.Context, group, resource, namespace string) ingest.PartitionAccess {
		// namespace "" is the cluster-wide part — exactly the pre-scope check.
		// A scoped part asks about ITS namespace only, so one denied namespace
		// skips one reflector, never the kind's siblings. A denied list asks
		// nothing about watch.
		access := ingest.PartitionAllowed
		for _, verb := range []string{"list", "watch"} {
			if ctx.Err() != nil {
				return ingest.PartitionUnconfirmed
			}
			ok, err := check(ctx, group, resource, verb, namespace)
			switch {
			case err != nil:
				access = ingest.PartitionUnconfirmed
			case !ok:
				return ingest.PartitionDenied
			}
		}
		return access
	}
}

// ingestVerbChecker selects which admission decisions the generation tracks.
func ingestVerbChecker(checker *permissions.Checker, grants *permissions.Grants) func(ctx context.Context, group, resource, verb, namespace string) (bool, error) {
	definitions := apiextensions.Identity
	tracked := domainpermissions.PartitionResources()
	return func(ctx context.Context, group, resource, verb, namespace string) (bool, error) {
		crd := namespace == "" && group == definitions.Group && resource == definitions.Resource
		if crd || tracked[permissions.ResourceKey(group, resource)] {
			return grants.CheckResourceVerbInNamespace(ctx, group, resource, verb, namespace)
		}
		decision, err := checker.ConfirmInNamespace(ctx, group, resource, verb, namespace)
		return decision.Allowed, err
	}
}

// RetireSnapshotServing ends reads permanently before a generation releases stores.
func (s *Subsystem) RetireSnapshotServing() {
	if s != nil {
		if service, ok := s.SnapshotService.(interface{ Retire() }); ok {
			service.Retire()
		}
	}
}
