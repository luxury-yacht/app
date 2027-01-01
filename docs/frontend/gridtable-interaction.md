# GridTable Interaction

Row activation and selection, focus, dropdown placement, dock offsets, virtualization, and
native table accessibility. Apply the [shared contract](gridtable.md). Column measurement
and resizing are in [column sizing](gridtable-columns.md#column-sizing).

## Interaction boundaries

- `allowRowClick` says whether a pointer click on a cell's control also reaches the row. It
  defaults to `true` in the shared column factories. Set it to `false` where that must not
  happen. `Enter` on a control runs only that control, whatever `allowRowClick` says.
- In the main content area, every GridTable region (filters, header, body, footer) takes
  the right-dock offset, so nothing stays under a right-docked panel.
- **Focus and selection are separate.**
  - Go to Table View highlights its target even if a click on a cell control
    previously hid that highlight. The destination consumes the request
    when it finds the row, including on an unchanged page. A later page turn
    must not replay it.
  - `Enter` runs `onRowClick`.
  - `Space` only expands or collapses rows (`onRowExpandToggle`). In a table that cannot,
    the table claims it so the page does not scroll. A focused control keeps its own Space.
  - A pointer click runs `onRowPointerClick`. Controls inside the row are excluded unless
    they allow the row click.
  - **A pointer click on a row never opens an object.** Only a link in the row, its menu's
    Open, or `Enter` does. A mocked table that calls `onRowClick` on any click cannot show the difference.
  - A right-click that opens a menu marks its row as a click does. One that opens no menu
    changes nothing. The menu closes when its row loses focus or leaves
    the page, including when another window activates a different cluster.
  - A view with selection supplies `isRowSelected` and `onRowSelectionClear`. The shared
    renderer owns the class and `aria-selected`. Clicking empty space, moving by keyboard,
    and entering a nested table clear the highlight.
- Row-control Tab order and focus recovery: [keyboard.md](keyboard.md).
- Workloads and Nodes open a row's Pods under it from the Pods count or `Space`. A click
  only highlights; `Enter` and the Kind and Name links open the object. Open rows are kept
  per cluster, view, and namespace until the cluster closes, and one clears when its row
  leaves the settled rows. Pod jumps land in the Pods view, never in a nested table.
- **CSS app zoom:** `getBoundingClientRect()` is scaled, and `scrollTop`, `clientHeight`,
  `offsetWidth`, fixed `left`/`top`, and virtual positions are not. Divide rects, and
  `window.innerWidth` and `innerHeight`, by `getAppZoomFactor()` before mixing them. Check
  at 50% and 200%, because at 100% a mistake does not show.
- Filter and Columns menus are portaled. They measure both axes on open, end-align when
  they would overflow, and stay within the visible width.

## Row detail

- `rowDetail` shows each open row's content in a native row directly under it. The view
  owns which rows are open, and `withRowDetailToggle` makes a count column the opener. A
  nested table renders `embedded` and takes no dock offsets; its parent already did.
- The accent rail and highlight mark only selected, focused, and hovered rows, so a
  selected row beside an open detail never reads as part of it. A detail takes its own
  row's highlight, and `getGroupClassName` tints the two as one block.
- A detail is exactly as wide as the view. That keeps it pinned while its parent scrolls
  sideways. Its height is capped, and a longer nested table scrolls inside.
- Opening scrolls a detail into view once, vertically only. Refreshes never scroll.
- Open rows stay mounted outside the virtual window and are keyed by row identity, so
  nested tables keep their state through sorting and refreshes.
- **One table holds the keyboard at a time,** and only it shows a row highlight.
  - Up and Down walk every row in screen order, into and out of nested tables. Alt+Up and
    Alt+Down skip nested tables. Home and End reach the first and last row on screen. Page
    Up and Page Down stay in the table that holds the keyboard.
  - The parent treats focus and input inside a detail as not its own. `Escape` from a
    detail, outside a text field, and closing a detail that has focus return to its row.
  - Cmd/Ctrl+F focuses the filter of the table that holds the keyboard. Escape in a filter
    bar returns to the rows and keeps the filter.
  - Shift+Tab must retrace Tab exactly, so other details are `data-focus-trap-ignore` and
    the parent's rows leave Tab order while a nested table holds the keyboard.
- DOM queries over a table use `queryOwnGridTableElements` or `isInNestedRowDetail`, or
  they reach a nested table's rows.

## Batch select

- A table opts in with `batchSelection`. At rest it adds only one toolbar button. The
  checkbox column exists only in the mode, and the action bar shows only while the
  selected rows have an action.
- Views whose kinds are too consequential to remove several at once do not opt in: Browse,
  API Resources, Namespaces, and Helm.
- `useBatchObjectActions` takes eligibility from the same policy and permission checks as
  a row's context menu.
- A row click selects, and Shift extends the range. A right-click never checks a row, and
  links in a row still open their object.
- **Only rows on screen count.** Hidden rows and other pages are neither counted nor acted
  on. Query-wide selection stays out
  ([large-data contract](../architecture/large-data.md#contract)).
- While `pageStale` is set, the rows are not the current query's page, so actions show
  disabled. A live refetch of the same page does not set it, and a failed new query keeps
  it set.
- **A selection belongs to the object that was checked.** Its key and every write carry
  the UID, so a replacement under the same name is never touched. A row without a UID is
  offered no action. Backend: [object actions](../architecture/permissions.md#object-actions).
- The state belongs to `scopeKey` and resets when it changes. A batch still running
  reports its result but cannot change the new scope.
- A delete counts as done on a 404 only when the error's `ref` is the deleted object.
- Retry shows only when every failure is a definite refusal. After any other error the
  write may have landed, so the row shows Unknown and stays selected, and running again is
  a new confirmed action.
- Each object holds its slot until its backend call returns. Never add a frontend timer:
  it would free the slot while the call still runs. A cluster that stops answering stops
  the batch from starting more, but one `RequestInterrupted` does not.
- The running dialog cannot be dismissed, so nothing may keep the results from replacing
  it: an `onRunComplete` or a reporter that throws changes no outcome.
- The dialog blocks app shortcuts, so the view that reports stays open. If the view goes
  anyway, queued objects do not start.
- Lists group by group, version, and kind, because kinds can share a name.
- Nodes drain with one set of options and one job per node, all at once. Every node delete
  warns about workload pods, because nothing the app reads proves a drained node stays
  empty. Retrying a node delete returns to that warning, with focus on Cancel. Targets:
  [drain target binding](../workflows/operation-lifecycle.md#drain-target-binding).

## DOM and identity rules

- Treat `data-row-key` and `data-column` as data. Look rows up with shared helpers or
  `dataset` comparisons, never with a CSS selector built from a raw key.
- Rows carry no DOM id, because two tables can show the same row. A detail region's id
  comes from `getGridTableRowDetailId`.

### Accessibility model

- `GridTable` renders native table elements through `AriaGridPrimitives.tsx`. App-log
  grids, tests, and stories use those primitives or `GridTable`, never synthetic roles.
- The table is the one keyboard entry point, and DOM focus stays on it while the arrow
  keys move the focused row. Virtual rows stay direct `tbody` children.
- The body table sits inside a separate `.gridtable-wrapper` viewport. Bind scrolling,
  measurement, and virtualization to the wrapper and focus to the table. Merging the two
  removes horizontal scrolling.
- Left and Right keep native horizontal scrolling. Ctrl+Left/Right (Command on macOS)
  change page, and stay unhandled when there is none that way.
- Sortable labels are native buttons. Resize handles are separators that the keyboard can
  adjust.
