# GridTable Columns

Column definitions, the Columns menu, sorting, sizing, and custom metadata
columns. Apply the [shared GridTable contract](gridtable.md).

## Column definitions

- Column keys are durable persistence identifiers; renaming one is a migration.
- A table saves its state only to an entry it has read. A waiting change goes to
  the entry it was made in. Opening a named workspace adopts its layouts on
  first hydration. Reloading a window or receiving a transferred view restores
  local layouts without replacing another window's defaults. The next user edit
  saves normally.
- Saved column order reconciles against the declared columns (`reconcileColumnOrder`): a new
  column enters at its declared position, never after the user's last one. Known gap: the
  favorite save modal adds a new column at the end (`reconcileFavoriteColumnOrder`).
- Default resource-table order: Kind, Name, Namespace, Status, view-specific
  columns, Age. A table showing Namespace only in All Namespaces adds it with
  `withNamespaceColumn` after Name (Events, which has no Name column: after
  Object Name). Status, or the view's state column, follows the identity
  columns; the only exception is Type (Normal/Warning), second in the Events
  tables.
- Capabilities are declarative: set `hideable: false` or `resizable: false` on
  the definition. The shared table never infers either from `name`, `kind`,
  `type`, `age`, or another key.
- `createResourceNameColumn` owns Kubernetes resource identity: always visible,
  still movable and resizable. `createKindColumn` adds the Kind badge; a plain
  column keyed `kind` or `type` stays plain.
- Data cells never wrap: they stay on one line and end in an ellipsis. The exceptions are badge
  columns (`gridtable-badge-column`) and values the user must choose between, which show in full.
- A cell that opens an object uses the Name column's classes, `gridtable-cell-button
  gridtable-link object-panel-link`, so every such link looks the same.
- Header and data alignment are independent: `alignHeader` / `alignData` take
  `left` (default), `center`, or `right`; use `className` only for styling
  outside alignment.
- Prefer shared column factories for common Kubernetes/resource fields.
- `createDetailSegmentsColumn` renders backend `DetailSegment[]` fields
  (multi-kind tables); never re-render segments with ad-hoc cells. Backend
  semantic slots (reference/address/counts) map to the namespace Network view's
  stable **Context**, **Network**, and **Summary** columns so mixed-kind rows
  align. Kind-specific meaning goes in segment labels (`Class`, `Hosts`, `Ports`), not
  slash-separated headings, and only exceptional values get a colored token. A collapsed
  list puts its full text in the segment's `search` field.
- An absent value renders as ASCII `-` in `--color-text-tertiary`. `GridTable`
  normalizes `-` and the legacy em dash through `tableNoValue`; native tables
  render potentially absent scalars through `TableCellValue`. Copy and CSV use
  the same hyphen.
- CPU and memory columns export plain integers with the unit in the header, so spreadsheets
  can sort and total them; cells keep display units.

## Columns menu

- The closed control says how many columns are hidden, because visibility persists per
  cluster and view.
- The menu lists every column in display order. Order and visibility are independent: a
  required column cannot be hidden, but it can still be moved, Name included. All/None
  affect hideable columns only.
- Visible headers can be dragged to reorder only when the table has the menu and its order
  can change. A drop that leaves the visible sequence unchanged does not move hidden
  columns. Resize handles stay resize-only.
- A required column is a locked control at full label contrast. It opts out of the shared
  disabled styling, so a dimmed label never sits beside a usable drag handle. Option
  presentation: [multi-select options](component-structure.md#multi-select-dropdown-options).
- `Reset` is the single recovery action: declaration order, every hideable
  column shown, every `autoWidth` column back to automatic (manually sized
  non-auto columns stay user-owned). Rejected: partial resets, because recovery must
  not take several actions across models.

## Sorting

- Emitted sort keys are visible column keys. Hidden fields such as timestamps
  may feed a column `sortValue` but are never published as active sort keys.
- Query-backed columns are `sortable: true` only when the backend adapter
  supports that exact key, or a documented alias, as a global sort. Hydrated
  post-page fields are never sortable query columns; expand the backend
  contract first. Production query-backed views keep a rendered-column contract
  test comparing their sortable keys with the supported query sort contract.

## Age And Metrics Columns

- Age columns come from `createAgeColumn`, which owns the right alignment and the timestamp
  sort value, or render `LiveAgeText` when a table needs its own
  ([live age](live-age.md)). The generic sort hook never infers Age from a key.
- Metric columns follow [resource metrics](../architecture/resource-metrics.md): usage is
  joined at serve and sorted in the backend. Rejected: metric domains, metric-row
  overlays, client-side metric merges, and local CPU/memory sorts over a
  query-backed page.

## Column sizing

- Widths come from persisted user state, the column definition, auto-width
  measurement, or the shared fallback. Columns never stretch to fill the
  viewport; narrower tables leave trailing space and wider tables scroll.
  Resizing affects only the declared column and respects `minWidth`,
  `maxWidth`, and `resizable`.
- Measurement considers every row of the current data page; never cap or stride
  it, because a skipped row can hold the widest value. `measurementSampleKey`
  may deduplicate only rows with guaranteed equivalent rendered width.
- Replacing the page forces every non-user-sized `autoWidth` column to
  recompute in both directions; a wider prior page never becomes the minimum.
  This pass reads the data page directly after render, not a visible-cell
  signature, because virtualization or loading can leave no rendered cells.
- Convert a measured rect for
  [app zoom](gridtable-interaction.md#interaction-boundaries) before storing a width.
- Header measurement reproduces the header cell inside a `gridtable-header` row,
  because header styles such as the uppercase transform live on the row.
- Measurement never mounts cell components or runs their effects. Plain
  composite values declare `measurementText`; composites whose wrapper changes
  box width declare an inert `measurementElement` with the rendered wrapper's
  host tag and classes, derived from the same presentation helpers.
- When a column changes from declared fixed to automatic sizing, its fresh
  measurement replaces persisted column-owned widths; only widths whose
  persisted source is `user` stay fixed.

## Custom metadata columns

- Every resource table declares `supportsCustomMetadataColumns`: `true` only when
  rows carry Kubernetes labels or annotations through `metadata` or the
  supported top-level compatibility fields, `false` for projected rows without
  them so the Columns menu omits a dead-end Add. Shared and query-backed wrappers
  forward the caller's value and never infer it from table mode.
- The editor offers only keys found on the loaded rows, with no free typing. Hiding a custom
  column and deleting it are separate operations.
- The durable key is `metadata:<label|annotation>:<exact-metadata-key>`; the
  heading is presentation only, so renaming preserves width, order, visibility,
  and favorite references. A source/key pair appears once per table scope; a
  label and an annotation with the same key are distinct.
- Custom columns are non-sortable until a query provider implements metadata-key ordering. A
  missing key renders `-`; a present empty string stays a present, blank value.
- Definitions persist under the table's cluster/view/namespace key and restore
  before order, visibility, or width pruning. Columns Reset keeps definitions.
  Favorites may reference a custom key but never own or recreate its
  definition; a deleted definition is ignored when the favorite applies.
