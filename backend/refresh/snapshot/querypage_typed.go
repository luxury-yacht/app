package snapshot

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/luxury-yacht/app/backend/kind/kindregistry"
	"github.com/luxury-yacht/app/backend/objectcatalog"
	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/doorbell"
	"github.com/luxury-yacht/app/backend/refresh/ingest"
	"github.com/luxury-yacht/app/backend/refresh/querypage"
)

// querypageSchemaFromAdapter derives a querypage Schema for a typed table from its
// existing typed-table adapter. It REUSES the adapter's exact comparable sort-value
// encoder (typedTableComparableSortValue) and row key (adapter.Key), so the
// querypage engine orders rows byte-identically to the live typed-table executor —
// the precondition for an invisible cutover. Facet extractors lower/trim to match
// the live matcher's namespace/kind set membership.
func querypageSchemaFromAdapter[T any](adapter typedTableQueryAdapter[T], sortFields []string) querypage.Schema[T] {
	sortKeys := make(map[string]func(T) string, len(sortFields))
	for _, f := range sortFields {
		// Requests are matched in lower case (typedEngineQuery).
		field := strings.ToLower(f)
		sortKeys[field] = func(row T) string {
			return typedTableComparableSortValue(row, field, adapter)
		}
	}
	facets := map[string]func(T) string{
		"kind":      func(r T) string { return strings.ToLower(strings.TrimSpace(adapter.Kind(r))) },
		"namespace": func(r T) string { return strings.ToLower(strings.TrimSpace(adapter.Namespace(r))) },
	}
	multiFacets := map[string]func(T) []string{}
	facetNormalizers := map[string]func(string) string{}
	for _, queryFacet := range adapter.Facets {
		facet := queryFacet
		facetNormalizers[facet.Descriptor.Key] = func(value string) string {
			return strings.ToLower(strings.TrimSpace(value))
		}
		if facet.Values != nil {
			multiFacets[facet.Descriptor.Key] = func(r T) []string {
				return lowerTrimAll(facet.Values(r))
			}
			continue
		}
		if facet.Value != nil {
			facets[facet.Descriptor.Key] = func(r T) string { return strings.TrimSpace(facet.Value(r)) }
		}
	}
	return querypage.Schema[T]{
		UID:              adapter.Key,
		SortKeys:         sortKeys,
		Facets:           facets,
		MultiFacets:      multiFacets,
		FacetNormalizers: facetNormalizers,
		// Join with NUL: the live search is "any SearchText element contains the
		// needle"; a NUL separator makes a single Contains equivalent because no real
		// needle contains NUL, so a match can never span the boundary.
		SearchText: func(row T) string {
			return strings.Join(adapter.SearchText(row), "\x00")
		},
	}
}

func lowerTrimAll(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		if v := strings.ToLower(strings.TrimSpace(s)); v != "" {
			out = append(out, v)
		}
	}
	return out
}

func stableFacetSelection(in []string) []string {
	out := make([]string, 0, len(in))
	for _, value := range in {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	sort.Strings(out)
	return out
}

// Length prefixes preserve selection boundaries when opaque facet values contain
// commas or other delimiters used by the surrounding signature format.
func writeLengthPrefixedStrings(b *strings.Builder, values []string) {
	for _, value := range values {
		fmt.Fprintf(b, "%d:", len(value))
		b.WriteString(value)
	}
}

// typedQuerySignature pins a cursor to its query shape so a cursor issued for one
// query can never mispage a different one (it is rejected → CursorInvalid). It
// folds EVERY field that changes the matched set — base scope, namespaces, kinds,
// statuses, nodes, search, includeMetadata, and predicates — into a stable string, sorting each
// list so map/slice ordering can never perturb the signature. This is the same
// matched-set identity perBuildCacheKey uses. The base-scope and metadata
// segments are last, so a scope/metadata change invalidates in-flight cursors
// (CursorInvalid → page-1 restart); tokens are ephemeral, so that is acceptable.
func typedQuerySignature(sortField string, dir querypage.Direction, limit int, baseScope string, request ResourceQueryRequest) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s|%s|%d|", sortField, dir, limit)
	if request.MatchNone {
		b.WriteString("match-none;")
	}
	// Mirror the historical sorted-key filter map: emit "kind=" before "namespace="
	// only when the corresponding list is non-empty, so an empty filter set produces
	// no segment at all (byte-identical to the pre-predicate signature).
	if v := lowerTrimAll(request.Kinds); len(v) > 0 {
		sort.Strings(v)
		b.WriteString("kind=")
		b.WriteString(strings.Join(v, ","))
		b.WriteByte(';')
	}
	if v := lowerTrimAll(request.Namespaces); len(v) > 0 {
		sort.Strings(v)
		b.WriteString("namespace=")
		b.WriteString(strings.Join(v, ","))
		b.WriteByte(';')
	}
	facetKeys := make([]string, 0, len(request.Facets))
	for key := range request.Facets {
		facetKeys = append(facetKeys, key)
	}
	sort.Strings(facetKeys)
	for _, key := range facetKeys {
		if values := stableFacetSelection(request.Facets[key]); len(values) > 0 {
			b.WriteString("facet.")
			b.WriteString(key)
			b.WriteByte('=')
			writeLengthPrefixedStrings(&b, values)
			b.WriteByte(';')
		}
	}
	if preds := typedQueryPredicateSignatureParts(request.Predicates); len(preds) > 0 {
		b.WriteString("predicates=")
		b.WriteString(strings.Join(preds, ","))
		b.WriteByte(';')
	}
	b.WriteString("search=")
	b.WriteString(strings.ToLower(strings.TrimSpace(request.Search)))
	// Base scope becomes the namespace filter in maintained queries, and
	// includeMetadata changes what search matches (labels/annotations) — both
	// change the matched set, so both must pin the cursor (perBuildCacheKey folds
	// them for the same reason). Written trailing so an all-defaults query keeps a
	// stable, order-independent tail.
	b.WriteString(";basescope=")
	b.WriteString(strings.TrimSpace(baseScope))
	if request.IncludeMetadata {
		b.WriteString(";metadata=1")
	}
	return b.String()
}

// typedQueryPredicateSignatureParts encodes each predicate as "Field|Op|Value" and
// sorts them so the signature is independent of predicate order. Predicates narrow
// the matched set, so two queries that differ only in predicates must not share a
// cursor.
func typedQueryPredicateSignatureParts(predicates []ResourceQueryPredicate) []string {
	if len(predicates) == 0 {
		return nil
	}
	parts := make([]string, 0, len(predicates))
	for _, p := range predicates {
		parts = append(parts, fmt.Sprintf("%s|%s|%s", p.Field, p.Op, p.Value))
	}
	sort.Strings(parts)
	return parts
}

// perBuildStoreCache is the single-slot per-(cluster, domain) reuse of the
// per-Build engine store (docs/architecture/large-data-measurements.md
// "Current Browse Budget"): page turns and
// sort changes reuse the matched-set store instead of paying an O(N log N)
// matcher+store+index rebuild per request. The slot is keyed by the matched-set
// identity plus the caller's version token and the metric revision — see
// perBuildCacheKey. Owned by the domain's per-cluster builder, so cluster
// teardown drops it with the builder. Cached stores are read-only after build
// (Query/QueryAround take the store's RLock), so concurrent Builds may share
// one safely; two concurrent misses both build and the last put wins —
// acceptable single-slot semantics.
type perBuildStoreCache[T any] struct {
	mu     sync.Mutex
	key    string
	result typedStoreResult[T]
}

func (c *perBuildStoreCache[T]) get(key string) (typedStoreResult[T], bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.result.store == nil || c.key != key {
		return typedStoreResult[T]{}, false
	}
	return c.result, true
}

func (c *perBuildStoreCache[T]) put(key string, result typedStoreResult[T]) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.key = key
	c.result = result
}

// perBuildCacheKey identifies the matched set a per-Build store was built
// from: the base scope + every matcher input (search, includeMetadata, kinds,
// namespaces, provider facets, predicates) + the caller's source-version token
// + the metric revision. DynamicRevision matters because metric-joined domains overlay
// usage onto the rows BEFORE the store is built — a key without it would
// freeze metric values AND metric sort order across ticks. Sort, direction,
// limit, cursor, and anchor are deliberately excluded: the store carries every
// schema sort index, so those requests hit the same slot.
func perBuildCacheKey(query typedTableQuery, versionToken string) string {
	var b strings.Builder
	b.WriteString(versionToken)
	b.WriteByte('\n')
	b.WriteString(query.DynamicRevision)
	b.WriteByte('\n')
	b.WriteString(query.BaseScope)
	b.WriteByte('\n')
	b.WriteString(strings.ToLower(strings.TrimSpace(query.Request.Search)))
	b.WriteByte('\n')
	if query.Request.MatchNone {
		b.WriteString("match-none")
	}
	b.WriteByte('\n')
	if query.Request.IncludeMetadata {
		b.WriteByte('m')
	}
	b.WriteByte('\n')
	kinds := lowerTrimAll(query.Request.Kinds)
	sort.Strings(kinds)
	b.WriteString(strings.Join(kinds, ","))
	b.WriteByte('\n')
	namespaces := lowerTrimAll(query.Request.Namespaces)
	sort.Strings(namespaces)
	b.WriteString(strings.Join(namespaces, ","))
	b.WriteByte('\n')
	facetKeys := make([]string, 0, len(query.Request.Facets))
	for key := range query.Request.Facets {
		facetKeys = append(facetKeys, key)
	}
	sort.Strings(facetKeys)
	for _, key := range facetKeys {
		b.WriteString(key)
		b.WriteByte('=')
		writeLengthPrefixedStrings(&b, stableFacetSelection(query.Request.Facets[key]))
		b.WriteByte(';')
	}
	b.WriteByte('\n')
	b.WriteString(strings.Join(typedQueryPredicateSignatureParts(query.Request.Predicates), ","))
	return b.String()
}

// typedServeOption configures optional serve behavior without touching the
// call sites that don't need it.
type typedServeOption[T any] func(*typedServeConfig[T])

type typedServeConfig[T any] struct {
	cache        *perBuildStoreCache[T]
	versionToken string
}

type typedStoreResult[T any] struct {
	store             *querypage.Store[T]
	matchedTotal      int
	matchedNamespaces []string
	matchedKinds      []string
	scopeFacetValues  []ResourceQueryFacetValues
}

// withPerBuildCache opts a per-Build serve into the single-slot store cache.
// versionToken must change whenever the domain's source data changes (the
// domain's snapshot version watermark); metric ticks are covered separately by
// query.DynamicRevision inside the cache key.
func withPerBuildCache[T any](cache *perBuildStoreCache[T], versionToken string) typedServeOption[T] {
	return func(cfg *typedServeConfig[T]) {
		cfg.cache = cache
		cfg.versionToken = versionToken
	}
}

// applyTypedTableQueryViaStore answers a typed table query through the querypage
// engine — the one production executor. Its output order and facets/totals are
// pinned byte-identical to the brute sort→filter→slice oracle
// (typed_table_query_oracle_test.go) by the per-domain parity gates. The
// continue token is the engine's opaque cursor — the frontend only round-trips
// it. Precondition: query.Enabled (every caller checks; window mode is served
// by truncateSnapshotWindow, not an executor).
func applyTypedTableQueryViaStore[T any](items []T, query typedTableQuery, adapter typedTableQueryAdapter[T], schema querypage.Schema[T], opts ...typedServeOption[T]) typedTableQueryPage[T] {
	cfg := typedServeOptions(opts)
	storeResult := resolveTypedTableStore(items, query, adapter, schema, cfg)
	engineQuery := typedEngineQuery(query, schema)
	anchorKey := typedAnchorKey(adapter, query.Request.Anchor)
	page, anchorResult := executeTypedEngineQuery(storeResult.store, engineQuery, query.Request, anchorKey)
	// This store contains only matched rows. An absent anchor still present in
	// the full input was filtered out; the maintained store resolves this itself.
	if anchorResult != nil && !anchorResult.Found && typedItemsContainKey(items, adapter.Key, anchorKey) {
		anchorResult.Reason = ResourceQueryAnchorFiltered
	}
	return typedTableQueryPage[T]{
		Rows:            page.Rows,
		Continue:        page.NextCursor,
		Previous:        page.PrevCursor,
		Self:            page.SelfCursor,
		OrderRevision:   page.OrderRevision,
		CursorInvalid:   page.CursorInvalid,
		Anchor:          anchorResult,
		PageStartRank:   pageStartRankPtr(page.PageStartRank),
		Total:           storeResult.matchedTotal,
		UnfilteredTotal: len(items),
		TotalIsExact:    true,
		FacetsExact:     true,
		Namespaces:      storeResult.matchedNamespaces,
		Kinds:           storeResult.matchedKinds,
		FacetValues:     storeResult.scopeFacetValues,
		Dynamic:         query.dynamicRef(),
		SortField:       query.Request.SortField,
	}
}

func typedServeOptions[T any](opts []typedServeOption[T]) typedServeConfig[T] {
	var cfg typedServeConfig[T]
	for _, opt := range opts {
		opt(&cfg)
	}
	return cfg
}

func resolveTypedTableStore[T any](items []T, query typedTableQuery, adapter typedTableQueryAdapter[T], schema querypage.Schema[T], cfg typedServeConfig[T]) typedStoreResult[T] {
	// Apply the FULL live matcher first — namespace + kind + provider facets + search + predicates —
	// so the engine sees only the matched set. Building the store from `matched`
	// (rather than all items and re-filtering inside Query) is what makes the engine
	// honor predicates: the engine's Filters/Search cover only its facet dimensions,
	// not the adapter's predicate function, so a predicate the engine never sees must
	// already have been excluded here. A caller-owned single-slot cache skips this
	// whole rebuild when the matched-set identity and source version are unchanged
	// (page turns, sort flips).
	var result typedStoreResult[T]
	cacheKey := ""
	if cfg.cache != nil {
		cacheKey = perBuildCacheKey(query, cfg.versionToken)
		var cached bool
		result, cached = cfg.cache.get(cacheKey)
		if cached {
			return result
		}
	}
	result = buildTypedTableStore(items, query, adapter, schema)
	if cfg.cache != nil {
		cfg.cache.put(cacheKey, result)
	}
	return result
}

func buildTypedTableStore[T any](items []T, query typedTableQuery, adapter typedTableQueryAdapter[T], schema querypage.Schema[T]) typedStoreResult[T] {
	matcher := newTypedTableQueryMatcher(query, adapter)
	matched := make([]T, 0, len(items))
	for _, item := range items {
		if matcher.Matches(item) {
			matched = append(matched, item)
		}
	}
	store := querypage.NewStore(schema)
	for _, item := range matched {
		store.Upsert(item)
	}
	result := typedStoreResult[T]{
		store:             store,
		matchedTotal:      len(matched),
		matchedNamespaces: collectTypedTableFacet(matched, adapter.Namespace),
		matchedKinds:      collectTypedTableFacet(matched, adapter.Kind),
		scopeFacetValues:  collectTypedTableFacetValues(items, adapter.Facets, true),
	}
	if query.Request.MatchNone {
		result.matchedNamespaces = collectTypedTableFacet(items, adapter.Namespace)
		result.matchedKinds = collectTypedTableFacet(items, adapter.Kind)
	}
	return result
}

func typedEngineQuery[T any](query typedTableQuery, schema querypage.Schema[T]) querypage.Query {
	sortField := strings.ToLower(strings.TrimSpace(query.Request.SortField))
	if _, ok := schema.SortKeys[sortField]; !ok {
		sortField = "name"
	}
	dir := querypage.Ascending
	if strings.EqualFold(query.Request.SortDirection, "desc") {
		dir = querypage.Descending
	}
	// Cursor decode/validate is owned by the engine: an invalid token restarts at
	// page 1 and surfaces on page.CursorInvalid — no caller pre-validation.
	// Per-build stores already contain matched rows. Maintained stores add
	// their scope filters and search to this shared paging identity.
	return querypage.Query{
		ClusterID: query.Request.ClusterID,
		Signature: typedQuerySignature(sortField, dir, query.Request.Limit, query.BaseScope, query.Request),
		Sort:      sortField,
		Direction: dir,
		Limit:     query.Request.Limit,
	}
}

// executeTypedEngineQuery applies the shared anchor, page-rank and cursor precedence.
func executeTypedEngineQuery[T any](store *querypage.Store[T], engineQuery querypage.Query, request ResourceQueryRequest, anchorKey string) (querypage.Page[T], *ResourceQueryAnchorResult) {
	var page querypage.Page[T]
	var anchorResult *ResourceQueryAnchorResult
	switch {
	case request.Anchor != nil:
		var outcome querypage.AnchorOutcome
		page, outcome, _ = store.QueryAround(engineQuery, anchorKey)
		anchorResult = anchorResultFromOutcome(outcome)
	case request.StartRank != nil:
		// Numbered page jumps clamp to the last aligned page in the engine.
		page, _ = store.QueryAt(engineQuery, *request.StartRank)
	default:
		engineQuery.Cursor = request.Continue
		page, _ = store.Query(engineQuery)
	}
	return page, anchorResult
}

func typedItemsContainKey[T any](items []T, keyOf func(T) string, key string) bool {
	if key == "" {
		return false
	}
	for _, item := range items {
		if keyOf(item) == key {
			return true
		}
	}
	return false
}

// typedAnchorKey resolves a request anchor to the adapter's row key, or ""
// when the adapter cannot key anchors (no AnchorKey — the anchor then reports
// not-found).
func typedAnchorKey[T any](adapter typedTableQueryAdapter[T], anchor *ResourceQueryAnchor) string {
	if anchor == nil || adapter.AnchorKey == nil {
		return ""
	}
	return adapter.AnchorKey(anchor.Kind, anchor.Namespace, anchor.Name)
}

// anchorResultFromOutcome maps the engine's anchor outcome onto the wire
// contract's user-visible result ("filtered" vs "not-found" are distinct
// truths; rank is -1 when not found).
func anchorResultFromOutcome(outcome querypage.AnchorOutcome) *ResourceQueryAnchorResult {
	if outcome.Found {
		return &ResourceQueryAnchorResult{Found: true, Rank: outcome.Rank}
	}
	reason := ResourceQueryAnchorNotFound
	if outcome.Filtered {
		reason = ResourceQueryAnchorFiltered
	}
	return &ResourceQueryAnchorResult{Found: false, Rank: -1, Reason: reason}
}

// pageStartRankPtr maps the engine's -1 "not computed" sentinel to a nil wire
// pointer, keeping rank 0 explicit on the wire.
func pageStartRankPtr(rank int) *int {
	if rank < 0 {
		return nil
	}
	return &rank
}

// maintainedScopeBase builds the querypage facet filters that pin a maintained
// store query to THIS request's visible scope: the available kinds for the request
// (optionally intersected with the user's kind filter) and, for a namespaced domain,
// the namespace (optionally intersected with the user's namespace filter). All values
// are lowered+trimmed to match the schema's facet extractor, which lowers+trims too.
//
// userKinds/userNamespaces are the request's kind/namespace filters. When a user list
// is empty the scope is just the available kinds / the domain namespace; when it is
// non-empty the effective filter is the intersection (AND), exactly as the live
// matcher applies namespace AND kind. An intersection that is empty yields a filter
// that matches nothing, mirroring the matcher rejecting every row.
func maintainedScopeBase(availableKinds map[string]bool, namespace string, userKinds, userNamespaces []string, includeUser bool) map[string][]string {
	available := make([]string, 0, len(availableKinds))
	for kind, ok := range availableKinds {
		if ok {
			available = append(available, strings.ToLower(strings.TrimSpace(kind)))
		}
	}
	base := map[string][]string{"kind": available}
	if namespace != "" {
		base["namespace"] = []string{strings.ToLower(strings.TrimSpace(namespace))}
	}
	if !includeUser {
		return base
	}

	if selected := lowerTrimAll(userKinds); len(selected) > 0 {
		base["kind"] = intersectLowered(available, selected)
	}
	selectedNamespaces := lowerTrimAll(userNamespaces)
	if len(selectedNamespaces) == 0 {
		return base
	}
	if namespace == "" {
		base["namespace"] = selectedNamespaces
	} else {
		base["namespace"] = intersectLowered(base["namespace"], selectedNamespaces)
	}
	return base
}

// intersectLowered returns the values in `a` that also appear in `b` (both already
// lowered+trimmed). An empty result is preserved as a non-nil empty slice so the
// caller can distinguish "no values, match nothing" from "no filter".
func intersectLowered(a, b []string) []string {
	allow := make(map[string]struct{}, len(b))
	for _, v := range b {
		allow[v] = struct{}{}
	}
	out := make([]string, 0, len(a))
	for _, v := range a {
		if _, ok := allow[v]; ok {
			out = append(out, v)
		}
	}
	return out
}

// maintainedFacetValues maps a Scope facet count map (keyed by the schema's
// lowered+trimmed facet value) back to the original-cased display facet list,
// byte-identically to collectTypedTableFacet over the matched rows. casing maps a
// lowered facet value to the original-cased value the rows carry; a value absent from
// it (e.g. a namespace, already lowercase) is displayed as-is. Empty/"—" values are
// dropped to match addTypedTableFacetValue.
func maintainedFacetValues(counts map[string]int, casing map[string]string) []string {
	out := make([]string, 0, len(counts))
	for value := range counts {
		display := value
		if original, ok := casing[value]; ok {
			display = original
		}
		display = strings.TrimSpace(display)
		if display == "" || display == "—" {
			continue
		}
		out = append(out, display)
	}
	sort.Strings(out)
	return out
}

func maintainedQueryFacetValues[T any](counts map[string]map[string]int, facets []typedTableQueryFacet[T], exact bool) []ResourceQueryFacetValues {
	result := make([]ResourceQueryFacetValues, 0, len(facets))
	for _, facet := range facets {
		values := maintainedFacetValues(counts[facet.Descriptor.Key], nil)
		options := make([]ResourceQueryFacetOption, 0, len(values))
		for _, value := range values {
			label := value
			if facet.Label != nil {
				label = facet.Label(value)
			}
			options = append(options, ResourceQueryFacetOption{Value: value, Label: label})
		}
		result = append(result, ResourceQueryFacetValues{Key: facet.Descriptor.Key, Options: options, Exact: exact})
	}
	return result
}

// resolveMaintainedDirect serves a typed-table query (or window) straight from the
// persistent maintained store, querying it in place (O(log N + page), plus two O(N)
// scans for the in-scope counts) instead of snapshotting every row and rebuilding a fresh per-Build store. Its output is
// byte-identical to resolveTypedSnapshotPageViaStore(domain, store.rows(namespace,
// availableKinds), …): same page rows/order, Total (matched count), UnfilteredTotal
// (in-scope rows before the user's filters/search), facet value lists, and cursor.
//
// The kind facet list is mapped back to original casing from availableKinds (whose
// keys are the original-cased Kind the rows carry — the descriptor identity), so it
// matches collectTypedTableFacet's output without reconstructing the matched rows.
type maintainedQueryScope struct {
	availableKinds map[string]bool
	namespace      string
	visible        rowVisibility
}

// Required scope filters differ from optional UI filters: an empty allowed
// set means no rows are authorized, rather than an unrestricted query.
func maintainedScopeEmpty(filters map[string][]string) bool {
	for _, values := range filters {
		if len(values) == 0 {
			return true
		}
	}
	return false
}

type typedSnapshotPageConfig[T any] struct {
	capabilities ResourceQueryCapabilities
	windowLimit  int
	windowNoun   string
	kindOf       func(T) string
	issues       []ResourceQueryIssue
}

func newTypedSnapshotPageConfig[T any](capabilities ResourceQueryCapabilities, windowLimit int, windowNoun string, kindOf func(T) string, issues []ResourceQueryIssue) typedSnapshotPageConfig[T] {
	return typedSnapshotPageConfig[T]{
		capabilities: capabilities, windowLimit: windowLimit, windowNoun: windowNoun,
		kindOf: kindOf, issues: issues,
	}
}

func resolveMaintainedDirect[T any](store *querypage.Store[T], query typedTableQuery, scope maintainedQueryScope, adapter typedTableQueryAdapter[T], schema querypage.Schema[T], windowRows func() []T, config typedSnapshotPageConfig[T]) typedSnapshotPage[T] {
	if !query.Enabled {
		// Window mode reproduces the truncated, domain-sorted local window exactly via
		// the existing path. windowRows supplies the scope-filtered rows already in the
		// domain's canonical sort order (the same order the list path produces), so the
		// truncated window is byte-identical. This runs only off the paged hot path.
		return resolveTypedSnapshotPageViaStore(
			query.Request.Table, windowRows(), query, adapter, schema, config,
		)
	}

	// The page query honors the request's full visible scope (available ∩ user kinds,
	// namespace ∩ user namespaces) plus search, walking the FULL sort index and
	// skipping non-matching rows. Because the matched rows keep their relative order in
	// the full index, the page rows, order, and boundary cursor are identical to a
	// matched-only store queried with no filters. Cursor decode/validate is owned by
	// the engine: an invalid token restarts at page 1 on page.CursorInvalid.
	pageBase := maintainedScopeBase(scope.availableKinds, scope.namespace, query.Request.Kinds, query.Request.Namespaces, true)
	matchNone := query.Request.MatchNone || maintainedScopeEmpty(pageBase)
	for key, selected := range query.Request.Facets {
		pageBase[key] = stableFacetSelection(selected)
	}
	engineQuery := typedEngineQuery(query, schema)
	// This store retains all rows, so the engine applies the request filters
	// and owns the found/filtered/not-found anchor result.
	engineQuery.Search = query.Request.Search
	engineQuery.IncludeMetadata = query.Request.IncludeMetadata
	engineQuery.Filters = pageBase
	engineQuery.MatchNone = matchNone
	if scope.visible != nil {
		engineQuery.Visible = func(row querypage.RowFacets) bool {
			return scope.visible(row.Value("kind"), row.Value("namespace"))
		}
	}
	page, anchorResult := executeTypedEngineQuery(store, engineQuery, query.Request, typedAnchorKey(adapter, query.Request.Anchor))

	// Facets + Total are over the user-matched set (page query's scope). UnfilteredTotal
	// is over the scope-only set (available kinds + namespace, NO user filters/search) —
	// the count of in-scope rows the list path passed in as `items`.
	matchedFacets, matchedTotal := store.QueryScope(engineQuery)
	scopeOnlyBase := maintainedScopeBase(scope.availableKinds, scope.namespace, nil, nil, false)
	scopeOnlyFacets, unfilteredTotal := store.QueryScope(querypage.Query{
		Filters: scopeOnlyBase, Visible: engineQuery.Visible, MatchNone: maintainedScopeEmpty(scopeOnlyBase),
	})

	// availableKinds keys are the original-cased Kind the rows carry (the descriptor
	// identity), so lowered facet value -> original casing for the kind facet list.
	kindCasing := make(map[string]string, len(scope.availableKinds))
	for kind := range scope.availableKinds {
		kindCasing[strings.ToLower(strings.TrimSpace(kind))] = kind
	}

	namespaceFacets := matchedFacets["namespace"]
	kindFacets := matchedFacets["kind"]
	if query.Request.MatchNone {
		namespaceFacets = scopeOnlyFacets["namespace"]
		kindFacets = scopeOnlyFacets["kind"]
	}
	resultPage := typedTableQueryPage[T]{
		Rows:            page.Rows,
		Continue:        page.NextCursor,
		Previous:        page.PrevCursor,
		Self:            page.SelfCursor,
		OrderRevision:   page.OrderRevision,
		CursorInvalid:   page.CursorInvalid,
		Anchor:          anchorResult,
		PageStartRank:   pageStartRankPtr(page.PageStartRank),
		Total:           matchedTotal,
		UnfilteredTotal: unfilteredTotal,
		TotalIsExact:    true,
		FacetsExact:     true,
		Namespaces:      maintainedFacetValues(namespaceFacets, nil),
		Kinds:           maintainedFacetValues(kindFacets, kindCasing),
		FacetValues:     maintainedQueryFacetValues(scopeOnlyFacets, adapter.Facets, true),
		Dynamic:         query.dynamicRef(),
		SortField:       query.Request.SortField,
	}
	return typedSnapshotPage[T]{
		Envelope: typedQueryEnvelope(query.Request.Table, resultPage, config.capabilities).withDegraded(len(config.issues) == 0, config.issues),
		Rows:     resultPage.Rows,
		Stats:    refresh.SnapshotStats{ItemCount: len(resultPage.Rows)},
	}
}

// resolveTypedSnapshotPageViaStore mirrors resolveTypedSnapshotPage but serves the
// query branch through the querypage engine. The window branch and all envelope
// wiring are unchanged, so the snapshot payload is byte-identical apart from the
// opaque continue token.
func resolveTypedSnapshotPageViaStore[T any](
	domain string,
	rows []T,
	query typedTableQuery,
	adapter typedTableQueryAdapter[T],
	schema querypage.Schema[T],
	config typedSnapshotPageConfig[T],
	opts ...typedServeOption[T],
) typedSnapshotPage[T] {
	if query.Enabled {
		page := applyTypedTableQueryViaStore(rows, query, adapter, schema, opts...)
		return typedSnapshotPage[T]{
			Envelope: typedQueryEnvelope(domain, page, config.capabilities).withDegraded(len(config.issues) == 0, config.issues),
			Rows:     page.Rows,
			Stats:    refresh.SnapshotStats{ItemCount: len(page.Rows)},
		}
	}
	window, totalItems := truncateSnapshotWindow(rows, config.windowLimit)
	exact := totalItems == len(window) && len(config.issues) == 0
	return typedSnapshotPage[T]{
		Envelope: typedWindowEnvelope(domain, totalItems, exact, snapshotSortedKinds(window, config.kindOf), collectTypedTableFacetValues(rows, adapter.Facets, len(config.issues) == 0), config.capabilities).withIssues(config.issues),
		Rows:     window,
		Stats:    snapshotWindowStats(len(window), totalItems, config.windowNoun),
	}
}

// typedMaintainedStore is a per-cluster, reflector-fed view of a typed table's rows.
// Its ingest sinks project each object into a row of type T and Upsert/Delete it
// here, so the snapshot builder can serve rows straight from RAM (scope-filtered)
// instead of listing + re-projecting every request. Every change advances its
// version, the snapshot's refetch identity.
//
// Correctness rests on the querypage engine's fuzz-proven incremental maintenance
// (store_property_test.go) and on adding the sinks before the ingest manager
// starts, so each source's initial list reaches the store.
type typedMaintainedStore[T any] struct {
	restored bool // set during setup only, after decoding the independent spill
	store    *querypage.Store[T]
	meta     ClusterMeta
	adapter  typedTableQueryAdapter[T]

	// A direct page reads rows and two facet scopes from the index. Publish
	// each sink mutation with its version so none can split those reads.
	// Take this lock before the index lock and release it before ringing.
	mu      sync.RWMutex
	version uint64
}

func newTypedMaintainedStore[T any](meta ClusterMeta, schema querypage.Schema[T], adapter typedTableQueryAdapter[T]) *typedMaintainedStore[T] {
	// The maintained store answers searches itself, so it carries the adapter's
	// metadata text for queries that include metadata. Per-build stores don't
	// need it: their rows are matched by the typed matcher before they're built.
	if adapter.MetadataText != nil {
		schema.MetadataText = func(row T) string {
			return strings.Join(adapter.MetadataText(row), "\x00")
		}
	}
	return &typedMaintainedStore[T]{
		store:   querypage.NewStore(schema),
		meta:    meta,
		adapter: adapter,
	}
}

// feedMaintainedFromIngest wires each kind in the domain to feed the maintained store
// from its owned reflector: the kind's ingest store delivers its whole projected bundle
// to the store's sink (Table half on upsert, Catalog-half key on delete). Each sink rings
// the domain's doorbell after the store applies a change. ingestManager may be nil (a
// unit test), in which case it is a no-op.
func feedMaintainedFromIngest[T any](
	maintained *typedMaintainedStore[T],
	domainName string,
	ingestManager *ingest.IngestManager,
	bell doorbell.Bell,
	derived rowDerivation[T],
) {
	if ingestManager == nil {
		return
	}
	for _, d := range kindregistry.StreamDescriptorsForDomain(domainName) {
		publication := descriptorRowPublication(maintained, domainName, d, bell)
		if derived.changes != nil {
			publication.derived = derived.changes
			publication.derivedDomains = derived.domains
		}
		ingestManager.AddBundleSink(d.GVR(), maintained.sinkFor(d.Kind, publication))
	}
}

// sinkFor returns a new sink feeding this store from one source registration.
// kind, when set, scopes a bulk relist to that kind's rows, so one GVR's relist
// cannot remove another kind's rows from a multi-kind store. The sink holds its
// own relist batch: sources feeding one store relist independently.
func (m *typedMaintainedStore[T]) sinkFor(kind string, publication rowPublication[T]) *maintainedStoreSink[T] {
	sink := &maintainedStoreSink[T]{store: m, publish: publication}
	if kind != "" {
		sink.owns = func(row T) bool { return m.adapter.Kind(row) == kind }
	}
	return sink
}

// maintainedStoreSink adapts a typedMaintainedStore to ingest.Sink (Table half) and
// ingest.BundleSink (whole bundle). The reflector store delivers a row/bundle as
// interface{}; a row of the wrong type is ignored (it cannot belong to this store),
// mirroring the type guard in ingest. A scoped relist stages the partition's
// deletes and upserts until the source commits. Other sources can still publish.
// Only the source store's write lock reaches a sink, so batch needs no lock.
type maintainedStoreSink[T any] struct {
	store   *typedMaintainedStore[T]
	owns    func(T) bool
	publish rowPublication[T]
	batch   *maintainedRelist[T]
}

type maintainedRelist[T any] struct {
	redefined bool
	deletes   []string
	rows      []T
}

var (
	_ ingest.BundleReplacer    = (*maintainedStoreSink[NodeSummary])(nil)
	_ ingest.Replacer          = (*maintainedStoreSink[NodeSummary])(nil)
	_ ingest.RelistBoundary    = (*maintainedStoreSink[NodeSummary])(nil)
	_ ingest.PartitionRetainer = (*maintainedStoreSink[NodeSummary])(nil)
)

func (s *maintainedStoreSink[T]) Upsert(tableRow interface{}) {
	if row, ok := tableRow.(T); ok {
		s.upsert(row, nil)
	}
}

func (s *maintainedStoreSink[T]) Delete(tableRow interface{}) {
	if row, ok := tableRow.(T); ok {
		s.remove(s.store.adapter.Key(row), nil)
	}
}

func (s *maintainedStoreSink[T]) Replace(tableRows []interface{}) {
	rows := make([]T, 0, len(tableRows))
	for _, tableRow := range tableRows {
		if row, ok := tableRow.(T); ok {
			rows = append(rows, row)
		}
	}
	s.replaceRows(rows)
}

// UpsertBundle upserts the bundle's Table half by the adapter key. The Table half is present
// at upsert (it is dropped from the STORED bundle only AFTER fanning to sinks), so a missing
// or wrong-typed Table half means this bundle does not belong to this store and is ignored.
func (s *maintainedStoreSink[T]) UpsertBundle(bundle ingest.Bundle) {
	if row, ok := bundle.Table.(T); ok {
		s.upsert(row, catalogOf(bundle))
	}
}

func (s *maintainedStoreSink[T]) ReplaceBundles(bundles []ingest.Bundle) {
	rows := make([]T, 0, len(bundles))
	for _, bundle := range bundles {
		if row, ok := bundle.Table.(T); ok {
			rows = append(rows, row)
		}
	}
	s.replaceRows(rows)
}

// DeleteBundle evicts by the key derived from the bundle's RETAINED Catalog half. A bundle
// with no catalog Summary (a kind with no catalog projector) cannot be keyed this way and is
// ignored — but every ingest-owned maintained-store kind registers a catalog projector, so in
// production the Catalog half is always present (proven for all of them by
// TestKeyFromCatalogMatchesAdapterKeyForEveryMaintainedKind).
func (s *maintainedStoreSink[T]) DeleteBundle(bundle ingest.Bundle) {
	if summary := catalogOf(bundle); summary != nil {
		s.remove(keyFromCatalog(*summary), summary)
	}
}

func (s *maintainedStoreSink[T]) HasRestoredBaseline() bool { return s.store.restored }

// RetainPartitions drops this source's rows outside the namespaces the
// manager confirmed the identity may read. They were restored from the
// store's own spill, and only a relist the identity may run would replace
// them.
func (s *maintainedStoreSink[T]) RetainPartitions(namespaces []string) {
	if slices.Contains(namespaces, "") {
		return
	}
	owns := s.owns
	removed := s.store.removeWhere(func(row T) bool {
		return (owns == nil || owns(row)) && !slices.Contains(namespaces, s.store.adapter.Namespace(row))
	})
	if len(removed) > 0 {
		s.publish.ring(s.publish.redefined())
	}
}

func (s *maintainedStoreSink[T]) BeginRelist(string) {
	s.batch = &maintainedRelist[T]{}
}

func (s *maintainedStoreSink[T]) EndRelist(string) {
	batch := s.batch
	s.batch = nil
	switch {
	case batch == nil:
	case batch.redefined:
		s.publish.ring(s.publish.redefined())
	case len(batch.deletes)+len(batch.rows) > 0:
		changes := s.store.applyDelta(batch.deletes, batch.rows)
		var pending []doorbell.Change
		for _, change := range changes {
			pending = append(pending, s.rowChanges(change.Before, change.After, nil)...)
		}
		s.publish.ring(mergeByDomain(pending))
	}
}

func (s *maintainedStoreSink[T]) upsert(row T, catalog *objectcatalog.Summary) {
	if s.batch != nil {
		s.batch.rows = append(s.batch.rows, row)
		return
	}
	previous, replaced := s.store.upsert(row)
	var before *T
	if replaced {
		before = &previous
	}
	s.publish.ring(s.rowChanges(before, &row, catalog))
}

func (s *maintainedStoreSink[T]) remove(key string, catalog *objectcatalog.Summary) {
	if s.batch != nil {
		s.batch.deletes = append(s.batch.deletes, key)
		return
	}
	removed, existed := s.store.remove(key)
	if existed {
		s.publish.ring(s.rowChanges(&removed, nil, catalog))
	}
}

func (s *maintainedStoreSink[T]) rowChanges(before, after *T, catalog *objectcatalog.Summary) []doorbell.Change {
	kind := doorbell.MessageTypeModified
	if before == nil {
		kind = doorbell.MessageTypeAdded
	} else if after == nil {
		kind = doorbell.MessageTypeDeleted
	}
	return s.publish.changes(before, after, catalog, kind)
}

func (s *maintainedStoreSink[T]) replaceRows(rows []T) {
	owns := s.owns
	if owns == nil {
		owns = func(T) bool { return true }
	}
	s.store.replaceWhere(rows, owns)
	if s.batch != nil {
		s.batch.redefined = true
		return
	}
	s.publish.ring(s.publish.redefined())
}

func catalogOf(bundle ingest.Bundle) *objectcatalog.Summary {
	if summary, ok := bundle.Catalog.(objectcatalog.Summary); ok {
		return &summary
	}
	return nil
}

func (m *typedMaintainedStore[T]) applyDelta(deletes []string, rows []T) []querypage.RowChange[T] {
	m.mu.Lock()
	defer m.mu.Unlock()
	changes := m.store.ApplyDelta(deletes, rows)
	if len(changes) > 0 {
		m.version++
	}
	return changes
}

func (m *typedMaintainedStore[T]) upsert(row T) (T, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	previous, replaced := m.store.UpsertReplacing(row)
	m.version++
	return previous, replaced
}

func (m *typedMaintainedStore[T]) remove(key string) (T, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	removed, existed := m.store.DeleteReturning(key)
	if existed {
		m.version++
	}
	return removed, existed
}

func (m *typedMaintainedStore[T]) replaceWhere(rows []T, owns func(T) bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.store.ReplaceWhere(rows, owns)
	m.version++
}

// removeWhere deletes the rows matching remove and returns them, bumping the
// version only when something was removed.
func (m *typedMaintainedStore[T]) removeWhere(remove func(T) bool) []T {
	var removed []T
	for _, row := range m.store.Snapshot() {
		if remove(row) {
			removed = append(removed, row)
		}
	}
	if len(removed) == 0 {
		return nil
	}
	m.replaceWhere(nil, remove)
	return removed
}

// bumpSinkVersion advances the snapshot version by one on every sink mutation.
// The reflector-fed rows carry no resourceVersion, so the maintained store cannot
// reuse resourceVersionOrTimestamp; a per-change counter is an equally valid
// monotonic refetch identity that changes exactly when the served set changes.
func (m *typedMaintainedStore[T]) bumpSinkVersion() {
	m.mu.Lock()
	m.version++
	m.mu.Unlock()
}

// spillTo flushes the store's rows to path in the Tier 2.6 columnar on-disk format (scalar
// columns flat/mmap-friendly, dynamic fields gob'd) so a Cold cluster's heap can be reclaimed
// and the store re-painted fast on re-warm. Only the rows are written; the indexes/facets are
// rebuilt from them on restore.
func (m *typedMaintainedStore[T]) SpillTo(path string) error {
	return m.store.SpillColumns(path)
}

// SwapToMmap spills this store's columns to path and swaps the SAME underlying querypage
// store in place to a read-only, mmap-aliased view of that file — so Build keeps serving from
// m.store (same pointer) but with the bulk column data off-heap (OS-reclaimable page cache),
// the governor's Cold-tier serving transition. It bumps the refetch identity on success so the
// first Build after cooling reflects the cooled (frozen) state. The returned closer unmaps the
// file and MUST be held for the cooled store's lifetime, then called exactly once on
// re-warm/teardown (it is itself idempotent and waits for any in-flight Query). On error the
// store is left unchanged (safe-degrade — the caller falls back to full teardown).
func (m *typedMaintainedStore[T]) SwapToMmap(path string) (func() error, error) {
	closer, err := m.store.ReopenInternedColumnsInPlace(path)
	if err != nil {
		return nil, err
	}
	m.bumpSinkVersion()
	return closer, nil
}

// restoreFrom loads spilled rows from path into this store (warm-paint), then bumps the
// refetch identity so the first Build after re-warm serves the restored rows. It reads the
// columnar format and falls back to the gob format if that fails — handling a spill file
// written by a prior (gob) build during a same-version transition, and degrading safely on
// any columnar parse error. The rows are possibly STALE: the fresh reflectors' initial
// Replace (or resumed watch) reconciles them once the subsystem syncs. A missing spill file (never spilled) is not an error — the store stays empty and the
// normal sync populates it, exactly as a cold start does.
func (m *typedMaintainedStore[T]) RestoreFrom(path string) error {
	if err := m.store.RestoreColumnsFromFileInto(path); err != nil {
		if m.store.RestoreFromFile(path) != nil {
			return err // report the columnar error (the current format); the gob fallback also failed
		}
	}
	m.restored = true
	m.bumpSinkVersion()
	return nil
}

// Builders that query a copy only need the publication lock while copying
// its rows and version. Filtering and joining can run after the lock is free.
func (m *typedMaintainedStore[T]) snapshotRows() ([]T, uint64) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.store.Snapshot(), m.version
}

// rows returns the maintained rows for a namespace ("" = all namespaces), restricted
// to the kinds available for THIS request — mirroring the list path's per-request
// runtimeResourceAllowed gating so the two produce the same set.
func (m *typedMaintainedStore[T]) rows(namespace string, availableKinds map[string]bool) []T {
	return m.visibleRows(namespace, func(kind, _ string) bool { return availableKinds[kind] })
}

func (m *typedMaintainedStore[T]) visibleRows(namespace string, visible rowVisibility) []T {
	return m.filterRows(m.store.Snapshot(), namespace, visible)
}

func (m *typedMaintainedStore[T]) filterRows(all []T, namespace string, visible rowVisibility) []T {
	return slices.DeleteFunc(all, func(row T) bool {
		ns := m.adapter.Namespace(row)
		return namespace != "" && ns != namespace || visible != nil && !visible(m.adapter.Kind(row), ns)
	})
}

// rowsInNamespace applies only the namespace filter ("" = all namespaces).
func (m *typedMaintainedStore[T]) rowsInNamespace(namespace string) []T {
	return m.filterRows(m.store.Snapshot(), namespace, nil)
}
