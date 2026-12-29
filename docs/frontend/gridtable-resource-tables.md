# GridTable Resource Tables

Pagination, source adapters, loading/empty/partial state, and new resource
tables. Apply the [shared contract](gridtable.md); table modes and completeness
live in [large data](../architecture/large-data.md#table-modes).

## Pagination

- Keep pagination controls together in the table footer. Query-backed footers
  show page size, visible range, and honest total/page-count state
  ([exactness](../architecture/large-data.md#contract)). Show the footer only
  when there is something to page: navigation in either direction, or more rows
  than the smallest supported page size (25). An approximate total that fits
  one page with no other page omits it too; the continue token, not the count,
  proves another page.
- Complete or explicitly partial local row sets may use `localPagination` for
  presentation paging, never combined with external `paginationControls`. It does not change
  the table mode, and Download still covers every locally matching row. The page index is
  transient: it resets when filter, sort, scope, or page size changes.
- A view's own footer facts (the Cost views' totals) go in `renderFooterSummary`, built from
  every row the filters keep, across all pages. A summary shows the footer even when there
  is nothing to page.
- A table that is missing data, or whose data may be out of date, says what in a few words at
  the start of its footer and explains it on hover (`partialData`, drawn by `PartialDataNote`).
  Query-backed tables build it from the backend's issues with `partialDataFromIssues`; never
  write a second marker in a view.
- Rows-per-page is persisted table state under the same cluster/view/namespace
  key as sort, filters, widths, and visibility, validated against the table's
  supported page-size options.

## Resource Inventory Tables

Every production resource inventory table (cluster, namespace, Browse/catalog,
object-panel related lists) renders through one controller:

- `ResourceInventoryTable`
  (`frontend/src/modules/resource-grid/ResourceInventoryTable.tsx`) takes a
  normalized `source` plus `gridTableProps` and owns the loading boundary,
  refresh overlay, settled-empty state, and missing-data note. It is the only
  sanctioned direct `GridTable` consumer for resource data, apart from the object
  panel's `EventsTab.tsx`.
- `useResourceInventoryTable` turns the source's lifecycle into what the table shows. Empty
  comes from lifecycle, never `rows.length`: a refresh that briefly reports zero rows is
  `loading`, and a settled zero-row partial result is `degraded` with its reason, not the
  view's "No X found" copy. Do not reintroduce these checks in a view.

### Source adapters

`source` (`ResourceInventorySourceState`) comes from exactly one of two
adapters; there is no third shape:

- `boundedRowsSource`: bounded local data (`Local Complete`, or an explicitly
  `Local Partial` window). It never fetches pages, so a bounded table cannot
  silently fan out to query scale. It carries `completeness` and an optional
  `partialData`; a producer-reported truncation surfaces as `Local Partial`.
- `backendQuerySource`: catalog/backend query results (Browse, Custom). The
  typed wrappers (`useQueryBackedClusterResourceGridTable` /
  `useQueryBackedNamespaceResourceGridTable`) call it and
  return `{ source, gridTableProps, favModal }`; read rows, loading, and error
  from `source`.

To add a resource table, pick the adapter (if neither fits, extend the backend
contract), render
`<ResourceInventoryTable source={source} gridTableProps={gridTableProps} />`,
and never hand-roll loading/empty/partial booleans or call `GridTable` directly.

### Kind vocabulary

The Kinds dropdown lists the family's `capabilities.kindVocabulary`, published
on every query payload (`ResourceQueryCapabilities` in
`backend/refresh/snapshot/resource_query_contract.go`, pinned by
`TestTypedResourceProvidersPublishKindVocabulary`). Builders narrow it to kinds
whose backing resource can currently produce rows
(`capabilitiesWithAvailableKinds`, over the issues channel's source lists), so
Gateway API kinds appear only on clusters that serve them. Result kind facets
collapse to the active selection and must never feed the dropdown. Rejected:
frontend kind lists and threading `availableKinds` from snapshot meta; the query
wrapper supplies the vocabulary to the binding.

### Quiet refresh

A server-backed source reports `loading: true` only before its first applied
result for the current scope (cluster, namespace, or base scope, where rows
reset). Filter, sort, page-size, manual, and background refetches never raise
`loading`; the table keeps the last applied rows, or the settled "no matches"
state, until the new result lands. Raising it mid-session dims the table or,
with zero rows, swaps the whole surface (filter bar included) for the loading
boundary, unmounting the filter input and stealing focus mid-typing.

### Enforcement

`shared/components/tables/persistence/gridTableViewRegistry.contract.test.ts`
rejects a resource-grid call without a table mode, a direct `<GridTable>` or a `source`
built outside the adapters that is not on its allowlist, and stale allowlist entries.
`DIRECT_GRIDTABLE_USAGE_EXCEPTIONS` there lists each exception with its reason.
