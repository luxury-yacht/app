# GridTable Filtering

Filter controls, query facets, search, cross-view filter requests, and favorite
snapshots. Apply the [shared contract](gridtable.md). Dropdown placement and
zoom follow [interaction boundaries](gridtable-interaction.md#interaction-boundaries).

## Filter controls and navigation

- Filter-bar `Tab`/`Shift+Tab` follows rendered control order, provider facets
  included; adding a facet must not create a focus trap.
- One icon bar follows the search box, in order: Include metadata, the view's
  `viewActions` (such as Manage ignored findings), a
  separator, Favorite, a separator, Download. Favorite has no leading separator
  when it is first. Include metadata shows when rows carry labels and
  annotations (`supportsCustomMetadataColumns`), except catalog-backed Browse
  and custom views; local tables match metadata in `gridTableFilterEngine`,
  query-backed tables in the backend
  ([typed query contract](../architecture/large-data-query.md#typed-resource-query-contract)).
  Favorite shows on main-window views only.
- Search ignores case on every table; there is no case-sensitive option. Saved
  state and favorites carrying the old `caseSensitive` flag load and drop it.
- Download (`useGridTableDownloadAction` on `@shared/hooks/useDownloadMenu`,
  shared with log views) copies or saves CSV: busy while running, then flashes
  success or error; a canceled save changes nothing. It takes every matching row
  when the view supplies `fetchAllRows`, otherwise the local filtered rows, and
  says "visible rows" instead of "all matching rows" for a backend page without
  `fetchAllRows` or a partial window (`partialDataLabel`).
- A table with partial data (`partialDataLabel`) shows a warning `Partial` chip
  in the filter bar's summary row, filtered or not, with the label on hover and
  as screen-reader text.
- Every visible multi-select Kinds dropdown has search, `Select all`, and
  `Select none`; GridTable owns this, and views only decide whether it shows.
- Filter multiselects have three explicit states: `all` (unrestricted, includes
  options discovered later), `some` (stored values only), and `none` (matches
  no rows). Controlled Dropdown values project `all` to every current option and
  `none` to an empty selection. Query adapters serialize `none` as
  `matchNone=true` and may drop a full-dimension `all` only from the built
  backend query, never writing that optimization back into dropdown state. The
  Columns dropdown differs: its values are enabled columns, so none hides every
  hideable column.
- Non-default filters render as removable chips beneath the controls with one
  `Clear all` (the table's reset contract; no duplicate reset icon). Search and
  boolean chips use descriptive labels; a one-value multiselect shows the
  singular type and option label (`Namespace: kube-system`, or the stored value
  when the option is gone); zero or several show the plural type and count
  (`Namespaces: 0`, `Statuses: 2`). Chips follow the stored mode (`all`: none,
  `some`: count, `none`: zero). Removing a multiselect chip restores `all`, never
  a selection synthesized from current options. A narrowing filter prefixes the
  row with `Showing N of M items`.
- Query-backed filter feedback shows the backend's filtered total against the
  unfiltered total for the same view scope; producers never widen the
  denominator beyond cluster-scoped, all-namespaces, or pinned-namespace
  boundaries when clearing user filters.
- Cross-view filter navigation uses the shared one-shot GridTable filter
  request, naming the exact destination `viewId` and `clusterId`. Stage it
  before activating the destination route. A destination table opts in
  (`acceptsFilterRequests`); its persistence takes the request as part of
  hydration, so the table's first query already carries the requested filters,
  and a request arriving after hydration replaces them. Taking consumes it, so
  no other table or cluster receives it.

## Filtering And Search

- Search locally only when the table owns the complete searchable row set;
  otherwise use query-backed search ([table modes](../architecture/large-data.md#table-modes)).
- Namespace filters preserve cluster-scoped resources where the table includes
  them.
- All Namespaces tables showing the Namespaces filter share one selection per
  cluster: `useGridTablePersistence({ shareNamespaceFilter })` keeps it in the
  cluster's `shared-namespace-filter` entry, saved immediately rather than
  debounced so the next table to share it reads it; the table's own entry stores
  Namespaces as `all`. Single-namespace and cluster views never read the shared
  selection.
- An All Namespaces table without a Namespaces control applies no Namespaces
  filter: the query wrapper drops a saved selection from persistence, published
  state, and the request, so it cannot narrow the table invisibly.
- Multi-cluster local tables use the first-class Cluster filter: option values
  and row accessors carry `clusterId`; context names are display labels only.
  Build options from the table's full open-cluster scope so partial row
  availability never renames, collapses, or removes selections. Selections
  persist with table state and favorites.

### Query facets

- Providers add `queryFacets` to the shared filter state and options. Each facet
  has a stable provider-owned key, persists through table state and favorites,
  and only shapes backend queries; GridTable never applies it to the current
  page.
- Backend capability descriptors declare provider facets, paired by key with
  envelope `facetValues`. The shared resource-query adapter maps descriptor
  labels, placeholders, searchability, bulk actions, and option values/labels
  into GridTable controls, and serializes selections as repeated `facet.<key>`
  query values. Values are opaque and never comma-split, because structured
  identities may contain commas. Views add no key-specific projection or
  serializer branches, and a new facet needs no new GridTable state field.
- A facet with `placement: 'before-kinds'` constrains the Kind vocabulary and
  must declare `invalidates: ['kinds']`, so changing it clears the Kind selection
  in the same transition; the provider supplies the dependent Kind options.
- A view may exclude provider facets through the shared query wrapper. Exclusion
  removes both the control and its active query state; hiding only the control
  would leave an invisible persisted filter.
- A table attached under a parent row (a GridTable row detail) is narrowed by
  that row through the wrapper's `selectionQueryFacets`: they join the request
  only, never table state, persistence, favorites, or the filter bar, and their
  keys are excluded so the table offers no control for them. A filter change
  keeps its rows while the narrowed page loads (quiet filtering), unlike a scope
  or predicate change.
- Publish a facet only after request serialization, backend
  extraction/filtering, full-structural-scope options, UI projection, and shared
  persistence exist. Rejected: advertising status, owner, node, application, or
  other row-field filters from response facets alone.
- Pods, Workloads, and Nodes are the reference implementations: options describe
  the full structural scope, stay stable when a selection narrows the result,
  and feed the shared typed-resource scope builder. Their providers publish
  Status, but the user-facing tables exclude it. The Pods view and the object
  panel's Pods tab show Owner then Node, after Namespace in all-namespaces
  views. The Pods table attached under a Workloads or Nodes row shows no
  Namespaces, Owner, or Node control: its parent row narrows it as a selection
  facet (`owners` for a workload or standalone Pod, `nodes` for a node), and it
  omits the column that would only repeat that row (Owner under a workload,
  Node under a node). Its table state is in memory only (`transientTableState`):
  it starts fresh each time it opens.

### Favorite snapshots

- A favorite is a main-window route (cluster, view tab, namespace) plus that
  view's table state. Every main-window table view offers exactly one favorite
  action; tables inside an object panel, and tables attached under a row,
  offer none, because the route they would save is not theirs. An attached
  table's state is never saved and never changes the view's own table.
- A favorite snapshots the view table's complete `GridTableFilterState` and
  display state (sort, visibility, column order). Favorites code
  compares, edits, saves, and restores that state as a whole, with no separate
  allowlist of Kinds, Namespaces, or provider facet keys. Restoring reconciles
  the saved order with current definitions: removed keys drop and newly added
  columns append in declaration order.
- The save modal derives editable controls from the table's
  `GridTableFilterOptions`, so structural filters and every `queryFacets` entry
  use the live table's vocabulary and selection semantics. Every favorite
  multi-select exposes the semantic `all` selection and persists it as
  `mode: all`, never a snapshot of the options at save time. Its closed control
  shows `All` for `mode: all`, `None` for `mode: none`, and `n selected` for
  `mode: some`.
- Restore waits for the route and the table's own persistence (handoff:
  [navigation](navigation.md#favorites)). A highlighted or open row is never
  saved.
- Favorites schema v4 stores the table state on the favorite itself. The
  backend migrates v1, v2, and v3 entries individually, keeping valid entries
  when another is malformed. A v3 favorite (one state per split-view pane)
  keeps the pane named after its view (`workloads`, `nodes`, `pods`), else
  `main`, else its only pane, and drops the rest; one with no table for its view
  is dropped. Favorites exports are version 2; importing a version 1 export
  flattens it the same way and rejects a favorite with no table for its view.
  The migrated collection saves as v4; a newer, unsupported schema fails to
  load. The v1 to v3 readers are
  [temporary](../architecture/application-lifecycle.md#converting-saved-data).
