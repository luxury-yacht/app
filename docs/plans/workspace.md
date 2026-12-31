# Workspace verification

The [window contract](../architecture/application-lifecycle.md#windows)
covers native ownership. [Navigation](../frontend/navigation.md#window-navigation)
and [panel handoffs](../frontend/dockable-panels.md#acknowledged-handoffs)
describe the renderer responsibilities. The integration record is in
[migration.md](migration.md).

## Focused evidence

| Outcome | Evidence |
| --- | --- |
| Reload keeps the window intact | Directory and registry tests recover routes, order, table layouts and docked placements. The renderer harness restores Global with its hidden active cluster and namespace routes, including after failed discovery. |
| Replaced and stale writers cannot update a window | The selection regression reproduced an obsolete page removing a cluster. Selection now verifies the page again after waiting. Directory tests reject an out-of-order edit and foreign members without changing any field. |
| Closing and moving respect membership | Directory tests move a cluster with its arrangement and layout, reject a mismatched handoff, and confirm that a reopened cluster has no retired route. Frontend tests cover pending reads, blocked close, delayed publication and recovery after a page reload. |
| A renderer can recover window-specific table settings | A harness test replaces another window’s shared defaults between page lifetimes. The window recovers its own tab order and sort direction. Global layouts survive without an active cluster in directory tests. |
| Save cannot combine a stale reply with a changed window | A registry test reproduced a successful save after a reply was superseded. The capture now reports a conflict. Frontend tests check the submitted cursor against the last flushed command. They first reproduced a pending table change overtaking capture and transfer, then confirmed that both wait for its publication. |
| Saved state is present before renderer creation | Directory tests restore an existing saved view with Global, two cluster tabs and table state, and reject a later restore over a live writer. |

Focused Go race tests passed in `internal/panelwindow`, `internal/appwindow`
and `backend`. The focused frontend run passed 678 tests across 61 files,
including the shared app harness and Diagnostics. A subsequent run passed
58 tests across the three suites affected by the table flush change. TypeScript and local
complexity checks passed for these changes. The frontend harness simulates the
desktop boundary. Native interactions, coverage and the full release gate
are separate integrated checks.
