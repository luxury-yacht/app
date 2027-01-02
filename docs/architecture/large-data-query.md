# Large Data Query Contract

Backend query semantics, typed envelopes, page addressing, and query liveness.
Shared rules and table modes live in [large data](large-data.md).

## Browse Query Chain

- `backend/objectcatalog.Service.Query` owns Browse filtering, search, sort,
  page limits, cursor validation, totals, and facets. A cursor is bound to its cluster,
  query, sort, direction, and page size.
- Search requires every whitespace-separated word to match a row's name,
  namespace, or kind; typed tables keep a single substring. `sort=relevance` with a search
  ranks every match before the page limit and serves one page without cursors; the command
  palette uses it, and the request boundary rejects paging it.
- Default, search-only, and sort-only queries may scan every row, but only into a bounded
  page buffer and exact-metadata budget, never a full in-memory result.
- Store seam: the `Querier` interface (`backend/objectcatalog/query_store.go`,
  default in-memory index) preserves `QueryOptions` → `QueryResult`. Replace it
  only on a measured latency, residency, or cursor-churn regression, under the
  pure-Go rule in [data-layer.md](data-layer.md); frontend scopes and snapshot
  payloads never change with the store.
- `backend/refresh/snapshot/catalog.go` parses the scope and emits `CatalogSnapshot`.
  `frontend/src/modules/browse/hooks/useBrowseCatalog.ts` builds the scoped query and
  restarts from page one only on `cursorInvalid`.

## Typed Resource Query Contract

- `ResourceQueryRequest` / `ResourceQueryResult`
  (`backend/refresh/snapshot/resource_query_contract.go`, mirrored in frontend
  refresh types): each row carries one complete `ref` (identity plus plural
  resource) and no flat identity copies, plus stable projected fields; the
  envelope carries backend predicates, facets, exactness flags,
  partial/degraded issues, and an object revision reference.
- A maintained table reads the rows, cursor or anchor, order revision,
  totals, filter choices and source version from one publication. Concurrent
  readers share the index. A watch update waits until the page and its metadata
  are complete. A namespace relist publishes its deletes and upserts together,
  leaving sibling namespaces intact.
- The Network table copies Service endpoint counts, the EndpointSlice source
  revision and table rows under the source read lock. Release it before
  filtering or sorting. The copy must never read another source.
- Cached results stay immutable through delivery. A page that downgrades
  facet accuracy owns the descriptors it changes, even if another page
  uses the same cached rows and filter choices.
- CPU/memory usage is joined at serve, with no metric-domain query contracts
  ([resource metrics](resource-metrics.md)); metric sorts (`usageSortValue`)
  use the same keyset cursor as every sort.
- Metadata search runs in the backend: adapters whose rows carry labels and
  annotations supply `MetadataText`, matched only when the request sets
  `includeMetadata`, a flag included in cursor and store keys. New typed tables
  with metadata must supply it; catalog-backed tables (Browse, custom resources)
  do not support it yet. Metadata values have no app size cap, so a page's row count does
  not bound its bytes.
- Page sort and cursor boundary derive from one comparable value per row, or pages skip or
  duplicate rows. Numeric sort fields stay numeric: a missing value sorts as a `-Inf`
  sentinel with `ok=true`, never a string fallback (`typedTableComparableSortValue` in
  `backend/refresh/snapshot/typed_table_query.go`).
- Typed builders serve a query page when the scope carries a query
  (`query.Enabled`), otherwise a bounded window. The window is the canonical
  snapshot for object panels, counts, and other bounded consumers. A
  `query` lease is a placeholder for a table. It opens no subscription.
  A `snapshot` lease requests the exact page or bounded window its owner
  consumes. The two answers have distinct scopes, even when the backend
  shares one underlying source observation.
- Single-namespace tables are query-backed too (`baseScope =
  namespace:<name>`), so paging semantics match every scope.
- Every issue has a `summary` (the few words the table's footer shows, and the same for issues
  that are one gap to the reader) and a `message` that stands on its own.
- With a namespace scope, a source is checked in each namespace the query covers
  (`typedTableQueryResourceIssues`), because it is ready as a whole while a namespace the
  identity cannot read is skipped. Ordinary tables count those namespaces and never name them.
- Both paths surface degraded and unavailable-source reasons. A window missing a
  permission-blocked source is inexact and issue-bearing. When an ingest sync
  deadline releases the liveness gate before the initial list succeeds, the
  envelope stays partial and inexact until raw source readiness is
  authoritative. A kind discovery confirms the cluster does not serve (a
  Gateway API kind on a cluster without the Gateway API) is not a missing
  source: it has no rows, no kind option, and no issue. When discovery did not
  complete for its group, the kind stays an unavailable source.
- Object-panel related-resource tables stay local while their owner-scoped
  domain keeps them bounded. The Pods tab is the exception: it is query-backed over its
  workload or node scope.

## Page Addressing Contract

A request addresses its page exactly one way (validated server-side):

| Field | Contract |
| --- | --- |
| `continue` | An opaque keyset cursor from the backend. The client holds only the current page's `previous` and `continue` cursors for adjacent pages. Previous from page two opens the query without a cursor so page one includes new leading rows. |
| `anchor.*` | Full object reference (`clusterId` equals the request cluster; version, kind, name required). Serves the page-aligned window containing it plus `anchor: {found, rank, reason}`. A missing anchor serves the first page with `reason: "filtered" \| "not-found" \| "unlisted" \| "unavailable"` in one round trip. API Resources uses `unlisted` for a definition that exists without a served kind row and `unavailable` when the catalog cannot verify the definition. |
| `startRank` | 0-based offset for numbered jumps, offered only while `totalIsExact`; past-the-end starts clamp to the last aligned page. |

- Counted serves (anchor, `startRank`) also return `pageStartRank` (the exact rank of the
  first row) and `self` (a landing-page cursor the client adopts, so live refetches stay on
  the page instead of re-anchoring). Plain cursor pages carry neither; their
  footer positions stay client-derived. Rejected: rank on every cursor page —
  the O(rank) walk failed the position-honesty gate at ~2× the worst page-serve
  budget at 250k ([Current Browse Budget](large-data-measurements.md#current-browse-budget)).
- `orderRevision` is an opaque equality token for matching row keys and their
  active sort values. Compare it only within the same query. The store maintains
  the unfiltered token with its sort index. Filtered queries combine the matching
  entries during the existing count scan. A change to another column leaves the
  token alone unless the row enters or leaves the result.
- Anchors resolve to engine row keys in the serve layer, never the engine. A typed kind
  whose adapter has no `AnchorKey` cannot be anchor-jumped to, and a typed jump does not
  check the UID. The catalog does, and reports a recreated object as `not-found`.
- Anchor intent is navigation state, never persisted table state, so favorites
  never replay jumps. A held jump re-fires on sort, filter, or page-size change
  (no bounce to page 1), clears on manual pagination, and retries with the
  anchor when a cursor is rejected mid-jump.
- Export walks compare the raw `sourceVersions["object"]` clock across pages.
  The folded `sourceVersion` token varies by page. Browse computes the clock
  from the keys and resource versions of all matching objects, independent of
  the cursor. An off-page edit counts even if the sort order is unchanged.
  Changes outside the result have no effect. The first change restarts the walk.
  A second delivers the export with a visible "data changed during export"
  notification. Failed, blocked, or empty pages reject outright.

## Liveness Contract for Query-Backed Tables

Each mounted page declares a complete cluster-scoped query. The server sends
the initial answer and replaces the page when its inputs change. The renderer
treats each published result as immutable.

### Shared frontend mechanics

- `useCursorPageSession` owns cursors and footer position for typed and Browse
  queries. It exposes controls only for the applied page. A table reused
  across clusters waits for the destination's saved filters and sort before
  the first query. `useQuerySearch` owns the search debounce.
- A jump belongs to the destination cluster, view and namespace. An All
  Namespaces table must leave a jump into one namespace for that table,
  even when both tables share the same view ID.
- A failed page change, including a numbered jump, restores the previous
  page's controls and subscription. An anchor landing on page one resumes
  at the start of the query so later inserts cannot move the view with the object.
- When no matches remain beyond a cursor in its direction, the engine
  signals `cursorInvalid` so the table returns to page one. The shared page
  session also resets when a settled exact total rules out the page number
  despite a surviving cursor. An empty first page is a valid result.
- A cursor can survive an insert ahead of it paired with a removal after
  it. The total and the rows on a full middle page can both stay the same
  while its position changes. After page one, a changed exact total or
  `orderRevision` triggers one seek to the intended position unless the
  last page still lines up. This can cost one seek for changes entirely
  after the page. During the handoff to the new cursor, keep the counted
  position for comparison on the next ordinary update. This defers a second
  correction without starting a seek loop. A failed correction during navigation restores
  the previous page. Approximate totals never trigger a seek.
- A denied page clears the rows and controls. A retry at the same address
  compares the last exact total and order revision to repair a moved cursor.
  A new access generation discards that address and comparison state.
- Browse and custom resource queries send namespace filters only for explicit
  selections or pinned namespaces. In All Namespaces a change in the list of
  available namespaces updates the choices without changing the page address.
- `watchQueryPage` leases a page through data access and follows its scoped
  store entry. A second viewer receives the existing result. Releasing one
  viewer keeps the query alive until its last consumer leaves.
- Typed queries reset paging on a changed filter, sort or page size. They
  retain a held anchor for the new order and restore the previous cursor on
  failed navigation. A cluster, domain or selector change clears the applied
  page before the next render. Permissions and namespace access changes
  invalidate in-flight work even when the query string stays the same.
- Browse metadata and the layout's resource discovery lease use complete
  queries. Export walks use fresh finite reads and retain their own cursors,
  even when the visible table has the same page size. A failed page or a
  catalog still loading rejects the walk before any file is offered.

### Guarantees

- Each exact scope receives its own result, including a newly selected page
  on a healthy connection. The live watch finishes partial catalog pages.
  While paused, the refresh orchestrator retries a partial catalog read
  once per leased address until a final answer, release, or resume. This
  applies to discovery and filter choices as well as the visible page.
  Partial and final deliveries advance the page position only once.
  Replacement results for an old subscription cannot overwrite a new page.
- [Refresh leases and readiness](data-freshness.md#retention-and-leases)
  govern startup and reactivation. A foreground request while paused uses a
  finite read. The orchestrator holds it through cluster warm-up while the
  lease is active. Automatic replacements resume with a fresh watch.
- The backend owns coalescing, periodic builds and recovery. A stream
  acknowledgement, quiet connection or failed live read cannot start a
  client polling loop.
- Value-based keyset cursors (sort value + row key) survive concurrent inserts
  and deletes without skips or duplicates, and metric sorts tolerate
  metrics-revision advances. A cursor whose anchor context disappears reports
  `cursorInvalid` and the table resets to page 1.
- Every refetch is visually silent
  ([quiet refresh](../frontend/gridtable-resource-tables.md#quiet-refresh)).
- Unchanged rows and refs are reused between refetches of the same query page. Metric-bearing
  and event-churn families share refs only, because their projected values normally
  change. Sharing stays local to the consumer ([measurements](large-data-measurements.md#resource-row-efficiency-measurements)).
