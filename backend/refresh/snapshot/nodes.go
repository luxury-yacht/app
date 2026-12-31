package snapshot

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/luxury-yacht/app/backend/internal/config"
	"github.com/luxury-yacht/app/backend/internal/parallel"
	"github.com/luxury-yacht/app/backend/internal/timeutil"
	"github.com/luxury-yacht/app/backend/kind/streamrows"
	"github.com/luxury-yacht/app/backend/objectcatalog"
	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/domain"
	"github.com/luxury-yacht/app/backend/refresh/doorbell"
	"github.com/luxury-yacht/app/backend/refresh/ingest"
	"github.com/luxury-yacht/app/backend/refresh/metrics"
	"github.com/luxury-yacht/app/backend/refresh/permissions"
	"github.com/luxury-yacht/app/backend/refresh/querypage"
	nodepkg "github.com/luxury-yacht/app/backend/resources/nodes"
	podres "github.com/luxury-yacht/app/backend/resources/pods"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// nodeDomainIngestSource is everything the feed-backed nodes domain still reads from the
// ingest manager AFTER the node OWN-rows moved to the maintained store: the cut pod kind's
// projected aggregation rows (podAggregateIngestSource) and the node store revision for the
// version (nodeIngestSource — only StoreRevision is still read here; the node-sync
// gate stays for the cluster-overview consumer). *ingest.IngestManager satisfies both.
type nodeDomainIngestSource interface {
	nodeIngestSource
	podAggregateIngestSource
}

// NodeBuilder constructs node snapshots from the cut node kind's projected OWN-fields rows
// served straight from a per-cluster maintained store (fed by the node reflector's Table-half
// ingest Sink — same pattern as pods) plus the cut pod kind's projected aggregation rows read
// from the ingest manager, re-joining pod aggregates + metrics onto each node row at serve.
type NodeBuilder struct {
	// maintained is the per-cluster store of node OWN-rows (NodeSummary), fed by the node
	// reflector's Table-half Sink. Build serves own-rows straight from it. nil in a unit test
	// with no store wired, in which case no nodes are served.
	maintained *typedMaintainedStore[NodeSummary]
	// ingest still supplies the per-node pod-aggregate join rows and the store revisions for the
	// version; the node OWN-rows no longer come from here.
	ingest nodeDomainIngestSource
	// metrics supplies the poller usage joined onto the served rows AT SERVE — usage is
	// never written to the maintained store, so a metric tick cannot re-project stored
	// rows. nil (a unit test) serves rows without usage.
	metrics metrics.Provider
	// perBuild reuses the per-Build engine store across page turns/sort flips
	// while the version watermark + metric tick are unchanged (plan P6). The
	// list-fallback builder deliberately passes no cache.
	perBuild *perBuildStoreCache[NodeSummary]
}

// NodeListBuilder assembles node payloads by issuing direct list calls.
type NodeListBuilder struct {
	namespaces []string
	client     kubernetes.Interface
	metrics    metrics.Provider
}

// NodeSnapshot is the payload for the nodes domain. Rows carry live usage joined at
// serve from the metrics poller; Metrics is the poller's freshness/error metadata.
type NodeSnapshot struct {
	ClusterMeta
	ResourceQueryEnvelope
	Rows    []NodeSummary   `json:"rows"`
	Metrics NodeMetricsInfo `json:"metrics"`
}

func nodeQueryCapabilities() ResourceQueryCapabilities {
	return newTypedResourceCapabilities(
		[]string{"name", "kind", "status", "roles", "version", "cpu", "memory", "pods", "restarts", "age"},
		nil,
		[]string{"name", "status", "roles", "version", "internalIP", "externalIP"},
		nil, // no kind filtering
		typedTableFacetDescriptors(nodeQueryFacets())...,
	)
}

func nodeQueryFacets() []typedTableQueryFacet[NodeSummary] {
	return []typedTableQueryFacet[NodeSummary]{
		statusQueryFacet(func(row NodeSummary) string { return row.Status }),
	}
}

// nodesQuerypageSchema derives the querypage Schema for the nodes table from its
// typed-table adapter (reusing the adapter's exact sort encoder + row key), so the
// engine orders rows byte-identically to the live executor. cpu/memory sort the
// live usage joined at serve.
func nodesQuerypageSchema() querypage.Schema[NodeSummary] {
	return querypageSchemaFromAdapter(nodeTableQueryAdapter(), nodeQueryCapabilities().SortableFields)
}

// NodeMetricsInfo captures metadata about metrics collection.
type NodeMetricsInfo struct {
	CollectedAt int64 `json:"collectedAt,omitempty"`
	Stale       bool  `json:"stale"`
	// StaleAfterSeconds ships the staleness threshold so the frontend can flip
	// the stale banner client-side; see PodMetricsInfo.StaleAfterSeconds.
	StaleAfterSeconds   int64  `json:"staleAfterSeconds,omitempty"`
	LastError           string `json:"lastError,omitempty"`
	ConsecutiveFailures int    `json:"consecutiveFailures,omitempty"`
	SuccessCount        uint64 `json:"successCount"`
	FailureCount        uint64 `json:"failureCount"`
}

// NodeSummary and its sub-types live in the streamrows leaf so every streaming
// row type has one home; these aliases keep the snapshot-side names and wire JSON.
type NodeSummary = streamrows.NodeSummary

// NodeTaint represents a node taint in snapshot payload.
type NodeTaint = streamrows.NodeTaint

// RegisterNodeDomain registers the nodes snapshot domain. Node and pods are both cut to the
// ingest path. The node OWN-rows are served from a per-cluster maintained store fed by the
// node reflector's Table-half ingest Sink — the SAME mechanism pods uses (RegisterPodDomain):
// the bespoke node projector (NewNodeIngestProjector) builds the same OWN-fields NodeSummary
// the maintained store holds, so the served own-rows are byte-identical and the serve-time
// pod-aggregate join is unchanged. The Sink is registered BEFORE the ingest
// manager starts (this runs during registration), so the snapshot sync gate guarantees the
// store is populated before the first Build serves from it. The per-node pod aggregation still
// comes from the ingest manager. ingestManager may be nil in a unit test, in which case the
// store has no feed and no pods are read.
// nodeDomainName is the Nodes table's refresh domain.
const nodeDomainName = "nodes"

func RegisterNodeDomain(reg *domain.Registry, provider metrics.Provider, clusterMeta ClusterMeta, ingestManager *ingest.IngestManager, bell doorbell.Bell) error {
	maintained := newTypedMaintainedStore(clusterMeta, nodesQuerypageSchema(), nodeTableQueryAdapter())
	reg.RegisterMaintainedStore(nodeDomainName, maintained) // spill/restore across Cold/re-warm
	if ingestManager != nil {
		ingestManager.AddBundleSink(NodeGVR, maintained.sinkFor("", clusterRowPublication(maintained, nodeDomainName, bell)))
	}

	builder := &NodeBuilder{
		maintained: maintained,
		ingest:     ingestManager,
		metrics:    provider,
		perBuild:   &perBuildStoreCache[NodeSummary]{},
	}
	return reg.Register(refresh.DomainConfig{
		Name:          "nodes",
		BuildSnapshot: builder.Build,
	})
}

// RegisterNodeDomainList registers a list-based fallback node domain, used when
// pods cannot be read. It lists nodes from the API server and has no maintained
// store to ring for it, so the node ingest store does: its reflector runs
// whenever nodes can be listed and watched. ingestManager may be nil in a unit
// test.
func RegisterNodeDomainList(
	reg *domain.Registry,
	client kubernetes.Interface,
	namespaces []string,
	provider metrics.Provider,
	ingestManager *ingest.IngestManager,
	bell doorbell.Bell,
) error {
	if client == nil {
		return fmt.Errorf("nodes: kubernetes client is nil")
	}
	if ingestManager != nil {
		ingestManager.AddBundleSink(NodeGVR, nodeListChangeSink{bell: bell})
	}
	builder := &NodeListBuilder{
		namespaces: slices.Clone(namespaces),
		client:     client,
		metrics:    provider,
	}
	return reg.Register(refresh.DomainConfig{
		Name:          "nodes",
		RuntimePolicy: refresh.RuntimePolicyDirectList,
		BuildSnapshot: builder.Build,
	})
}

// nodeListChangeSink rings the Nodes table after the node ingest store applies
// a change, for the LIST fallback. The API server already holds any change the
// watch delivered, so the fallback's next LIST sees it. Nodes are
// cluster-scoped, so a relist is one bulk ReplaceBundles and rings once.
type nodeListChangeSink struct {
	bell doorbell.Bell
}

func (s nodeListChangeSink) UpsertBundle(bundle ingest.Bundle) {
	s.bell.Ring(nodeListChange(bundle, doorbell.MessageTypeModified))
}

func (s nodeListChangeSink) DeleteBundle(bundle ingest.Bundle) {
	s.bell.Ring(nodeListChange(bundle, doorbell.MessageTypeDeleted))
}

func (s nodeListChangeSink) ReplaceBundles([]ingest.Bundle) {
	s.bell.Ring(nodeListChange(ingest.Bundle{}, doorbell.MessageTypeModified))
}

// nodeListChange is the Nodes ring for one node bundle; a bundle without a
// catalog half (a relist) rings without an object Ref.
func nodeListChange(bundle ingest.Bundle, kind doorbell.MessageType) doorbell.Change {
	change := doorbell.Change{
		Domain: nodeDomainName,
		Source: doorbell.SourceObject,
		Target: doorbell.Scopes(clusterDoorbellScopes()...),
		Type:   kind,
	}
	if catalog, ok := bundle.Catalog.(objectcatalog.Summary); ok {
		ref := catalog.Ref
		change.Ref = &ref
		change.ResourceVersion = catalog.ResourceVersion
	}
	return change
}

// Build returns the node snapshot payload. The node OWN-rows and the per-node pod aggregation
// both read the projected rows from ingest (node and pods are cut — no typed listers); the
// per-node pod-aggregate join AND the latest poller usage are re-joined onto each own-row at
// serve. The store rows stay usage-free: a metric tick changes only the served copies and the
// metric source clock, never the object version.
func (b *NodeBuilder) Build(ctx context.Context, scope string) (*refresh.Snapshot, error) {
	nodeUsage, metadata := latestNodeMetrics(b.metrics)
	version := ingestStoreRevision(b.ingest, NodeGVR, PodGVR)
	return buildNodeSnapshotFromIngestUsage(
		ctx,
		scope,
		nodeIngestSnapshotInputs{
			ownRows: b.ownRows(),
			// Both stores count: the rows join pod aggregates, so pod changes must
			// advance the version or the reused per-build store serves stale pod counts.
			storeVersion:  version,
			podAggregates: nodePodAggregates(ctx, b.ingest),
			usage: nodeUsageInputs{
				nodes: nodeUsage, metadata: metadata,
			},
		},
		// Reuse the per-Build engine store across page turns/sort flips while
		// the version and metric tick (DynamicRevision, in the cache key) are
		// unchanged. The same version keys the cache: pod-aggregate changes
		// advance it, so re-joined rows can never serve stale from the cache.
		withPerBuildCache(b.perBuild, strconv.FormatUint(version, 10)+" "+tableAccessFingerprint(ctx, nodeDomainName)),
	)
}

// ownRows returns the node OWN-fields NodeSummary rows from the maintained store (the rows the
// node reflector's Table-half Sink feeds). Nodes are cluster-scoped (no namespace) and the
// store holds the single node kind, so it reads every node row. A nil store (a unit test with
// no store wired) yields no rows.
func (b *NodeBuilder) ownRows() []NodeSummary {
	if b.maintained == nil {
		return nil
	}
	return b.maintained.rows("", map[string]bool{nodepkg.Identity.Kind: true})
}

// Build returns the node snapshot payload using direct list API calls.
func (b *NodeListBuilder) Build(ctx context.Context, scope string) (*refresh.Snapshot, error) {
	// Each list task owns its result; RunLimited joins both before these are read.
	var (
		nodes    []*corev1.Node
		pods     []*corev1.Pod
		readable []string
	)

	tasks := []func(context.Context) error{
		func(ctx context.Context) error {
			resp, err := b.client.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
			if err != nil {
				return err
			}
			nodes = parallel.CopyToPointers(resp.Items)
			return nil
		},
		func(ctx context.Context) error {
			var err error
			pods, readable, err = listScopedPods(ctx, b.client, b.namespaces)
			return err
		},
	}

	if err := parallel.RunLimited(ctx, 2, tasks...); err != nil {
		return nil, err
	}

	// The list fallback projects its typed pods to the same PodAggregate rows the
	// feed path reads from ingest, so the shared aggregation stays byte-equivalent.
	// WorkloadKind is unused by the nodes domain, so a nil RS lister is correct here.
	// Pod RVs fold into the version watermark for the same reason the ingest path
	// folds the pod store RV: pod changes alter served aggregates and must
	// advance it.
	aggregates := make([]streamrows.PodAggregate, 0, len(pods))
	var podsVersion uint64
	for _, pod := range pods {
		if pod == nil {
			continue
		}
		aggregates = append(aggregates, projectPodAggregate(pod, nil))
		if v := parsePodResourceVersion(pod); v > podsVersion {
			podsVersion = v
		}
	}
	nodeUsage, metadata := latestNodeMetrics(b.metrics)
	ctx = withResourceReadiness(ctx, podListReadiness(b.namespaces, readable))
	return buildNodeSnapshotFromUsage(ctx, scope, nodeSnapshotInputs{
		nodes: nodes, podAggregates: aggregates, podsVersion: podsVersion,
		usage: nodeUsageInputs{nodes: nodeUsage, metadata: metadata},
	})
}

// A successful empty list is ready. A forbidden sibling contributes a
// partial-access notice even when the permission review had allowed it.
func podListReadiness(namespaces, readable []string) map[string]refresh.ResourceReadiness {
	pods := permissions.ResourceKey("", "pods")
	states := map[string]refresh.ResourceReadiness{pods: refresh.ResourceReadinessUnavailable}
	if len(readable) > 0 {
		states[pods] = refresh.ResourceReadinessReady
	}
	if len(namespaces) > 0 {
		for _, ns := range namespaces {
			states[refresh.NamespaceReadinessKey(pods, ns)] = refresh.ResourceReadinessUnavailable
		}
		for _, ns := range readable {
			states[refresh.NamespaceReadinessKey(pods, ns)] = refresh.ResourceReadinessReady
		}
	}
	return states
}

// buildNodeSnapshotFromUsage assembles node summaries using pre-resolved
// metrics maps. This is the metrics-as-parameter path required by the
// resource-stream projection contract: stream handlers fetch the usage
// snapshot once and pass it in, so per-event row projection is
// deterministic and tests can use fixture metrics. The pod aggregation reads the
// projected PodAggregate rows (the same rows the typed-pod path produced), so pods is
// never touched here.
type nodeUsageInputs struct {
	nodes    map[string]metrics.NodeUsage
	metadata metrics.Metadata
}

type nodeSnapshotInputs struct {
	nodes         []*corev1.Node
	podAggregates []streamrows.PodAggregate
	// podsVersion is the max RV of the pods the aggregates were projected from;
	// it floors the version watermark so pod-driven aggregate changes advance
	// the validator (0 when the caller has no pod versions, e.g. the
	// single-node stream projection, which never reads the snapshot version).
	podsVersion uint64
	usage       nodeUsageInputs
}

func buildNodeSnapshotFromUsage(ctx context.Context, scope string, inputs nodeSnapshotInputs) (*refresh.Snapshot, error) {
	meta := ClusterMetaFromContext(ctx)
	ownRows := make([]NodeSummary, 0, len(inputs.nodes))
	version := inputs.podsVersion
	for _, node := range inputs.nodes {
		if node == nil {
			continue
		}
		ownRows = append(ownRows, buildNodeOwnSummary(meta, node))
		version = max(version, parseNodeResourceVersion(node))
	}
	return buildNodeSnapshotFromIngestUsage(ctx, scope, nodeIngestSnapshotInputs{
		ownRows:       ownRows,
		storeVersion:  version,
		podAggregates: inputs.podAggregates,
		usage:         inputs.usage,
	})
}

// buildNodeSnapshotFromIngestUsage assembles the node snapshot from the cut node kind's
// projected OWN-fields NodeSummary rows (read from the ingest store) instead of typed nodes.
// It re-joins the per-node pod aggregates + metrics onto each own-row exactly as the typed
// serve loop does, so the resulting rows are byte-identical. storeVersion is the ingest stores'
// revision, or the highest listed resourceVersion for the list fallback.
type nodeIngestSnapshotInputs struct {
	ownRows       []NodeSummary
	storeVersion  uint64
	podAggregates []streamrows.PodAggregate
	usage         nodeUsageInputs
}

func buildNodeSnapshotFromIngestUsage(ctx context.Context, scope string, inputs nodeIngestSnapshotInputs, opts ...typedServeOption[NodeSummary]) (*refresh.Snapshot, error) {
	items := make([]NodeSummary, 0, len(inputs.ownRows))
	podsByNode := podAggregatesByNode(inputs.podAggregates)
	for _, own := range inputs.ownRows {
		items = append(items, reaggregateNodeSummary(own, podsByNode[own.Ref.Name], inputs.usage.nodes))
	}
	return finishNodeSnapshot(ctx, scope, items, inputs.storeVersion, inputs.usage.metadata, opts...)
}

// podAggregatesByNode groups the projected pod aggregates by their NodeName for the per-node
// resource/restart/metric join. An aggregate with no NodeName (an unscheduled pod) is dropped,
// matching the pre-cut loop's `if agg.NodeName != ""` guard.
func podAggregatesByNode(podAggregates []streamrows.PodAggregate) map[string][]streamrows.PodAggregate {
	podsByNode := make(map[string][]streamrows.PodAggregate)
	for _, agg := range podAggregates {
		if agg.NodeName != "" {
			podsByNode[agg.NodeName] = append(podsByNode[agg.NodeName], agg)
		}
	}
	return podsByNode
}

// finishNodeSnapshot is the shared tail both node serve paths (typed list-fallback and ingest)
// run after they assemble the per-node NodeSummary rows + version watermark: it resolves the
// query page and builds the snapshot payload. This is the part of the build that is identical
// regardless of whether the rows came from typed nodes or the ingest store. metricsMetadata is
// the poller sample the rows were joined with: its revision is stamped as the snapshot's
// metric source clock (so a metric tick breaks the 304 validator without moving the object
// Version) and its freshness/error state is published as the payload's Metrics block.
func finishNodeSnapshot(
	ctx context.Context,
	scope string,
	items []NodeSummary,
	version uint64,
	metricsMetadata metrics.Metadata,
	opts ...typedServeOption[NodeSummary],
) (*refresh.Snapshot, error) {
	meta := ClusterMetaFromContext(ctx)
	clusterID, trimmed := refresh.SplitClusterScope(scope)
	revision := metricRevisionFromMetadata(metricsMetadata)
	_, query, err := parseTypedTableQueryScope(clusterID, strings.TrimSpace(trimmed), "nodes", revision)
	if err != nil {
		// Every typed builder rejects a malformed query scope; silently serving
		// default-ordered rows under the requested identity is a contract hole.
		return nil, err
	}
	issues := typedTableQueryResourceIssues(ctx, "nodes", query, []typedTableResourceSource{
		{Kind: nodepkg.Identity.Kind, Group: "", Resource: "nodes", State: typedTableResourceAvailable},
		{Kind: podres.Identity.Kind, Group: "", Resource: "pods", State: typedTableResourceAvailable, QueryKinds: []string{nodepkg.Identity.Kind}},
	})

	resolved := resolveTypedSnapshotPageViaStore(
		"nodes",
		items,
		query,
		nodeTableQueryAdapter(),
		nodesQuerypageSchema(),
		newTypedSnapshotPageConfig(
			nodeQueryCapabilities(),
			config.SnapshotClusterNodesEntryLimit,
			"nodes",
			func(NodeSummary) string { return nodepkg.Identity.Kind },
			issues,
		),
		opts...,
	)
	// The window snapshot is the canonical unscoped refresh payload; only the
	// query page publishes the request scope.
	snapshotScope := ""
	if query.Enabled {
		snapshotScope = refresh.JoinClusterScope(clusterID, strings.TrimSpace(trimmed))
	}
	return &refresh.Snapshot{
		Domain:         "nodes",
		Scope:          snapshotScope,
		Version:        version,
		SourceVersions: metricSourceVersions(revision),
		Payload: NodeSnapshot{
			ClusterMeta:           meta,
			ResourceQueryEnvelope: resolved.Envelope,
			Rows:                  resolved.Rows,
			Metrics:               nodeMetricsInfoFromMetadata(metricsMetadata),
		},
		Stats: resolved.Stats,
	}, nil
}

func nodeUsageOrEmpty(m map[string]metrics.NodeUsage) map[string]metrics.NodeUsage {
	if m == nil {
		return map[string]metrics.NodeUsage{}
	}
	return m
}

func podUsageOrEmpty(m map[string]metrics.PodUsage) map[string]metrics.PodUsage {
	if m == nil {
		return map[string]metrics.PodUsage{}
	}
	return m
}

func extractRoles(labels map[string]string) []string {
	roles := []string{}
	for key := range labels {
		if role, ok := strings.CutPrefix(key, "node-role.kubernetes.io/"); ok && role != "" {
			roles = append(roles, role)
		}
	}
	return roles
}

func parseNodeResourceVersion(node *corev1.Node) uint64 {
	if node == nil {
		return 0
	}
	if rv := node.ResourceVersion; rv != "" {
		if parsed, err := strconv.ParseUint(rv, 10, 64); err == nil {
			return parsed
		}
	}
	return uint64(node.CreationTimestamp.UnixNano())
}

func findNodeAddress(node *corev1.Node, addressType corev1.NodeAddressType) string {
	if node == nil {
		return ""
	}
	for _, addr := range node.Status.Addresses {
		if addr.Type == addressType {
			return addr.Address
		}
	}
	return ""
}

func formatRoles(roles []string) string {
	if len(roles) == 0 {
		return "worker"
	}
	sort.Strings(roles)
	filtered := make([]string, 0, len(roles))
	var last string
	for i, role := range roles {
		if role == "" {
			continue
		}
		if i == 0 || role != last {
			filtered = append(filtered, role)
			last = role
		}
	}
	if len(filtered) == 0 {
		return "worker"
	}
	return strings.Join(filtered, ",")
}

func formatAge(t time.Time) string {
	return timeutil.FormatAge(t)
}

// aggregatePodResources totals a node's pods. unfinished counts those that use one
// of the node's pod slots.
func aggregatePodResources(pods []streamrows.PodAggregate) (cpuReq, cpuLim, memReq, memLim int64, restarts int32, unfinished int) {
	for _, agg := range pods {
		if !podres.FinishedPhase(corev1.PodPhase(agg.Phase)) {
			unfinished++
		}
		cpuReq += agg.CPURequestMilli
		cpuLim += agg.CPULimitMilli
		memReq += agg.MemRequestBytes
		memLim += agg.MemLimitBytes
		// Node restart total counts container + init statuses only (no ephemeral),
		// which RestartCountContainersInit carries.
		restarts += agg.RestartCountContainersInit
	}
	return
}

func convertTaints(taints []corev1.Taint) []NodeTaint {
	if len(taints) == 0 {
		return nil
	}
	out := make([]NodeTaint, 0, len(taints))
	for _, taint := range taints {
		out = append(out, NodeTaint{
			Key:    taint.Key,
			Value:  taint.Value,
			Effect: string(taint.Effect),
		})
	}
	return out
}
