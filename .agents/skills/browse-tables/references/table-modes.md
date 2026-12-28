# Broad Table Change Inventory

For tier 3 work: global sort, filter, or pagination, export, select-all, caps, or
metric-backed behavior. Mode definitions live in
[large data](../../../../docs/architecture/large-data.md#table-modes).

## Inventory every production table

Cover `ResourceInventoryTable` render sites and their sources, `boundedRowsSource` and
`backendQuerySource` callers, query-backed and local grid hooks, object-panel tables, direct
table-sort hook consumers, and direct `GridTable` sites, which must be classified
non-resource exceptions.

For each, record its owner, row type and producer, scope, completeness and caps, stream or
query behavior, sort, filter, and search sources, worst-case row count, table mode, and what
export, selection, and actions cover. Browse, typed tables, all-namespaces views, metric
tables, Events, custom resources, related objects, parsed logs, and diagnostics are separate
problems.

## Trace the producer

Before changing ownership, caps, query semantics, or dynamic ordering, identify the scope
shape, row projection, stream parity, index or query owner, where rows are truncated and how
that is shown, permission and degraded behavior, revisions, and every consumer that assumes a
row shape or completeness. See
[producers](../../../../docs/architecture/large-data-producers.md) and the
[typed query contract](../../../../docs/architecture/large-data-query.md#typed-resource-query-contract).

## Specify

- whether paging, totals, selection, select-all, and export cover the current page or every
  matching row, and whether totals are exact;
- that context menus, navigation, and changes use concrete full references.

## Done when

- The mode matches counts, facets, sorting, paging, export, selection, and actions. `Local
  Complete` has a proven bound, `Local Partial` is visibly limited, and query modes keep
  global behavior in the backend.
- Registration, generated payload, diagnostics, manual refresh, and the stream descriptor
  agree, and snapshot and stream rows match.
- Tests cover the producer, table mode, permissions, and the large-data boundary.
