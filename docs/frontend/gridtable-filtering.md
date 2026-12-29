# GridTable Filtering

Filter controls, query facets, search, cross-view filter requests, and favorite
snapshots. Apply the [shared contract](gridtable.md). Dropdown placement and
zoom follow [interaction boundaries](gridtable-interaction.md#interaction-boundaries).

## Filter controls and navigation

- Filter-bar `Tab`/`Shift+Tab` follows rendered control order, provider facets
  included; adding a facet must not create a focus trap.
- One icon bar follows the search box: Include metadata, the view's own `viewActions`,
  Favorite, batch select, then Download.
- Include metadata shows when rows carry labels and annotations
  (`supportsCustomMetadataColumns`), except in the catalog-backed Browse and custom views,
  whose query does not support it
  ([typed query contract](../architecture/large-data-query.md#typed-resource-query-contract)).
- Search ignores case on every table; there is no case-sensitive option.
- Download copies or saves every matching row when the view supplies `fetchAllRows`,
  otherwise the local filtered rows. It must say "visible rows" instead of "all matching
  rows" for a backend page without `fetchAllRows` or a partial window.
- A table with partial data (`partialData`) says what is missing in its footer, filtered or
  not. See [resource tables](gridtable-resource-tables.md).
- GridTable owns the Kinds dropdown's search and bulk choices; a view only decides whether
  it shows.
- Filter multiselects have three explicit states: `all` (unrestricted, includes
  options discovered later), `some` (stored values only), and `none` (matches
  no rows). Query adapters serialize `none` as `matchNone=true` and may drop a
  full-dimension `all` only from the built backend query, never writing that optimization
  back into dropdown state. The Columns dropdown differs: its values are enabled columns.
- Non-default filters render as removable chips with one `Clear all`. Chips follow the
  stored state, so removing a multiselect chip restores `all`, never a selection
  synthesized from the current options.
- Query-backed filter feedback shows the backend's filtered total against the
  unfiltered total for the same view scope; producers never widen the
  denominator beyond cluster-scoped, all-namespaces, or pinned-namespace
  boundaries when clearing user filters.
- Cross-view filter navigation uses the shared one-shot GridTable filter
  request, naming the exact destination `viewId` and `clusterId`. Stage it
  before activating the destination route. A destination opts in with
  `acceptsFilterRequests` and takes the request as part of hydration, so its first query
  already carries the filters. Taking consumes it, so no other table or cluster gets it.

## Filtering And Search

- Search locally only when the table owns the complete searchable row set;
  otherwise use query-backed search ([table modes](../architecture/large-data.md#table-modes)).
- Namespace filters preserve cluster-scoped resources where the table includes
  them.
- All Namespaces tables that show the Namespaces filter share one selection per
  cluster (`useGridTablePersistence({ shareNamespaceFilter })`). Single-namespace and
  cluster views never read it.
- An All Namespaces table without a Namespaces control applies no Namespaces filter, so a
  saved selection cannot narrow it invisibly.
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
- Backend capability descriptors declare provider facets, paired by key with envelope
  `facetValues`, and the shared resource-query adapter turns them into controls and
  repeated `facet.<key>` query values. Values are opaque and never comma-split, because
  structured identities may contain commas. A view adds no key-specific projection or
  serializer branch, and a new facet needs no new GridTable state field.
- A facet with `placement: 'before-kinds'` constrains the Kind vocabulary and
  must declare `invalidates: ['kinds']`, so changing it clears the Kind selection
  in the same transition; the provider supplies the dependent Kind options.
- A view may exclude provider facets through the shared query wrapper. Exclusion
  removes both the control and its active query state; hiding only the control
  would leave an invisible persisted filter.
- A table attached under a parent row is narrowed by that row through the wrapper's
  `selectionQueryFacets`: they join the request only, never table state, persistence,
  favorites, or the filter bar, and the table offers no control for them.
- Publish a facet only after request serialization, backend
  extraction/filtering, full-structural-scope options, UI projection, and shared
  persistence exist. Rejected: advertising status, owner, node, application, or
  other row-field filters from response facets alone.
- Options describe the full structural scope and stay stable when a selection narrows the
  result. Pods, Workloads, and Nodes are the reference implementations. They publish Status,
  but the user-facing tables leave it out. The Pods table attached under a row is described
  in [large-data producers](../architecture/large-data-producers.md#workloads).

### Favorite snapshots

- A favorite is a main-window route (cluster, view tab, namespace) plus that
  view's table state. Every main-window table view offers exactly one favorite
  action; tables inside an object panel, and tables attached under a row,
  offer none, because the route they would save is not theirs.
- A favorite snapshots the view table's complete `GridTableFilterState` and display state
  as a whole, with no separate allowlist of Kinds, Namespaces, or provider facet keys.
  Restoring reconciles the saved order with the current columns.
- The save modal derives its controls from the table's `GridTableFilterOptions`, so every
  filter and facet uses the live table's vocabulary. It saves `all` as `mode: all`, never a
  snapshot of the options at save time.
- Restore waits for the route and the table's own persistence (handoff:
  [navigation](navigation.md#favorites)). A highlighted or open row is never
  saved.
- Older saved favorites migrate entry by entry, so a malformed one is skipped and the rest
  are kept. An import is all or nothing: one invalid or duplicate favorite rejects the
  file. A newer, unsupported schema fails to load. The older readers are
  [temporary](../architecture/application-lifecycle.md#converting-saved-data).
