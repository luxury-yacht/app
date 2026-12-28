// Package ingest implements an owned-reflector columnar ingestion path: a
// cache.Store that projects each Kubernetes object to a row at intake and keeps
// ONLY the projection, fed by a reflector that borrows client-go's List/Watch/
// relist machinery.
//
// client-go's typed informers cache the full typed object (*corev1.Pod, …), so
// a maintained store beside them holds a second copy as projected rows.
// ProjectingStore avoids that double storage: the source object is projected the
// moment it lands and is then droppable, so the store holds the projected row
// alone. It is wired into the live refresh subsystem via IngestManager
// (system.NewSubsystemWithServices -> ingest.NewIngestManager), which feeds the
// maintained stores the cut kinds serve from.
package ingest

import (
	"bufio"
	"encoding/gob"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"k8s.io/client-go/tools/cache"
	"k8s.io/klog/v2"
)

// spilledBundles is the on-disk form of a ProjectingStore: the projected Bundle per object
// key plus the resourceVersion the store had observed, so a restart can restore the full
// projected state and resume the watch from RV instead of a full re-LIST (Tier 2.5 stage 3).
type spilledBundles struct {
	Rows map[string]Bundle
	RV   string
	// PartitionRVs are the per-namespace resource versions of a scoped
	// store's partitions (docs/architecture/namespace-scope.md), so each scoped
	// reflector resumes from ITS namespace's persisted RV. Empty for
	// unscoped spills; gob ignores it when absent from old files.
	PartitionRVs map[string]string
}

// ProjectFunc maps a Kubernetes object to its projected row (any type). It is
// injected so the store stays generic — there is no per-kind logic here; the
// caller supplies the projection for the kind it ingests.
type ProjectFunc func(obj interface{}) (interface{}, error)

// Bundle is the per-object projection a kind ingested for multiple consumers
// holds: the Table half is the directly-streamed/summary-table row (the kind's
// StreamRow output), the Catalog half is the object-catalog Summary, and the
// ObjectMap half is the object-map graph node (the kind's collector status +
// action facts + pre-resolved edges). Any half may be nil when the kind has no
// projector for that consumer. The store keeps the bundle, never the source
// object, so every consumer reads its half from one ingestion.
type Bundle struct {
	Table     interface{}
	Catalog   interface{}
	ObjectMap interface{}
	// Aggregate is an optional fourth half: a small reduced row a kind's bespoke
	// aggregation consumers read (for example PodAggregate for overview/workloads
	// and ResourceQuotaAggregate for namespace pressure). It is nil for kinds with
	// no aggregate consumer, exactly as ObjectMap is nil for kinds with no graph node.
	Aggregate interface{}
	// Practices is an optional fifth half: the object's best-practice check
	// results, computed from its pod spec at intake for the kinds the Best
	// Practices view checks (pods and pod-template workloads). Services and
	// PodDisruptionBudgets carry their pod selector here instead. Like the other
	// non-Table halves it is retained in the stored bundle and spilled.
	Practices interface{}
}

// BundleIndexFunc returns the values a stored Bundle is reachable through under one
// secondary index (see ProjectingStore.AddIndex). The store derives them from the
// bundle on every add, remove, and rebuild instead of keeping them per object, so the
// func must be a pure function of the bundle's retained halves (the Table half is nil
// unless the store retains it). It runs under the store's write lock and must not call
// back into the store. Empty values are not indexed.
type BundleIndexFunc func(Bundle) []string

// Sink receives a kind's Table-half row incrementally as the reflector mutates
// the store: Upsert on Add/Update/Replace, Delete on eviction. Both halves carry
// the Table-half row (never the source object), so the sink derives its own key
// from the row and need not share the store's cache keyspace. A maintained store
// registers as a Sink so it stays current without polling. Sink calls happen
// while the store holds its write lock, so a Sink implementation must not call
// back into the store.
type Sink interface {
	Upsert(tableRow interface{})
	Delete(tableRow interface{})
}

// UpsertChanger is an optional Catalog-sink extension. Instead of Upsert, the store
// hands it the Catalog half of the row being replaced (nil for a new key) with
// the new one, so the sink can tell a relist's unchanged re-upsert from a real
// change without remembering every row itself. Replaying the current set to a
// newly added sink pairs each row with itself. Deletes arrive through Delete.
type UpsertChanger interface {
	UpsertChange(previous, row interface{})
}

// Replacer is an optional Sink extension for relist/Replace delivery. A sink that
// maintains an indexed downstream view can replace the whole source set in one batch
// instead of receiving N incremental Upserts while the reflector's initial relist is
// still holding the source store lock.
type Replacer interface {
	Replace(rows []interface{})
}

// BundleSink receives the WHOLE projected Bundle (every half together) as the store
// mutates: UpsertBundle on Add/Update/Replace, DeleteBundle on eviction. It exists for a
// consumer that needs more than one half of the SAME object in one delivery — the pod
// live-stream notify needs the Table half (Node/owner for the broadcast scope) and the
// Catalog half (UID/resourceVersion for the change Ref) of the same pod, which separate
// Table/Catalog sinks cannot guarantee across a concurrent mutation. Like Sink, calls
// happen under the store's write lock, so an implementation must not call back in.
type BundleSink interface {
	UpsertBundle(bundle Bundle)
	DeleteBundle(bundle Bundle)
}

// RelistBoundary is an optional extension for any sink: the store brackets
// every relist (Replace and ReplacePartition) so a sink can treat the rows it
// receives in between as one change. EndRelist runs after the relisted rows
// and indexes are committed, still under the store's write lock. A store's
// relists are serialized by that lock, so a sink sees at most one open relist.
type RelistBoundary interface {
	BeginRelist(partition string)
	EndRelist(partition string)
}

// BundleReplacer receives a store's complete Bundle set on full relists and on
// subscription to an already synced store.
type BundleReplacer interface {
	ReplaceBundles(rows []Bundle)
}

// BundleSeeder is an optional BundleSink extension for a consumer that needs the
// full source set and does not spill it itself (an owner index, or the source
// records behind Attention's spilled findings, for stores whose rows keep what
// those records read).
// RestoreBundles hands it every restored Bundle, under the store's write lock,
// after the rows and indexes are installed. Restore runs before the reflector
// starts, so the seed precedes every live delta. Like any sink, a seeder must
// not call back into the store.
type BundleSeeder interface {
	SeedBundles(rows []Bundle)
}

// ScopedBundleSeeder receives the scopes whose restored resource versions
// establish a LIST baseline, including namespaces with zero objects.
type ScopedBundleSeeder interface {
	SeedBundlesWithScope(rows []Bundle, clusterWide bool, namespaces []string)
}

// PartitionRetainer is an optional extension for a sink that keeps state the
// store did not give it, such as a maintained table restored from its own
// spill. During the restore, before anything can read that state or a
// reflector runs, the manager tells it which namespaces it may keep: those
// whose access the permission filter confirmed ("" is cluster-wide: every
// namespace). It drops what it holds for any other
// namespace; a denied namespace is never relisted, and one whose check failed
// is shown again only once its own LIST lands.
// It is not a delete: the objects may still exist, the identity just can't
// list them, so a sink must not treat it as one (Attention keeps the user's
// saved ignore rules). Like any sink, a retainer must not call back into the
// store.
type PartitionRetainer interface {
	// A watch can only supply deltas. It cannot rebuild a missing table.
	HasRestoredBaseline() bool
	RetainPartitions(namespaces []string)
}

// ProjectingStore is a cache.Store that holds the PROJECTED row per object
// instead of the full source object. On Add/Update/Replace it runs the injected
// projection and stores only the result keyed by cache.MetaNamespaceKeyFunc; the
// source typed object is never retained. It is safe for concurrent use: a
// reflector mutates it from its watch goroutine while readers list it.
type ProjectingStore struct {
	project ProjectFunc

	mu   sync.RWMutex
	rows map[string]interface{}
	// indexers are the registered secondary indexes by name (AddIndex). indexes maps
	// indexName -> indexValue -> projected-store keys, derived from the stored rows by
	// indexers. It is maintained alongside rows and points back into rows so indexed
	// reads return the same stored projections as List.
	indexers map[string]BundleIndexFunc
	indexes  map[string]map[string]map[string]struct{}

	// sinks receive each row's Table half incrementally as the store mutates
	// (Upsert on store, Delete on eviction), so consumers — a maintained store, a
	// response-cache invalidator — stay current without polling. They are read
	// under the store's lock, so AddSink must be called before the reflector
	// starts. Multiple sinks let several consumers observe one ingestion.
	sinks []Sink

	// catalogSinks receive each row's Catalog half incrementally, on the same
	// Upsert/Delete events, so the object catalog stays current for an ingest-owned
	// kind without a second watch. They are registered and
	// fanned exactly like sinks, but carry the Catalog half rather than the Table half.
	catalogSinks []Sink

	// bundleSinks receive the WHOLE projected Bundle on the same Upsert/Delete events,
	// so a consumer needing more than one half of the same object (the pod live-stream
	// notify) gets both halves in one delivery. Non-Bundle projections are not fanned to
	// them (the value is not a Bundle).
	bundleSinks []BundleSink

	// rv is the latest resource version the store has observed, recorded by
	// Replace (relist) and Bookmark (watch bookmark) and returned by
	// LastStoreSyncResourceVersion — the reflector's relist/resume bookkeeping.
	rv string

	// revision counts every change to the stored rows. Unlike rv, which moves
	// only on a relist or bookmark, it changes with each watch event, so a
	// reader can tell whether rows it built from are still current.
	revision uint64

	// synced flips true the first time Replace runs — i.e. when the reflector's
	// initial relist has landed — and stays true. The ingest manager gates
	// readiness on it (HasSynced), mirroring a SharedInformer's HasSynced.
	synced bool
	// syncedAt stamps WHEN synced first flipped true, so the manager can report
	// per-kind initial-sync durations (the cold-start telemetry that names which
	// kinds dominate the first-connect window). Zero until the first sync.
	syncedAt time.Time

	// projectErrLogged ensures a recurring projection failure is logged once,
	// matching the repo rule that recurring identical errors log exactly once.
	projectErrLogged bool

	// expectedPartitions/syncedPartitions/partitionRVs support the
	// namespace-partitioned scoped ingest path (partition.go,
	// docs/architecture/namespace-scope.md). Unset for the classic single-reflector
	// store — every field's zero value preserves pre-scope behavior.
	expectedPartitions []string
	syncedPartitions   map[string]struct{}
	partitionRVs       map[string]string

	// retainTable keeps the Bundle's Table half in the STORED row when true; when false
	// (the default) the Table half is dropped from the stored bundle after it has been
	// fanned to the sinks, because the columnar maintained store already holds that row —
	// keeping it here would be the double-storage this path removes. The sinks are still
	// fed the FULL projected value (Table present); only the stored copy is nilled, and a
	// maintained store's delete then keys off the retained Catalog half. Pods set it true
	// because their standalone-synthesis and live-notify paths read the stored Table half.
	retainTable bool
}

var _ cache.Store = (*ProjectingStore)(nil)

// NewProjectingStore returns a store that projects each object via project and
// retains only the projected row.
func NewProjectingStore(project ProjectFunc) *ProjectingStore {
	return &ProjectingStore{
		project: project,
		rows:    make(map[string]interface{}),
		indexes: make(map[string]map[string]map[string]struct{}),
	}
}

// SetRetainTable controls whether the Bundle's Table half is kept in the STORED row.
// It must be called before the reflector starts (it is not synchronized against the
// mutation paths). The default (false) drops the Table half from stored bundles after
// fanning it to the sinks; a kind whose consumers read the stored Table half (pods) sets
// it true.
func (s *ProjectingStore) SetRetainTable(retain bool) {
	s.retainTable = retain
}

// storedValue returns the value to write into s.rows for a freshly projected value: the
// value itself when retainTable is true or the value is not a Bundle with a Table half,
// otherwise a copy of the Bundle with the Table half dropped (the maintained store already
// holds that row columnar). The Catalog/ObjectMap/Aggregate halves are preserved.
func (s *ProjectingStore) storedValue(projected interface{}) interface{} {
	if s.retainTable {
		return projected
	}
	b, ok := projected.(Bundle)
	if !ok || b.Table == nil {
		return projected
	}
	b.Table = nil
	return b
}

// AddIndex registers a secondary index that RowsByIndex and RewriteBundlesByIndex
// read under name, then indexes the rows already stored, so it may run before or
// after the reflector's first relist or a restore. An empty name or nil func is
// ignored; registering a name again replaces its func.
func (s *ProjectingStore) AddIndex(name string, index BundleIndexFunc) {
	if name == "" || index == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.indexers == nil {
		s.indexers = make(map[string]BundleIndexFunc)
	}
	s.indexers[name] = index
	s.rebuildIndexesLocked()
}

// addIndexesForKey and removeIndexesForKey must see the same stored value for a key:
// removal recomputes the values the add derived. Duplicate values are harmless
// because set insert and delete are idempotent.
func (s *ProjectingStore) addIndexesForKey(key string, stored interface{}) {
	b, ok := stored.(Bundle)
	if !ok {
		return
	}
	for name, index := range s.indexers {
		for _, value := range index(b) {
			if value != "" {
				s.addIndexEntry(name, value, key)
			}
		}
	}
}

func (s *ProjectingStore) addIndexEntry(name, value, key string) {
	byValue := s.indexes[name]
	if byValue == nil {
		byValue = make(map[string]map[string]struct{})
		s.indexes[name] = byValue
	}
	keys := byValue[value]
	if keys == nil {
		keys = make(map[string]struct{})
		byValue[value] = keys
	}
	keys[key] = struct{}{}
}

func (s *ProjectingStore) removeIndexesForKey(key string, stored interface{}) {
	b, ok := stored.(Bundle)
	if !ok {
		return
	}
	for name, index := range s.indexers {
		for _, value := range index(b) {
			s.removeIndexEntry(name, value, key)
		}
	}
}

func (s *ProjectingStore) removeIndexEntry(name, value, key string) {
	byValue := s.indexes[name]
	keys := byValue[value]
	if keys == nil {
		return
	}
	delete(keys, key)
	if len(keys) == 0 {
		delete(byValue, value)
	}
	if len(byValue) == 0 {
		delete(s.indexes, name)
	}
}

func (s *ProjectingStore) rebuildIndexesLocked() {
	s.indexes = make(map[string]map[string]map[string]struct{})
	if len(s.indexers) == 0 {
		return
	}
	for key, row := range s.rows {
		s.addIndexesForKey(key, row)
	}
}

// AddSink registers a Sink fed each row's Table half incrementally. It must be
// called before the reflector starts so no mutation is missed. Multiple sinks may
// be registered; each receives every Upsert/Delete. A nil sink is ignored.
func (s *ProjectingStore) AddSink(sink Sink) {
	if sink == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sinks = append(s.sinks, sink)
}

// AddCatalogSink registers a Sink fed each row's Catalog half incrementally, on the
// same Upsert/Delete events as AddSink, and immediately replays the Catalog half of
// every row already in the store to the new sink as an Upsert. The replay mirrors a
// SharedIndexInformer's AddEventHandler, which re-delivers the current store to a
// handler added after the informer synced — so the catalog may register its sink
// AFTER the reflector started (the production order, since the catalog Service is
// built after the ingest manager) without missing the already-ingested set. A nil
// sink is ignored.
func (s *ProjectingStore) AddCatalogSink(sink Sink) {
	if sink == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.catalogSinks = append(s.catalogSinks, sink)
	if bulk, ok := sink.(Replacer); ok {
		rows := make([]interface{}, 0, len(s.rows))
		for _, row := range s.rows {
			if cat := catalogHalf(row); cat != nil {
				rows = append(rows, cat)
			}
		}
		bulk.Replace(rows)
		return
	}
	for _, row := range s.rows {
		if cat := catalogHalf(row); cat != nil {
			upsertCatalogRow(sink, cat, cat)
		}
	}
}

// AddBundleSink registers a BundleSink fed the whole projected Bundle on each
// Upsert/Delete. It must be called before the reflector starts so no mutation is missed.
// A nil sink is ignored.
func (s *ProjectingStore) AddBundleSink(sink BundleSink) {
	if sink == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.bundleSinks = append(s.bundleSinks, sink)
}

// hasSinks reports whether any Table-half, Catalog-half, or whole-bundle sink is
// registered, so the mutation paths can skip extraction work when nothing observes them.
func (s *ProjectingStore) hasSinks() bool {
	return len(s.sinks) > 0 || len(s.catalogSinks) > 0 || len(s.bundleSinks) > 0
}

// emitUpsert / emitDelete fan a projected value's Table half out to every Table sink
// and its Catalog half out to every Catalog sink, each only when that half is
// non-nil. They assume the caller holds the write lock; a sink must not call back
// into the store.
// previous is the stored value the upsert replaces, or nil for a new key.
func (s *ProjectingStore) emitUpsert(previous, projected interface{}) {
	emitSinkUpsert(s.sinks, tableHalf(projected))
	emitCatalogUpsert(s.catalogSinks, catalogHalf(previous), catalogHalf(projected))
	emitBundleUpsert(s.bundleSinks, projected)
}

func (s *ProjectingStore) emitDelete(projected interface{}) {
	emitSinkDelete(s.sinks, tableHalf(projected))
	emitSinkDelete(s.catalogSinks, catalogHalf(projected))
	emitBundleDelete(s.bundleSinks, projected)
}

func emitSinkUpsert(sinks []Sink, value interface{}) {
	if value == nil {
		return
	}
	for _, sink := range sinks {
		sink.Upsert(value)
	}
}

func emitCatalogUpsert(sinks []Sink, previous, value interface{}) {
	if value == nil {
		return
	}
	for _, sink := range sinks {
		upsertCatalogRow(sink, previous, value)
	}
}

func upsertCatalogRow(sink Sink, previous, value interface{}) {
	if change, ok := sink.(UpsertChanger); ok {
		change.UpsertChange(previous, value)
		return
	}
	sink.Upsert(value)
}

func emitSinkDelete(sinks []Sink, value interface{}) {
	if value == nil {
		return
	}
	for _, sink := range sinks {
		sink.Delete(value)
	}
}

func emitBundleUpsert(sinks []BundleSink, projected interface{}) {
	bundle, ok := projected.(Bundle)
	if !ok {
		return
	}
	for _, sink := range sinks {
		sink.UpsertBundle(bundle)
	}
}

func emitBundleDelete(sinks []BundleSink, projected interface{}) {
	bundle, ok := projected.(Bundle)
	if !ok {
		return
	}
	for _, sink := range sinks {
		sink.DeleteBundle(bundle)
	}
}

// tableHalf returns the Table half of a projected value: the Table field when the
// value is a Bundle, otherwise the value itself (the table-only projection path,
// where the stored value IS the table row). nil Table yields nil.
func tableHalf(projected interface{}) interface{} {
	if b, ok := projected.(Bundle); ok {
		return b.Table
	}
	return projected
}

// catalogHalf returns the Catalog half of a projected value, or nil when the value
// is not a Bundle or carries no catalog projection.
func catalogHalf(projected interface{}) interface{} {
	if b, ok := projected.(Bundle); ok {
		return b.Catalog
	}
	return nil
}

// objectMapHalf returns the ObjectMap half of a projected value, or nil when the
// value is not a Bundle or carries no object-map projection.
func objectMapHalf(projected interface{}) interface{} {
	if b, ok := projected.(Bundle); ok {
		return b.ObjectMap
	}
	return nil
}

// aggregateHalf returns the Aggregate half of a projected value, or nil when the
// value is not a Bundle or carries no aggregate projection.
func aggregateHalf(projected interface{}) interface{} {
	if b, ok := projected.(Bundle); ok {
		return b.Aggregate
	}
	return nil
}

// keyOf resolves an object's store key, unwrapping a delete tombstone first so a
// DeletedFinalStateUnknown keys to the same string its live object did.
func keyOf(obj interface{}) (string, error) {
	if tombstone, ok := obj.(cache.DeletedFinalStateUnknown); ok {
		return tombstone.Key, nil
	}
	return cache.MetaNamespaceKeyFunc(obj)
}

// projectAndStore keys the object, projects it, and stores ONLY the projected
// row. A projection error is logged once and the object skipped (it is never
// stored and the error is not propagated), so one bad object cannot fail a whole
// Add/Update/Replace. It assumes the caller holds the write lock.
func (s *ProjectingStore) projectAndStore(obj interface{}) error {
	key, err := keyOf(obj)
	if err != nil {
		return cache.KeyError{Obj: obj, Err: err}
	}
	projected, err := s.project(obj)
	if err != nil {
		s.logProjectionError(key, "", err)
		return nil
	}
	s.storeProjectedRow(key, projected)
	return nil
}

// Both watch updates and owner corrections deliver the full row before retention
// strips its Table half. Callers hold the store's write lock throughout.
func (s *ProjectingStore) storeProjectedRow(key string, projected interface{}) {
	s.revision++
	// Fan the FULL projected value (Table half present) to the sinks BEFORE dropping the
	// Table half from the stored copy, so the maintained store is fed the row even though
	// the store no longer keeps it.
	previous, existed := s.rows[key]
	if s.hasSinks() {
		s.emitUpsert(previous, projected)
	}
	if existed {
		s.removeIndexesForKey(key, previous)
	}
	stored := s.storedValue(projected)
	s.rows[key] = stored
	s.addIndexesForKey(key, stored)
}

func (s *ProjectingStore) logProjectionError(key, operation string, err error) {
	if s.projectErrLogged {
		return
	}
	s.projectErrLogged = true
	klog.V(2).Infof("ingest: projection failed for %q%s, skipping (logged once): %v", key, operation, err)
}

// Add projects obj and stores the projected row under its key. The source
// object is not retained.
func (s *ProjectingStore) Add(obj interface{}) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.projectAndStore(obj)
}

// Update re-projects obj and replaces the projected row under its key. Projecting
// and storing replaces any existing row, so it is the same operation as Add.
func (s *ProjectingStore) Update(obj interface{}) error {
	return s.Add(obj)
}

// Delete removes the projected row for obj's key, unwrapping a
// DeletedFinalStateUnknown tombstone so a missed delete still evicts the row.
func (s *ProjectingStore) Delete(obj interface{}) error {
	key, err := keyOf(obj)
	if err != nil {
		return cache.KeyError{Obj: obj, Err: err}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	stored, existed := s.rows[key]
	if !existed {
		return nil
	}
	s.revision++
	delete(s.rows, key)
	s.removeIndexesForKey(key, stored)
	if s.hasSinks() {
		s.emitDelete(stored)
	}
	return nil
}

// List returns a snapshot slice of the projected rows. The elements are the
// projections, never source objects.
func (s *ProjectingStore) List() []interface{} {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]interface{}, 0, len(s.rows))
	for _, row := range s.rows {
		out = append(out, row)
	}
	return out
}

// TableRows returns a snapshot slice of the Table half of every stored projection
// (the directly-streamed/summary-table row). Rows whose Table half is nil are
// omitted. For a table-only projection (the stored value is not a Bundle) the
// stored value itself is the table row.
func (s *ProjectingStore) TableRows() []interface{} {
	return s.projectedRows(tableHalf)
}

// CatalogRows returns a snapshot slice of the Catalog half of every stored
// projection (the object-catalog Summary). Rows whose Catalog half is nil — kinds
// with no catalog projector — are omitted.
func (s *ProjectingStore) CatalogRows() []interface{} {
	return s.projectedRows(catalogHalf)
}

// ObjectMapRows returns a snapshot slice of the ObjectMap half of every stored
// projection (the object-map graph node). Rows whose ObjectMap half is nil — kinds
// with no object-map projector — are omitted.
func (s *ProjectingStore) ObjectMapRows() []interface{} {
	return s.projectedRows(objectMapHalf)
}

// AggregateRows returns a snapshot slice of the Aggregate half of every stored
// projection (a kind's bespoke aggregation row, such as the pod kind's PodAggregate).
// Rows of a kind that sets no Aggregate half are omitted.
func (s *ProjectingStore) AggregateRows() []interface{} {
	return s.projectedRows(aggregateHalf)
}

func (s *ProjectingStore) projectedRows(project func(interface{}) interface{}) []interface{} {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]interface{}, 0, len(s.rows))
	for _, row := range s.rows {
		if value := project(row); value != nil {
			out = append(out, value)
		}
	}
	return out
}

// RowsByIndex returns full projected rows whose values under the indexName index
// (AddIndex) include one of the supplied values. The returned rows are the same stored
// projections List would return, read under one lock and de-duplicated across values.
func (s *ProjectingStore) RowsByIndex(indexName string, values []string) []interface{} {
	if indexName == "" || len(values) == 0 {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	keys := indexedKeys(s.indexes[indexName], values)
	if len(keys) == 0 {
		return nil
	}
	out := make([]interface{}, 0, len(keys))
	for _, key := range keys {
		if row, ok := s.rows[key]; ok {
			out = append(out, row)
		}
	}
	return out
}

// indexedKeys snapshots the union before callers read or rewrite indexed rows.
// The caller holds the store lock throughout selection and use of these keys.
func indexedKeys(byValue map[string]map[string]struct{}, values []string) []string {
	keySet := make(map[string]struct{})
	for _, value := range values {
		for key := range byValue[value] {
			keySet[key] = struct{}{}
		}
	}
	keys := make([]string, 0, len(keySet))
	for key := range keySet {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// RewriteBundlesByIndex applies an out-of-band correction to stored Bundles — a
// consumer-side fix for a projection whose input dependency arrived AFTER the
// object was projected (the pod owner heal: a pod projected before its
// ReplicaSet was observed). For every stored Bundle reachable through indexName/
// values where rewrite returns (newBundle, true), the store delivers the FULL new
// bundle to every sink exactly like a reflector Update, replaces the stored copy
// (honoring retainTable), and moves its secondary-index entries. Bundles the
// rewrite declines are untouched. It returns the new bundles so the caller can
// emit any extra signals (e.g. stale-scope deletes) for what changed.
//
// The rewrite func receives the STORED bundle: on a retainTable store it carries
// the Table half; elsewhere the Table half is nil, so a Table-dependent rewrite
// is only meaningful for retainTable kinds (pods). Sinks run under the store's
// write lock — the same rule as every mutation path — so rewrite and sinks must
// not call back into this store.
func (s *ProjectingStore) RewriteBundlesByIndex(
	indexName string,
	values []string,
	rewrite func(Bundle) (Bundle, bool),
) []Bundle {
	if indexName == "" || len(values) == 0 || rewrite == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	keys := indexedKeys(s.indexes[indexName], values)
	if len(keys) == 0 {
		return nil
	}
	rewritten := make([]Bundle, 0, len(keys))
	for _, key := range keys {
		stored, ok := s.rows[key].(Bundle)
		if !ok {
			continue
		}
		next, changed := rewrite(stored)
		if !changed {
			continue
		}
		s.storeProjectedRow(key, next)
		rewritten = append(rewritten, next)
	}
	return rewritten
}

// ListKeys returns a snapshot slice of the keys currently associated with a
// projected row.
func (s *ProjectingStore) ListKeys() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]string, 0, len(s.rows))
	for key := range s.rows {
		out = append(out, key)
	}
	return out
}

// Get returns the projected row for obj's key.
func (s *ProjectingStore) Get(obj interface{}) (item interface{}, exists bool, err error) {
	key, err := keyOf(obj)
	if err != nil {
		return nil, false, cache.KeyError{Obj: obj, Err: err}
	}
	return s.GetByKey(key)
}

// GetByKey returns the projected row stored under key.
func (s *ProjectingStore) GetByKey(key string) (item interface{}, exists bool, err error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	item, exists = s.rows[key]
	return item, exists, nil
}

// Replace atomically re-projects the whole supplied set, dropping every key not
// present in it. This is the relist path: the new list fully defines the store.
// A projection error on one object is logged once and that object skipped — the
// rest of the set is still installed. resourceVersion is the relist RV the
// reflector resumes its watch from; it is recorded for
// LastStoreSyncResourceVersion.
func (s *ProjectingStore) Replace(list []interface{}, resourceVersion string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next, err := s.projectRows(list, " during replace")
	if err != nil {
		return err
	}
	prev := s.rows
	s.revision++
	s.rv = resourceVersion
	s.markSyncedLocked()
	s.markPartitionSyncedLocked("")
	s.emitRelistBoundary(true, "")
	// Fan the FULL projected values (Table half present) to the sinks first, then store the
	// (possibly Table-dropped) copies — the same emit-then-drop ordering Add/Update use. A
	// relist-delete fans each vanished key's PREVIOUS stored bundle, whose Catalog half is
	// retained, so a catalog-keyed maintained store still evicts the ghost.
	if s.hasSinks() {
		s.feedSinksReplace(prev, next)
	}
	for key, projected := range next {
		next[key] = s.storedValue(projected)
	}
	s.rows = next
	s.rebuildIndexesLocked()
	s.emitRelistBoundary(false, "")
	return nil
}

// emitRelistBoundary tells every RelistBoundary sink that a relist of the
// partition begins or ends. The caller holds the write lock.
func (s *ProjectingStore) emitRelistBoundary(begin bool, partition string) {
	notify := func(sink interface{}) {
		boundary, ok := sink.(RelistBoundary)
		if !ok {
			return
		}
		if begin {
			boundary.BeginRelist(partition)
			return
		}
		boundary.EndRelist(partition)
	}
	for _, sink := range s.sinks {
		notify(sink)
	}
	for _, sink := range s.catalogSinks {
		notify(sink)
	}
	for _, sink := range s.bundleSinks {
		notify(sink)
	}
}

// Full and namespace relists share projection/error handling; their publication
// paths keep the distinct bulk versus partition sink contracts. Call under s.mu.
func (s *ProjectingStore) projectRows(list []interface{}, operation string) (map[string]interface{}, error) {
	next := make(map[string]interface{}, len(list))
	for _, obj := range list {
		key, err := keyOf(obj)
		if err != nil {
			return nil, cache.KeyError{Obj: obj, Err: err}
		}
		projected, err := s.project(obj)
		if err != nil {
			s.logProjectionError(key, operation, err)
			continue
		}
		next[key] = projected
	}
	return next, nil
}

// feedSinksReplace reconciles a relist against every sink: it deletes every key that
// vanished from the new set, then upserts the whole new set — fanning each projected
// value's Table and Catalog halves to their respective sinks. It assumes the caller
// holds the write lock and at least one sink is registered.
func (s *ProjectingStore) feedSinksReplace(prev, next map[string]interface{}) {
	for key, stored := range prev {
		if _, kept := next[key]; kept {
			continue
		}
		s.emitDeleteToIncrementalSinks(stored)
	}
	tableRows, catalogRows, bundles := replaceRows(next)
	emitReplaceRows(s.sinks, tableRows)
	emitReplaceCatalogRows(s.catalogSinks, catalogRows, prev, next)
	s.emitReplaceBundles(bundles)
}

// emitReplaceCatalogRows is emitReplaceRows for Catalog sinks: an UpsertChanger gets
// each new row paired with the row it replaces.
func emitReplaceCatalogRows(sinks []Sink, rows []interface{}, prev, next map[string]interface{}) {
	for _, sink := range sinks {
		change, ok := sink.(UpsertChanger)
		if !ok {
			emitReplaceRows([]Sink{sink}, rows)
			continue
		}
		for key, projected := range next {
			if cat := catalogHalf(projected); cat != nil {
				change.UpsertChange(catalogHalf(prev[key]), cat)
			}
		}
	}
}

func (s *ProjectingStore) emitDeleteToIncrementalSinks(projected interface{}) {
	emitDeleteToIncrementalRowSinks(s.sinks, tableHalf(projected))
	emitDeleteToIncrementalRowSinks(s.catalogSinks, catalogHalf(projected))
	emitDeleteToIncrementalBundleSinks(s.bundleSinks, projected)
}

func emitDeleteToIncrementalRowSinks(sinks []Sink, value interface{}) {
	if value == nil {
		return
	}
	for _, sink := range sinks {
		if _, bulk := sink.(Replacer); !bulk {
			sink.Delete(value)
		}
	}
}

func emitDeleteToIncrementalBundleSinks(sinks []BundleSink, projected interface{}) {
	bundle, ok := projected.(Bundle)
	if !ok {
		return
	}
	for _, sink := range sinks {
		if _, bulk := sink.(BundleReplacer); !bulk {
			sink.DeleteBundle(bundle)
		}
	}
}

func replaceRows(next map[string]interface{}) ([]interface{}, []interface{}, []Bundle) {
	tableRows := make([]interface{}, 0, len(next))
	catalogRows := make([]interface{}, 0, len(next))
	bundles := make([]Bundle, 0, len(next))
	for _, projected := range next {
		if table := tableHalf(projected); table != nil {
			tableRows = append(tableRows, table)
		}
		if cat := catalogHalf(projected); cat != nil {
			catalogRows = append(catalogRows, cat)
		}
		if bundle, ok := projected.(Bundle); ok {
			bundles = append(bundles, bundle)
		}
	}
	return tableRows, catalogRows, bundles
}

func emitReplaceRows(sinks []Sink, rows []interface{}) {
	for _, sink := range sinks {
		if bulk, ok := sink.(Replacer); ok {
			bulk.Replace(rows)
			continue
		}
		for _, row := range rows {
			sink.Upsert(row)
		}
	}
}

func (s *ProjectingStore) emitReplaceBundles(rows []Bundle) {
	if len(s.bundleSinks) == 0 {
		return
	}
	for _, sink := range s.bundleSinks {
		if bulk, ok := sink.(BundleReplacer); ok {
			bulk.ReplaceBundles(rows)
			continue
		}
		for _, row := range rows {
			sink.UpsertBundle(row)
		}
	}
}

// HasSynced reports whether the reflector's initial relist has landed: it is
// false until the first Replace and true forever after. The ingest manager
// waits on it to know a kind's store is populated, exactly as a SharedInformer's
// HasSynced gates readiness.
func (s *ProjectingStore) HasSynced() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.synced
}

// SpillBundles writes the store's projected Bundles (keyed by object) plus its observed
// resourceVersion to path, so a restart can restore the full projected state and resume the
// watch from that RV (stage 3). Only Bundle-valued rows are written (every ingest projection
// is a Bundle). It gob-encodes through the Bundle's interface halves, so every concrete
// projected type must be gob-registered; an encode error (an unregistered type) is returned
// so the caller skips this kind and lets its reflector full-sync instead — never a regression.
func (s *ProjectingStore) SpillBundles(path string) error {
	s.mu.RLock()
	snap := spilledBundles{Rows: make(map[string]Bundle, len(s.rows)), RV: s.rv}
	if len(s.partitionRVs) > 0 {
		snap.PartitionRVs = make(map[string]string, len(s.partitionRVs))
		for ns, rv := range s.partitionRVs {
			snap.PartitionRVs[ns] = rv
		}
	}
	for key, row := range s.rows {
		if b, ok := row.(Bundle); ok {
			snap.Rows[key] = b
		}
	}
	s.mu.RUnlock()

	f, err := os.Create(path)
	if err != nil {
		return fmt.Errorf("ingest: spill create %q: %w", path, err)
	}
	defer f.Close()
	bw := bufio.NewWriter(f)
	if err := gob.NewEncoder(bw).Encode(snap); err != nil {
		return fmt.Errorf("ingest: spill encode %q: %w", path, err)
	}
	if err := bw.Flush(); err != nil {
		return fmt.Errorf("ingest: spill flush %q: %w", path, err)
	}
	return f.Close()
}

// RestoreBundles loads spilled Bundles from path DIRECTLY into the store (they are already
// projected — the source object is gone, so they are not re-projected), keeping only the
// rows in restorable: the namespaces whose reflectors will run and whose access the
// permission filter confirmed ("" is cluster-wide and keeps every row). A row of any other
// namespace — one the identity can no longer list, one whose check failed, or one that left
// the namespace scope — is not restored: nothing proves it may still be shown.
//
// It returns the resourceVersion each partition the spill covered resumes from: the
// cluster-wide "" from a cluster-wide spill, a namespace from the version the spill recorded
// for it. A covered partition reads as synced (the restored state is the baseline a delta
// resume builds on); the store as a whole is synced only when the spill covered every
// launched partition, so a namespace the restore did not cover is not an authoritative
// empty until it lists. A missing/corrupt file or a decode error (an unregistered type) returns an error so
// the caller skips → full sync; the store is left untouched on failure.
//
// Unlike Replace, restore does NOT fan the loaded rows to the incremental sinks (Table/
// Bundle). Consumers that rebuild their own baseline from a separate spill (the maintained
// stores) learn which partitions they may keep from the manager (PartitionRetainer); the live-notify sinks
// only want deltas. A bundle sink that needs the FULL baseline and has no independent restore
// implements BundleSeeder and receives the restored set here.
func (s *ProjectingStore) RestoreBundles(path string, restorable, launched []string) (map[string]string, error) {
	snap, err := readSpilledBundles(path)
	if err != nil {
		return nil, err
	}
	covered := snap.coveredVersions(restorable)

	s.mu.Lock()
	defer s.mu.Unlock()
	s.revision++
	s.rows = snap.rowsIn(restorable)
	s.rebuildIndexesLocked()
	// A restore that covered nothing has no baseline: keeping the spill's
	// version would make the next spill read as a complete cluster-wide one.
	s.rv = ""
	if len(covered) > 0 {
		s.rv = snap.RV
	}
	s.partitionRVs = nil
	for namespace, rv := range snap.PartitionRVs {
		if _, ok := covered[namespace]; ok {
			s.recordRestoredVersionLocked(namespace, rv)
		}
	}
	s.markRestoredLocked(launched, covered)
	s.seedBundleSinksLocked(covered)
	return covered, nil
}

func readSpilledBundles(path string) (spilledBundles, error) {
	f, err := os.Open(path)
	if err != nil {
		return spilledBundles{}, fmt.Errorf("ingest: restore open %q: %w", path, err)
	}
	defer f.Close()
	var snap spilledBundles
	if err := gob.NewDecoder(bufio.NewReader(f)).Decode(&snap); err != nil {
		return spilledBundles{}, fmt.Errorf("ingest: restore decode %q: %w", path, err)
	}
	return snap, nil
}

// clusterWide reports whether the spill came from a cluster-wide store: a
// scoped store records a version per namespace partition.
func (snap spilledBundles) clusterWide() bool {
	for namespace := range snap.PartitionRVs {
		if namespace != "" {
			return false
		}
	}
	return true
}

// coveredVersions maps each partition the spill listed to the version it
// resumes from. A cluster-wide spill covers the cluster-wide partition; a
// scoped spill covers each namespace it recorded a version for.
func (snap spilledBundles) coveredVersions(partitions []string) map[string]string {
	covered := make(map[string]string, len(partitions))
	clusterWide := snap.clusterWide()
	for _, partition := range partitions {
		rv := snap.PartitionRVs[partition]
		if partition == "" && clusterWide {
			rv = snap.RV
		}
		if rv != "" {
			covered[partition] = rv
		}
	}
	return covered
}

// rowsIn keeps the spilled rows in partitions; "" keeps every row.
func (snap spilledBundles) rowsIn(partitions []string) map[string]interface{} {
	rows := make(map[string]interface{}, len(snap.Rows))
	all := slices.Contains(partitions, "")
	for key, bundle := range snap.Rows {
		namespace, _, namespaced := strings.Cut(key, "/")
		if all || (namespaced && slices.Contains(partitions, namespace)) {
			rows[key] = bundle
		}
	}
	return rows
}

func (s *ProjectingStore) recordRestoredVersionLocked(namespace, rv string) {
	if s.partitionRVs == nil {
		s.partitionRVs = make(map[string]string)
	}
	s.partitionRVs[namespace] = rv
}

// markRestoredLocked marks each covered partition synced, and the store once
// every launched partition is covered; callers hold the write lock.
func (s *ProjectingStore) markRestoredLocked(launched []string, covered map[string]string) {
	if s.syncedPartitions == nil {
		s.syncedPartitions = make(map[string]struct{}, len(covered))
	}
	for namespace := range covered {
		s.syncedPartitions[namespace] = struct{}{}
	}
	for _, namespace := range launched {
		if _, ok := covered[namespace]; !ok {
			return
		}
	}
	if len(launched) > 0 {
		s.markSyncedLocked()
	}
}

// partitionRetainers collects sinks that restore an independent baseline.
// Restore runs before Start, once all sinks have been attached.
func (s *ProjectingStore) partitionRetainers() []PartitionRetainer {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var retainers []PartitionRetainer
	collect := func(sink any) {
		if r, ok := sink.(PartitionRetainer); ok {
			retainers = append(retainers, r)
		}
	}
	for _, sink := range s.sinks {
		collect(sink)
	}
	for _, sink := range s.catalogSinks {
		collect(sink)
	}
	for _, sink := range s.bundleSinks {
		collect(sink)
	}
	return retainers
}

// seedBundleSinksLocked hands the restored set to every BundleSeeder; callers
// hold the write lock.
func (s *ProjectingStore) seedBundleSinksLocked(covered map[string]string) {
	var bundles []Bundle
	for _, sink := range s.bundleSinks {
		seeder, ok := sink.(BundleSeeder)
		scoped, usesScope := sink.(ScopedBundleSeeder)
		if !ok && !usesScope {
			continue
		}
		if bundles == nil {
			_, _, bundles = replaceRows(s.rows)
		}
		if usesScope {
			seedBundleScope(scoped, bundles, covered)
		} else {
			seeder.SeedBundles(bundles)
		}
	}
}

// seedBundleScope tells a scoped seeder which partitions the restore covered,
// so only those establish a LIST baseline.
func seedBundleScope(seeder ScopedBundleSeeder, bundles []Bundle, covered map[string]string) {
	_, clusterWide := covered[""]
	namespaces := make([]string, 0, len(covered))
	for namespace := range covered {
		if namespace != "" {
			namespaces = append(namespaces, namespace)
		}
	}
	sort.Strings(namespaces)
	seeder.SeedBundlesWithScope(bundles, clusterWide, namespaces)
}

// MarkSynced flips the store's synced flag without a Replace, for the stage-3 resume path:
// when the store's baseline came from a restored spill (not a relist) and a delta watch keeps
// it current, the store is serveable and ready even though Replace never ran. It only ever
// turns synced on (readiness latches), mirroring Replace's synced=true.
func (s *ProjectingStore) MarkSynced() {
	s.mu.Lock()
	s.markSyncedLocked()
	s.markPartitionSyncedLocked("")
	s.mu.Unlock()
}

// markSyncedLocked latches synced and stamps syncedAt exactly once (the first sync);
// callers hold the write lock.
func (s *ProjectingStore) markSyncedLocked() {
	s.synced = true
	if s.syncedAt.IsZero() {
		s.syncedAt = time.Now()
	}
}

// SyncedAt reports when the store first synced; zero while unsynced.
func (s *ProjectingStore) SyncedAt() time.Time {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.syncedAt
}

// Resync is a no-op: the projected rows and secondary indexes are updated by the
// mutation paths.
func (s *ProjectingStore) Resync() error {
	return nil
}

// Revision returns the number of changes made to the stored rows. Read it
// before the rows: a change that lands in between then shows as a newer
// revision instead of being missed.
func (s *ProjectingStore) Revision() uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.revision
}

// LastStoreSyncResourceVersion returns the latest resource version the store has
// observed, used by the reflector to determine where to resume after a relist.
func (s *ProjectingStore) LastStoreSyncResourceVersion() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.rv
}

// Bookmark records a resource version observed from a watch bookmark event, so
// LastStoreSyncResourceVersion advances without a relist.
func (s *ProjectingStore) Bookmark(rv string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rv = rv
}
