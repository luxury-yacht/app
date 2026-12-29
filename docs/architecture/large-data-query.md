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
  snapshot for object panels, counts, and other snapshot consumers. Rejected:
  deleting it as a "path consolidation" — it is not redundant. A query-backed
  table holds `query` demand (base live scope plus current page); a consumer
  needing the window holds separate `snapshot` demand. Both share one live
  source and its readiness/permission/source clocks.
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
| `continue` | Opaque backend-minted keyset cursor. Every engine-served response carries `previous` and `continue`; the client keeps no token stack. |
| `anchor.*` | Full object reference (`clusterId` equals the request cluster; version, kind, name required). Serves the page-aligned window containing it plus `anchor: {found, rank, reason}`. A missing anchor serves the first page with `reason: "filtered" \| "not-found" \| "unlisted" \| "unavailable"` in one round trip. API Resources uses `unlisted` for a definition that exists without a served kind row and `unavailable` when the catalog cannot verify the definition. |
| `startRank` | 0-based offset for numbered jumps, offered only while `totalIsExact`; past-the-end starts clamp to the last aligned page. |

- Counted serves (anchor, `startRank`) also return `pageStartRank` (the exact rank of the
  first row) and `self` (a landing-page cursor the client adopts, so live refetches stay on
  the page instead of re-anchoring). Plain cursor pages carry neither; their
  footer positions stay client-derived. Rejected: rank on every cursor page —
  the O(rank) walk failed the position-honesty gate at ~2× the worst page-serve
  budget at 250k ([Current Browse Budget](large-data-measurements.md#current-browse-budget)).
- Anchors resolve to engine row keys in the serve layer, never the engine. A typed kind
  whose adapter has no `AnchorKey` cannot be anchor-jumped to, and a typed jump does not
  check the UID. The catalog does, and reports a recreated object as `not-found`.
- Anchor intent is navigation state, never persisted table state, so favorites
  never replay jumps. A held jump re-fires on sort, filter, or page-size change
  (no bounce to page 1), clears on manual pagination, and retries with the
  anchor when a cursor is rejected mid-jump.
- Export walks compare the raw `sourceVersions["object"]` clock per page, never
  the folded `sourceVersion` token, which differs per page. The first drift restarts the
  walk once; a second delivers the export with a visible "data changed during export"
  notification. Failed, blocked, or empty pages reject outright.

## Liveness Contract for Query-Backed Tables

Query pages are one-shot; liveness comes from refetching, never from mutating
displayed rows in place.

### Shared frontend mechanics

- `useCursorPageSession` owns cursors and footer position for typed and Browse queries, and
  its `useQuerySearch` owns the search debounce.
- `executeQueryPageRequest` delivers results only to the current request owner;
  data access still owns acquisition, fetch, read, and release. Adapter policies
  stay out of it: typed queries own declarative scopes, warm-up retry,
  anchors, and failed-navigation rollback; Browse owns imperative cursor
  requests, quiet-request coalescing with one trailing re-read, and its warm-up and error
  policies.
- Every query scope is one-shot for every domain (`hasOneShotQuery`); only base
  scopes stream.
- `useLiveScope` (`modules/resource-grid/useLiveQueryRead.ts`) is a reader's live lease:
  query demand on the domain's base scope. `useLiveQueryRead` reads one whole query (Browse
  facets, resource discovery) once per scope and again per live signal.
- `useQueryStreamSignal` (core refresh hooks) owns query signal identity. Snapshot leases
  need no hook: the orchestrator refetches each scope with snapshot demand once per
  declared clock advance, however many consumers hold it.

### Guarantees

- Typed queries refetch when a declared `signalVersions` source clock or stream
  acknowledgement identity changes, never on payload applies or refresh timestamps, so
  responses cannot echo into queries. Older in-flight responses are rejected.
- When a query lease reads, and what a fallback poll does, is in
  [data freshness](data-freshness.md#retention-and-leases). A fallback reread asks for the
  current cursor page, which keeps the position and the one-page retention bound.
- Update latency is one stream coalescing window (`UPDATE_COALESCE_MS`) plus one query
  round-trip (tens of milliseconds at 100k rows), or the poll cadence plus the
  round-trip for poll-backed domains.
- Value-based keyset cursors (sort value + row key) survive concurrent inserts
  and deletes without skips or duplicates, and metric sorts tolerate
  metrics-revision advances. A cursor whose anchor context disappears reports
  `cursorInvalid` and the table resets to page 1.
- Every refetch is visually silent
  ([quiet refresh](../frontend/gridtable-resource-tables.md#quiet-refresh)).
- Unchanged rows and refs are reused between refetches of the same query page. Metric-bearing
  and event-churn families share refs only, because their projected values normally
  change ([measurements](large-data-measurements.md#resource-row-efficiency-measurements)).
