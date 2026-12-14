package snapshot

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/luxury-yacht/app/backend/bestpractices"
	"github.com/luxury-yacht/app/backend/internal/config"
	"github.com/luxury-yacht/app/backend/objectcatalog"
	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/domain"
	"github.com/luxury-yacht/app/backend/refresh/domainpermissions"
	"github.com/luxury-yacht/app/backend/refresh/doorbell"
	"github.com/luxury-yacht/app/backend/refresh/ingest"
	"github.com/luxury-yacht/app/backend/refresh/permissions"
	"github.com/luxury-yacht/app/backend/resourcemodel"
	pdbres "github.com/luxury-yacht/app/backend/resources/poddisruptionbudget"
	podres "github.com/luxury-yacht/app/backend/resources/pods"
	"github.com/luxury-yacht/app/backend/resources/service"
)

// ClusterBestPracticesDomainName is the Best Practices table's refresh domain.
const ClusterBestPracticesDomainName = "cluster-best-practices"

// bestPracticeStoreState is the state of a store the findings are joined
// with: namespaces, which set Security levels, and the Services and budgets
// the join checks match.
type bestPracticeStoreState int

const (
	// bestPracticeStoreUnreadable: the store can't be listed, so every
	// namespace is held to baseline or a join check is skipped. It is the
	// zero state, so a store nothing reported on is never trusted.
	bestPracticeStoreUnreadable bestPracticeStoreState = iota
	// bestPracticeStorePending: the store has not synced, so what depends on
	// it is withheld: Security findings, or a join check.
	bestPracticeStorePending
	// bestPracticeStoreKnown: the store has synced.
	bestPracticeStoreKnown
)

// BestPracticeCause is one check an object fails. Type is the check ID, which
// ignore rules persist, as Attention's cause types are.
type BestPracticeCause struct {
	Type     string `json:"type"`
	Category string `json:"category"`
	Label    string `json:"label"`
	Message  string `json:"message"`
}

// BestPracticeFinding is one checked object and the checks it fails, in the
// registry's worst-first order.
type BestPracticeFinding struct {
	Ref          resourcemodel.ResourceRef            `json:"ref"`
	Metadata     *resourcemodel.ResourceTableMetadata `json:"metadata,omitempty"`
	Causes       []BestPracticeCause                  `json:"causes"`
	Age          string                               `json:"age"`
	AgeTimestamp int64                                `json:"ageTimestamp,omitempty"`
}

// ObjectBestPractices is one object's Best Practices section in Details: the
// view's findings for it, and the Security checks it would also need to pass
// to meet Restricted. Those are not findings: no ignore rule hides them and
// they never reach the view.
type ObjectBestPractices struct {
	// Delegated: the object's pod spec comes from a workload template, which
	// is checked instead.
	Delegated  bool                `json:"delegated,omitempty"`
	Findings   []BestPracticeCause `json:"findings"`
	Restricted []BestPracticeCause `json:"restricted"`
	// Issues explain namespace levels, Services or budgets that are still
	// loading or can't be listed, as the view's notice does.
	Issues []ResourceQueryIssue `json:"issues,omitempty"`
	// Ignored counts the findings ignore rules hide, so an object with none
	// left is not said to pass every check.
	Ignored int `json:"ignored,omitempty"`
}

// ClusterBestPracticesSnapshot is the Best Practices table. FindingTypes names
// every check, so the Ignored list can label ignored checks no object fails.
type ClusterBestPracticesSnapshot struct {
	ClusterMeta
	ResourceQueryEnvelope
	FindingTypes []AttentionFindingTypeDefinition `json:"findingTypes"`
	IgnoreRules  AttentionIgnoreRules             `json:"ignoreRules"`
	Rows         []BestPracticeFinding            `json:"rows"`
}

// bestPracticeObjectSource is one kind the view checks, with its own store.
type bestPracticeObjectSource struct {
	gvr  schema.GroupVersionResource
	kind string
}

func bestPracticeObjectSources() []bestPracticeObjectSource {
	sources := []bestPracticeObjectSource{{gvr: PodGVR, kind: podres.Identity.Kind}}
	for _, workload := range workloadStoreGVRKinds {
		sources = append(sources, bestPracticeObjectSource{gvr: workload.GVR, kind: workload.Kind})
	}
	return sources
}

func clusterBestPracticesSources(fed func(group, resource string) bool) []typedTableResourceSource {
	objectSources := bestPracticeObjectSources()
	sources := make([]typedTableResourceSource, 0, len(objectSources))
	for _, source := range objectSources {
		sources = append(sources, typedTableResourceSource{
			Kind: source.kind, Group: source.gvr.Group, Resource: source.gvr.Resource,
			State: typedTableSourceState(fed(source.gvr.Group, source.gvr.Resource)),
		})
	}
	return sources
}

// RegisterClusterBestPracticesDomain feeds the index from the pod, workload,
// namespace, Service and PodDisruptionBudget stores the identity may read, and
// registers the domain.
func RegisterClusterBestPracticesDomain(
	reg *domain.Registry,
	allowed domainpermissions.AllowedResources,
	meta ClusterMeta,
	ingestManager *ingest.IngestManager,
	ignoreRules AttentionIgnoreRules,
	bell doorbell.Bell,
	access func(context.Context) (domainpermissions.AccessDecision, error),
) (*ClusterBestPracticesIndex, error) {
	if reg == nil {
		return nil, fmt.Errorf("%s registry is nil", ClusterBestPracticesDomainName)
	}
	index := newClusterBestPracticesIndex(meta, bell)
	index.access = access
	index.SetIgnoreRules(ignoreRules)
	feed := func(gvr schema.GroupVersionResource, sink ingest.BundleSink) bool {
		return allowed.Allows(gvr.Group, gvr.Resource) && ingestManager != nil && ingestManager.AddBundleSink(gvr, sink)
	}
	fed := domainpermissions.AllowedResources{}
	for _, source := range bestPracticeObjectSources() {
		fed[permissions.ResourceKey(source.gvr.Group, source.gvr.Resource)] = feed(source.gvr, index.objectSink(source.gvr))
	}
	index.namespacesReadable = feed(NamespaceGVR, index.namespaceSink())
	index.services.readable = feed(index.services.gvr, index.serviceSink())
	index.budgets.readable = feed(index.budgets.gvr, index.budgetSink())
	if ingestManager != nil {
		index.partitions = ingestManager.PartitionReadinessFor
	}
	builder := &ClusterBestPracticesBuilder{index: index, sources: clusterBestPracticesSources(fed.Allows)}
	if err := reg.Register(refresh.DomainConfig{Name: ClusterBestPracticesDomainName, BuildSnapshot: builder.Build}); err != nil {
		return nil, err
	}
	return index, nil
}

// bestPracticeRecord is one checked object that fails a check or may fail a
// join check, as intake recorded it, before the joins, namespace levels and
// ignore rules apply.
type bestPracticeRecord struct {
	ref          resourcemodel.ResourceRef
	metadata     *resourcemodel.ResourceTableMetadata
	ageTimestamp int64
	result       bestpractices.Result
}

// clusterBestPracticesIndex holds one cluster's checked objects, namespace
// levels and pod selectors, fed by ingest bundle sinks. It rings the domain's doorbell only when
// what the view serves changes, so pod status churn, which re-delivers
// identical check results, never rings.
type clusterBestPracticesIndex struct {
	meta ClusterMeta
	bell doorbell.Bell

	mu      sync.Mutex
	records map[string]bestPracticeRecord
	// owners maps each source GVR to its record keys, so one kind's relist
	// replaces only that kind's records.
	owners map[string]map[string]struct{}
	// relisted holds, per source GVR, the partitions whose first relist has
	// landed; each one's first rings, even when it changes no row.
	relisted         map[string]map[string]struct{}
	standards        map[string]bestpractices.Standard
	namespacesSynced bool
	ignoreRules      AttentionIgnoreRules
	revision         uint64
	// namespacesReadable is set once at registration: false when the identity
	// can't list namespaces or the cluster has no namespace store, so levels
	// are unknown.
	namespacesReadable bool
	// services and budgets hold the pod selectors the join checks match.
	services, budgets bestPracticeSelectors
	// partitions reports a store's data state in each partition it reads. It
	// reads the store, not the sink, because a namespace-scoped store relists
	// per namespace and never sends its full set. It takes the store's lock,
	// so it is never called under mu.
	partitions func(schema.GroupVersionResource) []ingest.PartitionReadiness
	// access checks the identity's current access to the domain's sources:
	// the check the snapshot service runs before each of the domain's builds.
	// Details, which build in another domain, ask it. Nil when no runtime
	// check applies.
	access func(context.Context) (domainpermissions.AccessDecision, error)
}

// ClusterBestPracticesIndex is the subsystem-owned handle for the cluster
// Best Practices domain.
type ClusterBestPracticesIndex = clusterBestPracticesIndex

func newClusterBestPracticesIndex(meta ClusterMeta, bell doorbell.Bell) *clusterBestPracticesIndex {
	return &clusterBestPracticesIndex{
		meta:        meta,
		bell:        bell,
		records:     make(map[string]bestPracticeRecord),
		owners:      make(map[string]map[string]struct{}),
		relisted:    make(map[string]map[string]struct{}),
		standards:   make(map[string]bestpractices.Standard),
		ignoreRules: normalizeAttentionIgnoreRules(AttentionIgnoreRules{}),
		services:    newBestPracticeSelectors(ServiceGVR, service.Identity.Kind, "readiness probe"),
		budgets:     newBestPracticeSelectors(pdbres.Identity.GVR(), pdbres.Identity.Kind, "disruption budget"),
	}
}

func (i *clusterBestPracticesIndex) SetIgnoreRules(rules AttentionIgnoreRules) {
	if i == nil {
		return
	}
	rules = normalizeAttentionIgnoreRules(rules)
	i.mu.Lock()
	defer i.mu.Unlock()
	if reflect.DeepEqual(i.ignoreRules, rules) {
		return
	}
	previous := i.ignoreRules
	i.ignoreRules = rules
	i.ringLocked()
	i.ringIgnoreDetailsLocked(previous)
}

func (i *clusterBestPracticesIndex) IgnoreRules() AttentionIgnoreRules {
	if i == nil {
		return AttentionIgnoreRules{}
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	return cloneAttentionIgnoreRules(i.ignoreRules)
}

// ringLocked records one change to the served findings. Ringing takes only
// the doorbell's leaf locks, so it runs under the index lock, after the commit.
func (i *clusterBestPracticesIndex) ringLocked() {
	i.revision++
	if i.bell == nil {
		return
	}
	i.bell.Ring(doorbell.Change{
		Domain: ClusterBestPracticesDomainName,
		Source: doorbell.SourceObject,
		Target: doorbell.Scopes(clusterDoorbellScopes()...),
	})
}

// relistEnded rings the first completed relist of one source partition: a
// store that syncs empty changes no row, but what waited for it (a join
// check, or the source's own rows) is now served.
func (i *clusterBestPracticesIndex) relistEnded(owner, namespace string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.firstRelistLocked(owner, namespace) {
		i.ringLocked()
	}
}

func (i *clusterBestPracticesIndex) firstRelistLocked(owner, namespace string) bool {
	if _, seen := i.relisted[owner][namespace]; seen {
		return false
	}
	if i.relisted[owner] == nil {
		i.relisted[owner] = make(map[string]struct{})
	}
	i.relisted[owner][namespace] = struct{}{}
	return true
}

func (i *clusterBestPracticesIndex) objectSink(gvr schema.GroupVersionResource) bestPracticesObjectSink {
	return bestPracticesObjectSink{index: i, owner: gvr.String()}
}

func (i *clusterBestPracticesIndex) namespaceSink() bestPracticesNamespaceSink {
	return bestPracticesNamespaceSink{index: i}
}

// recordFromBundle reads one object's check results. key is empty for a
// bundle without this cluster's complete identity; record is nil for an
// object that can fail no check or is checked through its controller.
func (i *clusterBestPracticesIndex) recordFromBundle(bundle ingest.Bundle) (string, *bestPracticeRecord) {
	catalog, ok := bundle.Catalog.(objectcatalog.Summary)
	if !ok || !attentionRefBelongsToCluster(catalog.Ref, i.meta.ClusterID) {
		return "", nil
	}
	key := attentionRefKey(catalog.Ref)
	result, checked := bundle.Practices.(bestpractices.Result)
	if !checked || result.Delegated || !result.MayFail() {
		return key, nil
	}
	return key, &bestPracticeRecord{
		ref: catalog.Ref, metadata: catalog.Metadata,
		ageTimestamp: catalogCreationMillis(catalog), result: result,
	}
}

func catalogCreationMillis(catalog objectcatalog.Summary) int64 {
	created, err := time.Parse(time.RFC3339, catalog.CreationTimestamp)
	if err != nil {
		return 0
	}
	return created.UnixMilli()
}

func (i *clusterBestPracticesIndex) upsertObject(owner string, bundle ingest.Bundle) {
	key, record := i.recordFromBundle(bundle)
	if key == "" {
		return
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.putLocked(owner, key, record) {
		i.ringLocked()
	}
}

func (i *clusterBestPracticesIndex) deleteObject(owner string, bundle ingest.Bundle) {
	key, _ := i.recordFromBundle(bundle)
	if key == "" {
		return
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.putLocked(owner, key, nil) {
		i.ringLocked()
	}
}

// putLocked stores or removes one object's record, reporting a change.
func (i *clusterBestPracticesIndex) putLocked(owner, key string, record *bestPracticeRecord) bool {
	previous, existed := i.records[key]
	if record == nil {
		delete(i.records, key)
		delete(i.owners[owner], key)
		return existed
	}
	i.records[key] = *record
	if i.owners[owner] == nil {
		i.owners[owner] = make(map[string]struct{})
	}
	i.owners[owner][key] = struct{}{}
	return !existed || !reflect.DeepEqual(previous, *record)
}

// replaceObjects replaces one source's records with the store's full set.
func (i *clusterBestPracticesIndex) replaceObjects(owner string, bundles []ingest.Bundle) {
	next := make(map[string]*bestPracticeRecord, len(bundles))
	for _, bundle := range bundles {
		if key, record := i.recordFromBundle(bundle); record != nil {
			next[key] = record
		}
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	changed := false
	for key := range i.owners[owner] {
		if _, keep := next[key]; !keep {
			changed = i.putLocked(owner, key, nil) || changed
		}
	}
	for key, record := range next {
		changed = i.putLocked(owner, key, record) || changed
	}
	if changed {
		i.ringLocked()
	}
}

func namespaceStandardFromBundle(bundle ingest.Bundle) (string, bestpractices.Standard, bool) {
	namespace, ok := bundle.Aggregate.(*corev1.Namespace)
	if !ok || namespace == nil || namespace.Name == "" {
		return "", bestpractices.Standard{}, false
	}
	return namespace.Name, bestpractices.NamespaceStandard(namespace.Labels), true
}

// standardLocked is the namespace's standard; a namespace not seen yet is
// held to baseline, as an unlabelled one is.
func (i *clusterBestPracticesIndex) standardLocked(name string) bestpractices.Standard {
	if standard, ok := i.standards[name]; ok {
		return standard
	}
	return bestpractices.BaselineStandard()
}

func (i *clusterBestPracticesIndex) upsertNamespace(bundle ingest.Bundle) {
	name, standard, ok := namespaceStandardFromBundle(bundle)
	if !ok {
		return
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	changed := i.standardLocked(name) != standard
	i.standards[name] = standard
	if changed && i.namespacesSynced {
		i.ringJoinLocked(bestPracticeNamespaces{name: true}, false)
	}
}

func (i *clusterBestPracticesIndex) deleteNamespace(bundle ingest.Bundle) {
	name, _, ok := namespaceStandardFromBundle(bundle)
	if !ok {
		return
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	changed := i.standardLocked(name) != bestpractices.BaselineStandard()
	delete(i.standards, name)
	if changed && i.namespacesSynced {
		i.ringJoinLocked(bestPracticeNamespaces{name: true}, false)
	}
}

// replaceNamespaces installs the namespace store's full set. A listed set
// marks namespace levels known, which releases Security findings; the first
// one rings even when it changes no level.
func (i *clusterBestPracticesIndex) replaceNamespaces(bundles []ingest.Bundle, listed bool) {
	next := make(map[string]bestpractices.Standard, len(bundles))
	for _, bundle := range bundles {
		if name, standard, ok := namespaceStandardFromBundle(bundle); ok {
			next[name] = standard
		}
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	changed := i.changedStandardsLocked(next)
	i.standards = next
	if listed && !i.namespacesSynced {
		i.namespacesSynced = true
		changed = bestPracticeNamespaces{"": true}
	}
	if i.namespacesSynced {
		i.ringJoinLocked(changed, false)
	}
}

func (i *clusterBestPracticesIndex) changedStandardsLocked(next map[string]bestpractices.Standard) bestPracticeNamespaces {
	changed := bestPracticeNamespaces{}
	for name, standard := range i.standards {
		if _, kept := next[name]; !kept && standard != bestpractices.BaselineStandard() {
			changed[name] = true
		}
	}
	for name, standard := range next {
		if i.standardLocked(name) != standard {
			changed[name] = true
		}
	}
	return changed
}

// bestPracticesView is one consistent read of the index for a build.
type bestPracticesView struct {
	records          []bestPracticeRecord
	standards        map[string]bestpractices.Standard
	namespacesSynced bool
	ignoreRules      AttentionIgnoreRules
	revision         uint64
	// services and budgets are the pod selectors by namespace.
	services, budgets map[string][]labels.Selector
}

func (i *clusterBestPracticesIndex) view() bestPracticesView {
	i.mu.Lock()
	defer i.mu.Unlock()
	records := make([]bestPracticeRecord, 0, len(i.records))
	for _, record := range i.records {
		records = append(records, record)
	}
	standards := make(map[string]bestpractices.Standard, len(i.standards))
	for name, standard := range i.standards {
		standards[name] = standard
	}
	return bestPracticesView{
		records: records, standards: standards, namespacesSynced: i.namespacesSynced,
		ignoreRules: cloneAttentionIgnoreRules(i.ignoreRules), revision: i.revision,
		services: i.services.byNamespaceLocked(""), budgets: i.budgets.byNamespaceLocked(""),
	}
}

type bestPracticesObjectSink struct {
	index *clusterBestPracticesIndex
	owner string
}

func (s bestPracticesObjectSink) UpsertBundle(bundle ingest.Bundle) {
	s.index.upsertObject(s.owner, bundle)
}
func (s bestPracticesObjectSink) DeleteBundle(bundle ingest.Bundle) {
	s.index.deleteObject(s.owner, bundle)
}
func (s bestPracticesObjectSink) ReplaceBundles(bundles []ingest.Bundle) {
	s.index.replaceObjects(s.owner, bundles)
}
func (s bestPracticesObjectSink) BeginRelist(string) {
	// Nothing to stage: relisted rows update the index as they arrive, and
	// EndRelist marks the partition's first sync.
}

// EndRelist rings a partition's first sync, which an empty store marks with
// no row change.
func (s bestPracticesObjectSink) EndRelist(namespace string) {
	s.index.relistEnded(s.owner, namespace)
}

// SeedBundles rebuilds the source's records from the bundles restored from
// spill: the Practices half is retained and spilled with the store.
func (s bestPracticesObjectSink) SeedBundles(bundles []ingest.Bundle) {
	s.index.replaceObjects(s.owner, bundles)
}

type bestPracticesNamespaceSink struct {
	index *clusterBestPracticesIndex
}

func (s bestPracticesNamespaceSink) UpsertBundle(bundle ingest.Bundle) {
	s.index.upsertNamespace(bundle)
}
func (s bestPracticesNamespaceSink) DeleteBundle(bundle ingest.Bundle) {
	s.index.deleteNamespace(bundle)
}
func (s bestPracticesNamespaceSink) ReplaceBundles(bundles []ingest.Bundle) {
	s.index.replaceNamespaces(bundles, true)
}

// SeedBundlesWithScope installs the restored namespaces. They are a listed set
// only when the restore covered the cluster-wide partition; otherwise the spill
// was written before the store listed, its rows may be stale, and Security
// findings wait for the LIST.
func (s bestPracticesNamespaceSink) SeedBundlesWithScope(bundles []ingest.Bundle, clusterWide bool, _ []string) {
	s.index.replaceNamespaces(bundles, clusterWide)
}

type ClusterBestPracticesBuilder struct {
	index   *clusterBestPracticesIndex
	sources []typedTableResourceSource
}

func (b *ClusterBestPracticesBuilder) Build(ctx context.Context, scope string) (*refresh.Snapshot, error) {
	if b == nil || b.index == nil {
		return nil, fmt.Errorf("%s index is nil", ClusterBestPracticesDomainName)
	}
	meta := ClusterMetaFromContext(ctx)
	clusterID, trimmed := refresh.SplitClusterScope(scope)
	trimmed = strings.TrimSpace(trimmed)
	baseScope, query, err := parseTypedTableQueryScope(clusterID, trimmed, ClusterBestPracticesDomainName, "")
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(baseScope) != "" {
		return nil, fmt.Errorf("%s scope must be cluster-wide", ClusterBestPracticesDomainName)
	}
	sources := withTypedTableResourceReadiness(ctx, ClusterBestPracticesDomainName, b.sources)
	readable := b.index.readable(ctx)
	view := b.index.view()
	levels := b.index.namespaceLevels(readable.namespaces, view.namespacesSynced)
	join := b.index.joinFor(view, readable)
	rows := bestPracticeRows(view, levels, join, servedBestPracticeObjects(sources, readable.access))
	capabilities := capabilitiesWithAvailableKinds(clusterBestPracticesQueryCapabilities(), sources)
	adapter := bestPracticesQueryAdapter()
	resolved := resolveTypedSnapshotPageViaStore(ClusterBestPracticesDomainName, rows, query, adapter,
		querypageSchemaFromAdapter(adapter, capabilities.SortableFields),
		newTypedSnapshotPageConfig(capabilities, config.SnapshotClusterBestPracticesEntryLimit, "findings", adapter.Kind,
			slices.Concat(b.objectIssues(ctx, query, readable.access),
				bestPracticeNamespaceIssues(levels), join.forNamespaces(query.Request.Namespaces).issues())))
	snapshotScope := ""
	if query.Enabled {
		snapshotScope = refresh.JoinClusterScope(clusterID, trimmed)
	}
	return &refresh.Snapshot{
		Domain:  ClusterBestPracticesDomainName,
		Scope:   snapshotScope,
		Version: view.revision,
		Payload: ClusterBestPracticesSnapshot{
			ClusterMeta:           meta,
			ResourceQueryEnvelope: resolved.Envelope,
			FindingTypes:          BestPracticeFindingTypes(),
			IgnoreRules:           view.ignoreRules,
			Rows:                  resolved.Rows,
		},
		Stats: resolved.Stats,
	}, nil
}

// A kind can be ready across all launched reflectors while access to
// another namespace was skipped or revoked. Check coverage even when the
// selected namespace supplies no rows.
func (b *ClusterBestPracticesBuilder) objectIssues(ctx context.Context, query typedTableQuery, access bestPracticeAccess) []ResourceQueryIssue {
	byKind := make(map[string]schema.GroupVersionResource)
	for _, source := range bestPracticeObjectSources() {
		byKind[source.kind] = source.gvr
	}
	var unscoped []typedTableResourceSource
	var issues []ResourceQueryIssue
	for _, source := range b.sources {
		if !typedTableQueryNeedsSource(query, source) {
			continue
		}
		coverage := b.index.sourceCoverage(byKind[source.Kind], access)
		if coverage.byNamespace == nil || !source.State.servesRows() {
			unscoped = append(unscoped, source)
			continue
		}
		coverage = coverage.forNamespaces(query.Request.Namespaces)
		issues = append(issues, coverage.objectIssues(source.Kind)...)
	}
	return append(issues, typedTableQueryResourceIssues(ctx, ClusterBestPracticesDomainName, query, unscoped)...)
}

// bestPracticeReadable combines the cluster-wide Namespace decision with
// Service and budget coverage in each namespace. Object rows check their
// own partition through access.
type bestPracticeReadable struct {
	namespaces        bestPracticeStoreState
	services, budgets bestPracticeCoverage
	access            bestPracticeAccess
}

// readable decides, for the view and Details alike, how far a read may trust
// each optional source: the generation must have registered it and the
// current access check must still allow it. A revocation leaves the
// generation serving until a rebuild succeeds, so registration alone is not
// enough. The check is the build's own when ctx carries it, otherwise the same
// check run now. A failed review leaves its partition pending. A failed
// domain check without any confirmed access defers every dependent check.
func (i *clusterBestPracticesIndex) readable(ctx context.Context) bestPracticeReadable {
	access := i.currentAccess(ctx)
	namespaces := access(NamespaceGVR, "")
	if namespaces == bestPracticeStoreKnown && !i.namespacesReadable {
		namespaces = bestPracticeStoreUnreadable
	}
	return bestPracticeReadable{
		namespaces: namespaces,
		services:   i.selectorCoverage(&i.services, access),
		budgets:    i.selectorCoverage(&i.budgets, access),
		access:     access,
	}
}

func registeredState(registered bool) bestPracticeStoreState {
	if registered {
		return bestPracticeStoreKnown
	}
	return bestPracticeStoreUnreadable
}

type bestPracticeAccess func(schema.GroupVersionResource, string) bestPracticeStoreState

// currentAccess is the domain's current access decision for each source. No
// decision (no permission checker) restricts nothing. It may ask the API
// server, so it is never called under mu.
func (i *clusterBestPracticesIndex) currentAccess(ctx context.Context) bestPracticeAccess {
	allowed, ok := domainpermissions.AllowedResourcesFromContext(ctx, ClusterBestPracticesDomainName)
	if !ok && i.access != nil {
		decision, err := i.access(ctx)
		if err != nil {
			return func(schema.GroupVersionResource, string) bestPracticeStoreState { return bestPracticeStorePending }
		}
		allowed, ok = decision.AllowedResources, len(decision.AllowedResources) > 0
	}
	return func(gvr schema.GroupVersionResource, namespace string) bestPracticeStoreState {
		if allowed.UnconfirmedInNamespace(gvr.Group, gvr.Resource, namespace) {
			return bestPracticeStorePending
		}
		return registeredState(!ok || allowed.AllowsInNamespace(gvr.Group, gvr.Resource, namespace))
	}
}

// namespaceLevels decides how Security findings meet namespace levels. A
// namespace store that can't be listed holds every namespace to baseline; one
// that has not synced yet, or whose access is unconfirmed, withholds Security
// findings. The view and Details both decide it from readable (registration
// and the current access check) and the store, so they agree.
func (i *clusterBestPracticesIndex) namespaceLevels(readable bestPracticeStoreState, synced bool) bestPracticeStoreState {
	// Namespaces are cluster-scoped: one partition covers every namespace, and
	// their sink sees every full relist and tracks the sync itself, which also
	// rings the first sync.
	if readable == bestPracticeStorePending {
		return bestPracticeStorePending
	}
	if i.coverage(NamespaceGVR).in("") == bestPracticeStoreUnreadable {
		return bestPracticeStoreUnreadable
	}
	if !synced {
		return min(readable, bestPracticeStorePending)
	}
	return readable
}

// bestPracticeNamespaceIssues says, in the table's partial-data notice, when
// Security findings are not matched to each namespace's own level. The notice
// prefixes each message with its kind ("Namespace: ...").
func bestPracticeNamespaceIssues(levels bestPracticeStoreState) []ResourceQueryIssue {
	switch levels {
	case bestPracticeStorePending:
		return []ResourceQueryIssue{{Kind: NamespaceGVK.Kind,
			Message: "still syncing; Security findings appear once namespace security levels load"}}
	case bestPracticeStoreUnreadable:
		return []ResourceQueryIssue{{Kind: NamespaceGVK.Kind,
			Message: "can't be listed, so security levels are unknown; every namespace is held to Baseline"}}
	default:
		return nil
	}
}

func servedBestPracticeObjects(sources []typedTableResourceSource, access bestPracticeAccess) func(resourcemodel.ResourceRef) bool {
	served := make(map[string]bool, len(sources))
	for _, source := range sources {
		served[source.Kind] = source.State.servesRows()
	}
	return func(ref resourcemodel.ResourceRef) bool {
		gvr := schema.GroupVersionResource{Group: ref.Group, Version: ref.Version, Resource: ref.Resource}
		return served[ref.Kind] && access(gvr, ref.Namespace) == bestPracticeStoreKnown
	}
}

// standardFor is the standard a record's namespace is held to.
func (v bestPracticesView) standardFor(namespace string, levels bestPracticeStoreState) bestpractices.Standard {
	switch levels {
	case bestPracticeStorePending:
		return bestpractices.PrivilegedStandard()
	case bestPracticeStoreUnreadable:
		return bestpractices.BaselineStandard()
	}
	if standard, ok := v.standards[namespace]; ok {
		return standard
	}
	return bestpractices.BaselineStandard()
}

// bestPracticeRows builds the served findings, in the view's default order:
// worst check first, then name.
func bestPracticeRows(view bestPracticesView, levels bestPracticeStoreState, join bestPracticeJoin, served func(resourcemodel.ResourceRef) bool) []BestPracticeFinding {
	ignores := newBestPracticeIgnores(view.ignoreRules)
	rows := make([]BestPracticeFinding, 0, len(view.records))
	for _, record := range view.records {
		if !served(record.ref) {
			continue
		}
		failures := view.standardFor(record.ref.Namespace, levels).Applicable(join.failures(record.ref.Namespace, record.result))
		causes := ignores.causes(record.ref, failures)
		if len(causes) == 0 {
			continue
		}
		rows = append(rows, BestPracticeFinding{
			Ref: record.ref, Metadata: record.metadata, Causes: causes,
			Age: bestPracticeAge(record.ageTimestamp), AgeTimestamp: record.ageTimestamp,
		})
	}
	sort.Slice(rows, func(left, right int) bool {
		leftKey, rightKey := bestPracticeCheckSortValue(rows[left]), bestPracticeCheckSortValue(rows[right])
		if leftKey != rightKey {
			return leftKey < rightKey
		}
		return attentionRefKey(rows[left].Ref) < attentionRefKey(rows[right].Ref)
	})
	return rows
}

func bestPracticeAge(ageTimestamp int64) string {
	if ageTimestamp <= 0 {
		return ""
	}
	return formatAge(time.UnixMilli(ageTimestamp))
}

// bestPracticeIgnores is one build's ignore rules, indexed for lookup.
type bestPracticeIgnores struct {
	types   map[string]struct{}
	objects map[string]struct{}
}

func newBestPracticeIgnores(rules AttentionIgnoreRules) bestPracticeIgnores {
	ignores := bestPracticeIgnores{types: make(map[string]struct{}), objects: make(map[string]struct{})}
	for _, findingType := range append(append([]string(nil), rules.ClusterFindingTypes...), rules.GlobalFindingTypes...) {
		ignores.types[strings.TrimSpace(findingType)] = struct{}{}
	}
	for _, ignore := range rules.ObjectFindings {
		if key := attentionIgnoredObjectFindingKey(ignore); key != "" {
			ignores.objects[key] = struct{}{}
		}
	}
	return ignores
}

func (ig bestPracticeIgnores) ignored(ref resourcemodel.ResourceRef, findingType string) bool {
	if _, ok := ig.types[findingType]; ok {
		return true
	}
	key := attentionIgnoredObjectFindingKey(AttentionObjectFindingIgnore{Ref: ref, FindingType: findingType})
	_, ok := ig.objects[key]
	return ok && key != ""
}

func (ig bestPracticeIgnores) causes(ref resourcemodel.ResourceRef, failures []bestpractices.Failure) []BestPracticeCause {
	causes, _ := ig.split(ref, failures)
	return causes
}

// split labels the failures no ignore rule hides and counts the ones a rule
// does.
func (ig bestPracticeIgnores) split(ref resourcemodel.ResourceRef, failures []bestpractices.Failure) ([]BestPracticeCause, int) {
	causes := make([]BestPracticeCause, 0, len(failures))
	ignored := 0
	for _, failure := range failures {
		check, known := bestpractices.Lookup(failure.Check)
		switch {
		case !known:
		case ig.ignored(ref, string(check.ID)):
			ignored++
		default:
			causes = append(causes, BestPracticeCause{
				Type: string(check.ID), Category: string(check.Category), Label: check.Label, Message: failure.Detail,
			})
		}
	}
	return causes, ignored
}

// bestPracticeCauses labels failures no ignore rule applies to.
func bestPracticeCauses(failures []bestpractices.Failure) []BestPracticeCause {
	return bestPracticeIgnores{}.causes(resourcemodel.ResourceRef{}, failures)
}

func clusterBestPracticesQueryCapabilities() ResourceQueryCapabilities {
	adapter := bestPracticesQueryAdapter()
	objectSources := bestPracticeObjectSources()
	kinds := make([]string, 0, len(objectSources))
	for _, source := range objectSources {
		kinds = append(kinds, source.kind)
	}
	return newTypedResourceCapabilities(
		[]string{"name", "kind", "namespace", "check", "age"},
		[]string{"kinds", "namespaces"},
		[]string{"kind", "name", "namespace", "check"},
		kinds,
		typedTableFacetDescriptors(adapter.Facets)...,
	)
}

func bestPracticesQueryAdapter() typedTableQueryAdapter[BestPracticeFinding] {
	return typedTableQueryAdapter[BestPracticeFinding]{
		Key:          func(row BestPracticeFinding) string { return attentionRefKey(row.Ref) },
		Namespace:    func(row BestPracticeFinding) string { return row.Ref.Namespace },
		Kind:         func(row BestPracticeFinding) string { return row.Ref.Kind },
		MetadataText: func(row BestPracticeFinding) []string { return tableMetadataSearchText(row.Metadata) },
		Facets: []typedTableQueryFacet[BestPracticeFinding]{
			{
				Descriptor: ResourceQueryFacetDescriptor{Key: "categories", Label: "Category", Placeholder: "All categories", BulkActions: true},
				Values:     bestPracticeFindingCategories,
				Label:      bestPracticeCategoryLabel,
				Rank:       bestPracticeCategoryRank,
			},
			{
				Descriptor: ResourceQueryFacetDescriptor{Key: "checks", Label: "Check", Placeholder: "All checks", Searchable: true, BulkActions: true},
				Values:     bestPracticeFindingTypes,
				Label:      bestPracticeCheckLabel,
				Rank:       bestPracticeCheckRank,
			},
		},
		SearchText: func(row BestPracticeFinding) []string {
			values := []string{row.Ref.Kind, row.Ref.Name, row.Ref.Namespace}
			for _, cause := range row.Causes {
				values = append(values, cause.Label, cause.Message)
			}
			return values
		},
		Predicate: func(BestPracticeFinding, string, string) bool { return true },
		SortValue: bestPracticeSortValue,
		NumericSort: func(row BestPracticeFinding, field string) (float64, bool) {
			if strings.EqualFold(field, "age") || strings.EqualFold(field, "ageTimestamp") {
				return numericAgeSortValue(row.AgeTimestamp)
			}
			return 0, false
		},
	}
}

func bestPracticeSortValue(row BestPracticeFinding, field string) string {
	switch strings.ToLower(field) {
	case "kind":
		return row.Ref.Kind
	case "namespace":
		return row.Ref.Namespace
	case "check":
		return bestPracticeCheckSortValue(row)
	case "age", "agetimestamp":
		return strconv.FormatInt(row.AgeTimestamp, 10)
	default:
		return row.Ref.Name
	}
}

// bestPracticeCheckSortValue orders objects by the worst check they fail
// (severity, then the registry's fixed order), then by name. Causes arrive
// worst first, so the first one decides.
func bestPracticeCheckSortValue(row BestPracticeFinding) string {
	worst := bestpractices.Precedence("")
	if len(row.Causes) > 0 {
		worst = bestpractices.Precedence(bestpractices.CheckID(row.Causes[0].Type))
	}
	return fmt.Sprintf("%04d\x00%s", worst, strings.ToLower(row.Ref.Name))
}

func bestPracticeFindingTypes(row BestPracticeFinding) []string {
	types := make([]string, 0, len(row.Causes))
	for _, cause := range row.Causes {
		types = append(types, cause.Type)
	}
	return types
}

func bestPracticeFindingCategories(row BestPracticeFinding) []string {
	categories := make([]string, 0, len(row.Causes))
	for _, cause := range row.Causes {
		categories = appendReason(categories, cause.Category)
	}
	return categories
}

func bestPracticeCheckLabel(id string) string {
	if check, ok := bestpractices.Lookup(bestpractices.CheckID(id)); ok {
		return check.Label
	}
	return id
}

func bestPracticeCategoryLabel(id string) string {
	for _, category := range bestpractices.Categories() {
		if string(category.ID) == id {
			return category.Label
		}
	}
	return id
}

// bestPracticeCheckRank and bestPracticeCategoryRank keep the filter options in
// the registry's fixed order.
func bestPracticeCheckRank(id string) int {
	return bestpractices.Rank(bestpractices.CheckID(id))
}

func bestPracticeCategoryRank(id string) int {
	categories := bestpractices.Categories()
	for index, category := range categories {
		if string(category.ID) == id {
			return index
		}
	}
	return len(categories)
}

// BestPracticeFindingTypes names every check for the Ignored list.
func BestPracticeFindingTypes() []AttentionFindingTypeDefinition {
	checks := bestpractices.Checks()
	definitions := make([]AttentionFindingTypeDefinition, 0, len(checks))
	for _, check := range checks {
		definitions = append(definitions, AttentionFindingTypeDefinition{ID: string(check.ID), Label: check.Label})
	}
	return definitions
}

// JoinObjectBestPractices joins a live object's check with the Services,
// budgets, namespace level and ignore rules the view applies, read from the
// same stores. The table requires permission to list the object. Details
// already has its own read and only checks access to the joined sources.
func (i *clusterBestPracticesIndex) JoinObjectBestPractices(ctx context.Context, ref resourcemodel.ResourceRef, result bestpractices.Result) ObjectBestPractices {
	if result.Delegated {
		return ObjectBestPractices{Delegated: true}
	}
	readable := i.readable(ctx)
	view := i.namespaceView(ref.Namespace)
	levels := i.namespaceLevels(readable.namespaces, view.namespacesSynced)
	join := i.joinFor(view, readable).within(ref.Namespace)
	standard := view.standardFor(ref.Namespace, levels)
	findings, ignored := newBestPracticeIgnores(view.ignoreRules).split(ref, standard.Applicable(join.failures(ref.Namespace, result)))
	details := ObjectBestPractices{
		Findings: findings,
		Ignored:  ignored,
		Issues:   slices.Concat(bestPracticeNamespaceIssues(levels), join.issues()),
	}
	// Security waits for namespace levels, in both lists.
	if levels != bestPracticeStorePending {
		details.Restricted = bestPracticeCauses(standard.RestrictedGap(result.Failures))
	}
	return details
}

// namespaceView is the index state one namespace's objects are joined with.
func (i *clusterBestPracticesIndex) namespaceView(namespace string) bestPracticesView {
	i.mu.Lock()
	defer i.mu.Unlock()
	standards := make(map[string]bestpractices.Standard, 1)
	if standard, ok := i.standards[namespace]; ok {
		standards[namespace] = standard
	}
	return bestPracticesView{
		standards: standards, namespacesSynced: i.namespacesSynced,
		ignoreRules: cloneAttentionIgnoreRules(i.ignoreRules), revision: i.revision,
		services: i.services.byNamespaceLocked(namespace), budgets: i.budgets.byNamespaceLocked(namespace),
	}
}
