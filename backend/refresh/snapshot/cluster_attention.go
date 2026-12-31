package snapshot

import (
	"container/heap"
	"context"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/luxury-yacht/app/backend/internal/config"
	"github.com/luxury-yacht/app/backend/kind/observation"
	"github.com/luxury-yacht/app/backend/kind/streamrows"
	"github.com/luxury-yacht/app/backend/objectcatalog"
	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/domain"
	"github.com/luxury-yacht/app/backend/refresh/doorbell"
	"github.com/luxury-yacht/app/backend/refresh/ingest"
	"github.com/luxury-yacht/app/backend/refresh/querypage"
	"github.com/luxury-yacht/app/backend/resourcemodel"
)

const (
	clusterAttentionDomainName = "cluster-attention"
	attentionWarningGrace      = 5 * time.Minute
	attentionEventLookback     = 24 * time.Hour
	attentionNotifyDebounce    = 500 * time.Millisecond
)

type attentionSource string

const (
	attentionSourcePod      attentionSource = "pod"
	attentionSourceWorkload attentionSource = "workload"
	attentionSourceNode     attentionSource = "node"
	attentionSourceService  attentionSource = "service"
	attentionSourceEvent    attentionSource = "event"
	// attentionSourceReportedStatus is a status an object reports about itself, published
	// by the object catalog (for example an Argo CD Application's sync status).
	attentionSourceReportedStatus attentionSource = "reported-status"

	attentionReportedStatusOwner = "reported-status"
)

// AttentionFinding is one Kubernetes object that currently warrants operator
// attention. Causes combines every active finding for that source object.
type AttentionFinding struct {
	Ref      resourcemodel.ResourceRef            `json:"ref"`
	Metadata *resourcemodel.ResourceTableMetadata `json:"metadata,omitempty"`
	// Namespace is the affected object's display namespace. For Event findings,
	// Ref identifies the Event while Namespace belongs to its involved object.
	Namespace    string            `json:"namespace,omitempty"`
	Severity     AttentionSeverity `json:"severity"`
	Status       string            `json:"status"`
	Causes       []AttentionCause  `json:"causes"`
	Age          string            `json:"age"`
	AgeTimestamp int64             `json:"ageTimestamp,omitempty"`
}

// AttentionCause is one stable, independently suppressible reason an object
// appears in Attention. Type is persisted; Message is current display data.
type AttentionCause struct {
	Type     string            `json:"type"`
	Label    string            `json:"label"`
	Message  string            `json:"message"`
	Severity AttentionSeverity `json:"severity"`
}

// AttentionObjectFindingIgnore suppresses one finding type for one exact
// object identity. The UID prevents a replacement object from inheriting the
// old object's suppression.
type AttentionObjectFindingIgnore struct {
	Ref         resourcemodel.ResourceRef `json:"ref"`
	FindingType string                    `json:"findingType"`
}

// AttentionIgnoreRules is the effective suppression state for one cluster.
// ClusterFindingTypes apply only to this cluster; GlobalFindingTypes apply to
// every cluster, including clusters opened after the rule was persisted.
type AttentionIgnoreRules struct {
	ObjectFindings      []AttentionObjectFindingIgnore `json:"objectFindings"`
	ClusterFindingTypes []string                       `json:"clusterFindingTypes"`
	GlobalFindingTypes  []string                       `json:"globalFindingTypes"`
}

// AttentionFindingTypeDefinition is one stable type users can suppress.
type AttentionFindingTypeDefinition struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// AttentionSeverityCounts summarizes every current finding in the cluster,
// independent of the table's active query, page, or filters.
type AttentionSeverityCounts struct {
	Info    int `json:"info"`
	Warning int `json:"warning"`
	Error   int `json:"error"`
}

type ClusterAttentionSnapshot struct {
	ClusterMeta
	ResourceQueryEnvelope
	SeverityCounts AttentionSeverityCounts          `json:"severityCounts"`
	IgnoreRules    AttentionIgnoreRules             `json:"ignoreRules"`
	FindingTypes   []AttentionFindingTypeDefinition `json:"findingTypes"`
	Rows           []AttentionFinding               `json:"rows"`
}

type ClusterAttentionBuilder struct {
	index          *clusterAttentionIndex
	sources        []typedTableResourceSource
	catalogService func() *objectcatalog.Service
}

func (b *ClusterAttentionBuilder) Build(ctx context.Context, scope string) (*refresh.Snapshot, error) {
	if b == nil || b.index == nil {
		return nil, fmt.Errorf("%s index is nil", clusterAttentionDomainName)
	}
	meta := ClusterMetaFromContext(ctx)
	clusterID, trimmed := refresh.SplitClusterScope(scope)
	baseScope, query, err := parseTypedTableQueryScope(clusterID, strings.TrimSpace(trimmed), clusterAttentionDomainName, "")
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(baseScope) != "" {
		return nil, fmt.Errorf("%s scope must be cluster-wide", clusterAttentionDomainName)
	}
	rows, queryScope, filteredCauses := b.visibleRows(ctx)
	severityCounts := countAttentionSeverities(rows)
	capabilities := clusterAttentionQueryCapabilities()
	capabilities.KindVocabulary = make([]string, 0, len(queryScope.availableKinds))
	for kind := range queryScope.availableKinds {
		capabilities.KindVocabulary = append(capabilities.KindVocabulary, kind)
	}
	sort.Strings(capabilities.KindVocabulary)
	windowRows := func() []AttentionFinding { return sortedAttentionWindow(rows) }
	issues := typedTableQueryResourceIssues(ctx, clusterAttentionDomainName, query, b.sources)
	if b.catalogService != nil {
		if service := b.catalogService(); service != nil {
			issues = append(issues, catalogHealthIssues(service.Health())...)
		}
	}
	pageConfig := newTypedSnapshotPageConfig(
		capabilities, config.SnapshotClusterAttentionEntryLimit, "findings",
		func(row AttentionFinding) string { return row.Ref.Kind }, issues,
	)
	adapter, querySchema := attentionTableQueryAdapter(), attentionQuerypageSchema()
	var resolved typedSnapshotPage[AttentionFinding]
	if filteredCauses {
		// Removing evidence can change search matches, severity sort, and facets.
		resolved = resolveTypedSnapshotPageViaStore(query.Request.Table, windowRows(), query, adapter, querySchema, pageConfig)
	} else {
		resolved = resolveMaintainedDirect(b.index.maintained.store, query, queryScope, adapter, querySchema, windowRows, pageConfig)
	}

	snapshotScope := ""
	if query.Enabled {
		snapshotScope = refresh.JoinClusterScope(clusterID, strings.TrimSpace(trimmed))
	}
	return &refresh.Snapshot{
		Domain:  clusterAttentionDomainName,
		Scope:   snapshotScope,
		Version: b.index.Revision(),
		Payload: ClusterAttentionSnapshot{
			ClusterMeta:           meta,
			ResourceQueryEnvelope: resolved.Envelope,
			SeverityCounts:        severityCounts,
			IgnoreRules:           b.index.IgnoreRules(),
			FindingTypes:          AttentionFindingTypes(),
			Rows:                  resolved.Rows,
		},
		Stats: resolved.Stats,
	}, nil
}

func (b *ClusterAttentionBuilder) visibleRows(ctx context.Context) ([]AttentionFinding, maintainedQueryScope, bool) {
	unavailable := make(map[schema.GroupResource]bool)
	for _, source := range withTypedTableResourceReadiness(ctx, clusterAttentionDomainName, b.sources) {
		unavailable[schema.GroupResource{Group: source.Group, Resource: source.Resource}] = !source.State.servesRows()
	}
	rows := b.index.Snapshot()
	visible := rows[:0]
	kinds := make(map[string]bool)
	resources := make(map[string]bool)
	filteredCauses := false
	for _, row := range rows {
		// Catalog-owned kinds have their own permission checks. Match the complete
		// group/resource so a revoked built-in kind cannot hide an unrelated CRD.
		if unavailable[schema.GroupResource{Group: row.Ref.Group, Resource: row.Ref.Resource}] {
			continue
		}
		var changed bool
		row, changed = attentionFilterUnavailableCauses(row, unavailable)
		filteredCauses = filteredCauses || changed
		if changed && len(row.Causes) == 0 {
			continue
		}
		visible = append(visible, row)
		kinds[row.Ref.Kind] = true
		resources[attentionResourceKey(row)] = true
	}
	allowed := make([]string, 0, len(resources))
	for resource := range resources {
		allowed = append(allowed, resource)
	}
	return visible, maintainedQueryScope{
		availableKinds: kinds,
		filters:        map[string][]string{"resource": allowed},
	}, filteredCauses
}

func countAttentionSeverities(rows []AttentionFinding) AttentionSeverityCounts {
	var counts AttentionSeverityCounts
	for _, row := range rows {
		switch row.Severity {
		case AttentionSeverityInfo:
			counts.Info++
		case AttentionSeverityWarning:
			counts.Warning++
		case AttentionSeverityError:
			counts.Error++
		}
	}
	return counts
}

func clusterAttentionQueryCapabilities() ResourceQueryCapabilities {
	adapter := attentionTableQueryAdapter()
	return newTypedResourceCapabilities(
		[]string{"name", "kind", "namespace", "severity", "status", "reason", "age"},
		[]string{"kinds", "namespaces"},
		[]string{"kind", "name", "namespace", "severity", "status", "reason"},
		nil,
		typedTableFacetDescriptors(adapter.Facets)...,
	)
}

type attentionSourceRecord struct {
	Ref                    resourcemodel.ResourceRef
	Metadata               *resourcemodel.ResourceTableMetadata
	Source                 attentionSource
	objectNamespace        string
	Status                 string
	StatusState            string
	StatusPresentation     string
	StatusReason           string
	Ready                  string
	Restarts               int32
	FinalizerBlocked       bool
	DeletionTimestamp      int64
	Message                string
	AgeTimestamp           int64
	podIPAllocationMessage string
	startupFailure         *attentionStartupFailure
	awaitingVolumeSetup    bool
	conditionCauses        []AttentionCause
	trackServiceEndpoints  bool
	// ReportedStatuses maps each aspect a reported-status object reports about itself (for
	// example an Argo CD Application's sync, health, and conditions) to its current values.
	ReportedStatuses map[string][]string
}

type attentionEvaluation struct {
	Finding        *AttentionFinding
	NextEvaluation time.Time
}

type attentionSourceState struct {
	record     attentionSourceRecord
	owner      string
	generation uint64
	deadline   time.Time
}

type attentionDeadline struct {
	key        string
	generation uint64
	at         time.Time
}

type attentionDeadlineHeap []attentionDeadline

func (h attentionDeadlineHeap) Len() int           { return len(h) }
func (h attentionDeadlineHeap) Less(i, j int) bool { return h[i].at.Before(h[j].at) }
func (h attentionDeadlineHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *attentionDeadlineHeap) Push(value interface{}) {
	*h = append(*h, value.(attentionDeadline))
}
func (h *attentionDeadlineHeap) Pop() interface{} {
	old := *h
	last := old[len(old)-1]
	*h = old[:len(old)-1]
	return last
}

// clusterAttentionIndex owns source records, time-based reevaluation, and the
// maintained query rows for exactly one cluster.
type clusterAttentionIndex struct {
	meta             ClusterMeta
	maintained       *typedMaintainedStore[AttentionFinding]
	now              func() time.Time
	serviceEndpoints *ingest.CountView

	mu                   sync.Mutex
	sources              map[string]attentionSourceState
	owners               map[string]map[string]struct{}
	ownerKinds           map[string]map[string]struct{}
	unavailableOwners    map[string]struct{}
	healthFindings       map[string]AttentionFinding
	startupFailureEvents map[string]map[string]struct{}
	finalizerFindings    map[string]AttentionFinding
	findings             map[string]AttentionFinding
	deadlines            attentionDeadlineHeap
	// bell rings the Attention doorbell and owns the index's timers, so
	// stopping the cluster generation cancels or joins them.
	bell                doorbell.Bell
	timer               doorbell.Timer
	notify              doorbell.Timer
	dirty               bool
	revision            uint64
	ignoreRules         AttentionIgnoreRules
	ignoredObjectPruner func(resourcemodel.ResourceRef)
}

// ClusterAttentionIndex is the subsystem-owned lifecycle handle for the
// cluster Attention domain.
type ClusterAttentionIndex = clusterAttentionIndex

func newClusterAttentionIndex(meta ClusterMeta, now func() time.Time, bell doorbell.Bell) *clusterAttentionIndex {
	if now == nil {
		now = time.Now
	}
	index := &clusterAttentionIndex{
		meta:                 meta,
		now:                  now,
		bell:                 bell,
		sources:              make(map[string]attentionSourceState),
		owners:               make(map[string]map[string]struct{}),
		ownerKinds:           make(map[string]map[string]struct{}),
		unavailableOwners:    make(map[string]struct{}),
		healthFindings:       make(map[string]AttentionFinding),
		startupFailureEvents: make(map[string]map[string]struct{}),
		finalizerFindings:    make(map[string]AttentionFinding),
		findings:             make(map[string]AttentionFinding),
		deadlines:            attentionDeadlineHeap{},
	}
	index.maintained = newTypedMaintainedStore(meta, attentionQuerypageSchema(), attentionTableQueryAdapter())
	heap.Init(&index.deadlines)
	for _, kind := range attentionReportedStatusKinds() {
		index.registerOwnerKind(attentionReportedStatusOwner, kind)
	}
	return index
}

// SetIgnoreRules replaces the cluster's suppression rules and immediately
// reprojects every maintained source so both the table and sidebar counts
// reflect the new state without rebuilding the refresh subsystem.
func (i *clusterAttentionIndex) SetIgnoreRules(rules AttentionIgnoreRules) {
	if i == nil {
		return
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	rules = normalizeAttentionIgnoreRules(rules)
	if reflect.DeepEqual(i.ignoreRules, rules) {
		return
	}
	i.ignoreRules = rules
	// Suppression changes only the published rows. Keep the underlying
	// health evaluations, EndpointSlice joins and grace deadlines intact.
	i.reprojectAllFindingsLocked()
	i.revision++
	i.markDirtyLocked()
}

func (i *clusterAttentionIndex) IgnoreRules() AttentionIgnoreRules {
	if i == nil {
		return AttentionIgnoreRules{}
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	return cloneAttentionIgnoreRules(i.ignoreRules)
}

func (i *clusterAttentionIndex) SetIgnoredObjectPruner(pruner func(resourcemodel.ResourceRef)) {
	if i == nil {
		return
	}
	i.mu.Lock()
	i.ignoredObjectPruner = pruner
	i.mu.Unlock()
}

func cloneAttentionIgnoreRules(rules AttentionIgnoreRules) AttentionIgnoreRules {
	return AttentionIgnoreRules{
		ObjectFindings:      append([]AttentionObjectFindingIgnore(nil), rules.ObjectFindings...),
		ClusterFindingTypes: append([]string(nil), rules.ClusterFindingTypes...),
		GlobalFindingTypes:  append([]string(nil), rules.GlobalFindingTypes...),
	}
}

func normalizeAttentionIgnoreRules(rules AttentionIgnoreRules) AttentionIgnoreRules {
	return AttentionIgnoreRules{
		ObjectFindings:      dedupeAttentionObjectFindings(rules.ObjectFindings),
		ClusterFindingTypes: normalizeAttentionFindingTypes(rules.ClusterFindingTypes),
		GlobalFindingTypes:  normalizeAttentionFindingTypes(rules.GlobalFindingTypes),
	}
}

func normalizeAttentionFindingTypes(rawTypes []string) []string {
	types := make([]string, 0, len(rawTypes))
	seenTypes := make(map[string]struct{}, len(rawTypes))
	for _, raw := range rawTypes {
		findingType := strings.TrimSpace(raw)
		if findingType == "" {
			continue
		}
		if _, exists := seenTypes[findingType]; exists {
			continue
		}
		seenTypes[findingType] = struct{}{}
		types = append(types, findingType)
	}
	return types
}

func (i *clusterAttentionIndex) filterIgnoredFindingLocked(finding *AttentionFinding) *AttentionFinding {
	if finding == nil {
		return finding
	}
	ignoredTypes := make(map[string]struct{}, len(i.ignoreRules.ClusterFindingTypes)+len(i.ignoreRules.GlobalFindingTypes))
	for _, findingType := range i.ignoreRules.ClusterFindingTypes {
		ignoredTypes[strings.TrimSpace(findingType)] = struct{}{}
	}
	for _, findingType := range i.ignoreRules.GlobalFindingTypes {
		ignoredTypes[strings.TrimSpace(findingType)] = struct{}{}
	}
	causes := make([]AttentionCause, 0, len(finding.Causes))
	for _, cause := range finding.Causes {
		if _, ignored := ignoredTypes[cause.Type]; ignored {
			continue
		}
		if i.objectFindingIgnoredLocked(finding.Ref, cause.Type) {
			continue
		}
		causes = append(causes, cause)
	}
	if len(causes) == 0 {
		return nil
	}
	sort.SliceStable(causes, func(left, right int) bool {
		return attentionSeverityPriority(causes[left].Severity) > attentionSeverityPriority(causes[right].Severity)
	})
	finding.Causes = causes
	finding.Severity = attentionCauseSeverity(causes)
	return finding
}

func (i *clusterAttentionIndex) objectFindingIgnoredLocked(ref resourcemodel.ResourceRef, findingType string) bool {
	target := attentionIgnoredObjectFindingKey(AttentionObjectFindingIgnore{Ref: ref, FindingType: findingType})
	if target == "" {
		return false
	}
	for _, ignored := range i.ignoreRules.ObjectFindings {
		if attentionIgnoredObjectFindingKey(ignored) == target {
			return true
		}
	}
	return false
}

func (i *clusterAttentionIndex) pruneIgnoredObjectLocked(ref resourcemodel.ResourceRef) bool {
	target := attentionIgnoredObjectKey(ref)
	if target == "" {
		return false
	}
	kept := i.ignoreRules.ObjectFindings[:0]
	removed := false
	for _, ignored := range i.ignoreRules.ObjectFindings {
		if attentionIgnoredObjectKey(ignored.Ref) == target {
			removed = true
			continue
		}
		kept = append(kept, ignored)
	}
	i.ignoreRules.ObjectFindings = kept
	if removed {
		i.revision++
		i.markDirtyLocked()
	}
	return removed
}

func attentionIgnoredObjectKey(ref resourcemodel.ResourceRef) string {
	if strings.TrimSpace(ref.UID) == "" {
		return ""
	}
	return strings.ToLower(strings.Join([]string{
		ref.ClusterID, ref.Group, ref.Version, ref.Kind, ref.Namespace, ref.Name, ref.UID,
	}, "\x00"))
}

func attentionIgnoredObjectFindingKey(ignore AttentionObjectFindingIgnore) string {
	objectKey := attentionIgnoredObjectKey(ignore.Ref)
	findingType := strings.TrimSpace(ignore.FindingType)
	if objectKey == "" || findingType == "" {
		return ""
	}
	return objectKey + "\x00" + strings.ToLower(findingType)
}

func dedupeAttentionObjectFindings(ignores []AttentionObjectFindingIgnore) []AttentionObjectFindingIgnore {
	deduped := make([]AttentionObjectFindingIgnore, 0, len(ignores))
	seen := make(map[string]struct{}, len(ignores))
	for _, ignore := range ignores {
		ignore.FindingType = strings.TrimSpace(ignore.FindingType)
		key := attentionIgnoredObjectFindingKey(ignore)
		if key == "" {
			continue
		}
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		deduped = append(deduped, ignore)
	}
	return deduped
}

func dedupeAttentionRefs(refs []resourcemodel.ResourceRef) []resourcemodel.ResourceRef {
	deduped := make([]resourcemodel.ResourceRef, 0, len(refs))
	seen := make(map[string]struct{}, len(refs))
	for _, ref := range refs {
		key := attentionIgnoredObjectKey(ref)
		if key == "" {
			continue
		}
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		deduped = append(deduped, ref)
	}
	return deduped
}

func (i *clusterAttentionIndex) UpsertSource(owner string, record attentionSourceRecord) {
	if i == nil || strings.TrimSpace(owner) == "" || !attentionRefBelongsToCluster(record.Ref, i.meta.ClusterID) {
		return
	}
	i.mu.Lock()
	pruned := i.upsertSourceLocked(owner, record, i.now(), true)
	pruner := i.ignoredObjectPruner
	i.armTimerLocked()
	i.mu.Unlock()
	pruneAttentionRefs(pruner, pruned)
}

// A live observation can supersede an earlier UID. Only a full LIST
// additionally proves that a missing object has gone away.
type attentionObservation uint8

const (
	attentionRestored attentionObservation = iota
	attentionObserved
	attentionListed
)

func (i *clusterAttentionIndex) ReplaceSource(owner string, records []attentionSourceRecord) {
	i.replaceSource(owner, records, attentionListed)
}

func (i *clusterAttentionIndex) replaceSource(owner string, records []attentionSourceRecord, observation attentionObservation) {
	if i == nil || strings.TrimSpace(owner) == "" {
		return
	}
	i.mu.Lock()
	replacement := newAttentionSourceReplacement(records, i.now(), observation)
	i.upsertReplacementRecords(owner, records, replacement)
	i.removeMissingReplacementSources(owner, replacement)
	i.removeMissingReplacementFindings(owner, replacement)
	if observation == attentionListed {
		i.pruneMissingReplacementIgnores(owner, replacement)
	}
	i.owners[owner] = replacement.want
	i.armTimerLocked()
	pruner := i.ignoredObjectPruner
	i.mu.Unlock()
	pruneAttentionRefs(pruner, replacement.pruned)
}

type attentionSourceReplacement struct {
	observation        attentionObservation
	want               map[string]struct{}
	presentIgnoredKeys map[string]struct{}
	pruned             []resourcemodel.ResourceRef
	now                time.Time
}

func newAttentionSourceReplacement(records []attentionSourceRecord, now time.Time, observation attentionObservation) *attentionSourceReplacement {
	return &attentionSourceReplacement{
		observation:        observation,
		want:               make(map[string]struct{}, len(records)),
		presentIgnoredKeys: make(map[string]struct{}, len(records)),
		pruned:             make([]resourcemodel.ResourceRef, 0),
		now:                now,
	}
}

func (i *clusterAttentionIndex) upsertReplacementRecords(
	owner string,
	records []attentionSourceRecord,
	replacement *attentionSourceReplacement,
) {
	for _, record := range records {
		if !attentionRefBelongsToCluster(record.Ref, i.meta.ClusterID) {
			continue
		}
		key := attentionRefKey(record.Ref)
		replacement.want[key] = struct{}{}
		replacement.presentIgnoredKeys[attentionIgnoredObjectKey(record.Ref)] = struct{}{}
		replacement.pruned = append(replacement.pruned, i.upsertSourceLocked(owner, record, replacement.now, replacement.observation != attentionRestored)...)
	}
}

func (i *clusterAttentionIndex) removeMissingReplacementSources(
	owner string,
	replacement *attentionSourceReplacement,
) {
	for key := range i.owners[owner] {
		if _, keep := replacement.want[key]; keep {
			continue
		}
		state := i.sources[key]
		i.deleteSourceLocked(owner, key)
		if replacement.observation == attentionListed && !i.finalizerConfirmsObjectLocked(state.record.Ref) && i.pruneIgnoredObjectLocked(state.record.Ref) {
			replacement.pruned = append(replacement.pruned, state.record.Ref)
		}
	}
}

func (i *clusterAttentionIndex) removeMissingReplacementFindings(
	owner string,
	replacement *attentionSourceReplacement,
) {
	for key, finding := range i.healthFindings {
		if _, ownedKind := i.ownerKinds[owner][finding.Ref.Kind]; !ownedKind {
			continue
		}
		if _, keep := replacement.want[key]; keep {
			continue
		}
		i.applyHealthFindingLocked(key, nil)
	}
}

func (i *clusterAttentionIndex) pruneMissingReplacementIgnores(
	owner string,
	replacement *attentionSourceReplacement,
) {
	ignores := append([]AttentionObjectFindingIgnore(nil), i.ignoreRules.ObjectFindings...)
	for _, ignored := range ignores {
		if _, ownedKind := i.ownerKinds[owner][ignored.Ref.Kind]; !ownedKind {
			continue
		}
		if _, exists := replacement.presentIgnoredKeys[attentionIgnoredObjectKey(ignored.Ref)]; exists {
			continue
		}
		if i.finalizerConfirmsObjectLocked(ignored.Ref) {
			continue
		}
		if i.pruneIgnoredObjectLocked(ignored.Ref) {
			replacement.pruned = append(replacement.pruned, ignored.Ref)
		}
	}
}

func pruneAttentionRefs(pruner func(resourcemodel.ResourceRef), refs []resourcemodel.ResourceRef) {
	if pruner == nil {
		return
	}
	for _, ref := range dedupeAttentionRefs(refs) {
		pruner(ref)
	}
}

func (i *clusterAttentionIndex) registerOwnerKind(owner, kind string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.ownerKinds[owner] == nil {
		i.ownerKinds[owner] = make(map[string]struct{})
	}
	i.ownerKinds[owner][kind] = struct{}{}
}

func (i *clusterAttentionIndex) markOwnerUnavailable(owner string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.unavailableOwners[owner] = struct{}{}
}

func (i *clusterAttentionIndex) SpillTo(path string) error {
	return i.maintained.SpillTo(path)
}

func (i *clusterAttentionIndex) RestoreFrom(path string) error {
	if err := i.maintained.RestoreFrom(path); err != nil {
		return err
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	rows := i.maintained.store.Snapshot()
	for _, row := range rows {
		i.maintained.store.Delete(attentionRefKey(row.Ref))
	}
	for _, row := range rows {
		if !attentionRefBelongsToCluster(row.Ref, i.meta.ClusterID) {
			continue
		}
		key := attentionRefKey(row.Ref)
		// Catalog findings have no ingest partition to establish access.
		// Wait for this generation's catalog to supply them.
		if _, reported := i.ownerKinds[attentionReportedStatusOwner][row.Ref.Kind]; reported {
			continue
		}
		row.Causes = restoredAttentionCauses(row.Causes)
		if len(row.Causes) == 0 {
			continue
		}
		row.Severity = attentionCauseSeverity(row.Causes)
		if row.Status == "Terminating" {
			row.Status = row.Causes[0].Message
		}
		i.healthFindings[key] = row
		i.publishMergedFindingLocked(key)
	}
	return nil
}

func (i *clusterAttentionIndex) SwapToMmap(path string) (func() error, error) {
	return i.maintained.SwapToMmap(path)
}

// The Attention index is the one maintained store with rows a relist does not
// remove (findings from sources that are now unavailable), so re-warm must reach it.
var _ domain.Reconciler = (*clusterAttentionIndex)(nil)

func (i *clusterAttentionIndex) Reconcile() {
	if i == nil {
		return
	}
	i.mu.Lock()
	unavailableOwners := make([]string, 0, len(i.unavailableOwners))
	for owner := range i.unavailableOwners {
		unavailableOwners = append(unavailableOwners, owner)
	}
	i.mu.Unlock()
	for _, owner := range unavailableOwners {
		i.replaceSource(owner, nil, attentionRestored)
	}
}

func (i *clusterAttentionIndex) DeleteSource(owner string, ref resourcemodel.ResourceRef) {
	if i == nil || strings.TrimSpace(owner) == "" {
		return
	}
	i.mu.Lock()
	i.deleteSourceLocked(owner, attentionRefKey(ref))
	pruned := !i.finalizerConfirmsObjectLocked(ref) && i.pruneIgnoredObjectLocked(ref)
	pruner := i.ignoredObjectPruner
	i.armTimerLocked()
	i.mu.Unlock()
	if pruned && pruner != nil {
		pruner(ref)
	}
}

// retainOwnerNamespaces drops the owner's sources and findings outside
// namespaces ("" is every namespace). The objects may still exist, so saved
// ignore rules are kept.
func (i *clusterAttentionIndex) retainOwnerNamespaces(owner string, namespaces []string) {
	if i == nil || slices.Contains(namespaces, "") {
		return
	}
	outside := func(ref resourcemodel.ResourceRef) bool {
		return !slices.Contains(namespaces, ref.Namespace)
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	for key := range i.owners[owner] {
		if outside(i.sources[key].record.Ref) {
			i.deleteSourceLocked(owner, key)
		}
	}
	for key, finding := range i.healthFindings {
		if _, owned := i.ownerKinds[owner][finding.Ref.Kind]; owned && outside(finding.Ref) {
			i.applyHealthFindingLocked(key, nil)
		}
	}
	i.armTimerLocked()
}

// ReplaceFinalizerBlockers replaces the catalog-owned lifecycle component for
// this cluster. Health and lifecycle causes for the same concrete object are
// merged into one Attention row.
func (i *clusterAttentionIndex) ReplaceFinalizerBlockers(blockers []objectcatalog.FinalizerBlocker) {
	if i == nil {
		return
	}
	next := finalizerFindingsForCluster(strings.TrimSpace(i.meta.ClusterID), blockers)

	i.mu.Lock()
	keys := make(map[string]struct{}, len(i.finalizerFindings)+len(next))
	pruned := make([]resourcemodel.ResourceRef, 0)
	for key, previous := range i.finalizerFindings {
		keys[key] = struct{}{}
		if replacement, exists := next[key]; exists && !sameAttentionObject(previous.Ref, replacement.Ref) {
			if i.pruneIgnoredObjectLocked(previous.Ref) {
				pruned = append(pruned, previous.Ref)
			}
		}
	}
	for key := range next {
		keys[key] = struct{}{}
	}
	i.finalizerFindings = next
	for key := range keys {
		i.publishMergedFindingLocked(key)
	}
	pruner := i.ignoredObjectPruner
	i.mu.Unlock()
	pruneAttentionRefs(pruner, pruned)
}

// ReplaceReportedStatuses replaces the catalog-owned source of statuses objects report
// about themselves, such as every Argo CD Application's and ApplicationSet's, for this cluster.
// Like the catalog's finalizer findings, an object missing from the catalog's view is not
// proof of deletion (its listing may have failed or been denied, or its CRD removed), so
// saved ignores survive; a recreated object (same name, new UID) drops the old one's
// ignores as soon as it is observed.
func (i *clusterAttentionIndex) ReplaceReportedStatuses(statuses []objectcatalog.ReportedStatus) {
	records := make([]attentionSourceRecord, 0, len(statuses))
	for _, status := range statuses {
		records = append(records, attentionSourceRecord{
			Ref: status.Ref, Metadata: status.Metadata, Source: attentionSourceReportedStatus,
			ReportedStatuses: status.Statuses, AgeTimestamp: status.CreationTimestamp,
		})
	}
	i.replaceSource(attentionReportedStatusOwner, records, attentionObserved)
}

func attentionRefBelongsToCluster(ref resourcemodel.ResourceRef, clusterID string) bool {
	return completeAttentionRef(ref) && ref.ClusterID == strings.TrimSpace(clusterID)
}

// finalizerFindingsForCluster keys the cluster's valid blockers by finding key.
func finalizerFindingsForCluster(clusterID string, blockers []objectcatalog.FinalizerBlocker) map[string]AttentionFinding {
	next := make(map[string]AttentionFinding, len(blockers))
	for _, blocker := range blockers {
		key, finding, valid := finalizerFindingForCluster(clusterID, blocker)
		if !valid {
			continue
		}
		next[key] = finding
	}
	return next
}

func finalizerFindingForCluster(clusterID string, blocker objectcatalog.FinalizerBlocker) (string, AttentionFinding, bool) {
	if !attentionRefBelongsToCluster(blocker.Ref, clusterID) || blocker.DeletionTimestamp <= 0 {
		return "", AttentionFinding{}, false
	}
	return attentionRefKey(blocker.Ref), finalizerAttentionFinding(blocker), true
}

func (i *clusterAttentionIndex) finalizerConfirmsObjectLocked(ref resourcemodel.ResourceRef) bool {
	finding, exists := i.finalizerFindings[attentionRefKey(ref)]
	return exists && sameAttentionObject(finding.Ref, ref)
}

func finalizerAttentionFinding(blocker objectcatalog.FinalizerBlocker) AttentionFinding {
	policy := attentionPolicyForSignal(attentionSignalDeletionBlockedByFinalizer)
	causes := []AttentionCause{signalCause(
		attentionSignalDeletionBlockedByFinalizer,
		policy,
		"Waiting for finalizer cleanup",
	)}
	return AttentionFinding{
		Ref: blocker.Ref, Metadata: blocker.Metadata, Namespace: blocker.Ref.Namespace, Severity: policy.Severity,
		Status: "Terminating", Causes: causes,
		Age: formatAge(time.UnixMilli(blocker.DeletionTimestamp)), AgeTimestamp: blocker.DeletionTimestamp,
	}
}

func (i *clusterAttentionIndex) upsertSourceLocked(owner string, record attentionSourceRecord, now time.Time, live bool) []resourcemodel.ResourceRef {
	key := attentionRefKey(record.Ref)
	previous := i.sources[key]
	var pruned []resourcemodel.ResourceRef
	if live {
		pruned = i.pruneSupersededIgnoresLocked(record.Ref)
		if previous.owner != "" && attentionIgnoredObjectKey(previous.record.Ref) != attentionIgnoredObjectKey(record.Ref) &&
			i.pruneIgnoredObjectLocked(previous.record.Ref) {
			pruned = append(pruned, previous.record.Ref)
		}
	}
	if previous.owner != "" && previous.owner != owner {
		delete(i.owners[previous.owner], key)
	}
	state := attentionSourceState{
		record: record, owner: owner, generation: previous.generation + 1,
	}
	if i.owners[owner] == nil {
		i.owners[owner] = make(map[string]struct{})
	}
	i.owners[owner][key] = struct{}{}
	i.publishSourceEvaluationLocked(key, state, now)
	i.updateStartupFailureEventLocked(key, previous.record.startupFailure, record.startupFailure)
	return pruned
}

func (i *clusterAttentionIndex) publishSourceEvaluationLocked(key string, state attentionSourceState, now time.Time) {
	evaluation := i.evaluateSourceLocked(state.record, now)
	state.deadline = evaluation.NextEvaluation
	i.sources[key] = state
	i.applyHealthFindingLocked(key, evaluation.Finding)
	if !state.deadline.IsZero() {
		heap.Push(&i.deadlines, attentionDeadline{key: key, generation: state.generation, at: state.deadline})
	}
}

// pruneSupersededIgnoresLocked drops saved ignores of an earlier object with the live
// object's identity coordinates. Kubernetes allows one object per name at a time, so a
// different UID proves the ignored object is gone, even when the index never saw it.
func (i *clusterAttentionIndex) pruneSupersededIgnoresLocked(live resourcemodel.ResourceRef) []resourcemodel.ResourceRef {
	if len(i.ignoreRules.ObjectFindings) == 0 || strings.TrimSpace(live.UID) == "" {
		return nil
	}
	var pruned []resourcemodel.ResourceRef
	for _, ignored := range append([]AttentionObjectFindingIgnore(nil), i.ignoreRules.ObjectFindings...) {
		if supersededAttentionObject(ignored.Ref, live) && i.pruneIgnoredObjectLocked(ignored.Ref) {
			pruned = append(pruned, ignored.Ref)
		}
	}
	return pruned
}

func supersededAttentionObject(ignored, live resourcemodel.ResourceRef) bool {
	return strings.TrimSpace(ignored.UID) != "" && ignored.UID != live.UID &&
		ignored.ClusterID == live.ClusterID && ignored.Group == live.Group && ignored.Kind == live.Kind &&
		ignored.Namespace == live.Namespace && ignored.Name == live.Name
}

func (i *clusterAttentionIndex) deleteSourceLocked(owner, key string) {
	state, exists := i.sources[key]
	if !exists {
		i.deleteRestoredFindingLocked(owner, key)
		return
	}
	if state.owner != owner {
		return
	}
	delete(i.sources, key)
	delete(i.owners[owner], key)
	i.applyHealthFindingLocked(key, nil)
	i.updateStartupFailureEventLocked(key, state.record.startupFailure, nil)
}

// deleteRestoredFindingLocked removes a finding restored from spill that has
// no source record, because its store could not rebuild one on restore, when
// the owner reports the object deleted.
func (i *clusterAttentionIndex) deleteRestoredFindingLocked(owner, key string) {
	finding, exists := i.healthFindings[key]
	if !exists {
		return
	}
	if _, ownedKind := i.ownerKinds[owner][finding.Ref.Kind]; !ownedKind {
		return
	}
	i.applyHealthFindingLocked(key, nil)
}

func (i *clusterAttentionIndex) applyHealthFindingLocked(key string, finding *AttentionFinding) {
	if finding == nil {
		delete(i.healthFindings, key)
	} else {
		i.healthFindings[key] = *finding
	}
	i.publishMergedFindingLocked(key)
}

func (i *clusterAttentionIndex) publishMergedFindingLocked(key string) {
	previous, existed := i.findings[key]
	merged := i.mergedFindingLocked(key)
	if merged == nil {
		if !existed {
			return
		}
		delete(i.findings, key)
		i.maintained.store.Delete(key)
		i.maintained.bumpSinkVersion()
		i.revision++
		i.markDirtyLocked()
		return
	}
	row := *merged
	if existed && reflect.DeepEqual(previous, row) {
		return
	}
	i.findings[key] = row
	i.maintained.store.Upsert(row)
	i.maintained.bumpSinkVersion()
	i.revision++
	i.markDirtyLocked()
}

func (i *clusterAttentionIndex) mergedFindingLocked(key string) *AttentionFinding {
	health, hasHealth := i.healthWithStartupFailuresLocked(key)
	finalizer, hasFinalizer := i.finalizerFindings[key]
	if !hasHealth && !hasFinalizer {
		return nil
	}
	var row AttentionFinding
	switch {
	case hasFinalizer && (!hasHealth || !sameAttentionObject(finalizer.Ref, health.Ref)):
		row = finalizer
	case hasFinalizer:
		row = finalizer
		row.Causes = compactAttentionCauses(append(append([]AttentionCause(nil), finalizer.Causes...), health.Causes...))
		row.Severity = attentionCauseSeverity(row.Causes)
	case hasHealth:
		row = health
	}
	return i.filterIgnoredFindingLocked(&row)
}

func (i *clusterAttentionIndex) reprojectAllFindingsLocked() {
	keys := make(map[string]struct{}, len(i.healthFindings)+len(i.finalizerFindings)+len(i.findings))
	for key := range i.healthFindings {
		keys[key] = struct{}{}
	}
	for key := range i.finalizerFindings {
		keys[key] = struct{}{}
	}
	for key := range i.findings {
		keys[key] = struct{}{}
	}
	for key := range keys {
		i.publishMergedFindingLocked(key)
	}
}

func sameAttentionObject(left, right resourcemodel.ResourceRef) bool {
	leftUID := strings.TrimSpace(left.UID)
	rightUID := strings.TrimSpace(right.UID)
	return leftUID == "" || rightUID == "" || leftUID == rightUID
}

func restoredAttentionCauses(causes []AttentionCause) []AttentionCause {
	var health []AttentionCause
	for _, cause := range causes {
		switch cause.Type {
		case string(attentionSignalDeletionBlockedByFinalizer),
			string(attentionSignalPodIPAllocationFailed), string(attentionSignalServiceNoReadyEndpoints),
			string(attentionSignalPodVolumeSetupFailed), string(attentionSignalPVCProvisioningFailed):
			// Rebuild joined causes when their sources are seeded.
		default:
			health = append(health, cause)
		}
	}
	return health
}

func (i *clusterAttentionIndex) EvaluateDue(now time.Time) {
	if i == nil {
		return
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	for {
		i.pruneDeadlinesLocked()
		if len(i.deadlines) == 0 || i.deadlines[0].at.After(now) {
			break
		}
		deadline := heap.Pop(&i.deadlines).(attentionDeadline)
		state, exists := i.sources[deadline.key]
		if !exists || state.generation != deadline.generation || !state.deadline.Equal(deadline.at) {
			continue
		}
		i.publishSourceEvaluationLocked(deadline.key, state, now)
		i.publishStartupFailureTargetLocked(state.record.startupFailure)
	}
	i.armTimerLocked()
}

func (i *clusterAttentionIndex) Snapshot() []AttentionFinding {
	if i == nil {
		return nil
	}
	return i.maintained.store.Snapshot()
}

func (i *clusterAttentionIndex) Revision() uint64 {
	if i == nil {
		return 0
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.revision
}

func (i *clusterAttentionIndex) markDirtyLocked() {
	i.dirty = true
	i.armNotifyLocked()
}

func (i *clusterAttentionIndex) armNotifyLocked() {
	if i.notify != nil {
		return
	}
	i.notify = i.bell.AfterFunc(attentionNotifyDebounce, i.flushNotify)
}

func (i *clusterAttentionIndex) flushNotify() {
	i.mu.Lock()
	i.notify = nil
	if !i.dirty {
		i.mu.Unlock()
		return
	}
	i.dirty = false
	version := fmt.Sprintf("attention-%d", i.revision)
	i.mu.Unlock()
	i.bell.Ring(doorbell.Change{
		Domain:  clusterAttentionDomainName,
		Source:  doorbell.SourceAttention,
		Target:  doorbell.Subscribed(),
		Version: version,
	})
}

func (i *clusterAttentionIndex) pruneDeadlinesLocked() {
	for len(i.deadlines) > 0 {
		entry := i.deadlines[0]
		state, exists := i.sources[entry.key]
		if exists && state.generation == entry.generation && state.deadline.Equal(entry.at) {
			return
		}
		heap.Pop(&i.deadlines)
	}
}

func (i *clusterAttentionIndex) armTimerLocked() {
	if i.timer != nil {
		i.timer.Stop()
		i.timer = nil
	}
	i.pruneDeadlinesLocked()
	if len(i.deadlines) == 0 {
		return
	}
	delay := i.deadlines[0].at.Sub(i.now())
	if delay < 0 {
		delay = 0
	}
	i.timer = i.bell.AfterFunc(delay, func() { i.EvaluateDue(i.now()) })
}

func attentionRefKey(ref resourcemodel.ResourceRef) string {
	return strings.ToLower(strings.Join([]string{
		ref.ClusterID, ref.Group, ref.Version, ref.Kind, ref.Namespace, ref.Name,
	}, "\x00"))
}

func attentionQuerypageSchema() querypage.Schema[AttentionFinding] {
	schema := querypageSchemaFromAdapter(
		attentionTableQueryAdapter(),
		clusterAttentionQueryCapabilities().SortableFields,
	)
	schema.Facets["resource"] = attentionResourceKey
	return schema
}

func attentionResourceKey(row AttentionFinding) string {
	return row.Ref.Group + "\x00" + row.Ref.Resource
}

func attentionTableQueryAdapter() typedTableQueryAdapter[AttentionFinding] {
	return typedTableQueryAdapter[AttentionFinding]{
		MetadataText: func(row AttentionFinding) []string { return tableMetadataSearchText(row.Metadata) },
		Key:          func(row AttentionFinding) string { return attentionRefKey(row.Ref) },
		Namespace:    func(row AttentionFinding) string { return row.Namespace },
		Kind:         func(row AttentionFinding) string { return row.Ref.Kind },
		Facets: []typedTableQueryFacet[AttentionFinding]{
			{
				Descriptor: ResourceQueryFacetDescriptor{Key: "severities", Label: "Severity", Placeholder: "All severities", BulkActions: true},
				Value:      func(row AttentionFinding) string { return string(row.Severity) },
			},
			{
				Descriptor: ResourceQueryFacetDescriptor{Key: "findings", Label: "Findings", Placeholder: "All findings", Searchable: true, BulkActions: true},
				Values:     func(row AttentionFinding) []string { return attentionCauseTypes(row.Causes) },
				Label:      attentionFindingTypeLabel,
			},
		},
		SearchText: func(row AttentionFinding) []string {
			return []string{
				row.Ref.Kind,
				row.Ref.Name,
				row.Namespace,
				string(row.Severity),
				row.Status,
				strings.Join(attentionCauseLabels(row.Causes), " "),
				strings.Join(attentionCauseMessages(row.Causes), " "),
			}
		},
		Predicate: func(AttentionFinding, string, string) bool { return true },
		SortValue: func(row AttentionFinding, field string) string {
			switch strings.ToLower(field) {
			case "kind":
				return row.Ref.Kind
			case "namespace":
				return row.Namespace
			case "severity":
				return string(row.Severity)
			case "status":
				return row.Status
			case "reason":
				return strings.Join(attentionCauseLabels(row.Causes), ", ")
			case "age", "agetimestamp":
				return strconv.FormatInt(row.AgeTimestamp, 10)
			default:
				return row.Ref.Name
			}
		},
		NumericSort: func(row AttentionFinding, field string) (float64, bool) {
			if strings.EqualFold(field, "severity") {
				return attentionSeveritySortRank(row.Severity)
			}
			if strings.EqualFold(field, "age") || strings.EqualFold(field, "ageTimestamp") {
				return numericAgeSortValue(row.AgeTimestamp)
			}
			return 0, false
		},
	}
}

func attentionCauseTypes(causes []AttentionCause) []string {
	types := make([]string, 0, len(causes))
	for _, cause := range causes {
		types = appendReason(types, cause.Type)
	}
	return types
}

func attentionFindingTypeLabel(findingType string) string {
	for _, definition := range AttentionFindingTypes() {
		if definition.ID == findingType {
			return definition.Label
		}
	}
	return findingType
}

func attentionCauseLabels(causes []AttentionCause) []string {
	labels := make([]string, 0, len(causes))
	for _, cause := range causes {
		labels = appendReason(labels, cause.Label)
	}
	return labels
}

func attentionCauseMessages(causes []AttentionCause) []string {
	messages := make([]string, 0, len(causes))
	for _, cause := range causes {
		if message := strings.TrimSpace(cause.Message); message != "" {
			messages = append(messages, message)
		}
	}
	return messages
}

type ClusterAttentionPermissions struct {
	IncludePods           bool
	IncludeDeployments    bool
	IncludeStatefulSets   bool
	IncludeDaemonSets     bool
	IncludeJobs           bool
	IncludeCronJobs       bool
	IncludeNodes          bool
	IncludeEvents         bool
	IncludeServices       bool
	IncludeEndpointSlices bool
}

type ClusterAttentionOptions struct {
	ServiceEndpoints    *ingest.CountView
	IgnoreRules         AttentionIgnoreRules
	IgnoredObjectPruner func(resourcemodel.ResourceRef)
	CatalogService      func() *objectcatalog.Service
}

type attentionIngestRegistration struct {
	gvr     schema.GroupVersionResource
	source  attentionSource
	include bool
}

func RegisterClusterAttentionDomain(
	reg *domain.Registry,
	permissions ClusterAttentionPermissions,
	meta ClusterMeta,
	ingestManager *ingest.IngestManager,
	options ClusterAttentionOptions,
	bell doorbell.Bell,
) (*ClusterAttentionIndex, error) {
	if reg == nil {
		return nil, fmt.Errorf("%s registry is nil", clusterAttentionDomainName)
	}
	index := newClusterAttentionIndex(meta, time.Now, bell)
	index.SetIgnoreRules(options.IgnoreRules)
	index.SetIgnoredObjectPruner(options.IgnoredObjectPruner)
	sources := clusterAttentionSources(permissions)
	includeServiceHealth := permissions.IncludeServices && permissions.IncludeEndpointSlices
	registerAttentionIngestSources(index, ingestManager, []attentionIngestRegistration{
		{PodGVR, attentionSourcePod, permissions.IncludePods},
		{DeploymentGVR, attentionSourceWorkload, permissions.IncludeDeployments},
		{StatefulSetGVR, attentionSourceWorkload, permissions.IncludeStatefulSets},
		{DaemonSetGVR, attentionSourceWorkload, permissions.IncludeDaemonSets},
		{JobGVR, attentionSourceWorkload, permissions.IncludeJobs},
		{CronJobGVR, attentionSourceWorkload, permissions.IncludeCronJobs},
		{NodeGVR, attentionSourceNode, permissions.IncludeNodes},
		{EventGVR, attentionSourceEvent, permissions.IncludeEvents},
		{ServiceGVR, attentionSourceService, includeServiceHealth},
	})
	if includeServiceHealth && options.ServiceEndpoints != nil {
		index.serviceEndpoints = options.ServiceEndpoints
		index.serviceEndpoints.Observe(index.serviceCountsChanged)
	}
	reg.RegisterMaintainedStore(clusterAttentionDomainName, index)
	if err := reg.Register(refresh.DomainConfig{
		Name: clusterAttentionDomainName, BuildSnapshot: (&ClusterAttentionBuilder{
			index: index, sources: sources, catalogService: options.CatalogService,
		}).Build,
	}); err != nil {
		return nil, err
	}
	return index, nil
}

func clusterAttentionSources(permissions ClusterAttentionPermissions) []typedTableResourceSource {
	return []typedTableResourceSource{
		{Kind: "Pod", Group: "", Resource: "pods", State: typedTableSourceState(permissions.IncludePods)},
		{Kind: "Deployment", Group: "apps", Resource: "deployments", State: typedTableSourceState(permissions.IncludeDeployments)},
		{Kind: "StatefulSet", Group: "apps", Resource: "statefulsets", State: typedTableSourceState(permissions.IncludeStatefulSets)},
		{Kind: "DaemonSet", Group: "apps", Resource: "daemonsets", State: typedTableSourceState(permissions.IncludeDaemonSets)},
		{Kind: "Job", Group: "batch", Resource: "jobs", State: typedTableSourceState(permissions.IncludeJobs)},
		{Kind: "CronJob", Group: "batch", Resource: "cronjobs", State: typedTableSourceState(permissions.IncludeCronJobs)},
		{Kind: "Node", Group: "", Resource: "nodes", State: typedTableSourceState(permissions.IncludeNodes)},
		{Kind: "Event", Group: "", Resource: "events", State: typedTableSourceState(permissions.IncludeEvents)},
		{Kind: ServiceGVK.Kind, Group: ServiceGVR.Group, Resource: ServiceGVR.Resource, State: typedTableSourceState(permissions.IncludeServices)},
		{Kind: EndpointSliceGVK.Kind, Group: EndpointSliceGVR.Group, Resource: EndpointSliceGVR.Resource, QueryKinds: []string{ServiceGVK.Kind}, State: typedTableSourceState(permissions.IncludeEndpointSlices)},
	}
}

func registerAttentionIngestSources(index *ClusterAttentionIndex, ingestManager *ingest.IngestManager, registrations []attentionIngestRegistration) {
	for _, registration := range registrations {
		owner := registration.gvr.String()
		index.registerOwnerKind(owner, attentionKindForSource(registration.source, registration.gvr))
		if !registration.include || ingestManager == nil || !ingestManager.AddBundleSink(registration.gvr, attentionBundleSink{
			index: index, owner: owner, source: registration.source,
		}) {
			index.markOwnerUnavailable(owner)
		}
	}
}

func attentionKindForSource(source attentionSource, gvr schema.GroupVersionResource) string {
	switch source {
	case attentionSourcePod:
		return "Pod"
	case attentionSourceNode:
		return "Node"
	case attentionSourceService:
		return ServiceGVK.Kind
	case attentionSourceEvent:
		return "Event"
	case attentionSourceWorkload:
		for _, workload := range workloadStoreGVRKinds {
			if workload.GVR == gvr {
				return workload.Kind
			}
		}
	}
	return ""
}

type attentionBundleSink struct {
	index  *clusterAttentionIndex
	owner  string
	source attentionSource
}

func (s attentionBundleSink) UpsertBundle(bundle ingest.Bundle) {
	if record, ok := attentionRecordFromBundle(s.source, bundle); ok {
		s.index.UpsertSource(s.owner, record)
	}
}

func (s attentionBundleSink) DeleteBundle(bundle ingest.Bundle) {
	catalog, ok := bundle.Catalog.(objectcatalog.Summary)
	if !ok {
		return
	}
	s.index.DeleteSource(s.owner, catalog.Ref)
}

func (s attentionBundleSink) ReplaceBundles(bundles []ingest.Bundle) {
	s.index.ReplaceSource(s.owner, attentionRecordsFromBundles(s.source, bundles))
}

func (s attentionBundleSink) HasRestoredBaseline() bool { return s.index.maintained.restored }

// RetainPartitions drops the owner's findings outside the namespaces the
// manager confirmed the identity may read. Attention restores findings from
// its own spill, and only a relist the identity may run would replace them.
func (s attentionBundleSink) RetainPartitions(namespaces []string) {
	s.index.retainOwnerNamespaces(s.owner, namespaces)
}

// SeedBundles rebuilds the owner's source records from the bundles restored
// from spill. Attention restores its findings from its own spill, but expiry
// and deletes need the source record behind each finding, and a resumed watch
// delivers no relist to rebuild them. Restored bundles do not prove which
// objects were deleted since, so saved ignores are kept. A store that drops
// the Table half after intake (workloads, nodes) keeps too little to rebuild a
// record, so its restored findings are left as they are.
func (s attentionBundleSink) SeedBundles(bundles []ingest.Bundle) {
	for _, bundle := range bundles {
		if !attentionBundleCarriesSource(s.source, bundle) {
			return
		}
	}
	s.index.replaceSource(s.owner, attentionRecordsFromBundles(s.source, bundles), attentionRestored)
}

// attentionBundleCarriesSource reports whether a stored bundle still holds
// the half attentionRecordFromBundle reads for source: the Event's slim fact,
// or every other source's Table row.
func attentionBundleCarriesSource(source attentionSource, bundle ingest.Bundle) bool {
	if source == attentionSourceEvent || source == attentionSourceService {
		return bundle.Facts != nil
	}
	return bundle.Table != nil
}

func attentionRecordsFromBundles(source attentionSource, bundles []ingest.Bundle) []attentionSourceRecord {
	records := make([]attentionSourceRecord, 0, len(bundles))
	for _, bundle := range bundles {
		if record, ok := attentionRecordFromBundle(source, bundle); ok {
			records = append(records, record)
		}
	}
	return records
}

var (
	_ ingest.BundleReplacer = attentionBundleSink{}
	_ ingest.BundleSeeder   = attentionBundleSink{}
)

// fillEventAttentionRecord fills an Event's attention fields from its slim fact
// and its catalog Summary's lifecycle. The finding's display namespace is the
// involved object's; Ref stays the Event's own identity.
func fillEventAttentionRecord(record *attentionSourceRecord, catalog objectcatalog.Summary, aggregate observation.Value) bool {
	fact, typed := eventObservation.Read(aggregate)
	if !typed || fact == nil {
		return false
	}
	record.objectNamespace = fact.InvolvedNamespace
	record.Status = fact.Type
	record.StatusReason = fact.Reason
	record.Message = fact.Message
	record.AgeTimestamp = fact.lastObserved().UnixMilli()
	record.startupFailure = startupFailureFromEvent(record.Ref.ClusterID, fact)
	if blocker, blocked := catalog.FinalizerBlocker(); blocked {
		record.FinalizerBlocked = true
		record.DeletionTimestamp = blocker.DeletionTimestamp
	}
	return true
}

func evaluateAttentionSource(record attentionSourceRecord, now time.Time) attentionEvaluation {
	if !completeAttentionRef(record.Ref) {
		return attentionEvaluation{}
	}

	switch record.Source {
	case attentionSourcePod, attentionSourceWorkload:
		return evaluatePodOrWorkloadAttention(record, now)
	case attentionSourceNode:
		return evaluateNodeAttention(record)
	case attentionSourceEvent:
		return evaluateEventAttention(record, now)
	case attentionSourceReportedStatus:
		return evaluateReportedStatusAttention(record, now)
	default:
		return attentionEvaluation{}
	}
}

func attentionRecordFromBundle(source attentionSource, bundle ingest.Bundle) (attentionSourceRecord, bool) {
	catalog, ok := bundle.Catalog.(objectcatalog.Summary)
	if !ok {
		return attentionSourceRecord{}, false
	}
	record := attentionSourceRecord{
		Ref:      catalog.Ref,
		Metadata: catalog.Metadata,
		Source:   source,
	}
	switch source {
	case attentionSourcePod:
		row, typed := bundle.Table.(PodSummary)
		if !typed {
			return attentionSourceRecord{}, false
		}
		record.Status = row.Status
		record.StatusState = row.StatusState
		record.StatusPresentation = row.StatusPresentation
		record.StatusReason = row.StatusReason
		record.Ready = row.Ready
		record.Restarts = row.Restarts
		record.AgeTimestamp = row.AgeTimestamp
		facts, _ := streamrows.PodObservation.Read(bundle.Facts)
		record.podIPAllocationMessage = podIPAllocationFailureMessage(row, facts.PodAggregate)
		record.awaitingVolumeSetup = facts.AwaitingVolumeSetup
		record.conditionCauses = podAttentionConditionCauses(facts.PodAggregate)
	case attentionSourceWorkload:
		row, typed := bundle.Table.(WorkloadSummary)
		if !typed {
			return attentionSourceRecord{}, false
		}
		record.Status = row.Status
		record.StatusPresentation = row.StatusPresentation
		record.StatusReason = row.StatusReason
		record.Ready = row.Ready
		record.Restarts = row.Restarts
		record.AgeTimestamp = row.AgeTimestamp
	case attentionSourceNode:
		row, typed := bundle.Table.(NodeSummary)
		if !typed {
			return attentionSourceRecord{}, false
		}
		record.Status = row.Status
		record.StatusPresentation = row.StatusPresentation
		record.StatusReason = row.StatusReason
		record.Restarts = row.Restarts
		record.AgeTimestamp = row.AgeTimestamp
		record.conditionCauses = nodeAttentionConditionCauses(bundle.Facts)
	case attentionSourceEvent:
		if !fillEventAttentionRecord(&record, catalog, bundle.Facts) {
			return attentionSourceRecord{}, false
		}
	case attentionSourceService:
		if !fillServiceAttentionRecord(&record, catalog, bundle.Facts) {
			return attentionSourceRecord{}, false
		}
	default:
		return attentionSourceRecord{}, false
	}
	return record, completeAttentionRef(record.Ref)
}

func evaluatePodOrWorkloadAttention(record attentionSourceRecord, now time.Time) attentionEvaluation {
	classification, statusNeedsAttention := classifyAttentionSource(record)
	readinessSignal := attentionReadinessSignal(record)

	nextEvaluation := time.Time{}
	graceDeadline, beforeGrace := warningGraceDeadline(record.AgeTimestamp, now)
	causes := append(make([]AttentionCause, 0, 3+len(record.conditionCauses)), record.conditionCauses...)
	if statusNeedsAttention {
		var deferred bool
		causes, deferred = appendGraceAwareCause(
			causes,
			classificationCause(classification, record),
			classification.Grace,
			classification.GraceSeverity,
			record.Restarts == 0 && beforeGrace,
		)
		if deferred {
			nextEvaluation = graceDeadline
		}
	}
	if readinessSignal != "" {
		policy := attentionPolicyForSignal(readinessSignal)
		cause := signalCause(readinessSignal, policy, strings.TrimSpace(record.Ready)+" ready")
		var deferred bool
		// Pod readiness stays informational during startup even when restarts
		// contribute their own warning. Workload restarts bypass replica grace.
		withinGrace := beforeGrace && (readinessSignal == attentionSignalPodNotReady || record.Restarts == 0)
		causes, deferred = appendGraceAwareCause(causes, cause, policy.Grace, policy.GraceSeverity, withinGrace)
		if deferred {
			nextEvaluation = graceDeadline
		}
	}
	if record.Restarts > 0 {
		restartPolicy := attentionPolicyForSignal(attentionSignalRestarts)
		causes = appendAttentionCause(causes, signalCause(attentionSignalRestarts, restartPolicy, fmt.Sprintf("%d restarts", record.Restarts)))
	}
	evaluation := findingEvaluation(record, causes)
	evaluation.NextEvaluation = nextEvaluation
	return evaluation
}

func attentionReadinessSignal(record attentionSourceRecord) attentionSignal {
	ready, total, ok := parseReadyPairInt32(record.Ready)
	if !ok {
		return ""
	}
	if record.Source == attentionSourcePod {
		if podCountsAsNotReadySignal(record.StatusState, ready, total) {
			return attentionSignalPodNotReady
		}
	} else if total > 0 && ready < total {
		return attentionSignalReplicaMismatch
	}
	return ""
}

func appendGraceAwareCause(
	causes []AttentionCause,
	cause AttentionCause,
	grace time.Duration,
	graceSeverity AttentionSeverity,
	withinGrace bool,
) ([]AttentionCause, bool) {
	if grace > 0 && withinGrace {
		if graceSeverity != "" {
			cause.Severity = graceSeverity
			causes = appendAttentionCause(causes, cause)
		}
		return causes, true
	}
	return appendAttentionCause(causes, cause), false
}

// Every matching reported-status rule contributes a cause, since an object can report
// several problems at once (an Application out of sync and degraded).
func evaluateReportedStatusAttention(record attentionSourceRecord, now time.Time) attentionEvaluation {
	causes := make([]AttentionCause, 0, len(record.ReportedStatuses))
	expiryCause, nextEvaluation := certificateExpiryCause(record, now)
	causes = appendAttentionCause(causes, expiryCause)
	for _, rule := range attentionClassificationRules {
		view, applies := reportedStatusView(rule, record)
		if !applies {
			continue
		}
		if deadline := attentionGraceDeadline(record.AgeTimestamp, now, rule.Grace); !deadline.IsZero() {
			nextEvaluation = earlierAttentionDeadline(nextEvaluation, deadline)
			continue
		}
		causes = appendAttentionCause(causes, classificationCause(rule, view))
	}
	evaluation := findingEvaluation(record, causes)
	evaluation.NextEvaluation = nextEvaluation
	return evaluation
}

// reportedStatusView is the record as a reported-status rule sees it. The rule applies when
// any value of the aspect it names matches; the view's status lists every matching value
// (for example each active error condition).
func reportedStatusView(rule attentionClassificationRule, record attentionSourceRecord) (attentionSourceRecord, bool) {
	if rule.ReportedStatus == "" {
		return attentionSourceRecord{}, false
	}
	view := record
	var matched []string
	for _, value := range record.ReportedStatuses[rule.ReportedStatus] {
		view.Status = value
		if rule.matches(view) {
			matched = append(matched, value)
		}
	}
	view.Status = strings.Join(matched, ", ")
	return view, len(matched) > 0
}

func evaluateNodeAttention(record attentionSourceRecord) attentionEvaluation {
	classification, needsAttention := classifyAttentionSource(record)
	if !needsAttention {
		return findingEvaluation(record, record.conditionCauses)
	}
	causes := append([]AttentionCause{classificationCause(classification, record)}, record.conditionCauses...)
	return findingEvaluation(record, causes)
}

func evaluateEventAttention(record attentionSourceRecord, now time.Time) attentionEvaluation {
	classification, needsAttention := classifyAttentionSource(record)
	causes := appendFinalizerBlockedCause(nil, record.FinalizerBlocked)
	nextEvaluation := time.Time{}
	if needsAttention && record.AgeTimestamp > 0 {
		observedAt := time.UnixMilli(record.AgeTimestamp).UTC()
		expiresAt := observedAt.Add(attentionEventLookback)
		if now.Before(expiresAt) {
			message := strings.Join(compactReasons([]string{record.StatusReason, record.Message}), " · ")
			causes = appendAttentionCause(causes, AttentionCause{
				Type: classification.ID, Label: classification.Label, Message: message, Severity: classification.Severity,
			})
			nextEvaluation = expiresAt
		}
	}
	if record.FinalizerBlocked {
		record.Status = "Terminating"
		record.AgeTimestamp = record.DeletionTimestamp
	}
	evaluation := findingEvaluation(record, causes)
	evaluation.NextEvaluation = nextEvaluation
	return evaluation
}

func warningGraceDeadline(ageTimestamp int64, now time.Time) (time.Time, bool) {
	if ageTimestamp <= 0 {
		return time.Time{}, false
	}
	deadline := time.UnixMilli(ageTimestamp).UTC().Add(attentionWarningGrace)
	return deadline, now.Before(deadline)
}

func findingEvaluation(record attentionSourceRecord, causes []AttentionCause) attentionEvaluation {
	causes = compactAttentionCauses(causes)
	if len(causes) == 0 {
		return attentionEvaluation{}
	}
	return attentionEvaluation{Finding: &AttentionFinding{
		Ref:          record.Ref,
		Metadata:     record.Metadata,
		Namespace:    attentionFindingNamespace(record),
		Severity:     attentionCauseSeverity(causes),
		Status:       firstNonEmpty(record.Status, causes[0].Message),
		Causes:       causes,
		Age:          formatAge(time.UnixMilli(record.AgeTimestamp)),
		AgeTimestamp: record.AgeTimestamp,
	}}
}

func attentionFindingNamespace(record attentionSourceRecord) string {
	if record.Source == attentionSourceEvent {
		return strings.TrimSpace(record.objectNamespace)
	}
	return strings.TrimSpace(record.Ref.Namespace)
}

func classificationCause(rule attentionClassificationRule, record attentionSourceRecord) AttentionCause {
	return AttentionCause{
		Type: rule.ID, Label: rule.Label, Message: attentionClassificationReason(rule, record), Severity: rule.Severity,
	}
}

func signalCause(signal attentionSignal, policy attentionSignalPolicy, message string) AttentionCause {
	return AttentionCause{Type: string(signal), Label: policy.Label, Message: message, Severity: policy.Severity}
}

func appendFinalizerBlockedCause(causes []AttentionCause, blocked bool) []AttentionCause {
	if !blocked {
		return causes
	}
	policy := attentionPolicyForSignal(attentionSignalDeletionBlockedByFinalizer)
	return appendAttentionCause(causes, signalCause(
		attentionSignalDeletionBlockedByFinalizer,
		policy,
		"Waiting for finalizer cleanup",
	))
}

func appendAttentionCause(causes []AttentionCause, cause AttentionCause) []AttentionCause {
	if strings.TrimSpace(cause.Type) == "" || strings.TrimSpace(cause.Message) == "" {
		return causes
	}
	for _, existing := range causes {
		if existing.Type == cause.Type && existing.Message == cause.Message {
			return causes
		}
	}
	return append(causes, cause)
}

func compactAttentionCauses(causes []AttentionCause) []AttentionCause {
	compacted := make([]AttentionCause, 0, len(causes))
	for _, cause := range causes {
		compacted = appendAttentionCause(compacted, cause)
	}
	return compacted
}

func attentionCauseSeverity(causes []AttentionCause) AttentionSeverity {
	severity := AttentionSeverity("")
	for _, cause := range causes {
		severity = moreSevereAttentionLevel(severity, cause.Severity)
	}
	return severity
}

func completeAttentionRef(ref resourcemodel.ResourceRef) bool {
	return strings.TrimSpace(ref.ClusterID) != "" &&
		strings.TrimSpace(ref.Version) != "" &&
		strings.TrimSpace(ref.Kind) != "" &&
		strings.TrimSpace(ref.Resource) != "" &&
		strings.TrimSpace(ref.Name) != ""
}

func appendReason(reasons []string, reason string) []string {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return reasons
	}
	for _, existing := range reasons {
		if existing == reason {
			return reasons
		}
	}
	return append(reasons, reason)
}

func compactReasons(reasons []string) []string {
	compacted := make([]string, 0, len(reasons))
	for _, reason := range reasons {
		compacted = appendReason(compacted, reason)
	}
	return compacted
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			return value
		}
	}
	return ""
}
