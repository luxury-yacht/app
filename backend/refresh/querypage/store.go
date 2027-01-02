package querypage

import (
	"fmt"
	"hash/maphash"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/google/btree"
)

// Schema describes how the engine reads a stored row of type R: how to identify it,
// which sort orders and facets it exposes, and what text is searchable. Sort and
// facet values are strings; numeric sorts must be encoded order-preservingly by the
// extractor (e.g. zero-padded), so lexical order matches numeric order.
//
// UID is the store's unique row key AND the tie order for equal sort values
// (ascLess/descLess tie-break by it, ascending in both directions), so its shape is
// user-visible whenever sort values collide: give it a human-meaningful form — the
// typed tables use the lowercased kind/namespace/name adapter key, the catalog its
// identity chain — never an arbitrary identifier like the Kubernetes object UID.
// Pinned by TestTiedSortValuesOrderByHumanKey.
type Schema[R any] struct {
	UID func(R) string
	// SourceVersion identifies changes to row content independent of ordering.
	// Only sources supporting a cross-page consistency check need it.
	SourceVersion    func(R) string
	SortKeys         map[string]func(R) string
	Facets           map[string]func(R) string
	MultiFacets      map[string]func(R) []string
	FacetNormalizers map[string]func(string) string
	SearchText       func(R) string
	// MetadataText, when set, is extra text (e.g. labels and annotations) that a
	// search matches only when the query sets IncludeMetadata. It is not
	// trigram-indexed, so it costs nothing for ordinary searches.
	MetadataText func(R) string
	// SearchWords splits Query.Search on whitespace: a row must match every word,
	// each anywhere in its SearchText (or MetadataText, when the query includes
	// metadata). Unset, Search is one substring.
	SearchWords bool
}

func uniqueFacetValues(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	unique := make([]string, 0, len(values))
	for _, value := range values {
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		unique = append(unique, value)
	}
	return unique
}

// RowFacets provides read-only access to a row's cached single-value facets.
type RowFacets struct{ values map[string]string }

func (f RowFacets) Value(name string) string { return f.values[name] }

// Query is one page request against a kind's store.
type Query struct {
	ClusterID string
	Signature string // identifies the query shape (filters+scope); pins the cursor
	Sort      string // a key in Schema.SortKeys
	Direction Direction
	Limit     int
	Search    string              // case-insensitive substring filter over SearchText (all words with Schema.SearchWords)
	Filters   map[string][]string // facet filters: facet name -> allowed values (set membership; OR within, AND across facets)
	MatchNone bool                // explicit empty multiselect: no row can match
	Cursor    string              // opaque continueToken from a previous Page
	// IncludeMetadata lets Search also match the row's MetadataText.
	IncludeMetadata bool
	// Visible restricts the search space before user filters and anchor
	// lookup. It runs under the store lock and must only use local data.
	Visible func(RowFacets) bool
}

func (q Query) visible(values matchValues) bool {
	return q.Visible == nil || q.Visible(RowFacets{values.facets})
}

// Page is one page of results plus the (unfiltered) facet counts, the total number
// of rows matching filters+search, and the cursors for the next/prev page ("" when
// there is no page in that direction).
type Page[R any] struct {
	Rows       []R
	NextCursor string
	PrevCursor string
	Facets     map[string]map[string]int
	Total      int
	// OrderRevision changes when matching row keys or their sort values
	// change, even when the total and the visible keyset page do not.
	OrderRevision  string
	SourceRevision uint64

	// CursorInvalid asks the client to restart at page one. A malformed or
	// mismatched token serves the first page. A cursor with no matches left
	// in its direction serves an empty page with no way to navigate back.
	CursorInvalid bool

	// PageStartRank is the 0-based rank of the served page's first row among the
	// query's matching rows — exact position honesty for the footer. Counted
	// serves (QueryAround/QueryAt) fill it; the cursor-based Query path returns
	// -1 (not computed: the O(rank) walk was measured and rejected, see
	// docs/architecture/large-data-query.md). The wire layer maps ≥0 to a pointer so rank 0 survives
	// omitempty.
	PageStartRank int

	// SelfCursor addresses THIS page: a later plain Query with it reproduces the
	// window (the page-stability primitive live refetches use after an anchored
	// or offset landing — cursor-addressed pages already hold their own request
	// token). Counted serves mint it from the entry preceding the window; "" for
	// a first-page window, whose address is the empty token.
	SelfCursor string
}

// indexEntry is one sorted-index entry: a string sort value plus the row UID as the
// always-unique tiebreak — the value-keyed keyset the unified cursor pages over.
type indexEntry struct {
	val string
	uid string
}

// ascLess orders ascending by value, tie-broken by UID ascending.
func ascLess(a, b indexEntry) bool {
	if a.val != b.val {
		return a.val < b.val
	}
	return a.uid < b.uid
}

// descLess orders DESCENDING by value but keeps the UID tiebreak ASCENDING. This
// matches the live typed-table total order (typed_table_query.go:313) exactly, so a
// descending page lays tied rows out identically — a drop-in cutover, not a reorder.
// Maintaining one index per direction lets every query walk it the same ascending
// way (Ascend / AscendGreaterOrEqual), regardless of sort direction.
func descLess(a, b indexEntry) bool {
	if a.val != b.val {
		return a.val > b.val
	}
	return a.uid < b.uid
}

// sortIndex holds both direction orderings for one sort key.
type sortIndex struct {
	asc   *btree.BTreeG[indexEntry]
	desc  *btree.BTreeG[indexEntry]
	order revisionIndex
}

type revisionIndex struct {
	total uint64
	byRow []uint64
}

// One seed across stores lets an unchanged per-build projection keep its
// revision. XOR makes the set independent of insertion and map walk order.
var orderSeed = maphash.MakeSeed()

func (si *sortIndex) forDirection(d Direction) *btree.BTreeG[indexEntry] {
	if d == Descending {
		return si.desc
	}
	return si.asc
}

func (si *sortIndex) insert(e indexEntry, rowID uint32) {
	si.asc.ReplaceOrInsert(e)
	si.desc.ReplaceOrInsert(e)
	si.order.add(rowID, maphash.Comparable(orderSeed, e))
}

func (idx *revisionIndex) add(rowID uint32, hash uint64) {
	// The arena recycles row IDs and a cold restore can leave gaps.
	if int(rowID) >= len(idx.byRow) {
		idx.byRow = append(idx.byRow, make([]uint64, int(rowID)+1-len(idx.byRow))...)
	}
	idx.byRow[rowID] = hash
	idx.total ^= hash
}

func (idx *revisionIndex) remove(rowID uint32) {
	idx.total ^= idx.byRow[rowID]
}

func (si *sortIndex) remove(e indexEntry, rowID uint32) {
	si.asc.Delete(e)
	si.desc.Delete(e)
	si.order.remove(rowID)
}

// Store is the generic Query → Page engine for one kind. It holds rows in an
// interned columnar store keyed by UID, a b-tree keyset index per sort order, and
// exact facet counters, all maintained incrementally on Upsert/Delete. It is generic
// over R via the Schema extractors — the engine carries no per-kind logic.
//
// Row storage is a columnStore (see columnar.go): a structure-of-arrays with
// dictionary-interned string columns and a recycled rowId arena, replacing a plain
// map[string]R. To avoid an O(N)-reconstruction-per-query regression, the Schema's
// match inputs (facet values + lowercased SearchText) are extracted ONCE per row at
// Upsert time and cached by rowId in `matchByRowID`, so Query filters/searches and
// the filtered-Total scan read those cached values instead of reconstructing rows.
// Full rows are reconstructed via the codec only for the page actually returned, for
// Snapshot, and for the deindex of a replaced/deleted row.
type Store[R any] struct {
	mu     sync.RWMutex
	schema Schema[R]
	rows   *columnStore[R]
	match  map[uint32]matchValues // by rowId: precomputed facet values + lowercased search text
	idx    map[string]*sortIndex
	source revisionIndex
	facets map[string]map[string]int

	// tri is a trigram inverted index over each row's lowercased SearchText, keyed by the
	// same rowId as `match`, maintained in lockstep under s.mu on Upsert/Delete. A search
	// of >= 3 chars uses it to narrow which rows get the strings.Contains verify (the
	// trigram set is a SUPERSET, so the verify still decides membership — results, order,
	// and cursors stay identical to a linear scan). It is nil for read-only (mmap-aliased,
	// Cold) stores, whose whole point is off-heap column data; those fall back to a linear
	// scan (Cold is not the hot search path).
	tri *trigramIndex

	// readOnly marks a store whose columns ALIAS a memory mapping (the Tier 2.6 dual-mode
	// Cold-serving store): it answers Query but ignores Upsert/Delete, because mutating
	// mmap-aliased columns is invalid and a Cold cluster is never fed (a re-warm builds a
	// fresh mutable heap store instead). A normal store leaves this false.
	readOnly bool
}

// NewStore builds an empty store for a schema, creating a per-direction index per
// sort key and the columnar row store (codec built by reflecting over R's zero value).
func NewStore[R any](schema Schema[R]) *Store[R] {
	return newStoreWithCapacity(schema, 0)
}

func newStoreWithCapacity[R any](schema Schema[R], expectedRows int) *Store[R] {
	s := &Store[R]{
		schema: schema,
		rows:   newColumnStore[R](newRowCodec[R]()),
		match:  make(map[uint32]matchValues, expectedRows),
		idx:    make(map[string]*sortIndex, len(schema.SortKeys)),
		facets: make(map[string]map[string]int, len(schema.Facets)+len(schema.MultiFacets)),
		tri:    newTrigramIndex(expectedRows),
	}
	for name := range schema.SortKeys {
		s.idx[name] = &sortIndex{
			asc:   btree.NewG[indexEntry](32, ascLess),
			desc:  btree.NewG[indexEntry](32, descLess),
			order: revisionIndex{byRow: make([]uint64, 0, expectedRows)},
		}
	}
	for name := range schema.Facets {
		s.facets[name] = make(map[string]int)
	}
	for name := range schema.MultiFacets {
		if _, exists := s.facets[name]; exists {
			panic(fmt.Sprintf("querypage: facet %q is both single- and multi-valued", name))
		}
		s.facets[name] = make(map[string]int)
	}
	return s
}

// Upsert inserts or replaces a row, maintaining every index + facet incrementally. A
// read-only (mmap-aliased) store ignores writes — see Store.readOnly.
func (s *Store[R]) Upsert(row R) {
	s.UpsertReplacing(row)
}

// UpsertReplacing is Upsert that also returns the row it replaced, read under
// the same lock, so a caller can tell which row the store held before.
func (s *Store[R]) UpsertReplacing(row R) (previous R, replaced bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readOnly {
		return previous, false
	}
	return s.upsertLocked(row)
}

func (s *Store[R]) upsertLocked(row R) (previous R, replaced bool) {
	uid := s.schema.UID(row)
	if old, ok := s.rows.get(uid); ok {
		s.deindex(uid, old)
		previous, replaced = old, true
	}
	rowID := s.rows.put(uid, row)
	mv := extractMatchValues(s.schema, row)
	s.match[rowID] = mv
	// Maintain the trigram index in lockstep with `match`, keyed by the same rowID and the
	// same lowercased search text. update = remove-then-add, so it re-keys an in-place
	// replace and clears any prior occupant's trigrams on a recycled rowID.
	if s.tri != nil {
		s.tri.update(rowID, mv.searchText)
	}
	s.reindex(uid, row)
	return previous, replaced
}

// ReplaceWhere replaces the rows owned by one source with rows from that source,
// preserving rows owned by other sources. Passing owns=nil replaces the whole
// store. It is the batch counterpart to Upsert/Delete for reflector relists:
// rebuild derived indexes/facets once from the post-relist row set instead of
// issuing N incremental updates through downstream sinks.
func (s *Store[R]) ReplaceWhere(rows []R, owns func(R) bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readOnly {
		return
	}
	next := make([]R, 0, len(rows)+s.rows.len())
	if owns != nil {
		s.rows.forEach(func(_ string, row R) bool {
			if !owns(row) {
				next = append(next, row)
			}
			return true
		})
	}
	next = append(next, rows...)
	s.replaceAllLocked(next)
}

func (s *Store[R]) replaceAllLocked(rows []R) {
	next := newStoreWithCapacity(s.schema, len(rows))
	if s.tri == nil {
		next.tri = nil
	}
	for _, row := range rows {
		next.upsertLocked(row)
	}
	s.replaceDataLocked(next)
}

// replaceDataLocked publishes rebuilt data while retaining this store's lock,
// schema and external references. The replacement has not been published.
func (s *Store[R]) replaceDataLocked(next *Store[R]) {
	s.rows = next.rows
	s.match = next.match
	s.idx = next.idx
	s.source = next.source
	s.facets = next.facets
	s.tri = next.tri
	s.readOnly = next.readOnly
}

// Delete removes a row by UID, maintaining every index + facet incrementally. A read-only
// (mmap-aliased) store ignores deletes — see Store.readOnly.
func (s *Store[R]) Delete(uid string) {
	s.DeleteReturning(uid)
}

// DeleteReturning is Delete that also returns the row it removed, if any.
func (s *Store[R]) DeleteReturning(uid string) (removed R, existed bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readOnly {
		return removed, false
	}
	return s.deleteLocked(uid)
}

func (s *Store[R]) deleteLocked(uid string) (removed R, existed bool) {
	old, ok := s.rows.get(uid)
	if !ok {
		return removed, false
	}
	s.deindex(uid, old)
	rowID, _ := s.rows.delete(uid)
	delete(s.match, rowID)
	// Drop the freed rowID's trigrams so a recycled rowID never carries them.
	if s.tri != nil {
		s.tri.remove(rowID)
	}
	return old, true
}

// RowChange describes an applied mutation. An add has no Before row and a
// delete has no After row.
type RowChange[R any] struct {
	Before, After *R
}

// ApplyDelta publishes one partition's deletes and upserts atomically, without
// rebuilding indexes for sibling partitions. The caller can invalidate scopes
// from both sides of each change after the index lock has been released.
func (s *Store[R]) ApplyDelta(deletes []string, rows []R) []RowChange[R] {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readOnly {
		return nil
	}
	changes := make([]RowChange[R], 0, len(deletes)+len(rows))
	for _, uid := range deletes {
		if old, ok := s.deleteLocked(uid); ok {
			changes = append(changes, RowChange[R]{Before: &old})
		}
	}
	for i := range rows {
		change := RowChange[R]{After: &rows[i]}
		if old, ok := s.upsertLocked(rows[i]); ok {
			change.Before = &old
		}
		changes = append(changes, change)
	}
	return changes
}

// Len reports the number of stored rows.
func (s *Store[R]) Len() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.rows.len()
}

// Snapshot returns a copy of every stored row (unordered) under a read lock. It
// lets a caller hand the store's current rows to another consumer (e.g. a
// scope-filtered re-query) without exposing the internal store.
func (s *Store[R]) Snapshot() []R {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]R, 0, s.rows.len())
	s.rows.forEach(func(_ string, r R) bool {
		out = append(out, r)
		return true
	})
	return out
}

func (s *Store[R]) reindex(uid string, row R) {
	rowID := s.rows.rowByUID[uid]
	if version := s.schema.SourceVersion; version != nil {
		s.source.add(rowID, maphash.Comparable(orderSeed, [2]string{uid, version(row)}))
	}
	for name, get := range s.schema.SortKeys {
		s.idx[name].insert(indexEntry{val: get(row), uid: uid}, rowID)
	}
	for name, get := range s.schema.Facets {
		s.facets[name][get(row)]++
	}
	for name, get := range s.schema.MultiFacets {
		for _, value := range uniqueFacetValues(get(row)) {
			s.facets[name][value]++
		}
	}
}

func (s *Store[R]) deindex(uid string, row R) {
	rowID := s.rows.rowByUID[uid]
	if s.schema.SourceVersion != nil {
		s.source.remove(rowID)
	}
	for name, get := range s.schema.SortKeys {
		s.idx[name].remove(indexEntry{val: get(row), uid: uid}, rowID)
	}
	for name, get := range s.schema.Facets {
		removeFacetValue(s.facets[name], get(row))
	}
	for name, get := range s.schema.MultiFacets {
		for _, value := range uniqueFacetValues(get(row)) {
			removeFacetValue(s.facets[name], value)
		}
	}
}

func removeFacetValue(counts map[string]int, value string) {
	if counts[value] <= 1 {
		delete(counts, value)
	} else {
		counts[value]--
	}
}

// searchCandidates precomputes, ONCE per query, the trigram candidate set for a search
// term: the superset of rowIDs that MIGHT contain the term, or nil to mean "no trigram
// narrowing — run the linear strings.Contains on every row". It returns nil when the
// term is empty/<3 chars (no trigrams) or when the store has no trigram index (read-only
// Cold stores), so those callers keep the current linear-scan behavior. When non-nil, the
// caller gates the Contains check on membership (a rowID absent from the set cannot match,
// so its Contains call is skipped; a present rowID still gets verified).
func (s *Store[R]) searchCandidates(searchLower string) (set map[uint32]struct{}, narrow bool) {
	if s.tri == nil || len(searchLower) < 3 {
		return nil, false
	}
	return s.tri.searchSet(searchLower), true
}

// querySearch is a query's lowercased search, prepared once: its words (just the
// whole search unless the schema sets SearchWords), longest first, and the trigram
// candidates of the first. Every matching row contains that word, so its candidates
// narrow the scan; the other words are checked by substring.
type querySearch struct {
	words      []string
	candidates map[uint32]struct{}
	narrow     bool
}

func (s *Store[R]) prepareSearch(search string) querySearch {
	lower := strings.ToLower(search)
	words := []string{lower}
	if s.schema.SearchWords {
		words = strings.Fields(lower)
		slices.SortStableFunc(words, func(a, b string) int { return len(b) - len(a) })
	}
	if len(words) == 0 || words[0] == "" {
		return querySearch{}
	}
	candidates, narrow := s.searchCandidates(words[0])
	return querySearch{words: words, candidates: candidates, narrow: narrow}
}

// searchAllMatch reports a row that matches every search word, in its SearchText
// or, when the query includes metadata, its MetadataText. No words match every row.
func (s *Store[R]) searchAllMatch(rowID uint32, values matchValues, search querySearch, includeMetadata bool) bool {
	for i, word := range search.words {
		narrow := search.narrow && i == 0
		if !s.searchMatches(rowID, values.searchText, word, search.candidates, narrow) &&
			!s.metadataMatches(values.metadataText, word, includeMetadata) {
			return false
		}
	}
	return true
}

func (s *Store[R]) normalizeFacetFilters(filters map[string][]string) map[string][]string {
	if len(filters) == 0 || len(s.schema.FacetNormalizers) == 0 {
		return filters
	}
	normalized := make(map[string][]string, len(filters))
	for name, allowed := range filters {
		normalize := s.schema.FacetNormalizers[name]
		if normalize == nil {
			normalized[name] = allowed
			continue
		}
		values := make([]string, len(allowed))
		for i, value := range allowed {
			values[i] = normalize(value)
		}
		normalized[name] = uniqueFacetValues(values)
	}
	return normalized
}

// filtersMatch applies OR within a facet and AND across facets. An empty
// allowed list is ignored; Query.MatchNone owns explicit empty selections.
func (s *Store[R]) filtersMatch(mv matchValues, filters map[string][]string) bool {
	for name, allowed := range filters {
		if len(allowed) > 0 && !s.facetMatches(mv, name, allowed) {
			return false
		}
	}
	return true
}

func (s *Store[R]) facetMatches(mv matchValues, name string, allowed []string) bool {
	if _, ok := s.schema.Facets[name]; ok {
		value := mv.facets[name]
		if normalized, exists := mv.normalizedFacets[name]; exists {
			value = normalized
		}
		return slices.Contains(allowed, value)
	}
	if _, ok := s.schema.MultiFacets[name]; !ok {
		return false
	}
	values := mv.multiFacets[name]
	if normalized, exists := mv.normalizedMultiFacets[name]; exists {
		values = normalized
	}
	for _, value := range values {
		if slices.Contains(allowed, value) {
			return true
		}
	}
	return false
}

func (s *Store[R]) searchMatches(rowID uint32, text, searchLower string, candidates map[uint32]struct{}, narrow bool) bool {
	if searchLower == "" {
		return true
	}
	if s.schema.SearchText == nil {
		return false
	}
	if narrow {
		if _, ok := candidates[rowID]; !ok {
			return false
		}
	}
	return strings.Contains(text, searchLower)
}

// metadataMatches reports a search the row's metadata text satisfies, when the
// query includes metadata. The trigram candidates cover only SearchText, so this
// check is a plain substring scan.
func (s *Store[R]) metadataMatches(text, searchLower string, includeMetadata bool) bool {
	return includeMetadata && searchLower != "" && s.schema.MetadataText != nil &&
		strings.Contains(text, searchLower)
}

// Scope returns, over the rows matching `base` filters + `search`, the per-facet
// value→count map and the total — computed from the by-rowId match cache WITHOUT
// reconstructing any row. Same filter/search semantics as Query (OR within a facet,
// AND across facets; case-insensitive substring search). The facet values are the
// raw values the schema's facet extractor produced (e.g. lowercased), matching the
// stored match cache. This is the cheap O(N)-no-reconstruction count a direct serve
// uses for facets + UnfilteredTotal.
func (s *Store[R]) Scope(base map[string][]string, search string, includeMetadata bool) (map[string]map[string]int, int) {
	return s.QueryScope(Query{Filters: base, Search: search, IncludeMetadata: includeMetadata})
}

// QueryScope computes the facet counts and total across every matching
// row, including any visibility restriction applied to the page.
func (s *Store[R]) QueryScope(q Query) (map[string]map[string]int, int) {
	if q.MatchNone {
		return nil, 0
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	matches := s.matcherFor(q)
	counts := make(map[string]map[string]int, len(s.facets))
	for name := range s.facets {
		counts[name] = make(map[string]int)
	}
	total := 0
	for rowID, mv := range s.match {
		if !matches.byRow(rowID, mv) {
			continue
		}
		total++
		for name, value := range mv.facets {
			counts[name][value]++
		}
		for name, values := range mv.multiFacets {
			for _, value := range values {
				counts[name][value]++
			}
		}
	}
	return counts, total
}

// Query executes a page request: it seeks to the cursor position in the chosen
// sort index (O(log N)), walks in the requested direction collecting rows that pass
// the filters + search until the page is full, and returns the next cursor plus the
// facet counts and total match count.
func (s *Store[R]) Query(q Query) (Page[R], error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	si, ok := s.idx[q.Sort]
	if !ok {
		return Page[R]{}, fmt.Errorf("querypage: unknown sort %q", q.Sort)
	}
	limit := queryLimit(q.Limit)
	cursor := resolveQueryCursor(q, limit)
	matches := s.matcherFor(q)
	entries, overflow := walkQueryEntries(si.forDirection(q.Direction), &cursor, limit, matches.byUID)
	rows := s.rowsForEntries(entries)
	next, prev := s.queryPageCursors(q, limit, entries, cursor, overflow)
	page := Page[R]{Rows: rows, NextCursor: next, PrevCursor: prev, CursorInvalid: cursor.invalid, PageStartRank: -1}
	page.Facets, page.Total, page.OrderRevision, page.SourceRevision = s.pageMetadata(q, matches)
	return page, nil
}

// QueryRanked serves the first page of the rows matching q's filters and search,
// ordered by rank(lowercased SearchText) highest first, ties in UID order. Every
// match is ranked before the limit is applied, so the page holds the best matches
// rather than the first ones in a sort order. Ranks read the cached match values,
// and only the best `limit` matches are kept while scanning; only the returned rows
// are reconstructed. A ranked page is a single page: it has no cursors, and
// q.Sort/q.Cursor are ignored.
func (s *Store[R]) QueryRanked(q Query, rank func(searchText string) int) Page[R] {
	s.mu.RLock()
	defer s.mu.RUnlock()

	matches := s.matcherFor(q)
	limit := queryLimit(q.Limit)
	best := make([]rankedRow, 0, limit)
	var source uint64
	total := 0
	for uid, rowID := range s.rows.rowByUID {
		values := s.match[rowID]
		if !matches.byRow(rowID, values) {
			continue
		}
		total++
		if s.schema.SourceVersion != nil {
			source ^= s.source.byRow[rowID]
		}
		best = keepBestRanked(best, rankedRow{uid: uid, rowID: rowID, rank: rank(values.searchText)}, limit)
	}
	rows := make([]R, len(best))
	for i, row := range best {
		rows[i] = s.rows.getByRowID(row.rowID)
	}
	return Page[R]{Rows: rows, Facets: s.facetCounts(), Total: total, SourceRevision: source, PageStartRank: 0}
}

type rankedRow struct {
	uid   string
	rowID uint32
	rank  int
}

// compareRankedRows orders ranked rows best first: higher rank, then lower UID.
func compareRankedRows(a, b rankedRow) int {
	if a.rank != b.rank {
		return b.rank - a.rank
	}
	return strings.Compare(a.uid, b.uid)
}

// keepBestRanked inserts row into best (sorted best first, at most limit long),
// dropping whichever row falls past the limit.
func keepBestRanked(best []rankedRow, row rankedRow, limit int) []rankedRow {
	at, _ := slices.BinarySearchFunc(best, row, compareRankedRows)
	if at >= limit {
		return best
	}
	if len(best) == limit {
		best = best[:limit-1]
	}
	return slices.Insert(best, at, row)
}

type queryCursorState struct {
	hasPivot bool
	backward bool
	pivot    indexEntry
	invalid  bool
}

func queryLimit(requested int) int {
	if requested <= 0 {
		return 100
	}
	return requested
}

func resolveQueryCursor(q Query, limit int) queryCursorState {
	cur, err := Decode(q.Cursor)
	invalid := err != nil
	if !invalid {
		invalid = cur.Validate(q.ClusterID, q.Signature, q.Sort, q.Direction, limit) != nil
	}
	if invalid {
		cur = Cursor{}
	}
	hasPivot := !cur.IsFirstPage()
	return queryCursorState{
		hasPivot: hasPivot,
		backward: hasPivot && cur.Backward,
		pivot:    indexEntry{val: cur.Position, uid: cur.UID},
		invalid:  invalid,
	}
}

func walkQueryEntries(
	index *btree.BTreeG[indexEntry],
	cursor *queryCursorState,
	limit int,
	matchesUID func(string) bool,
) ([]indexEntry, bool) {
	entries := make([]indexEntry, 0, limit+1)
	collect := func(entry indexEntry) bool {
		if cursor.hasPivot && entry == cursor.pivot {
			return true
		}
		if matchesUID(entry.uid) {
			entries = append(entries, entry)
		}
		return len(entries) <= limit
	}
	if cursor.backward {
		index.DescendLessOrEqual(cursor.pivot, collect)
	} else if cursor.hasPivot {
		index.AscendGreaterOrEqual(cursor.pivot, collect)
	} else {
		index.Ascend(collect)
	}
	overflow := len(entries) > limit
	if overflow {
		entries = entries[:limit]
	}
	if cursor.hasPivot && len(entries) == 0 {
		cursor.invalid = true
	}
	if cursor.backward {
		slices.Reverse(entries)
	}
	return entries, overflow
}

func (s *Store[R]) rowsForEntries(entries []indexEntry) []R {
	rows := make([]R, len(entries))
	for i, entry := range entries {
		rows[i], _ = s.rows.get(entry.uid)
	}
	return rows
}

func (s *Store[R]) queryPageCursors(
	q Query,
	limit int,
	entries []indexEntry,
	cursor queryCursorState,
	overflow bool,
) (string, string) {
	if len(entries) == 0 {
		return "", ""
	}
	first, last := entries[0], entries[len(entries)-1]
	if cursor.backward {
		prev := ""
		if overflow {
			prev = s.pinCursor(q, limit, first, true)
		}
		return s.pinCursor(q, limit, last, false), prev
	}
	next, prev := "", ""
	if overflow {
		next = s.pinCursor(q, limit, last, false)
	}
	if cursor.hasPivot {
		prev = s.pinCursor(q, limit, first, true)
	}
	return next, prev
}

type queryMatcher struct {
	byRow func(uint32, matchValues) bool
	byUID func(string) bool
}

// matcherFor prepares filters, the lowercased search words and trigram candidates
// once. Index walks and column-only counts share this predicate without
// reconstructing rows. Callers hold s.mu while creating and using the matcher.
func (s *Store[R]) matcherFor(q Query) queryMatcher {
	filters := s.normalizeFacetFilters(q.Filters)
	search := s.prepareSearch(q.Search)
	byRow := func(rowID uint32, values matchValues) bool {
		return !q.MatchNone && q.visible(values) && s.filtersMatch(values, filters) &&
			s.searchAllMatch(rowID, values, search, q.IncludeMetadata)
	}
	return queryMatcher{
		byRow: byRow,
		byUID: func(uid string) bool {
			rowID, ok := s.rows.rowID(uid)
			return ok && byRow(rowID, s.match[rowID])
		},
	}
}

// Unfiltered queries read the maintained count and order in constant time.
// Filtered queries fold only matching keys into the existing count scan.
// Neither path walks to the cursor or reconstructs rows. Callers hold s.mu.
func (s *Store[R]) pageMetadata(q Query, matches queryMatcher) (map[string]map[string]int, int, string, uint64) {
	si := s.idx[q.Sort]
	order, source := si.order.total, s.source.total
	total := s.rows.len()
	if q.MatchNone {
		total, order, source = 0, 0, 0
	} else if q.Visible != nil || len(q.Filters) > 0 || q.Search != "" {
		total, order, source = 0, 0, 0
		for rowID, mv := range s.match {
			if !matches.byRow(rowID, mv) {
				continue
			}
			total++
			order ^= si.order.byRow[rowID]
			if s.schema.SourceVersion != nil {
				source ^= s.source.byRow[rowID]
			}
		}
	}
	return s.facetCounts(), total, strconv.FormatUint(order, 16), source
}

// FacetCounts returns every facet's value counts over the whole store, copied from
// the maintained counters, so it scans no rows.
func (s *Store[R]) FacetCounts() map[string]map[string]int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.facetCounts()
}

// facetCounts copies the unfiltered facet counters. Callers must hold s.mu.
func (s *Store[R]) facetCounts() map[string]map[string]int {
	facets := make(map[string]map[string]int, len(s.facets))
	for name, counts := range s.facets {
		facets[name] = maps.Clone(counts)
	}
	return facets
}

// pinCursor mints the opaque boundary cursor for one index entry under q's
// pinned query shape.
func (s *Store[R]) pinCursor(q Query, limit int, e indexEntry, back bool) string {
	c := FirstPage(q.ClusterID, q.Signature, q.Sort, q.Direction, limit)
	c.Position = e.val
	c.UID = e.uid
	c.Backward = back
	return c.Encode()
}

// AnchorOutcome reports how QueryAround resolved its anchor row under the
// query's filters — the engine-level truth the serve layer maps to the
// contract's user-visible "filtered" / "not-found" reasons.
type AnchorOutcome struct {
	// Found: the anchor row exists AND matches the query's filters/search;
	// Rank is then its 0-based position among matching rows in display order.
	Found bool
	// Filtered: the anchor row exists in the store but the query's
	// filters/search exclude it. Mutually exclusive with Found.
	Filtered bool
	// Rank is valid only when Found; -1 otherwise.
	Rank int
}

// QueryAround serves the PAGE-ALIGNED window containing the row whose schema
// UID equals anchorKey, under q's sort, direction, filters, and search — the
// engine primitive behind "jump to this object in the list". One counted
// O(rank + limit) walk (plus skipped non-matching entries) yields the exact
// 0-based rank, the aligned window (pageStart = rank - rank%limit), and
// ordinary keyset prev/next cursors minted from the window boundaries — so
// pagination after a jump is indistinguishable from pagination that arrived
// from page 1, and rank is derived per request, never stored. A missing or
// filtered-out anchor serves the FIRST page instead (one round trip, sane
// landing) with the outcome saying why. q.Cursor is ignored: anchor and
// continue are mutually exclusive at the contract layer.
func (s *Store[R]) QueryAround(q Query, anchorKey string) (Page[R], AnchorOutcome, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	si, ok := s.idx[q.Sort]
	if !ok {
		return Page[R]{}, AnchorOutcome{Rank: -1}, fmt.Errorf("querypage: unknown sort %q", q.Sort)
	}
	limit := queryLimit(q.Limit)
	matches := s.matcherFor(q)

	// Resolve the anchor BEFORE walking: an O(1) presence + match check under
	// the same RLock as the walk (no found-then-vanished race within a serve),
	// and an absent anchor skips the counted walk entirely.
	outcome := AnchorOutcome{Rank: -1}
	if rowID, present := s.rows.rowID(anchorKey); present && q.visible(s.match[rowID]) {
		if matches.byRow(rowID, s.match[rowID]) {
			outcome.Found = true
		} else {
			outcome.Filtered = true
		}
	}

	index := si.forDirection(q.Direction)
	var window []indexEntry
	var selfPivot indexEntry
	pageStart := 0
	overflow := false
	hasSelfPivot := false
	if outcome.Found {
		window, pageStart, outcome.Rank, overflow, selfPivot, hasSelfPivot = countedAnchorWindow(index, limit, matches.byUID, anchorKey)
	} else {
		window, overflow, selfPivot, hasSelfPivot = countedOffsetWindow(index, limit, 0, matches.byUID)
	}

	page := s.buildCountedPage(q, limit, window, pageStart, overflow, selfPivot, hasSelfPivot)
	page.Facets, page.Total, page.OrderRevision, page.SourceRevision = s.pageMetadata(q, matches)
	return page, outcome, nil
}

// QueryAt serves the page starting at startRank (0-based) among matching rows —
// the bounded offset contract behind numbered page jumps. startRank is clamped
// to the last page-aligned start (negatives to 0) so a stale page number lands
// on the nearest real page instead of an empty one; the served start is
// reported on Page.PageStartRank. q.Cursor is ignored.
func (s *Store[R]) QueryAt(q Query, startRank int) (Page[R], error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	si, ok := s.idx[q.Sort]
	if !ok {
		return Page[R]{}, fmt.Errorf("querypage: unknown sort %q", q.Sort)
	}
	limit := queryLimit(q.Limit)
	matches := s.matcherFor(q)

	// The exact filtered total is needed for the Page tail anyway; computing it
	// first lets the clamp use it without a second scan.
	facets, total, revision, source := s.pageMetadata(q, matches)
	if startRank < 0 || total == 0 {
		startRank = 0
	} else if last := ((total - 1) / limit) * limit; startRank > last {
		startRank = last
	}

	index := si.forDirection(q.Direction)
	window, overflow, selfPivot, hasSelfPivot := countedOffsetWindow(index, limit, startRank, matches.byUID)
	page := s.buildCountedPage(q, limit, window, startRank, overflow, selfPivot, hasSelfPivot)
	page.Facets, page.Total, page.OrderRevision, page.SourceRevision = facets, total, revision, source
	return page, nil
}

// buildCountedPage reconstructs the window's rows and mints its boundary
// cursors: prev exists iff the window starts past rank 0, next iff the walk
// probed one further match past the window, and self (from the entry
// preceding the window) addresses the window itself for page-stable refetch.
// Facets, total and order are filled by the caller (pageMetadata). CursorInvalid
// is never set on counted serves.
func (s *Store[R]) buildCountedPage(q Query, limit int, window []indexEntry, pageStart int, overflow bool, selfPivot indexEntry, hasSelfPivot bool) Page[R] {
	rows := s.rowsForEntries(window)
	next, prev, self := "", "", ""
	if len(window) > 0 {
		if overflow {
			next = s.pinCursor(q, limit, window[len(window)-1], false)
		}
		if pageStart > 0 {
			prev = s.pinCursor(q, limit, window[0], true)
		}
	}
	if hasSelfPivot {
		self = s.pinCursor(q, limit, selfPivot, false)
	}
	return Page[R]{Rows: rows, NextCursor: next, PrevCursor: prev, PageStartRank: pageStart, SelfCursor: self}
}

// countedAnchorWindow walks the direction index in display order counting
// matching rows, buffering the current page of up to limit entries and
// clearing the buffer at each page boundary, until the anchor lands in the
// buffer; it then fills the page and probes for one further match (overflow ⇒
// a next page exists). selfPivot is the last entry of the page BEFORE the
// window (captured at the final buffer clear) — the window's own keyset
// address. The caller guarantees the anchor matches, so the walk always
// terminates at the anchor's page in O(rank + limit) matching steps.
func countedAnchorWindow(index *btree.BTreeG[indexEntry], limit int, matches func(string) bool, anchorKey string) (window []indexEntry, pageStart, rank int, overflow bool, selfPivot indexEntry, hasSelfPivot bool) {
	window = make([]indexEntry, 0, limit)
	count := 0
	rank = -1
	index.Ascend(func(e indexEntry) bool {
		if !matches(e.uid) {
			return true
		}
		if rank >= 0 && len(window) == limit {
			overflow = true
			return false
		}
		if rank < 0 && len(window) == limit {
			selfPivot = window[limit-1]
			hasSelfPivot = true
			window = window[:0]
			pageStart = count
		}
		window = append(window, e)
		if e.uid == anchorKey {
			rank = count
		}
		count++
		return true
	})
	return window, pageStart, rank, overflow, selfPivot, hasSelfPivot
}

// countedOffsetWindow counts matching rows up to startRank, collects up to
// limit entries from there, and probes for one further match (overflow ⇒ a
// next page exists). selfPivot is the matching entry at rank startRank-1 (the
// window's keyset address); absent when the window starts at rank 0.
func countedOffsetWindow(index *btree.BTreeG[indexEntry], limit, startRank int, matches func(string) bool) (window []indexEntry, overflow bool, selfPivot indexEntry, hasSelfPivot bool) {
	window = make([]indexEntry, 0, limit)
	count := 0
	index.Ascend(func(e indexEntry) bool {
		if !matches(e.uid) {
			return true
		}
		if count >= startRank {
			if len(window) == limit {
				overflow = true
				return false
			}
			window = append(window, e)
		} else if count == startRank-1 {
			selfPivot = e
			hasSelfPivot = true
		}
		count++
		return true
	})
	return window, overflow, selfPivot, hasSelfPivot
}
