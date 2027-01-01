package snapshot

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/luxury-yacht/app/backend/resourcemodel"
	podres "github.com/luxury-yacht/app/backend/resources/pods"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/utils/ptr"

	"github.com/luxury-yacht/app/backend/internal/config"
	"github.com/luxury-yacht/app/backend/kind/streamrows"
	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/domain"
	"github.com/luxury-yacht/app/backend/refresh/doorbell"
	"github.com/luxury-yacht/app/backend/refresh/ingest"
	"github.com/luxury-yacht/app/backend/refresh/metrics"
	"github.com/luxury-yacht/app/backend/refresh/querypage"
)

// PodBuilder serves pod rows projected at intake, scoped by namespace, node or workload.
// Each builder and its stores belong to one cluster.
type PodBuilder struct {
	maintained *typedMaintainedStore[PodSummary]
	// Usage is joined onto served copies, never stored in the maintained rows.
	metrics metrics.Provider
	// Query indexes are reused while the object version and metric revision match.
	perBuild *perBuildStoreCache[PodSummary]
}

// PodSnapshot is the payload for the pods domain. Rows carry live usage joined at
// serve from the metrics poller; Metrics is the poller's freshness/error metadata.
type PodSnapshot struct {
	ClusterMeta
	ResourceQueryEnvelope
	Rows    []PodSummary   `json:"rows"`
	Metrics PodMetricsInfo `json:"metrics"`
	// TotalCount is the number of pods in the requested scope (before search/
	// pagination). HealthCounts holds the per-filter-mode counts (keys match the
	// "health" query predicate: "unhealthy", "restarts", "not-ready"). Together
	// they let a query-backed view show total/unhealthy badges and decide whether
	// a pending health filter has matches — without retaining the live row set.
	TotalCount   int            `json:"totalCount"`
	HealthCounts map[string]int `json:"healthCounts"`
}

// podHealthFilterModes are the "health" predicate values whose scope counts the
// frontend needs (badge + pending-filter restore). Counting via the predicate
// keeps each count consistent with the filter it gates.
const podNotReadyFilter = "not-ready"

var podHealthFilterModes = []string{"unhealthy", "restarts", podNotReadyFilter}

// podSummaryUnhealthy reports whether a pod row should count as unhealthy. It is
// the single source for the "unhealthy" notion shared by the scope count and the
// "show unhealthy" query predicate, so the badge and the filter stay consistent.
func podSummaryUnhealthy(pod PodSummary) bool {
	presentation := strings.ToLower(strings.TrimSpace(pod.StatusPresentation))
	return presentation == "warning" || presentation == "error" ||
		presentation == podNotReadyFilter || presentation == "terminating"
}

func podQueryCapabilities() ResourceQueryCapabilities {
	return newTypedResourceCapabilities(
		[]string{"name", "namespace", "status", "ready", "restarts", "owner", "node", "cpu", "memory", "age"},
		[]string{"kinds", "namespaces"},
		[]string{"name", "namespace", "status", "ready", "owner", "node"},
		[]string{podres.Identity.Kind},
		typedTableFacetDescriptors(podQueryFacets())...,
	)
}

func podQueryFacets() []typedTableQueryFacet[PodSummary] {
	return []typedTableQueryFacet[PodSummary]{
		statusQueryFacet(func(pod PodSummary) string { return pod.Status }),
		podOwnerQueryFacet(),
		nodeQueryFacet(func(pod PodSummary) string { return pod.Node }),
	}
}

func podOwnerQueryFacet() typedTableQueryFacet[PodSummary] {
	return typedTableQueryFacet[PodSummary]{
		Descriptor: ResourceQueryFacetDescriptor{
			Key:         "owners",
			Label:       "Owner",
			Placeholder: "All owners",
			Searchable:  true,
			BulkActions: true,
		},
		Values: podOwnerFacetValues,
		Label:  podOwnerFacetLabel,
	}
}

// Pod Owner facet values carry complete object identities in stable JSON
// tuples: [scope, kind, name, clusterId, group, version, namespace]. A standalone
// Pod uses its own identity so selecting that row in Workloads isolates exactly
// that Pod instead of every ownerless Pod in the namespace.
func podOwnerFacetValues(pod PodSummary) []string {
	if strings.EqualFold(strings.TrimSpace(pod.OwnerKind), "none") || strings.TrimSpace(pod.OwnerName) == "" {
		return []string{encodePodOwnerFacetValue("pod", podres.Identity.Kind, pod.Ref.Name, pod.Ref.ClusterID, podres.Identity.Group, podres.Identity.Version, pod.Ref.Namespace)}
	}
	gv, err := schema.ParseGroupVersion(strings.TrimSpace(pod.OwnerAPIVersion))
	if err != nil || strings.TrimSpace(pod.OwnerKind) == "" {
		return nil
	}
	values := []string{encodePodOwnerFacetValue("owner", pod.OwnerKind, pod.OwnerName, pod.Ref.ClusterID, gv.Group, gv.Version, pod.Ref.Namespace)}
	if pod.DirectOwnerKind == "" || pod.DirectOwnerName == "" {
		return values
	}
	directGV, err := schema.ParseGroupVersion(strings.TrimSpace(pod.DirectOwnerAPIVersion))
	if err != nil {
		return values
	}
	direct := encodePodOwnerFacetValue("owner", pod.DirectOwnerKind, pod.DirectOwnerName, pod.Ref.ClusterID, directGV.Group, directGV.Version, pod.Ref.Namespace)
	if direct != values[0] {
		values = append(values, direct)
	}
	return values
}

func encodePodOwnerFacetValue(scope, kind, name, clusterID, group, version, namespace string) string {
	encoded, _ := json.Marshal([]string{scope, kind, name, clusterID, group, version, namespace})
	return string(encoded)
}

func decodePodOwnerFacetValue(value string) []string {
	var identity []string
	if err := json.Unmarshal([]byte(value), &identity); err != nil || len(identity) != 7 {
		return nil
	}
	return identity
}

func podOwnerFacetLabel(value string) string {
	identity := decodePodOwnerFacetValue(value)
	if identity == nil {
		return value
	}
	if identity[0] == "pod" {
		return "No owner: " + identity[2]
	}
	return identity[1] + "/" + identity[2]
}

// podQuerypageSchema derives the querypage Schema for the pods table from its
// typed-table adapter, reusing the adapter's exact sort-value encoder and row key so
// the engine orders rows byte-identically to the live executor. The sort fields
// mirror the sortable fields published by podQueryCapabilities; cpu/memory sort the
// live usage joined at serve.
func podQuerypageSchema() querypage.Schema[PodSummary] {
	return querypageSchemaFromAdapter(
		podTableQueryAdapter(),
		podQueryCapabilities().SortableFields,
	)
}

// PodSummary lives in the streamrows leaf so the pods package can build it; this
// alias keeps the snapshot-side name and wire JSON unchanged.
type PodSummary = streamrows.PodSummary

// podRowPublication rings the scopes a pod row is viewed at, plus the workload
// and node rows that join pod aggregates at serve.
func podRowPublication(m *typedMaintainedStore[PodSummary], bell doorbell.Bell) rowPublication[PodSummary] {
	return rowPublication[PodSummary]{
		bell: bell, domain: podDomainName, meta: m.meta,
		scopes:         podDoorbellScopes,
		derived:        podDerivedChanges,
		derivedDomains: []string{namespaceWorkloadsDomainName, nodeDomainName},
		ref: func(row PodSummary) *resourcemodel.ResourceRef {
			ref := row.Ref
			return &ref
		},
	}
}

// podDoorbellScopes are the scopes a pod row is viewed at: its namespace and All
// Namespaces, its node, and the workload scopes of its collapsed owner and of its
// direct owner (a ReplicaSet-scoped Pods tab subscribes to the direct owner).
func podDoorbellScopes(row PodSummary) []string {
	var scopes []string
	if row.Ref.Namespace != "" {
		scopes = append(scopes, namespaceDoorbellScopes(row.Ref.Namespace)...)
	}
	if row.Node != "" {
		scopes = append(scopes, refresh.NodeSelector(row.Node).String())
	}
	if row.OwnerKind != "" && row.OwnerKind != "None" && row.OwnerName != "" && row.OwnerName != "None" {
		if scope := workloadDoorbellScope(row.Ref.Namespace, row.OwnerAPIVersion, row.OwnerKind, row.OwnerName); scope != "" {
			scopes = append(scopes, scope)
		}
	}
	if row.DirectOwnerKind != "" && row.DirectOwnerName != "" {
		if scope := workloadDoorbellScope(row.Ref.Namespace, row.DirectOwnerAPIVersion, row.DirectOwnerKind, row.DirectOwnerName); scope != "" {
			scopes = append(scopes, scope)
		}
	}
	return scopes
}

func workloadDoorbellScope(namespace, apiVersion, kind, name string) string {
	if namespace == "" || apiVersion == "" || kind == "" || name == "" {
		return ""
	}
	gv, err := schema.ParseGroupVersion(apiVersion)
	if err != nil || gv.Version == "" {
		return ""
	}
	return refresh.WorkloadSelector(refresh.ObjectScopeIdentity{Namespace: namespace, GVK: gv.WithKind(kind), Name: name}).String()
}

// podDerivedChanges rings the workload rows of the pod's namespace (a pod changes
// its owner's aggregates, or is a standalone workload row itself) and its node's row.
func podDerivedChanges(row PodSummary) []doorbell.Change {
	changes := []doorbell.Change{{
		Domain: namespaceWorkloadsDomainName,
		Source: doorbell.SourceObject,
		Target: doorbell.Scopes(namespaceDoorbellScopes(row.Ref.Namespace)...),
	}}
	if row.Node != "" {
		changes = append(changes, doorbell.Change{
			Domain: nodeDomainName,
			Source: doorbell.SourceObject,
			Target: doorbell.Scopes(clusterDoorbellScopes()...),
		})
	}
	return changes
}

// PodMetricsInfo mirrors metrics poller metadata for pods.
type PodMetricsInfo struct {
	CollectedAt int64 `json:"collectedAt,omitempty"`
	Stale       bool  `json:"stale"`
	// StaleAfterSeconds ships the staleness threshold so the frontend can flip
	// the stale banner client-side: the poller rings no doorbell on failure, so
	// on a quiet cluster nothing refetches to refresh a server-computed Stale.
	StaleAfterSeconds   int64  `json:"staleAfterSeconds,omitempty"`
	LastError           string `json:"lastError,omitempty"`
	ConsecutiveFailures int    `json:"consecutiveFailures,omitempty"`
	SuccessCount        uint64 `json:"successCount"`
	FailureCount        uint64 `json:"failureCount"`
}

const podDomainName = "pods"

var podSource = typedTableResourceSource{Kind: PodGVK.Kind, Group: PodGVR.Group, Resource: PodGVR.Resource}

// Object panels select a workload by scope. Attached tables and the Owner
// filter use exact identities, possibly spanning several namespaces.
func podOwnerNamespaces(query typedTableQuery) map[schema.GroupVersionKind][]string {
	selected := make(map[schema.GroupVersionKind][]string)
	selector, _ := domain.ParseDomainSelector(podDomainName, query.BaseScope)
	if selector.Kind == refresh.ScopeSelectorWorkload {
		selected[selector.Object.GVK] = []string{selector.Object.Namespace}
	}
	if len(query.Request.Facets["owners"]) == 0 {
		return selected
	}
	namespaces := typedTableQueryNamespaces(podDomainName, query)
	for _, value := range query.Request.Facets["owners"] {
		id := decodePodOwnerFacetValue(value)
		if id == nil || id[0] != "owner" || id[3] != query.Request.ClusterID {
			continue
		}
		if len(namespaces) > 0 && !slices.Contains(namespaces, id[6]) {
			continue
		}
		gvk := schema.GroupVersionKind{Group: id[4], Version: id[5], Kind: id[1]}
		selected[gvk] = append(selected[gvk], id[6])
	}
	return selected
}

// A direct owner is on the Pod itself. Missing the next hop only hides
// rows when the query specifically requests that ancestor.
func podQuerySources(ctx context.Context, query typedTableQuery) ([]typedTableResourceSource, []ResourceQueryIssue) {
	sources := []typedTableResourceSource{podSource}
	issues := typedTableQueryResourceIssues(ctx, podDomainName, query, []typedTableResourceSource{podSource})
	selected := podOwnerNamespaces(query)
	for _, join := range podControllerJoins {
		source := join.tableSource()
		sources = append(sources, source)
		namespaces := selected[join.parent]
		if len(namespaces) == 0 {
			continue
		}
		query.Request.Namespaces = namespaces
		source.QueryKinds = []string{PodGVK.Kind}
		source.Impact = fmt.Sprintf("The table uses %s to match Pods to %s.", pluralKind(source.Kind), pluralKind(join.parent.Kind))
		issues = append(issues, typedTableQueryResourceIssues(ctx, podDomainName, query, []typedTableResourceSource{source})...)
	}
	return withTypedTableResourceReadiness(ctx, podDomainName, sources), issues
}

// RegisterPodDomain registers the pods snapshot domain.
//
// The per-cluster maintained store of pod rows is fed by the owned pod reflector's
// Table-half ingest Sink — the bespoke pod projector (NewPodIngestProjector) builds
// the object-state PodSummary at intake. With no typed lister, the builder serves EVERY
// scope (namespace/node/workload) from the store rows, which carry the resolved Node
// and owner the scope filters need. ingestManager may be nil in a unit test, in which
// case the store has no feed.
func RegisterPodDomain(reg *domain.Registry, provider metrics.Provider, clusterMeta ClusterMeta, ingestManager *ingest.IngestManager, bell doorbell.Bell) error {
	// Maintain a per-cluster store of pod rows, fed by the pod
	// reflector's Table-half Sink. The sink is registered BEFORE the ingest manager
	// starts (this runs during registration), so the snapshot sync gate guarantees the
	// store is populated before the first Build serves from it.
	maintained := newTypedMaintainedStore(clusterMeta, podQuerypageSchema(), podTableQueryAdapter())
	reg.RegisterMaintainedStore(podDomainName, maintained) // spill/restore across Cold/re-warm
	if ingestManager != nil {
		ingestManager.AddSink(PodGVR, maintained.sinkFor("", podRowPublication(maintained, bell)))
	}

	builder := &PodBuilder{
		maintained: maintained,
		metrics:    provider,
		perBuild:   &perBuildStoreCache[PodSummary]{},
	}

	return reg.Register(refresh.DomainConfig{
		Name:          podDomainName,
		BuildSnapshot: builder.Build,
	})
}

// Build returns the pod snapshot for the requested scope.
func (b *PodBuilder) Build(ctx context.Context, scope string) (*refresh.Snapshot, error) {
	meta := ClusterMetaFromContext(ctx)
	clusterID, trimmed := refresh.SplitClusterScope(scope)
	trimmed = strings.TrimSpace(trimmed)
	if trimmed == "" {
		return nil, fmt.Errorf("pods scope is required")
	}

	podUsage, metricsMetadata := latestPodMetrics(b.metrics)
	revision := metricRevisionFromMetadata(metricsMetadata)
	_, query, err := parseTypedTableQueryScope(clusterID, trimmed, podDomainName, revision)
	if err != nil {
		return nil, err
	}

	sources, issues := podQuerySources(ctx, query)
	summaries, version, err := b.collectSummariesFromStore(query, tableVisibility(ctx, podDomainName, sources))
	if err != nil {
		return nil, err
	}
	// Join the latest poller usage onto the served copies. The maintained store's
	// rows carry no usage: a metric tick changes only this serve output
	// and the metric source clock, never the stored rows or the object version.
	overlayPodMetrics(summaries, podUsage)

	adapter := podTableQueryAdapter()
	healthCounts := podHealthCounts(summaries, adapter)

	// Pre-sort by (namespace, name) ONLY for the window branch, which truncates
	// input order. The query branch re-sorts via the engine and ignores this
	// order — sorting the full scope there is wasted work on every doorbell
	// refetch (pinned by TestPodBuilderWindowScopeOrdersRowsByNamespaceThenName).
	if !query.Enabled {
		sort.Slice(summaries, func(i, j int) bool {
			if summaries[i].Ref.Namespace == summaries[j].Ref.Namespace {
				return summaries[i].Ref.Name < summaries[j].Ref.Name
			}
			return summaries[i].Ref.Namespace < summaries[j].Ref.Namespace
		})
	}

	// Serve the query branch through the querypage engine (proven byte-equivalent to
	// the bespoke typed-table executor in querypage_pods_test.go); the window branch
	// and all envelope wiring are unchanged.
	resolved := resolveTypedSnapshotPageViaStore(
		podDomainName,
		summaries,
		query,
		adapter,
		podQuerypageSchema(),
		newTypedSnapshotPageConfig(
			podQueryCapabilities(),
			config.SnapshotNamespacePodsEntryLimit,
			"pods",
			func(PodSummary) string { return podres.Identity.Kind },
			issues,
		),
		withPerBuildCache(b.perBuild, strconv.FormatUint(version, 10)+" "+tableAccessFingerprint(ctx, podDomainName)),
	)

	snapshot := &refresh.Snapshot{
		Domain:         podDomainName,
		Scope:          refresh.JoinClusterScope(clusterID, trimmed),
		Version:        version,
		SourceVersions: metricSourceVersions(revision),
		Payload: PodSnapshot{
			ClusterMeta:           meta,
			ResourceQueryEnvelope: resolved.Envelope,
			Rows:                  resolved.Rows,
			Metrics:               podMetricsInfoFromMetadata(metricsMetadata),
			TotalCount:            len(summaries),
			HealthCounts:          healthCounts,
		},
		Stats: resolved.Stats,
	}

	return snapshot, nil
}

// Count through the table predicate so badges and their filters use the same policy.
func podHealthCounts(rows []PodSummary, adapter typedTableQueryAdapter[PodSummary]) map[string]int {
	counts := map[string]int{}
	for _, row := range rows {
		for _, mode := range podHealthFilterModes {
			if adapter.Predicate(row, "health", mode) {
				counts[mode]++
			}
		}
	}
	return counts
}

// collectSummariesFromStore filters intake-projected rows by the requested scope.
// The store's version changes on intake updates, independently of metrics. It is
// read before the rows: an update in between then shows as a newer version
// instead of being missed.
func (b *PodBuilder) collectSummariesFromStore(query typedTableQuery, visible rowVisibility) ([]PodSummary, uint64, error) {
	version := b.maintained.snapshotVersion()
	all := b.maintained.store.Snapshot()
	allowed := all[:0]
	parent := podQueryParent(query)
	for _, row := range all {
		if !visible(b.maintained.adapter.Kind(row), row.Ref.Namespace) {
			continue
		}
		restrictPodOwner(&row, visible)
		if parent.matches(row) {
			allowed = append(allowed, row)
		}
	}
	rows, err := filterPodRowsByScope(allowed, query.BaseScope)
	if err != nil {
		return nil, 0, err
	}
	return rows, version, nil
}

// A panel or attached table can narrow its existing selector to one instance.
// User-selected Owner filters can span multiple owners and carry no parent UID.
type podParent struct {
	uid string
	gvk schema.GroupVersionKind
}

func podQueryParent(query typedTableQuery) podParent {
	uid := resourceQueryPredicatesToMap(query.Request.Predicates)["parentUid"]
	if uid == "" {
		return podParent{}
	}
	selector, _ := domain.ParseDomainSelector(podDomainName, query.BaseScope)
	if selector.Kind == refresh.ScopeSelectorWorkload {
		return podParent{uid: uid, gvk: selector.Object.GVK}
	}
	if values := query.Request.Facets["owners"]; len(values) == 1 {
		if id := decodePodOwnerFacetValue(values[0]); id != nil {
			return podParent{uid: uid, gvk: schema.GroupVersionKind{Group: id[4], Version: id[5], Kind: id[1]}}
		}
	}
	return podParent{uid: uid}
}

// Check the UID on the selected hop before scope counts and pagination. The
// workload selector or exact owner facet also checks the name and namespace.
func (p podParent) matches(row PodSummary) bool {
	if p.uid == "" {
		return true
	}
	switch p.gvk {
	case PodGVK:
		return p.uid == row.Ref.UID
	case schema.FromAPIVersionAndKind(row.DirectOwnerAPIVersion, row.DirectOwnerKind):
		return p.uid == row.DirectOwnerUID
	case schema.FromAPIVersionAndKind(row.OwnerAPIVersion, row.OwnerKind):
		return p.uid == row.OwnerUID
	}
	return false
}

// filterPodRowsByScope matches node and namespace scopes against projected rows,
// and workload scopes against their resolved and direct owner identities.
func filterPodRowsByScope(rows []PodSummary, scope string) ([]PodSummary, error) {
	selector, err := domain.ParseDomainSelector(podDomainName, scope)
	if err != nil {
		return nil, err
	}
	switch selector.Kind {
	case refresh.ScopeSelectorNode:
		return filterPodRows(rows, func(row PodSummary) bool { return row.Node == selector.Node }), nil
	case refresh.ScopeSelectorWorkload:
		return filterPodRows(rows, func(row PodSummary) bool { return podRowMatchesWorkload(row, selector.Object) }), nil
	case refresh.ScopeSelectorNamespace:
		return filterPodRows(rows, func(row PodSummary) bool { return row.Ref.Namespace == selector.Namespace }), nil
	case refresh.ScopeSelectorAllNamespaces:
		return append([]PodSummary(nil), rows...), nil
	default:
		return nil, fmt.Errorf("pods scope %q selects no pods", scope)
	}
}

func filterPodRows(rows []PodSummary, keep func(PodSummary) bool) []PodSummary {
	out := make([]PodSummary, 0, len(rows))
	for _, row := range rows {
		if keep(row) {
			out = append(out, row)
		}
	}
	return out
}

// podRowMatchesWorkload accepts either the direct controller or resolved owner.
// ReplicaSet panels need the direct owner even after resolution to a Deployment.
func podRowMatchesWorkload(row PodSummary, workload refresh.ObjectScopeIdentity) bool {
	if row.Ref.Namespace != workload.Namespace {
		return false
	}
	return ownerTripleMatchesScope(row.DirectOwnerAPIVersion, row.DirectOwnerKind, row.DirectOwnerName, workload) ||
		ownerTripleMatchesScope(row.OwnerAPIVersion, row.OwnerKind, row.OwnerName, workload)
}

// ownerTripleMatchesScope compares the complete owner identity with the scope.
func ownerTripleMatchesScope(apiVersion, kind, name string, workload refresh.ObjectScopeIdentity) bool {
	gv, err := schema.ParseGroupVersion(apiVersion)
	if err != nil {
		return false
	}
	return gv.WithKind(kind) == workload.GVK && name == workload.Name
}

// metricSampleValid reports whether a metrics sample may be overlaid onto an object
// row whose creation time is creationMillis (UnixMilli, 0 if unknown). A sample is
// rejected when (a) it is absent (ok=false) or (b) it was scraped before the object
// was created — i.e. it belongs to a prior incarnation of a same-named object (a pod
// deleted and recreated under the same name with a new UID). metrics-server exposes
// no UID, so the sample-Timestamp-vs-creationTimestamp comparison is the sound proxy
// for the plan's name->UID join (v2 architecture Risk #9 / §3.6). A zero sample
// Timestamp (e.g. a test or a metrics source that omits it) is treated as valid so
// real-zero usage still renders its numbers. Freshness is capped at the scrape
// interval, which the plan accepts.
func metricSampleValid(ok bool, sampleTime time.Time, creationMillis int64) bool {
	if !ok {
		return false
	}
	if creationMillis > 0 && !sampleTime.IsZero() && sampleTime.UnixMilli() < creationMillis {
		return false
	}
	return true
}

// overlayPodMetrics joins an explicit metrics sample onto the SERVED row copies
// (never the stored rows). A pod with no sample, or a sample that predates the
// row's creation (a recreated same-name pod inheriting a prior incarnation's
// numbers), carries no usage rather than stale or zero numbers.
func overlayPodMetrics(rows []PodSummary, podUsage map[string]metrics.PodUsage) {
	for i := range rows {
		usage, ok := podUsage[rows[i].Ref.Namespace+"/"+rows[i].Ref.Name]
		var cpu, memory *int64
		if metricSampleValid(ok, usage.Timestamp, rows[i].AgeTimestamp) {
			cpu, memory = ptr.To(usage.CPUUsageMilli), ptr.To(usage.MemoryUsageBytes)
		}
		rows[i].CPUUsageMilli, rows[i].MemoryUsageBytes = cpu, memory
	}
}

func podTableQueryAdapter() typedTableQueryAdapter[PodSummary] {
	return typedTableQueryAdapter[PodSummary]{
		MetadataText: func(row PodSummary) []string { return tableMetadataSearchText(row.Metadata) },
		Key: func(pod PodSummary) string {
			return fmt.Sprintf("%s/%s", strings.ToLower(pod.Ref.Namespace), strings.ToLower(pod.Ref.Name))
		},
		AnchorKey: func(_, namespace, name string) string {
			return fmt.Sprintf("%s/%s", strings.ToLower(namespace), strings.ToLower(name))
		},
		Namespace: func(pod PodSummary) string { return pod.Ref.Namespace },
		Kind:      func(PodSummary) string { return podres.Identity.Kind },
		Facets:    podQueryFacets(),
		SearchText: func(pod PodSummary) []string {
			return []string{
				pod.Ref.Name,
				pod.Ref.Namespace,
				pod.Status,
				pod.Ready,
				pod.OwnerKind,
				pod.OwnerName,
				pod.Node,
			}
		},
		Predicate: func(pod PodSummary, field, value string) bool {
			switch strings.ToLower(strings.TrimSpace(field)) {
			case "health":
				switch strings.ToLower(strings.TrimSpace(value)) {
				case "restarts":
					return pod.Restarts > 0
				case podNotReadyFilter:
					ready, total, ok := parseReadyPair(pod.Ready)
					status := strings.ToLower(strings.TrimSpace(pod.Status))
					return ok && total > 0 && ready < total && status != "completed"
				case "unhealthy":
					return podSummaryUnhealthy(pod)
				default:
					return true
				}
			default:
				return true
			}
		},
		SortValue: func(pod PodSummary, field string) string {
			switch strings.ToLower(field) {
			case "namespace":
				return pod.Ref.Namespace
			case "status":
				return pod.Status
			case "ready":
				return pod.Ready
			case "restarts":
				return strconv.Itoa(int(pod.Restarts))
			case "owner":
				return pod.OwnerName
			case "node":
				return pod.Node
			case "age":
				return pod.Age
			default:
				return pod.Ref.Name
			}
		},
		NumericSort: func(pod PodSummary, field string) (float64, bool) {
			switch strings.ToLower(field) {
			case "cpu":
				return usageSortValue(pod.CPUUsageMilli)
			case "memory":
				return usageSortValue(pod.MemoryUsageBytes)
			case "restarts":
				return float64(pod.Restarts), true
			case "ready":
				ready, total, ok := parseReadyPair(pod.Ready)
				if !ok {
					// Keep "ready" uniformly numeric so the page sort and keyset
					// cursor agree; an unparseable pair sorts first ascending.
					return math.Inf(-1), true
				}
				return float64(ready*1000000 + total), true
			case "age":
				return numericAgeSortValue(pod.AgeTimestamp)
			default:
				return 0, false
			}
		},
	}
}

func parseReadyPair(value string) (int, int, bool) {
	parts := strings.Split(strings.TrimSpace(value), "/")
	if len(parts) != 2 {
		return 0, 0, false
	}
	ready, readyErr := strconv.Atoi(strings.TrimSpace(parts[0]))
	total, totalErr := strconv.Atoi(strings.TrimSpace(parts[1]))
	if readyErr != nil || totalErr != nil {
		return 0, 0, false
	}
	return ready, total, true
}

func parseReadyPairInt32(value string) (int32, int32, bool) {
	parts := strings.Split(strings.TrimSpace(value), "/")
	if len(parts) != 2 {
		return 0, 0, false
	}
	ready, readyErr := strconv.ParseInt(strings.TrimSpace(parts[0]), 10, 32)
	total, totalErr := strconv.ParseInt(strings.TrimSpace(parts[1]), 10, 32)
	if readyErr != nil || totalErr != nil {
		return 0, 0, false
	}
	return int32(ready), int32(total), true
}

func parsePodResourceVersion(pod *corev1.Pod) uint64 {
	if pod == nil {
		return 0
	}
	if rv := pod.ResourceVersion; rv != "" {
		if parsed, err := strconv.ParseUint(rv, 10, 64); err == nil {
			return parsed
		}
	}
	return uint64(pod.CreationTimestamp.UnixNano())
}
